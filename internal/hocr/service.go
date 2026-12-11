package hocr

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"html"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lehigh-university-libraries/htr/pkg/ocrpage"
	"github.com/lehigh-university-libraries/htr/pkg/providers"
	"github.com/lehigh-university-libraries/htr/pkg/segment"
	"github.com/lehigh-university-libraries/scribe/internal/config"
	"github.com/lehigh-university-libraries/scribe/internal/iiif"
	"github.com/lehigh-university-libraries/scribe/internal/imageservice"
	"github.com/lehigh-university-libraries/scribe/internal/pagelayout"
	"github.com/lehigh-university-libraries/scribe/internal/providerregistry"
	"github.com/lehigh-university-libraries/scribe/internal/safefile"
	"github.com/lehigh-university-libraries/scribe/internal/uploadlimits"
	"github.com/lehigh-university-libraries/scribe/internal/worddetection"
)

type Service struct {
	auditLogger ProviderCallAuditLogger
	registry    providerregistry.Registry
}

type ProviderCallAuditRecord struct {
	DiagnosticResponse string
	InputTokens        uint64
	OutputTokens       uint64
	ThoughtTokens      uint64
	WorkspaceID        uint64
	SessionID          string
	ItemImageID        *uint64
	ContextID          *uint64
	Provider           string
	Model              string
	Operation          string
	ErrorMessage       string
	HTTPStatus         *int
	DurationMS         int64
}

type ProviderCallAuditLogger func(context.Context, ProviderCallAuditRecord)

const (
	maxProviderAuditErrorBytes = 2 << 10
)

type providerCallMetadata struct {
	WorkspaceID uint64
	SessionID   string
	ItemImageID *uint64
	ContextID   *uint64
}

type providerCallMetadataKey struct{}
type transcriptionOptionsKey struct{}
type segmentationHintsKey struct{}

// DiplomaticTranscriptionInstructions is the shared text policy for line and
// page OCR. Collection-specific inclusion rules belong in the context prompt.
const DiplomaticTranscriptionInstructions = "Transcribe only the visible text exactly as written. Preserve original spelling, punctuation, capitalization, abbreviations, language, script and character forms. Do not modernize or simplify characters, translate, summarize, correct errors, add unwritten accents or vowel marks, or complete missing text from memory, including familiar phrases and quotations. Preserve visible line breaks. Mark uncertain or partly illegible text with [?] instead of guessing."

const defaultTranscriptionPrompt = DiplomaticTranscriptionInstructions + " Return ONLY the transcribed text with no commentary, added numbering, or explanation. If the entire text is not legible or cannot be read, return exactly: not legible."

var (
	// ErrNoTranscription means the provider returned no usable transcription,
	// including an unreadable region, exhausted output, or echoed instructions.
	// Callers may isolate this outcome
	// to one segment without treating provider or image-pipeline failures as
	// equivalent.
	ErrNoTranscription = errors.New("provider returned no transcription")
	// ErrPermanentProviderRequest classifies a redacted provider failure that
	// cannot succeed when the same job input is retried, such as bad
	// credentials or a rejected model request.
	ErrPermanentProviderRequest = errors.New("permanent provider request failure")
	// ErrRetryableProviderRequest classifies a redacted transient provider
	// failure. It carries no remote response body, URL, or credential detail.
	ErrRetryableProviderRequest = errors.New("retryable provider request failure")
)

// providerRequestError deliberately does not unwrap its cause. Provider
// libraries may include response bodies, URLs, or credentials in error text;
// allowing that error to escape would expose it through worker logs and audit
// rows. Is preserves cancellation/deadline checks without exposing the cause.
type providerRequestError struct {
	message   string
	cause     error
	status    int
	retryable bool
	permanent bool
}

func (e *providerRequestError) Error() string { return e.message }

func (e *providerRequestError) Is(target error) bool {
	if e == nil {
		return false
	}
	if target == ErrPermanentProviderRequest {
		return e.permanent
	}
	if target == ErrRetryableProviderRequest {
		return e.retryable
	}
	return e.cause != nil && errors.Is(e.cause, target)
}

type hocrFailureCategory string

const (
	hocrFailureCanceled hocrFailureCategory = "canceled"
	hocrFailureTimeout  hocrFailureCategory = "timeout"
	hocrFailureProvider hocrFailureCategory = "provider"
	hocrFailureInternal hocrFailureCategory = "internal"
)

// logHOCRFailure is the only hOCR processing-error logging boundary. Provider,
// HTTP, filesystem, image-decoder, and subprocess errors can contain document
// text, credentials, response bodies, URLs, and temporary paths, so their Error
// strings are never attached to logs.
func logHOCRFailure(message string, err error, attrs ...any) {
	category := hocrFailureInternal
	switch {
	case errors.Is(err, context.Canceled):
		category = hocrFailureCanceled
	case errors.Is(err, context.DeadlineExceeded):
		category = hocrFailureTimeout
	default:
		var providerFailure *providerRequestError
		if errors.As(err, &providerFailure) {
			category = hocrFailureProvider
			if providerFailure.status != 0 {
				attrs = append(attrs, "http_status", providerFailure.status)
			}
		}
	}
	attrs = append(attrs,
		"category", category,
		"error_type", fmt.Sprintf("%T", err),
	)
	slog.Warn(message, attrs...)
}

