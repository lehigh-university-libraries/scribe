package hocr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/lehigh-university-libraries/htr/pkg/ocrpage"
	"github.com/lehigh-university-libraries/htr/pkg/providers"
	"github.com/lehigh-university-libraries/scribe/internal/config"
	"github.com/lehigh-university-libraries/scribe/internal/worddetection"
)

type failingClient struct {
	err    error
	result providers.Result
}

func (p failingClient) Extract(context.Context, providers.Request) (providers.Result, error) {
	return p.result, p.err
}

func TestOutputLimitRetainsBilledUsageAndFailsOnlyTheLine(t *testing.T) {
	service := NewService()
	var audit ProviderCallAuditRecord
	service.SetProviderCallAuditLogger(func(_ context.Context, record ProviderCallAuditRecord) { audit = record })
	_, err := service.extractTextWithProvider(context.Background(), failingClient{
		err:    providers.NewError(providers.ErrorOutputLimit, 200, false, nil),
		result: providers.Result{Usage: providers.UsageInfo{InputTokens: 120, OutputTokens: 24, ThoughtTokens: 1000}},
	}, "gemini", providers.Config{Model: "gemini-3.1-pro-preview"}, providers.Image{}, "transcribe")
	if !errors.Is(err, ErrNoTranscription) || errors.Is(err, ErrPermanentProviderRequest) || isRetriableProviderError(err) {
		t.Fatalf("output limit classification: %v", err)
	}
	if audit.InputTokens != 120 || audit.OutputTokens != 24 || audit.ThoughtTokens != 1000 || audit.ErrorMessage != "provider output token limit reached" {
		t.Fatalf("failed call audit: %#v", audit)
	}
}

func (failingClient) Name() string { return "failing" }

type successfulClient struct {
	result providers.Result
}

func (client successfulClient) Extract(context.Context, providers.Request) (providers.Result, error) {
	return client.result, nil
}

func (successfulClient) Name() string { return "successful" }

type requestCaptureClient struct{ request *providers.Request }

func (requestCaptureClient) Name() string { return "capture" }
func (c requestCaptureClient) Extract(_ context.Context, request providers.Request) (providers.Result, error) {
	*c.request = request
	return providers.Result{Text: `{"lines":[{"id":1,"text":"example"}]}`}, nil
}

func TestGLMPageRequestsStructuredAssignments(t *testing.T) {
	for _, tc := range []struct {
		provider, model, operation string
		structured                 bool
	}{
		{"ollama", "glm-ocr:bf16", "transcribe_page", true},
		{"ollama", "glm-ocr:bf16", "transcribe_line", false},
		{"ollama", "another-model", "transcribe_page", false},
	} {
		var request providers.Request
		_, err := NewService().extractTextWithProvider(context.Background(), requestCaptureClient{&request}, tc.provider, providers.Config{Model: tc.model, Prompt: "transcribe"}, providers.Image{}, tc.operation)
		if err != nil {
			t.Fatal(err)
		}
		if (len(request.Format) != 0) != tc.structured {
			t.Fatalf("%s/%s: format=%s", tc.model, tc.operation, request.Format)
		}
		if tc.structured && !json.Valid(request.Format) {
			t.Fatal("invalid output schema")
		}
	}
}

func TestCompletedProviderWithUnreadableRegionReturnsTypedOutcome(t *testing.T) {
	imagePath := t.TempDir() + "/region.png"
	if err := os.WriteFile(imagePath, []byte("bounded-test-image"), 0o600); err != nil {
		t.Fatalf("write test image: %v", err)
	}
	service := NewService()
	for _, text := range []string{"", "not legible"} {
		_, err := service.extractTranscriptionFromImageWithOperation(
			context.Background(),
			successfulClient{result: providers.Result{Text: text}},
			"openai",
			"gpt-4o",
			imagePath,
			"test",
		)
		if !errors.Is(err, ErrNoTranscription) {
			t.Fatalf("unreadable provider text %q error = %v; want ErrNoTranscription", text, err)
		}
		if errors.Is(err, ErrPermanentProviderRequest) || errors.Is(err, ErrRetryableProviderRequest) {
			t.Fatalf("unreadable provider text %q received a provider failure disposition: %v", text, err)
		}
	}
}

