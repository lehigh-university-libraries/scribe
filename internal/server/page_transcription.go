package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lehigh-university-libraries/scribe/internal/config"
	"github.com/lehigh-university-libraries/scribe/internal/hocr"
	"github.com/lehigh-university-libraries/scribe/internal/iiif"
	"github.com/lehigh-university-libraries/scribe/internal/store"
)

// pageLineBoxes validates the original geometry and preserves reading order.
func pageLineBoxes(img store.ItemImage, items []any) ([]hocr.PageLineBox, error) {
	boxes := make([]hocr.PageLineBox, 0, len(items))
	ids := make(map[string]bool, len(items))
	for i, value := range items {
		anno, ok := value.(map[string]any)
		if !ok || annStringValue(anno, "textGranularity") != "line" || extractCanvasURI(anno) != img.CanvasURI {
			return nil, errors.New("invalid page transcription target")
		}
		id := annStringValue(anno, "id")
		if id == "" || ids[id] {
			return nil, errors.New("invalid page transcription line identity")
		}
		ids[id] = true
		x1, y1, x2, y2, err := parseXYWH(extractFragment(anno))
		if err != nil || x1 < 0 || y1 < 0 || x2 <= x1 || y2 <= y1 || int64(x2) > int64(img.Width) || int64(y2) > int64(img.Height) {
			return nil, errors.New("invalid page transcription geometry")
		}
		boxes = append(boxes, hocr.PageLineBox{ID: i + 1, Box: [4]int{x1, y1, x2 - x1, y2 - y1}})
	}
	return boxes, nil
}

// pageLineAssignments validates the entire response before changing any line.
// The decoder selects strict or GLM-specific line validation.
func pageLineAssignments(response string, items []any, decode func(string, int) ([]hocr.PageLineText, error)) (map[string]string, error) {
	lines, err := decode(response, len(items))
	invalid := func() (map[string]string, error) {
		return nil, permanentTranscriptionFailure("page transcription returned invalid line assignments")
	}
	if err != nil {
		return nil, permanentTranscriptionFailure(err.Error())
	}
	texts := make(map[string]string, len(items))
	for _, line := range lines {
		anno, ok := items[line.ID-1].(map[string]any)
		if !ok {
			return invalid()
		}
		id := annStringValue(anno, "id")
		text := strings.TrimSpace(*line.Text)
		if text == "" {
			texts[id] = ""
			continue
		}
		updated, err := cloneAnnotation(anno)
		if err != nil {
			return invalid()
		}
		updated["body"] = textBodyWithValue(updated["body"], text)
		clearFirstTextualBodyIdentity(updated["body"])
		data, err := json.Marshal(updated)
		if err != nil {
			return invalid()
		}
		texts[id] = string(data)
	}
	return texts, nil
}

func isGLMPageContext(pctx store.Context) bool {
	return strings.EqualFold(pctx.TranscriptionProvider, "ollama") && strings.EqualFold(pctx.TranscriptionModel, "glm-ocr:bf16")
}

func (h *Handler) transcribePageLines(ctx context.Context, img store.ItemImage, pctx store.Context, items []any, workspaceID uint64, userID *uint64) (map[string]string, error) {
	boxes, err := pageLineBoxes(img, items)
	if err != nil {
		return nil, err
	}
	if len(boxes) == 0 {
		return nil, errors.New("page transcription requires lines")
	}
	ctx = h.transcriptionProviderContext(ctx, img, pctx, workspaceID, userID)
	if hocr.PerLineProvider(pctx.TranscriptionProvider) {
		texts := make(map[string]string, len(items))
		for _, item := range items {
			anno := item.(map[string]any)
			enriched, err := h.transcribeLineCrop(ctx, img, pctx, anno)
			if err != nil {
				return nil, transcriptionJobFailureForSegment(err)
			}
			texts[annStringValue(anno, "id")] = enriched
		}
		return texts, nil
	}
	const glmPageLineLimit = 40
	glm := isGLMPageContext(pctx)
	if glm && len(items) > glmPageLineLimit {
		return h.transcribeGLMCrops(ctx, img, pctx, items, boxes, glmPageLineLimit)
	}
	fullPage := [4]int{0, 0, int(img.Width), int(img.Height)}
	texts, invalid, err := h.transcribeLineGroup(ctx, img, pctx, items, boxes, fullPage)
	if glm && invalid {
		return h.transcribeGLMCrops(ctx, img, pctx, items, boxes, min(glmPageLineLimit/2, max(1, len(items)/2)))
	}
	return texts, err
}