type transcriptionTaskKey struct{}

// WithTranscriptionTask selects server-owned task instructions for a structured
// OCR operation while preserving context-owned prompt and sampling options.
func WithTranscriptionTask(ctx context.Context, task string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, transcriptionTaskKey{}, task)
}

type transcriptionOptions struct {
	SystemPrompt string
	Temperature  *float64
}

func NewService(options ...providerregistry.Option) *Service {
	slog.Info("Initializing hOCR service (registered line segmentation + LLM transcription)")
	return &Service{registry: providerregistry.New(config.Get().Config, options...)}
}

func (s *Service) SetProviderCallAuditLogger(logger ProviderCallAuditLogger) {
	s.auditLogger = logger
}

func (s *Service) auditProviderCall(ctx context.Context, record ProviderCallAuditRecord) {
	if s == nil {
		return
	}
	if record.ErrorMessage != "" && !safeAuditFailure(record.ErrorMessage) {
		record.ErrorMessage = redactProviderError(errors.New(record.ErrorMessage), record.HTTPStatus).Error()
	}
	meta := providerCallMetadataFromContext(ctx)
	if record.WorkspaceID == 0 {
		record.WorkspaceID = meta.WorkspaceID
	}
	if record.SessionID == "" {
		record.SessionID = meta.SessionID
	}
	if record.ItemImageID == nil {
		record.ItemImageID = meta.ItemImageID
	}
	if record.ContextID == nil {
		record.ContextID = meta.ContextID
	}
	for _, secret := range providerAPIKeysFromContext(ctx) {
		if secret == "" {
			continue
		}
		record.ErrorMessage = strings.ReplaceAll(record.ErrorMessage, secret, "[REDACTED]")
	}
	record.ErrorMessage = boundedProviderAuditError(record.ErrorMessage)
	attrs := []any{
		"workspace_id", record.WorkspaceID,
		"session_id", record.SessionID,
		"provider", record.Provider,
		"model", record.Model,
		"operation", record.Operation,
		"duration_ms", record.DurationMS,
	}
	if record.ItemImageID != nil {
		attrs = append(attrs, "item_image_id", *record.ItemImageID)
	}
	if record.ContextID != nil {
		attrs = append(attrs, "context_id", *record.ContextID)
	}
	if record.HTTPStatus != nil {
		attrs = append(attrs, "http_status", *record.HTTPStatus)
	}
	if record.ErrorMessage != "" {
		attrs = append(attrs, "category", hocrFailureProvider, "failure", record.ErrorMessage, "diagnostic_response_captured", record.DiagnosticResponse != "")
		slog.Warn("provider call", attrs...)
	} else {
		slog.Info("provider call", attrs...)
	}
	if s.auditLogger != nil {
		s.auditLogger(ctx, record)
	}
}

func boundedProviderAuditError(value string) string {
	if len(value) <= maxProviderAuditErrorBytes {
		return value
	}
	digest := sha256.Sum256([]byte(value))
	return fmt.Sprintf("[TRUNCATED original_bytes=%d sha256=%x]", len(value), digest[:])
}

func WithProviderCallMetadata(ctx context.Context, workspaceID uint64, sessionID string, itemImageID, contextID *uint64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	metadata := providerCallMetadataFromContext(ctx)
	if workspaceID != 0 {
		metadata.WorkspaceID = workspaceID
	}
	if strings.TrimSpace(sessionID) != "" {
		metadata.SessionID = strings.TrimSpace(sessionID)
	}
	if itemImageID != nil {
		metadata.ItemImageID = itemImageID
	}
	if contextID != nil {
		metadata.ContextID = contextID
	}
	return context.WithValue(ctx, providerCallMetadataKey{}, providerCallMetadata{
		WorkspaceID: metadata.WorkspaceID,
		SessionID:   metadata.SessionID,
		ItemImageID: metadata.ItemImageID,
		ContextID:   metadata.ContextID,
	})
}

func providerCallMetadataFromContext(ctx context.Context) providerCallMetadata {
	if ctx == nil {
		return providerCallMetadata{}
	}
	meta, _ := ctx.Value(providerCallMetadataKey{}).(providerCallMetadata)
	return meta
}

func providerAPIKeysFromContext(ctx context.Context) []string {
	keys := providerregistry.ContextCredentialValues(ctx)
	runtime := config.Get().Secrets
	for _, value := range []string{runtime.OpenAIAPIKey, runtime.GeminiAPIKey} {
		if value = strings.TrimSpace(value); value != "" {
			keys = append(keys, value)
		}
	}
	return keys
}

// WithTranscriptionOptions attaches context-owned prompt and sampling options
// to every provider call made by an OCR operation.
func WithTranscriptionOptions(ctx context.Context, systemPrompt string, temperature *float64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	var copiedTemperature *float64
	if temperature != nil {
		value := *temperature
		copiedTemperature = &value
	}
	return context.WithValue(ctx, transcriptionOptionsKey{}, transcriptionOptions{
		SystemPrompt: strings.TrimSpace(systemPrompt),
		Temperature:  copiedTemperature,
	})
}