func TestProviderConfigUsesOllamaModelEndpointMap(t *testing.T) {
	config.Init(config.Runtime{
		Config: config.Config{
			LLM: config.LLMConfig{
				Ollama: config.OllamaConfig{
					URL:      "http://default-ollama:11434",
					Audience: "https://default.run.app",
					ModelEndpoints: map[string]config.ModelEndpoint{
						"glm-ocr:bf16": {
							URL:      "https://ollama-glm.run.app",
							Audience: "https://ollama-glm.run.app",
						},
					},
				},
			},
		},
	})
	t.Cleanup(func() {
		config.Init(config.Runtime{})
	})

	svc := NewService()
	cfg, err := svc.providerConfig("ollama", "glm-ocr:bf16", "prompt", 0)
	if err != nil {
		t.Fatal(err)
	}

	if cfg.BaseURL != "https://ollama-glm.run.app" {
		t.Fatalf("cfg.BaseURL = %q, want model-routed URL", cfg.BaseURL)
	}
	if cfg.Audience != "https://ollama-glm.run.app" {
		t.Fatalf("cfg.Audience = %q, want model-routed audience", cfg.Audience)
	}
}

func TestTranscriptionOptionsApplyPromptAndTemperature(t *testing.T) {
	temperature := 0.35
	ctx := WithTranscriptionOptions(context.Background(), "Preserve abbreviations.", &temperature)
	if got := promptFromContext(ctx, "Transcribe the line."); got != "Preserve abbreviations.\n\nTask instructions:\nTranscribe the line." {
		t.Fatalf("promptFromContext() = %q", got)
	}
	if got := temperatureFromContext(ctx); got != temperature {
		t.Fatalf("temperatureFromContext() = %v, want %v", got, temperature)
	}
}

func TestProviderAuditsAreMetadataOnlyAndErrorsAreBounded(t *testing.T) {
	recordType := reflect.TypeOf(ProviderCallAuditRecord{})
	for _, forbidden := range []string{"Prompt", "RequestJSON", "ResponseJSON"} {
		if _, found := recordType.FieldByName(forbidden); found {
			t.Fatalf("provider audit record still exposes captured body field %q", forbidden)
		}
	}
	oversized := strings.Repeat("x", maxProviderAuditErrorBytes+1)
	bounded := boundedProviderAuditError(oversized)
	if len(bounded) > maxProviderAuditErrorBytes || !strings.Contains(bounded, "sha256=") {
		t.Fatalf("bounded provider audit error = %q (%d bytes)", bounded, len(bounded))
	}
}

func TestProviderResponseContentIsRedactedFromErrorsAndAudit(t *testing.T) {
	const (
		responseSecret     = "sentinel-private-provider-response"
		providerCredential = "sentinel-private-provider-credential"
	)
	config.Init(config.Runtime{Secrets: config.Secrets{OpenAIAPIKey: providerCredential}})
	t.Cleanup(func() { config.Init(config.Runtime{}) })

	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	service := NewService()
	var audit ProviderCallAuditRecord
	service.SetProviderCallAuditLogger(func(_ context.Context, record ProviderCallAuditRecord) {
		audit = record
	})

	_, err := service.extractTextWithProvider(
		context.Background(),
		failingClient{err: fmt.Errorf(
			"provider response body %q used credential %q: %w",
			responseSecret,
			providerCredential,
			providers.NewError(providers.ErrorUpstream, http.StatusServiceUnavailable, true, nil),
		)},
		"openai",
		providers.Config{Model: "test-model"},
		providers.Image{Data: []byte("image"), MediaType: "image/png"},
		"test",
	)
	if err == nil {
		t.Fatal("extractTextWithProvider() error = nil")
	}
	if got := err.Error(); got != "provider request failed with HTTP status 503" {
		t.Fatalf("returned provider error = %q", got)
	}
	for _, secret := range []string{responseSecret, providerCredential} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("returned provider error leaked %q: %q", secret, err)
		}
		if strings.Contains(audit.ErrorMessage, secret) {
			t.Fatalf("provider audit error leaked %q: %q", secret, audit.ErrorMessage)
		}
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("provider failure log leaked %q: %s", secret, logs.String())
		}
	}
	if audit.HTTPStatus == nil || *audit.HTTPStatus != http.StatusServiceUnavailable {
		t.Fatalf("audit HTTP status = %v, want %d", audit.HTTPStatus, http.StatusServiceUnavailable)
	}
	if !isRetriableProviderError(err) {
		t.Fatal("redacted 503 error is not retryable")
	}
}

