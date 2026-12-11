package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/lehigh-university-libraries/htr/pkg/classification"
	"github.com/lehigh-university-libraries/htr/pkg/providers"
	"github.com/lehigh-university-libraries/scribe/internal/config"
	"github.com/lehigh-university-libraries/scribe/internal/providerregistry"
	"github.com/lehigh-university-libraries/scribe/internal/safefile"
	"github.com/lehigh-university-libraries/scribe/internal/store"
	"github.com/lehigh-university-libraries/scribe/internal/uploadlimits"
)

type pageClassifier func(context.Context, store.ItemImage, uint64) (classification.Page, providers.Result, error)

// classifyPage uses the registered Gemini endpoint and workspace credential.
// A complete page is fetched through the same bounded path as transcription.
func (h *Handler) classifyPage(ctx context.Context, img store.ItemImage, workspaceID uint64) (classification.Page, providers.Result, error) {
	if h.pageClassifier != nil {
		return h.pageClassifier(ctx, img, workspaceID)
	}
	ctx, err := h.contextWithWorkspaceProviderSecret(ctx, workspaceID, "gemini")
	if err != nil {
		return classification.Page{}, providers.Result{}, fmt.Errorf("resolve classification credential: %w", err)
	}
	descriptor, ok := providerregistry.New(config.Get().Config).Provider("gemini")
	if !ok {
		return classification.Page{}, providers.Result{}, fmt.Errorf("classification provider is unavailable")
	}
	client, err := descriptor.NewClassificationClient()
	if err != nil {
		return classification.Page{}, providers.Result{}, err
	}
	path, cleanup, err := h.regionFetcher()(ctx, img.ImageURL, 0, 0, int(img.Width), int(img.Height))
	if err != nil {
		return classification.Page{}, providers.Result{}, fmt.Errorf("fetch classification page: %w", err)
	}
	defer cleanup()
	data, err := safefile.ReadFileLimit(path, uploadlimits.MaxImageBytes)
	if err != nil {
		return classification.Page{}, providers.Result{}, fmt.Errorf("read classification page: %w", err)
	}
	release, err := h.processingLimiter.Acquire(ctx, workspaceID, "gemini")
	if err != nil {
		return classification.Page{}, providers.Result{}, err
	}
	defer release()
	return classification.Classify(ctx, client, providerregistry.ClassificationModel, providers.Image{Data: data, MediaType: http.DetectContentType(data)})
}

// recommendedClassificationContext supplies the built-in fallback when no
// workspace rule matches. An available catalog language overrides the guess.
func recommendedClassificationContext(page classification.Page, catalogLanguage string) string {
	if page.Material == "printed" && page.Layout == "multi_column" {
		return "Newspapers + GLM-OCR"
	}
	if page.Material != "manuscript" {
		return ""
	}
	language := strings.ToLower(strings.TrimSpace(catalogLanguage))
	if language == "" {
		language = page.Language
	}
	if language == "lat" {
		return "Medieval manuscripts + LightOnOCR"
	}
	return "Letters + Gemini Pro"
}

func (h *Handler) automaticPageContext(ctx context.Context, job *store.TranscriptionJob, fence store.TranscriptionAttemptFence, img store.ItemImage, workspaceID uint64) (store.Context, error) {
	selected, evidence, err := h.classifyAndSelectPageContext(ctx, img, workspaceID, nil)
	if err != nil {
		return store.Context{}, err
	}
	return h.transcriptionJobs.PinAutomaticContext(ctx, fence, workspaceID, job.ItemImageID, selected.ID, evidence)
}

func (h *Handler) classifyAndSelectPageContext(ctx context.Context, img store.ItemImage, workspaceID uint64, overrides map[string]any) (store.Context, store.PageClassification, error) {
	page, result, err := h.classifyPage(ctx, img, workspaceID)
	if err != nil {
		return store.Context{}, store.PageClassification{}, fmt.Errorf("classify page: %w", err)
	}
	item, err := h.items.GetForWorkspace(ctx, img.ItemID, workspaceID)
	if err != nil {
		return store.Context{}, store.PageClassification{}, err
	}
	metadata := map[string]any{"page.material": page.Material, "page.layout": page.Layout, "page.language": page.Language}
	for _, key := range []string{"catalog.language", "catalog.genre", "catalog.model", "catalog.resource_type"} {
		value, ok := item.Metadata[key].(string)
		if overrides != nil {
			value, ok = overrides[key].(string)
		}
		if ok && len(value) <= store.MaxContextMetadataScalarBytes {
			metadata[key] = value
		}
	}
	if language, ok := metadata["catalog.language"].(string); ok && strings.TrimSpace(language) != "" {
		metadata["page.language"] = strings.ToLower(strings.TrimSpace(language))
	}
	selected, isDefault, err := h.contexts.ResolveForWorkspace(ctx, workspaceID, metadata)
	if err != nil {
		return store.Context{}, store.PageClassification{}, fmt.Errorf("resolve classified page context: %w", err)
	}
	if isDefault {
		catalogLanguage, _ := metadata["catalog.language"].(string)
		if name := recommendedClassificationContext(page, catalogLanguage); name != "" {
			selected, err = h.contexts.SystemContextByName(ctx, name)
			if err != nil {
				return store.Context{}, store.PageClassification{}, fmt.Errorf("resolve recommended context: %w", err)
			}
		}
	}
	model := strings.TrimSpace(result.EffectiveModel)
	if model == "" {
		model = providerregistry.ClassificationModel
	}
	evidence := store.PageClassification{Material: page.Material, Layout: page.Layout, Language: page.Language, Model: model, Prompt: classification.Prompt}
	return selected, evidence, nil
}

func classificationInstruction(evidence *store.PageClassification) string {
	if evidence == nil {
		return ""
	}
	return fmt.Sprintf("Page classification: material %s; layout %s; language %s. Use this as guidance and transcribe only visible text.", evidence.Material, evidence.Layout, evidence.Language)
}

// recordPageClassification keeps processing evidence with the exact canonical
// revision. JSON-LD's @json type preserves the classifier's structured output.
func recordPageClassification(page map[string]any, evidence *store.PageClassification, transcriptionPrompt string) {
	delete(page, "scribeClassification")
	if evidence == nil {
		return
	}
	contextMapping := map[string]any{"scribeClassification": map[string]any{
		"@id": "https://lehigh-university-libraries.github.io/scribe/ns#classification", "@type": "@json",
	}}
	switch contexts := page["@context"].(type) {
	case []any:
		filtered := make([]any, 0, len(contexts)+1)
		for _, value := range contexts {
			if mapping, ok := value.(map[string]any); ok {
				if _, found := mapping["scribeClassification"]; found {
					copy := make(map[string]any, len(mapping))
					for key, entry := range mapping {
						if key != "scribeClassification" {
							copy[key] = entry
						}
					}
					if len(copy) > 0 {
						filtered = append(filtered, copy)
					}
					continue
				}
			}
			filtered = append(filtered, value)
		}
		page["@context"] = append(filtered, contextMapping)
	case nil:
		page["@context"] = []any{contextMapping}
	default:
		page["@context"] = []any{contexts, contextMapping}
	}
	page["scribeClassification"] = map[string]any{
		"material": evidence.Material, "layout": evidence.Layout, "language": evidence.Language,
		"classifier_model": evidence.Model, "classifier_prompt": evidence.Prompt,
		"transcription_instructions": transcriptionPrompt,
	}
}