func promptFromContext(ctx context.Context, taskPrompt string) string {
	taskPrompt = strings.TrimSpace(taskPrompt)
	if ctx == nil {
		return taskPrompt
	}
	if task, ok := ctx.Value(transcriptionTaskKey{}).(string); ok {
		taskPrompt = strings.TrimSpace(task)
	}
	options, _ := ctx.Value(transcriptionOptionsKey{}).(transcriptionOptions)
	if options.SystemPrompt == "" {
		return taskPrompt
	}
	if taskPrompt == "" {
		return options.SystemPrompt
	}
	return options.SystemPrompt + "\n\nTask instructions:\n" + taskPrompt
}

func temperatureFromContext(ctx context.Context) float64 {
	if ctx == nil {
		return 0
	}
	options, _ := ctx.Value(transcriptionOptionsKey{}).(transcriptionOptions)
	if options.Temperature == nil {
		return 0
	}
	return *options.Temperature
}

// ProcessingContext carries the parameters from a store.Context into the
// processing pipeline without importing the store package (avoids cycles).
type ProcessingContext struct {
	DocumentType          string
	SegmentationModel     string // Server-registered line segmentor selection.
	TranscriptionProvider string
	TranscriptionModel    string
	Temperature           *float64
	SystemPrompt          string
	// SegmentOnly skips LLM transcription and returns hOCR with line bounding
	// boxes only. Used when the client will handle transcription via a batch job.
	SegmentOnly bool
}

// ProcessImageWithContext runs the full pipeline using the supplied context and
// returns the generated hOCR plus the effective provider/model used.
func (s *Service) ProcessImageWithContext(ctx context.Context, imagePath string, pctx ProcessingContext) (string, string, string, error) {
	goCtx := ctx
	if goCtx == nil {
		goCtx = context.Background()
	}
	goCtx = WithTranscriptionOptions(goCtx, pctx.SystemPrompt, pctx.Temperature)
	goCtx = context.WithValue(goCtx, segmentationHintsKey{}, segment.Hints{DocumentType: pctx.DocumentType})

	width, height, err := s.getImageDimensions(goCtx, imagePath)
	if err != nil {
		return "", "", "", fmt.Errorf("get image dimensions: %w", err)
	}

	selectedWords, selectedProvider, err := s.detectWithModel(goCtx, imagePath, pctx.SegmentationModel, width, height)
	if err != nil {
		return "", "", "", fmt.Errorf("segmentation failed (model=%s): %w", pctx.SegmentationModel, err)
	}
	slog.Info("Word detection complete",
		"segmentation_model", pctx.SegmentationModel,
		"selected_provider", selectedProvider,
		"word_count", len(selectedWords))

	lines := s.groupWordsIntoLines(selectedWords)

	// SegmentOnly: return line boxes without any transcription.
	if pctx.SegmentOnly {
		slog.Info("Segment-only mode: skipping transcription", "line_count", len(lines))
		return s.generateHOCRFromDetectedLines(lines, width, height), selectedProvider, "", nil
	}

	llmProvider, providerName, model, err := s.initLLMProvider(ctx, pctx.TranscriptionProvider, pctx.TranscriptionModel)
	if err != nil {
		return "", "", "", fmt.Errorf("init LLM provider: %w", err)
	}

	transcribedWords, err := s.transcribeLines(goCtx, imagePath, lines, llmProvider, providerName, model)
	if err != nil {
		return "", "", "", fmt.Errorf("transcribe words: %w", err)
	}

	return AddProvenance(s.generateHOCRFromWords(transcribedWords, width, height), providerName, model), providerName, model, nil
}

// detectWithModel selects and runs the appropriate segmentation provider.
// Selection parsing, trusted endpoint routing, and factory construction all
// live in providerregistry so every runtime and catalog consumer agrees.
func (s *Service) detectWithModel(ctx context.Context, imagePath, segModel string, imageWidth, imageHeight int) ([]worddetection.WordBox, string, error) {
	return s.detectPageWithModel(ctx, imagePath, segModel, imageWidth, imageHeight, nil)
}

// SegmentImageWithContext returns the explicit geometry alongside the derived
// hOCR representation. The page is handed to canonical IIIF persistence rather
// than reconstructed from a lossy hOCR parse.
func (s *Service) SegmentImageWithContext(ctx context.Context, imagePath string, pctx ProcessingContext) (ocrpage.Page, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	width, height, err := s.getImageDimensions(ctx, imagePath)
	if err != nil {
		return ocrpage.Page{}, "", err
	}
	ctx = context.WithValue(ctx, segmentationHintsKey{}, segment.Hints{DocumentType: pctx.DocumentType})
	var page ocrpage.Page
	words, provider, err := s.detectPageWithModel(ctx, imagePath, pctx.SegmentationModel, width, height, &page)
	if err != nil {
		return ocrpage.Page{}, provider, err
	}
	if page.Width == 0 {
		lines := make([]ocrpage.Line, len(words))
		for i, box := range words {
			lines[i] = ocrpage.Line{ID: fmt.Sprintf("line_%d", i), Box: ocrpage.Rect{X1: box.X, Y1: box.Y, X2: box.X + box.Width, Y2: box.Y + box.Height}}
		}
		page = ocrpage.FromLines(width, height, lines)
	}
	return page, provider, nil
}