func TestRedactedProviderFailuresExposeOnlySafeRetryDisposition(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		provider  error
		permanent bool
		retryable bool
	}{
		{name: "authentication", provider: providers.NewError(providers.ErrorAuthentication, http.StatusUnauthorized, false, nil), permanent: true},
		{name: "invalid request", provider: providers.NewError(providers.ErrorInvalidRequest, http.StatusBadRequest, false, nil), permanent: true},
		{name: "timeout", provider: providers.NewError(providers.ErrorTimeout, http.StatusGatewayTimeout, true, nil), retryable: true},
		{name: "rate limited", provider: providers.NewError(providers.ErrorRateLimited, http.StatusTooManyRequests, true, nil), retryable: true},
		{name: "upstream retryable", provider: providers.NewError(providers.ErrorUpstream, http.StatusServiceUnavailable, true, nil), retryable: true},
		{name: "upstream non-retryable", provider: providers.NewError(providers.ErrorUpstream, http.StatusBadGateway, false, nil), permanent: true},
		{name: "invalid response", provider: providers.NewError(providers.ErrorInvalidResponse, http.StatusOK, false, nil), permanent: true},
		{name: "output limit", provider: providers.NewError(providers.ErrorOutputLimit, http.StatusOK, false, nil)},
		{name: "response too large", provider: providers.NewError(providers.ErrorResponseTooLarge, http.StatusRequestEntityTooLarge, false, nil), permanent: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			const privateDiagnostic = "private-provider-response-body"
			redacted := redactProviderError(fmt.Errorf("%s: %w", privateDiagnostic, test.provider), nil)
			wrapped := fmt.Errorf("transcribe region: %w", redacted)
			if got := errors.Is(wrapped, ErrPermanentProviderRequest); got != test.permanent {
				t.Fatalf("permanent classification = %v; want %v", got, test.permanent)
			}
			if got := errors.Is(wrapped, ErrRetryableProviderRequest); got != test.retryable {
				t.Fatalf("retryable classification = %v; want %v", got, test.retryable)
			}
			if strings.Contains(wrapped.Error(), privateDiagnostic) {
				t.Fatalf("classified error exposed provider diagnostic: %q", wrapped)
			}
		})
	}
}

func TestProviderAuditUsesOnlyTheRegisteredRequestedModel(t *testing.T) {
	const (
		registeredModel = "registered-model"
		untrustedModel  = "sentinel-provider-controlled-effective-model"
	)
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	service := NewService()
	var audit ProviderCallAuditRecord
	service.SetProviderCallAuditLogger(func(_ context.Context, record ProviderCallAuditRecord) {
		audit = record
	})
	text, err := service.extractTextWithProvider(
		context.Background(),
		successfulClient{result: providers.Result{
			Text:           "safe transcription",
			EffectiveModel: untrustedModel,
		}},
		"openai",
		providers.Config{Model: registeredModel},
		providers.Image{Data: []byte("image"), MediaType: "image/png"},
		"test",
	)
	if err != nil {
		t.Fatalf("extractTextWithProvider() error = %v", err)
	}
	if text != "safe transcription" {
		t.Fatalf("extractTextWithProvider() text = %q", text)
	}
	if audit.Model != registeredModel {
		t.Fatalf("audit model = %q, want registered model %q", audit.Model, registeredModel)
	}
	if strings.Contains(logs.String(), untrustedModel) {
		t.Fatalf("provider success log exposed untrusted effective model: %s", logs.String())
	}
	if !strings.Contains(logs.String(), `"model":"registered-model"`) {
		t.Fatalf("provider success log omitted registered model: %s", logs.String())
	}
}