// Crops follow the segmentor's reading order. Each call has local line IDs and
// coordinates. The assignments still update the original annotation IDs.
func (h *Handler) transcribeGLMCrops(ctx context.Context, img store.ItemImage, pctx store.Context, items []any, boxes []hocr.PageLineBox, limit int) (map[string]string, error) {
	texts := make(map[string]string, len(items))
	offset := 0
	var invalidCrop error
	for group := range slices.Chunk(boxes, limit) {
		crop := [4]int{int(img.Width), int(img.Height), 0, 0}
		for _, line := range group {
			x, y, w, h := line.Box[0], line.Box[1], line.Box[2], line.Box[3]
			crop = [4]int{min(crop[0], x), min(crop[1], y), max(crop[2], x+w), max(crop[3], y+h)}
		}
		local := slices.Clone(group)
		for i := range local {
			local[i].ID = i + 1
			local[i].Box[0] -= crop[0]
			local[i].Box[1] -= crop[1]
		}
		assignments, invalid, err := h.transcribeLineGroup(ctx, img, pctx, items[offset:offset+len(group)], local, crop)
		if invalid {
			invalidCrop = err
			offset += len(group)
			continue
		}
		if err != nil {
			return nil, err
		}
		for id, text := range assignments {
			texts[id] = text
		}
		offset += len(group)
	}
	if len(texts) == 0 && invalidCrop != nil {
		return nil, invalidCrop
	}
	return texts, nil
}

func (h *Handler) transcribeLineGroup(ctx context.Context, img store.ItemImage, pctx store.Context, items []any, boxes []hocr.PageLineBox, crop [4]int) (map[string]string, bool, error) {
	task, err := hocr.PageLineTask(crop[2]-crop[0], crop[3]-crop[1], boxes)
	if err != nil {
		return nil, false, err
	}
	path, cleanup, err := h.regionFetcher()(ctx, img.ImageURL, crop[0], crop[1], crop[2], crop[3])
	if err != nil {
		return nil, false, fmt.Errorf("fetch transcription page: %w", err)
	}
	defer cleanup()
	ctx = hocr.WithTranscriptionTask(ctx, task)
	response, err := h.ocr.TranscribeImageFileWithContext(ctx, path, pctx.TranscriptionProvider, pctx.TranscriptionModel)
	if err != nil {
		if errors.Is(err, hocr.ErrNoTranscription) {
			// A page with no legible text leaves every line empty; the job
			// treats each as unreadable and completes rather than failing.
			texts := make(map[string]string, len(items))
			for _, item := range items {
				texts[annStringValue(item.(map[string]any), "id")] = ""
			}
			return texts, false, nil
		}
		return nil, false, transcriptionJobFailureForSegment(err)
	}
	decode := hocr.PageLineTexts
	if isGLMPageContext(pctx) {
		decode = hocr.GLMPageLineTexts
	}
	texts, err := pageLineAssignments(response, items, decode)
	return texts, err != nil, err
}

func (h *Handler) regionFetcher() func(context.Context, string, int, int, int, int) (string, func(), error) {
	if h.imageRegionFetcher != nil {
		return h.imageRegionFetcher
	}
	return fetchImageRegionToTemp
}

// transcriptionProviderContext attaches audit metadata, the provider secret,
// and context options for every provider call made for this image.
func (h *Handler) transcriptionProviderContext(ctx context.Context, img store.ItemImage, pctx store.Context, workspaceID uint64, userID *uint64) context.Context {
	var contextID *uint64
	if pctx.ID > 0 {
		contextID = &pctx.ID
	}
	ctx = hocr.WithProviderCallMetadata(ctx, workspaceID, "", &img.ID, contextID)
	ctx = h.contextWithProviderSecret(ctx, workspaceID, userID, pctx.TranscriptionProvider)
	return hocr.WithTranscriptionOptions(ctx, pctx.SystemPrompt, pctx.Temperature)
}