func (s *Service) detectPageWithModel(ctx context.Context, imagePath, segModel string, imageWidth, imageHeight int, page *ocrpage.Page) ([]worddetection.WordBox, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()
	model := strings.TrimSpace(segModel)
	if model == "" {
		model = s.registry.DefaultSegmentation()
	}
	audit := func(operationErr error) error {
		redactedErr := redactSegmentationError(operationErr)
		record := ProviderCallAuditRecord{
			Provider: "segmentor", Model: model, Operation: "segment_image",
			DurationMS: time.Since(started).Milliseconds(),
		}
		if redactedErr != nil {
			record.ErrorMessage = redactedErr.Error()
			var providerErr *providerRequestError
			if errors.As(redactedErr, &providerErr) && providerErr.status != 0 {
				record.HTTPStatus = &providerErr.status
			}
		}
		s.auditProviderCall(ctx, record)
		return redactedErr
	}
	registry := s.registry.ForWorker(ctx)
	descriptor, _, _, err := registry.ResolveSegmentor(segModel)
	if err != nil {
		return nil, "", audit(err)
	}
	release, err := providerregistry.AcquireHostedRoute(ctx, descriptor.Endpoint)
	if err != nil {
		return nil, "", audit(err)
	}
	defer release()
	detector, err := registry.NewSegmentor(segModel)
	if err != nil {
		return nil, "", audit(err)
	}
	var words []worddetection.WordBox
	var provider string
	if pages, ok := detector.(interface {
		Segment(context.Context, string, segment.Hints) (segment.Result, error)
	}); ok {
		hints, _ := ctx.Value(segmentationHintsKey{}).(segment.Hints)
		if hints.DocumentType == "" {
			hints.DocumentType = "generic"
		}
		var result segment.Result
		result, err = pages.Segment(ctx, imagePath, hints)
		if err == nil && hints.DocumentType == "letter" {
			result.Page = pagelayout.LetterSpread(result.Page)
		}
		if page != nil && err == nil {
			*page = result.Page
		}
		provider = result.Page.Provenance.Provider
		for _, line := range result.Page.Lines() {
			words = append(words, worddetection.WordBox{X: line.Box.X1, Y: line.Box.Y1, Width: line.Box.X2 - line.Box.X1, Height: line.Box.Y2 - line.Box.Y1, Text: line.Text, Confidence: line.Confidence})
		}
	} else {
		words, provider, err = detector.DetectWords(ctx, imagePath)
	}
	if err != nil {
		return nil, provider, audit(err)
	}
	// A page contains both line and word annotations. Reserving half of the
	// canonical capacity for lines prevents segmentation from creating an
	// uncommittable page or unbounded transcription fan-out.
	if err := worddetection.ValidateBoxes(words, imageWidth, imageHeight, iiif.MaxAnnotationsPerPage/2); err != nil {
		return nil, provider, audit(err)
	}
	_ = audit(nil)
	return words, provider, nil
}

// redactSegmentationError prevents subprocess output, local paths, remote
// response content, and other provider diagnostics from crossing the hOCR
// service boundary. The cause is deliberately not unwrapped; Is retains only
// the cancellation semantics needed by workers and request handlers.
func redactSegmentationError(err error) error {
	if err == nil {
		return nil
	}
	var htrError *providers.Error
	if errors.As(err, &htrError) {
		return redactProviderError(err, nil)
	}
	switch {
	case errors.Is(err, context.Canceled):
		return &providerRequestError{message: "segmentation provider request canceled", cause: err}
	case errors.Is(err, context.DeadlineExceeded):
		return &providerRequestError{message: "segmentation provider request timed out", cause: err}
	default:
		return &providerRequestError{message: "segmentation provider request failed", cause: err}
	}
}

// SafeProviderFailureMessage returns only Scribe's fixed categorical provider
// message. Callers may expose it inside an already-authorized resource without
// leaking upstream bodies, URLs, credentials, paths, or model output.
func SafeProviderFailureMessage(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	var redacted *providerRequestError
	if errors.As(err, &redacted) && redacted != nil {
		return redacted.Error(), true
	}
	var htrError *providers.Error
	if !errors.As(err, &htrError) {
		return "", false
	}
	redactedErr := redactProviderError(htrError, nil)
	if !errors.As(redactedErr, &redacted) || redacted == nil {
		return "", false
	}
	return redacted.Error(), true
}

func (s *Service) TranscribeRegionWithContext(ctx context.Context, imagePath string, minX, minY, maxX, maxY int, providerOverride, modelOverride string) (string, error) {
	if maxX <= minX || maxY <= minY {
		return "", fmt.Errorf("invalid bbox")
	}
	if minX == 0 && minY == 0 {
		return s.transcribeImageFile(ctx, imagePath, providerOverride, modelOverride, "transcribe_region")
	}
	return s.transcribeRegionFromPath(ctx, imagePath, minX, minY, maxX, maxY, providerOverride, modelOverride)
}