func TestDirectProviderExecutionAndFailureLogsRedactRemoteDiagnostics(t *testing.T) {
	const privateDiagnostic = "PRIVATE_PROVIDER_BODY_https://user:token@example.test/tmp/document.png"

	service := NewService()
	_, err := service.executeProvider(
		context.Background(),
		failingClient{err: providers.NewError(providers.ErrorUpstream, http.StatusServiceUnavailable, true, nil)},
		"openai",
		providers.Config{Model: "test-model"},
		"/tmp/private-input.png",
		providers.Image{Data: []byte(privateDiagnostic), MediaType: "image/png"},
		"transcribe_line",
	)
	if err == nil || strings.Contains(err.Error(), privateDiagnostic) {
		t.Fatalf("direct provider execution error = %q, want categorical redaction", err)
	}

	previousLogger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previousLogger) })
	var logs bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	logHOCRFailure("provider operation failed", err, "line_index", 7)
	if strings.Contains(logs.String(), privateDiagnostic) || strings.Contains(logs.String(), "user:token") || strings.Contains(logs.String(), "/tmp/") {
		t.Fatalf("hOCR failure log exposed remote diagnostics: %s", logs.String())
	}
	for _, metadata := range []string{
		`"msg":"provider operation failed"`,
		`"line_index":7`,
		`"http_status":503`,
		`"category":"provider"`,
		`"error_type":"*hocr.providerRequestError"`,
	} {
		if !strings.Contains(logs.String(), metadata) {
			t.Fatalf("hOCR failure log omitted %s: %s", metadata, logs.String())
		}
	}
}

func TestProviderErrorRedactionPreservesCancellationWithoutUnwrapping(t *testing.T) {
	redacted := redactProviderError(fmt.Errorf("remote body contained a secret: %w", context.DeadlineExceeded), nil)
	if !errors.Is(redacted, context.DeadlineExceeded) {
		t.Fatal("redacted error no longer matches context deadline")
	}
	if strings.Contains(redacted.Error(), "remote body") || strings.Contains(redacted.Error(), "secret") {
		t.Fatalf("redacted error leaked original text: %q", redacted)
	}
	if got := redacted.Error(); got != "provider request timed out" {
		t.Fatalf("redacted deadline error = %q", got)
	}
	canceled := redactProviderError(providers.NewError(providers.ErrorCanceled, 0, false, nil), nil)
	if !errors.Is(canceled, context.Canceled) {
		t.Fatal("redacted provider cancellation no longer matches context cancellation")
	}
	if errors.Is(canceled, ErrPermanentProviderRequest) || errors.Is(canceled, ErrRetryableProviderRequest) {
		t.Fatalf("provider cancellation was assigned a job retry disposition: %v", canceled)
	}
}

func TestSegmentationErrorRedactionDoesNotExposeDetectorDiagnostics(t *testing.T) {
	const detectorDiagnostic = "PRIVATE_KRAKEN_STDERR_AND_MODEL_PATH"

	redacted := redactSegmentationError(fmt.Errorf("kraken failed: %s", detectorDiagnostic))
	if redacted == nil {
		t.Fatal("redactSegmentationError() error = nil")
	}
	if got := redacted.Error(); got != "segmentation provider request failed" {
		t.Fatalf("redactSegmentationError() = %q", got)
	}
	if strings.Contains(redacted.Error(), detectorDiagnostic) {
		t.Fatalf("redacted segmentation error exposed detector diagnostics: %q", redacted)
	}

	deadline := redactSegmentationError(fmt.Errorf("%s: %w", detectorDiagnostic, context.DeadlineExceeded))
	if !errors.Is(deadline, context.DeadlineExceeded) {
		t.Fatal("redacted segmentation error no longer matches context deadline")
	}
	if strings.Contains(deadline.Error(), detectorDiagnostic) {
		t.Fatalf("redacted deadline error exposed detector diagnostics: %q", deadline)
	}

	authentication := redactSegmentationError(fmt.Errorf(
		"%s: %w",
		detectorDiagnostic,
		providers.NewError(providers.ErrorAuthentication, http.StatusForbidden, false, nil),
	))
	if got := authentication.Error(); got != "provider request failed with HTTP status 403" {
		t.Fatalf("typed segmentation authentication error = %q", got)
	}
	if !errors.Is(authentication, ErrPermanentProviderRequest) || errors.Is(authentication, ErrRetryableProviderRequest) {
		t.Fatalf("typed segmentation authentication disposition = %v", authentication)
	}
	if safe, ok := SafeProviderFailureMessage(fmt.Errorf("segmentation: %w", authentication)); !ok || safe != authentication.Error() {
		t.Fatalf("SafeProviderFailureMessage() = %q, %v; want categorical authentication failure", safe, ok)
	}
	if strings.Contains(authentication.Error(), detectorDiagnostic) {
		t.Fatalf("typed segmentation error exposed detector diagnostics: %q", authentication)
	}
}