// transcribeJobLineCrop transcribes one line for a transcription job, holding
// provider capacity only for that request.
func (h *Handler) transcribeJobLineCrop(ctx context.Context, img store.ItemImage, pctx store.Context, line any, workspaceID uint64) (string, error) {
	anno, ok := line.(map[string]any)
	if !ok {
		return "", errors.New("invalid page transcription target")
	}
	release, err := h.processingLimiter.Acquire(ctx, workspaceID, processingLimitProvider(pctx))
	if err != nil {
		return "", err
	}
	defer release()
	return h.transcribeLineCrop(h.transcriptionProviderContext(ctx, img, pctx, workspaceID, nil), img, pctx, anno)
}

// transcribeLineCrop sends one cropped line and returns its updated annotation
// JSON. An unreadable crop returns "" with no error; other failures are
// returned unclassified so the caller decides whether they fail the line.
func (h *Handler) transcribeLineCrop(ctx context.Context, img store.ItemImage, pctx store.Context, anno map[string]any) (string, error) {
	x1, y1, x2, y2, err := parseXYWH(extractFragment(anno))
	if err != nil {
		return "", errors.New("invalid page transcription geometry")
	}
	path, cleanup, err := h.regionFetcher()(ctx, img.ImageURL, x1, y1, x2, y2)
	if err != nil {
		return "", fmt.Errorf("fetch transcription line: %w", err)
	}
	defer cleanup()
	text, err := h.ocr.TranscribeImageFileWithContext(ctx, path, pctx.TranscriptionProvider, pctx.TranscriptionModel)
	text = strings.TrimSpace(text)
	if errors.Is(err, hocr.ErrNoTranscription) || (err == nil && text == "") {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	updated, err := cloneAnnotation(anno)
	if err != nil {
		return "", err
	}
	updated["body"] = textBodyWithValue(updated["body"], text)
	clearFirstTextualBodyIdentity(updated["body"])
	data, err := json.Marshal(updated)
	return string(data), err
}

func (h *Handler) enrichPageWithAssignments(ctx context.Context, imageID uint64, payload string, pctx store.Context) (string, error) {
	var page map[string]any
	if err := iiif.DecodeJSON([]byte(payload), &page); err != nil {
		return "", errInvalidAnnotationEnrichmentInput
	}
	items, ok := page["items"].([]any)
	if !ok {
		return "", errInvalidAnnotationEnrichmentInput
	}
	var lines []any
	var positions []int
	limit := config.Get().Config.Processing.MaxPageEnrichmentLines
	if limit < 1 {
		limit = config.DefaultMaxPageEnrichmentLines
	}
	for i, item := range items {
		anno, ok := item.(map[string]any)
		if !ok {
			return "", errInvalidAnnotationEnrichmentInput
		}
		if annStringValue(anno, "textGranularity") == "line" {
			lines = append(lines, anno)
			positions = append(positions, i)
		}
		if len(lines) > limit {
			return "", fmt.Errorf("%w: page enrichment line limit exceeded", errInvalidAnnotationEnrichmentInput)
		}
	}
	if len(lines) == 0 {
		return payload, nil
	}
	workspaceID := h.currentWorkspaceID(ctx)
	img, err := h.items.GetImageForWorkspace(ctx, imageID, workspaceID)
	if err != nil {
		return "", err
	}
	var userID *uint64
	if id := h.currentUserID(ctx); id > 0 {
		userID = &id
	}
	results, err := h.transcribePageLines(ctx, img, pctx, lines, workspaceID, userID)
	if err != nil {
		return "", err
	}
	for i, line := range lines {
		enriched := results[annStringValue(line.(map[string]any), "id")]
		if enriched == "" {
			return "", errEmptyAnnotationTranscription
		}
		var updated map[string]any
		if err := json.Unmarshal([]byte(enriched), &updated); err != nil {
			return "", err
		}
		items[positions[i]] = updated
	}
	page["items"] = items
	data, err := json.Marshal(page)
	return string(data), err
}