func (s *Service) TranscribeImageWithContext(ctx context.Context, imagePath, providerOverride, modelOverride string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return s.transcribeImageFile(ctx, imagePath, providerOverride, modelOverride, "transcribe_image")
}

func (s *Service) transcribeRegionFromPath(ctx context.Context, imagePath string, minX, minY, maxX, maxY int, providerOverride, modelOverride string) (string, error) {
	if maxX <= minX || maxY <= minY {
		return "", fmt.Errorf("invalid bbox")
	}
	llmProvider, providerName, model, err := s.initLLMProvider(ctx, providerOverride, modelOverride)
	if err != nil {
		return "", fmt.Errorf("failed to initialize LLM provider: %w", err)
	}

	lineImagePath, err := s.extractLineImage(ctx, imagePath, minX, minY, maxX, maxY, 0)
	if err != nil {
		return "", fmt.Errorf("failed to extract region image: %w", err)
	}
	defer os.Remove(lineImagePath)

	return s.extractTranscriptionFromImageWithOperation(ctx, llmProvider, providerName, model, lineImagePath, "transcribe_region")
}

func (s *Service) transcribeImageFile(ctx context.Context, imagePath, providerOverride, modelOverride, operation string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	llmProvider, providerName, model, err := s.initLLMProvider(ctx, providerOverride, modelOverride)
	if err != nil {
		return "", fmt.Errorf("failed to initialize LLM provider: %w", err)
	}

	return s.extractTranscriptionFromImageWithOperation(ctx, llmProvider, providerName, model, imagePath, operation)
}

func (s *Service) extractTranscriptionFromImageWithOperation(ctx context.Context, llmProvider providers.Client, providerName, model, imagePath, operation string) (string, error) {
	imageData, err := safefile.ReadFileLimit(imagePath, uploadlimits.MaxImageBytes)
	if err != nil {
		return "", fmt.Errorf("failed to read image for transcription: %w", err)
	}
	image := providerImage(imagePath, imageData)

	if _, ok := ctx.Value(transcriptionTaskKey{}).(string); ok {
		operation = "transcribe_page"
	}
	prompt := promptFromContext(ctx, defaultTranscriptionPrompt)
	config, err := s.providerConfig(providerName, model, prompt, temperatureFromContext(ctx))
	if err != nil {
		return "", err
	}

	text, err := s.extractTextWithRetry(ctx, llmProvider, providerName, config, imagePath, image, operation)
	if err != nil {
		return "", fmt.Errorf("failed to transcribe image: %w", err)
	}

	text = strings.TrimSpace(text)
	if text == "" || s.isRefusalOrIllegible(text) {
		return "", ErrNoTranscription
	}
	return text, nil
}

func (s *Service) extractTextWithRetry(
	ctx context.Context,
	llmProvider providers.Client,
	providerName string,
	providerConfig providers.Config,
	imagePath string,
	image providers.Image,
	operation string,
) (string, error) {
	descriptor, err := s.registry.ForWorker(ctx).ResolveProvider(providerName)
	if err != nil {
		return "", err
	}
	endpoint := descriptor.EndpointForModel(providerConfig.Model)
	release, err := providerregistry.AcquireHostedRoute(ctx, endpoint)
	if err != nil {
		return "", err
	}
	defer release()
	retry := descriptor.Limits.Retry
	if descriptor.ID == "ollama" && endpoint.Audience != "" {
		retry.MaxAttempts = 1
	}
	if retry.MaxAttempts < 1 {
		retry.MaxAttempts = 1
	}

	var lastErr error
	for attempt := 1; attempt <= retry.MaxAttempts; attempt++ {
		text, err := s.executeProvider(ctx, llmProvider, descriptor.ID, providerConfig, imagePath, image, operation)
		if err == nil {
			return text, nil
		}
		err = redactProviderError(err, nil)
		lastErr = err

		if !isRetriableProviderError(err) || attempt == retry.MaxAttempts {
			break
		}

		delay := retry.BaseDelay * time.Duration(1<<(attempt-1))
		if retry.MaxDelay > 0 && delay > retry.MaxDelay {
			delay = retry.MaxDelay
		}
		logHOCRFailure(
			"provider request failed; retrying with backoff",
			err,
			"provider", descriptor.ID,
			"attempt", attempt,
			"max_attempts", retry.MaxAttempts,
			"delay_ms", delay.Milliseconds(),
		)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(delay):
		}
	}
	return "", lastErr
}

func (s *Service) executeProvider(
	ctx context.Context,
	client providers.Client,
	providerName string,
	cfg providers.Config,
	imagePath string,
	image providers.Image,
	operation string,
) (string, error) {
	descriptor, err := s.registry.ResolveProvider(providerName)
	if err != nil {
		return "", redactProviderError(err, nil)
	}
	var text string
	switch descriptor.Execution {
	case providerregistry.ExecutionAdapter:
		if client == nil {
			err = providers.NewError(providers.ErrorInvalidRequest, 0, false, nil)
			break
		}
		text, err = s.extractTextWithProvider(ctx, client, descriptor.ID, cfg, image, operation)
	default:
		err = fmt.Errorf("provider execution mode is not installed")
	}
	return text, redactProviderError(err, nil)
}