func TestDetectWithModelAuditsRedactedRemoteSegmentationFailure(t *testing.T) {
	const privateResponse = "PRIVATE_SEGMENTOR_RESPONSE_BODY"
	segmentorServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v2/segment" {
			t.Fatalf("segmentor request path = %q", request.URL.Path)
		}
		http.Error(w, privateResponse, http.StatusForbidden)
	}))
	t.Cleanup(segmentorServer.Close)
	config.Init(config.Runtime{Config: config.Config{
		LLM: config.LLMConfig{SegmentationModel: "scribe"},
		Segmentation: config.ServiceEndpointConfig{
			URL:    segmentorServer.URL,
			Models: []string{"scribe"},
		},
	}})
	t.Cleanup(func() { config.Init(config.Runtime{}) })

	imagePath := t.TempDir() + "/page.png"
	if err := os.WriteFile(imagePath, []byte("bounded image fixture"), 0o600); err != nil {
		t.Fatalf("write image fixture: %v", err)
	}
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	service := NewService()
	var audit ProviderCallAuditRecord
	service.SetProviderCallAuditLogger(func(_ context.Context, record ProviderCallAuditRecord) {
		audit = record
	})
	contextID := uint64(7)
	ctx := WithProviderCallMetadata(context.Background(), 42, "segmentation-audit", nil, &contextID)
	_, _, err := service.detectWithModel(ctx, imagePath, "scribe", 100, 100)
	if err == nil || err.Error() != "provider request failed with HTTP status 403" {
		t.Fatalf("detectWithModel() error = %v", err)
	}
	if audit.WorkspaceID != 42 || audit.SessionID != "segmentation-audit" || audit.ContextID == nil || *audit.ContextID != contextID ||
		audit.Provider != "segmentor" || audit.Model != "scribe" || audit.Operation != "segment_image" ||
		audit.HTTPStatus == nil || *audit.HTTPStatus != http.StatusForbidden || audit.ErrorMessage != "provider request failed with HTTP status 403" {
		t.Fatalf("segmentation audit = %#v", audit)
	}
	for _, output := range []string{err.Error(), audit.ErrorMessage, logs.String()} {
		if strings.Contains(output, privateResponse) || strings.Contains(output, segmentorServer.URL) || strings.Contains(output, imagePath) {
			t.Fatalf("segmentation diagnostic leaked private data: %q", output)
		}
	}
}