func (s *Service) providerConfig(providerName, model, prompt string, temperature float64) (providers.Config, error) {
	return s.registry.ProviderConfig(providerName, model, prompt, temperature)
}

func (s *Service) extractTextWithProvider(
	ctx context.Context,
	client providers.Client,
	providerName string,
	config providers.Config,
	image providers.Image,
	operation string,
) (string, error) {
	started := time.Now()
	if providerName == "gemini" && operation == "transcribe_page" {
		ctx = providerregistry.WithStructuredPageOutput(ctx)
	}
	var capture *providerregistry.DiagnosticResponse
	if providerDiagnosticsEnabled() {
		ctx, capture = providerregistry.WithDiagnosticResponse(ctx)
	}
	request := providers.Request{
		Model:       config.Model,
		Prompt:      config.Prompt,
		Temperature: config.Temperature,
		Image:       image,
	}
	if providerName == "ollama" && config.Model == "glm-ocr:bf16" && operation == "transcribe_page" {
		request.Format = []byte(`{"type":"object","properties":{"lines":{"type":"array","items":{"type":"object","properties":{"id":{"type":"integer"},"text":{"type":"string"}},"required":["id","text"]}}},"required":["lines"]}`)
	}
	result, err := client.Extract(ctx, request)
	if err == nil && echoedTranscriptionPrompt(ctx, result.Text, config.Prompt) {
		// Keep billed usage, but never let echoed instructions become OCR state.
		result.Text = ""
		err = &providerRequestError{message: "provider repeated transcription instructions", cause: ErrNoTranscription}
	}
	if err == nil && (strings.TrimSpace(result.Text) == "" || s.isRefusalOrIllegible(result.Text)) {
		err = &providerRequestError{message: "provider returned no transcription", cause: ErrNoTranscription}
	}
	redactedErr := redactProviderError(err, nil)
	record := ProviderCallAuditRecord{
		Provider: providerName, Model: config.Model, Operation: operation,
		InputTokens:   nonnegativeTokens(result.Usage.InputTokens),
		OutputTokens:  nonnegativeTokens(result.Usage.OutputTokens),
		ThoughtTokens: nonnegativeTokens(result.Usage.ThoughtTokens),
		DurationMS:    time.Since(started).Milliseconds(),
	}
	if redactedErr != nil {
		record.ErrorMessage = redactedErr.Error()
		record.DiagnosticResponse = diagnosticResponse(ctx, capture)
		if providerErr, ok := redactedErr.(*providerRequestError); ok && providerErr.status != 0 {
			record.HTTPStatus = &providerErr.status
		}
	}
	s.auditProviderCall(ctx, record)
	return result.Text, redactedErr
}

func echoedTranscriptionPrompt(ctx context.Context, text, prompt string) bool {
	normalize := func(value string) string { return strings.ToLower(strings.Join(strings.Fields(value), " ")) }
	text, prompt = normalize(text), normalize(prompt)
	if prompt == "" {
		return false
	}
	if text == prompt {
		return true
	}
	options, _ := ctx.Value(transcriptionOptionsKey{}).(transcriptionOptions)
	if instruction := normalize(options.SystemPrompt); instruction != "" && text == instruction {
		return true
	}
	// Match the complete server-owned task instructions, including when a model
	// inserts them between real lines. Ordinary phrases about transcription or
	// illegibility remain valid document text.
	task := normalize(defaultTranscriptionPrompt)
	return strings.Contains(prompt, task) && strings.Contains(text, task)
}

func providerImage(imagePath string, data []byte) providers.Image {
	return providers.Image{
		Data:      data,
		MediaType: detectImageContentType(imagePath, data),
		Filename:  filepath.Base(imagePath),
	}
}

// redactProviderError converts an untrusted provider error into a categorical
// error before it can reach logs, audit persistence, job state, or an API
// response. HTR errors are typed and already redacted; Scribe maps those types
// to its stable job/audit vocabulary without inspecting untrusted text.
func redactProviderError(err error, explicitStatus *int) error {
	if err == nil {
		return nil
	}
	if alreadyRedacted, ok := err.(*providerRequestError); ok {
		return alreadyRedacted
	}
	if errors.Is(err, context.Canceled) {
		return &providerRequestError{message: "provider request canceled", cause: context.Canceled}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &providerRequestError{message: "provider request timed out", cause: context.DeadlineExceeded, retryable: true}
	}

	status := 0
	if explicitStatus != nil && *explicitStatus >= 300 && *explicitStatus <= 599 {
		status = *explicitStatus
	}
	var htrError *providers.Error
	if errors.As(err, &htrError) {
		status = htrError.StatusCode
		message := "provider request failed"
		cause := error(nil)
		retryable := htrError.Retryable
		permanent := !retryable
		switch htrError.Kind {
		case providers.ErrorInvalidRequest:
			message = "provider request was rejected"
			permanent = true
			retryable = false
		case providers.ErrorAuthentication:
			message = "provider authentication failed"
			permanent = true
			retryable = false
		case providers.ErrorCanceled:
			message, cause = "provider request canceled", context.Canceled
			retryable = false
			permanent = false
		case providers.ErrorTimeout:
			message, cause = "provider request timed out", context.DeadlineExceeded
			retryable = true
			permanent = false
		case providers.ErrorResponseTooLarge:
			message = "provider response exceeded configured limit"
		case providers.ErrorRateLimited:
			message = "provider request was rate limited"
			retryable = true
			permanent = false
		case providers.ErrorInvalidResponse:
			message = "provider returned an invalid response"
		case providers.ErrorOutputLimit:
			message, cause = "provider output token limit reached", ErrNoTranscription
			permanent = false
			retryable = false
		}
		if status != 0 && (htrError.Kind == providers.ErrorUpstream || htrError.Kind == providers.ErrorRateLimited || htrError.Kind == providers.ErrorAuthentication || htrError.Kind == providers.ErrorInvalidRequest || htrError.Kind == providers.ErrorTimeout) {
			message = fmt.Sprintf("provider request failed with HTTP status %d", status)
		}
		return &providerRequestError{message: message, cause: cause, status: status, retryable: retryable, permanent: permanent}
	}
	if status != 0 {
		retryable := status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= http.StatusInternalServerError
		return &providerRequestError{
			message:   fmt.Sprintf("provider request failed with HTTP status %d", status),
			status:    status,
			retryable: retryable,
			permanent: !retryable,
		}
	}

	return &providerRequestError{message: "provider request failed", permanent: true}
}

func isRetriableProviderError(err error) bool {
	return errors.Is(err, ErrRetryableProviderRequest)
}