func TestDetectWithModelReturnsRedactedInvalidProviderGeometry(t *testing.T) {
	const privateText = "PRIVATE_SEGMENTOR_DOCUMENT_TEXT"
	segmentorServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v2/segment" {
			t.Fatalf("segmentor request path = %q", request.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"htrPage":1,"width":110,"height":100,"regions":[{"id":"r","box":{"x1":0,"y1":0,"x2":110,"y2":100},"lines":[{"id":"l","box":{"x1":95,"y1":1,"x2":105,"y2":11},"text":%q}]}]}`, privateText)
	}))
	t.Cleanup(segmentorServer.Close)
	config.Init(config.Runtime{Config: config.Config{
		LLM: config.LLMConfig{SegmentationModel: "scribe"},
		Segmentation: config.ServiceEndpointConfig{
			URL:    segmentorServer.URL,
			Models: []string{"scribe"},
		},
	}})
	t.Cleanup(func() { config.Init(config.Runtime{}) })

	imagePath := t.TempDir() + "/page.png"
	if err := os.WriteFile(imagePath, []byte("\x89PNG\r\n\x1a\nbounded image fixture"), 0o600); err != nil {
		t.Fatalf("write image fixture: %v", err)
	}
	service := NewService()
	var audit ProviderCallAuditRecord
	service.SetProviderCallAuditLogger(func(_ context.Context, record ProviderCallAuditRecord) {
		audit = record
	})

	_, _, err := service.detectWithModel(context.Background(), imagePath, "scribe", 100, 100)
	if err == nil || err.Error() != "segmentation provider request failed" {
		t.Fatalf("detectWithModel() error = %v; want redacted geometry failure", err)
	}
	if safe, ok := SafeProviderFailureMessage(err); !ok || safe != "segmentation provider request failed" {
		t.Fatalf("SafeProviderFailureMessage() = %q, %v; want bounded segmentation failure", safe, ok)
	}
	if audit.ErrorMessage != "provider request failed" || audit.Provider != "segmentor" || audit.Model != "scribe" || audit.Operation != "segment_image" {
		t.Fatalf("segmentation audit = %#v", audit)
	}
	for _, output := range []string{err.Error(), audit.ErrorMessage} {
		if strings.Contains(output, privateText) || strings.Contains(output, "95") {
			t.Fatalf("invalid geometry failure exposed provider output: %q", output)
		}
	}
}

func TestImageOperationsHonorCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	service := NewService()
	if _, err := service.extractLineImage(ctx, "unused.png", 0, 0, 10, 10, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("extractLineImage error = %v, want context.Canceled", err)
	}

}

func TestSegmentationPreservesSeparateColumnsNarrowNotesAndReadingOrder(t *testing.T) {
	service := NewService()
	boxes := []worddetection.WordBox{
		{X: 510, Y: 40, Width: 200, Height: 20},
		{X: 40, Y: 40, Width: 200, Height: 20},
		{X: 750, Y: 30, Width: 20, Height: 10},
	}
	result := service.generateHOCRFromDetectedLines(service.groupWordsIntoLines(boxes), 800, 1000)
	previous := -1
	for _, bbox := range []string{"bbox 510 40 710 60", "bbox 40 40 240 60", "bbox 750 30 770 40"} {
		position := strings.Index(result, bbox)
		if position <= previous {
			t.Fatalf("crop %q missing or reordered: %s", bbox, result)
		}
		previous = position
	}
	if got := strings.Count(result, "class='ocr_line'"); got != len(boxes) {
		t.Fatalf("line count = %d", got)
	}
}

func TestTranscriptionPreservesOrdinaryProseThatSoundsLikeRefusal(t *testing.T) {
	service := NewService()
	for _, text := range []string{"I cannot attend tomorrow.", "The signature is illegible.", "No text found in the earlier edition.", "漢字 Привет café"} {
		if service.isRefusalOrIllegible(text) {
			t.Fatalf("discarded document text %q", text)
		}
	}
	if !service.isRefusalOrIllegible(" NOT LEGIBLE ") {
		t.Fatal("failed to recognize the exact unreadable sentinel")
	}
}

func TestProviderPromptEchoIsRejectedBeforeTranscriptionOrAudit(t *testing.T) {
	service := NewService()
	ctx := WithTranscriptionOptions(t.Context(), "Preserve historical spelling.", nil)
	prompt := promptFromContext(ctx, defaultTranscriptionPrompt)
	for _, response := range []string{prompt, "Preserve historical spelling.", defaultTranscriptionPrompt, "A real line.\n" + defaultTranscriptionPrompt + "\nAnother real line.", strings.ToUpper(strings.Join(strings.Fields(defaultTranscriptionPrompt), "\n"))} {
		var audit ProviderCallAuditRecord
		service.SetProviderCallAuditLogger(func(_ context.Context, record ProviderCallAuditRecord) { audit = record })
		text, err := service.extractTextWithProvider(ctx, successfulClient{result: providers.Result{Text: response, Usage: providers.UsageInfo{InputTokens: 23, OutputTokens: 55}}}, "openai", providers.Config{Model: "registered", Prompt: prompt}, providers.Image{}, "transcribe_line")
		if !errors.Is(err, ErrNoTranscription) || text != "" || errors.Is(err, ErrPermanentProviderRequest) || isRetriableProviderError(err) {
			t.Fatalf("prompt echo accepted: text=%q err=%v", text, err)
		}
		if audit.ErrorMessage == "" || audit.InputTokens != 23 || audit.OutputTokens != 55 {
			t.Fatalf("failed call audit: %+v", audit)
		}
		if strings.Contains(err.Error(), "historical") || strings.Contains(audit.ErrorMessage, "Transcribe") {
			t.Fatal("prompt leaked into diagnostic")
		}
	}
	for _, response := range []string{"A real line.", "Please preserve historical spelling.", "Return only the transcribed text.", "The text in this image is not legible."} {
		text, err := service.extractTextWithProvider(ctx, successfulClient{result: providers.Result{Text: response}}, "openai", providers.Config{Model: "registered", Prompt: prompt}, providers.Image{}, "transcribe_line")
		if err != nil || text != response {
			t.Fatalf("legitimate text rejected: %q %v", text, err)
		}
	}
}

func TestSegmentImageWithContextAppliesOnlyLetterSpreadLayout(t *testing.T) {
	var lines []ocrpage.Line
	for i := 0; i < 3; i++ {
		for _, x := range []int{100, 1150} {
			lines = append(lines, ocrpage.Line{ID: fmt.Sprintf("line-%d-%d", x, i), Text: "text", Box: ocrpage.Rect{X1: x, Y1: 100 + i*100, X2: x + 750, Y2: 150 + i*100}})
		}
	}
	providerPage := ocrpage.FromLines(2000, 1400, lines)
	providerPage.Regions[0].Type = ocrpage.RegionHeading
	providerPage.Provenance.Provider = "fixture"
	requestedProfiles := make(chan string, 3)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/segment" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			return
		}
		defer func() {
			if err := r.MultipartForm.RemoveAll(); err != nil {
				t.Error(err)
			}
		}()
		var hints struct {
			DocumentType string `json:"documentType"`
		}
		if err := json.Unmarshal([]byte(r.FormValue("hints")), &hints); err != nil {
			t.Error(err)
		}
		requestedProfiles <- hints.DocumentType
		raw, err := ocrpage.WriteJSON(providerPage)
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = w.Write(raw)
	}))
	defer endpoint.Close()
	old := config.Get()
	config.Init(config.Runtime{Config: config.Config{LLM: config.LLMConfig{SegmentationModel: "scribe"}, Segmentation: config.ServiceEndpointConfig{URL: endpoint.URL, Models: []string{"scribe"}}}})
	t.Cleanup(func() { config.Init(old) })
	path := t.TempDir() + "/page.png"
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, image.NewRGBA(image.Rect(0, 0, 2000, 1400))); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	for _, profile := range []string{"letter", "generic", "manuscript"} {
		t.Run(profile, func(t *testing.T) {
			got, _, err := NewService().SegmentImageWithContext(context.Background(), path, ProcessingContext{SegmentationModel: "scribe", DocumentType: profile})
			if err != nil {
				t.Fatal(err)
			}
			if requestedProfile := <-requestedProfiles; requestedProfile != profile {
				t.Fatalf("wrong segmentation hint: %q", requestedProfile)
			}
			if profile == "letter" {
				if len(got.Regions) != 2 || got.Regions[0].ID != "letter-page-1" || got.Lines()[1].ID != "line-100-1" {
					t.Fatalf("letter layout not applied: %#v", got)
				}
			} else if !reflect.DeepEqual(got.Regions, providerPage.Regions) {
				t.Fatal("non-letter provider regions changed")
			}
		})
	}
}

func TestPageTranscriptionTaskKeepsContextPolicyAndReplacesPlainTextFormat(t *testing.T) {
	temperature := 0.2
	ctx := WithTranscriptionOptions(context.Background(), "Include stamps.", &temperature)
	ctx = WithTranscriptionTask(ctx, "Return JSON line assignments.")
	prompt := promptFromContext(ctx, defaultTranscriptionPrompt)
	if !strings.Contains(prompt, "Include stamps.") || !strings.Contains(prompt, "Return JSON line assignments.") || strings.Contains(prompt, "Return ONLY the transcribed text") {
		t.Fatalf("conflicting page prompt: %s", prompt)
	}
	if temperatureFromContext(ctx) != temperature {
		t.Fatal("sampling option lost")
	}
}