func (s *Service) getImageDimensions(ctx context.Context, imagePath string) (int, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	f, err := safefile.Open(imagePath)
	if err != nil {
		return 0, 0, fmt.Errorf("open image for dimension lookup: %w", err)
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	if err != nil {
		data, readErr := safefile.ReadFileLimit(imagePath, uploadlimits.MaxImageBytes)
		if readErr != nil {
			return 0, 0, fmt.Errorf("decode image config: %w", err)
		}
		client := imageservice.New()
		if !client.Enabled() {
			return 0, 0, fmt.Errorf("decode image config: %w", err)
		}
		normalized, normalizeErr := client.Normalize(ctx, data, detectImageContentType(imagePath, data))
		if normalizeErr != nil {
			return 0, 0, fmt.Errorf("decode image config: %w", err)
		}
		cfg, format, err = image.DecodeConfig(bytes.NewReader(normalized))
		if err != nil {
			return 0, 0, fmt.Errorf("decode image config: %w", err)
		}
	}
	if err := uploadlimits.ValidateImageDimensions(cfg.Width, cfg.Height); err != nil {
		return 0, 0, fmt.Errorf("invalid %s: %w", format, err)
	}
	return cfg.Width, cfg.Height, nil
}

func detectImageContentType(imagePath string, data []byte) string {
	contentType := http.DetectContentType(data)
	if contentType != "application/octet-stream" {
		return contentType
	}
	switch strings.ToLower(filepath.Ext(imagePath)) {
	case ".jp2", ".j2k", ".jpx":
		return "image/jp2"
	case ".tif", ".tiff":
		return "image/tiff"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return "image/jpeg"
	}
}

// TranscribedWord represents a word with its bounding box and transcribed text
type TranscribedWord struct {
	X, Y, Width, Height int
	Text                string
	Confidence          float64
	LineID              int
}

// initLLMProvider resolves a registered model and constructs its HTR client.
func (s *Service) initLLMProvider(ctx context.Context, providerOverride, modelOverride string) (providers.Client, string, string, error) {
	descriptor, err := s.registry.ForWorker(ctx).ResolveProvider(providerOverride)
	if err != nil {
		return nil, "", "", err
	}
	model, err := s.registry.EffectiveModel(descriptor.ID, modelOverride)
	if err != nil {
		return nil, "", "", err
	}
	client, err := descriptor.NewClient(model)
	if err != nil {
		return nil, "", "", err
	}
	slog.Info("Initializing transcription provider", "provider", descriptor.ID, "model", model)
	return client, descriptor.ID, model, nil
}

// transcribeLines recognizes all detected lines in one page request.
func (s *Service) transcribeLines(ctx context.Context, imagePath string, lines [][]worddetection.WordBox, provider providers.Client, providerName, model string) ([]TranscribedWord, error) {
	var boxes []PageLineBox
	var indices []int
	for i, line := range lines {
		if len(line) == 0 {
			continue
		}
		box := line[0]
		boxes = append(boxes, PageLineBox{ID: len(boxes) + 1, Box: [4]int{box.X, box.Y, box.Width, box.Height}})
		indices = append(indices, i)
	}
	if len(boxes) == 0 {
		return nil, nil
	}
	if PerLineProvider(providerName) {
		return s.transcribeLineCrops(ctx, imagePath, boxes, indices, provider, providerName, model)
	}
	width, height, err := s.getImageDimensions(ctx, imagePath)
	if err != nil {
		return nil, err
	}
	task, err := PageLineTask(width, height, boxes)
	if err != nil {
		return nil, err
	}
	response, err := s.extractTranscriptionFromImageWithOperation(WithTranscriptionTask(ctx, task), provider, providerName, model, imagePath, "transcribe_page")
	if err != nil {
		return nil, err
	}
	texts, err := PageLineTexts(response, len(boxes))
	if err != nil {
		return nil, err
	}
	transcribed := make([]TranscribedWord, 0, len(texts))
	for _, line := range texts {
		text := strings.TrimSpace(*line.Text)
		if text == "" || s.isRefusalOrIllegible(text) {
			continue
		}
		b := boxes[line.ID-1].Box
		transcribed = append(transcribed, TranscribedWord{X: b[0], Y: b[1], Width: b[2], Height: b[3], Text: text, Confidence: 85, LineID: indices[line.ID-1]})
	}
	return transcribed, nil
}

// PerLineProvider reports hosted OCR models that read a cropped line reliably
// but do not follow the page-level line-assignment task.
func PerLineProvider(providerName string) bool {
	return providerName == "chandra" || providerName == "lighton"
}

func (s *Service) transcribeLineCrops(ctx context.Context, imagePath string, boxes []PageLineBox, indices []int, provider providers.Client, providerName, model string) ([]TranscribedWord, error) {
	transcribed := make([]TranscribedWord, 0, len(boxes))
	for i, line := range boxes {
		b := line.Box
		cropPath, err := s.extractLineImage(ctx, imagePath, b[0], b[1], b[0]+b[2], b[1]+b[3], i)
		if err != nil {
			return nil, fmt.Errorf("failed to extract line image: %w", err)
		}
		text, err := s.extractTranscriptionFromImageWithOperation(ctx, provider, providerName, model, cropPath, "transcribe_region")
		os.Remove(cropPath)
		if errors.Is(err, ErrNoTranscription) {
			continue
		}
		if err != nil {
			return nil, err
		}
		transcribed = append(transcribed, TranscribedWord{X: b[0], Y: b[1], Width: b[2], Height: b[3], Text: text, Confidence: 85, LineID: indices[i]})
	}
	return transcribed, nil
}

// wrapInHOCRDocument wraps content in a complete hOCR document
func (s *Service) wrapInHOCRDocument(content string, width, height int) string {
	bbox := fmt.Sprintf("bbox 0 0 %d %d", width, height)
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE html PUBLIC "-//W3C//DTD XHTML 1.0 Transitional//EN" "http://www.w3.org/TR/xhtml1/DTD/xhtml1-transitional.dtd">
<html xmlns="http://www.w3.org/1999/xhtml" xml:lang="en" lang="en">
<head>
<title></title>
<meta http-equiv="Content-Type" content="text/html;charset=utf-8" />
<meta name='ocr-system' content='Scribe' />
<meta name='ocr-capabilities' content='ocr_page ocr_carea ocr_par ocr_line ocrx_word' />
</head>
<body>
<div class='ocr_page' id='page_1' title='%s'>
%s
</div>
</body>
</html>`, bbox, content)
}

// groupWordsIntoLines preserves model-defined chunks and reading order.
func (s *Service) groupWordsIntoLines(boxes []worddetection.WordBox) [][]worddetection.WordBox {
	lines := make([][]worddetection.WordBox, len(boxes))
	for index, box := range boxes {
		lines[index] = []worddetection.WordBox{box}
	}
	return lines
}

func (s *Service) generateHOCRFromDetectedLines(lines [][]worddetection.WordBox, width, height int) string {
	var spans []string
	for index, line := range lines {
		if len(line) == 0 {
			continue
		}
		box := line[0]
		spans = append(spans, fmt.Sprintf("<span class='ocr_line' id='line_%d' title='bbox %d %d %d %d'></span>", index, box.X, box.Y, box.X+box.Width, box.Y+box.Height))
	}
	return s.wrapInHOCRDocument(strings.Join(spans, "\n"), width, height)
}

func (s *Service) generateHOCRFromWords(words []TranscribedWord, width, height int) string {
	sort.SliceStable(words, func(i, j int) bool { return words[i].LineID < words[j].LineID })
	var spans []string
	for _, box := range words {
		bbox := fmt.Sprintf("bbox %d %d %d %d", box.X, box.Y, box.X+box.Width, box.Y+box.Height)
		spans = append(spans, fmt.Sprintf("<span class='ocr_line' id='line_%d' title='%s'><span class='ocrx_word' id='word_%d_0' title='%s; x_wconf %.0f'>%s</span></span>", box.LineID, bbox, box.LineID, bbox, box.Confidence, html.EscapeString(box.Text)))
	}
	return s.wrapInHOCRDocument(strings.Join(spans, "\n"), width, height)
}

// Only the exact requested sentinel means unreadable; document prose can
// legitimately contain words such as "illegible" or "I cannot".
func (*Service) isRefusalOrIllegible(text string) bool {
	return strings.EqualFold(strings.TrimSpace(text), "not legible")
}

func nonnegativeTokens(value int) uint64 {
	if value < 0 {
		return 0
	}
	return uint64(value)
}
