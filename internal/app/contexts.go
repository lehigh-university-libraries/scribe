package app

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/lehigh-university-libraries/scribe/internal/config"
	"github.com/lehigh-university-libraries/scribe/internal/providerregistry"
	"github.com/lehigh-university-libraries/scribe/internal/store"
)

var retiredSystemContextNames = [...]string{"Default", "Scribe Custom", "Tesseract OCR", "Kraken BLLA", "Gemini Pro", "Kraken CATMuS", "Kraken BLLA + GLM-OCR", "Kraken BLLA + Gemini Pro", "Kraken BLLA + Gemini Flash", "Kraken BLLA + CATMuS Medieval", "Kraken BLLA + CATMuS Print"}

func systemContexts(cfg config.Config) []store.Context {
	var catalog []store.Context
	transcriptions := []struct{ label, provider, model string }{
		{"GLM-OCR", "ollama", "glm-ocr:bf16"},
		{"Gemini Pro", "gemini", "gemini-3.1-pro-preview"},
		{"Gemini Flash", "gemini", "gemini-3.8-flash"},
		{"OpenAI", "openai", "gpt-4.1"},
	}
	if strings.TrimSpace(cfg.LLM.Chandra.URL) != "" {
		transcriptions = append(transcriptions, struct{ label, provider, model string }{"Chandra", "chandra", "chandra2-bf16"})
	}
	if strings.TrimSpace(cfg.LLM.Lighton.URL) != "" {
		transcriptions = append(transcriptions, struct{ label, provider, model string }{"LightOnOCR", "lighton", "lightonocr3-4b-bf16"})
	}
	for _, document := range []struct{ name, segmentor, profile string }{
		{"Letters", "kraken", "letter"}, {"Medieval manuscripts", "kraken", "manuscript"}, {"Newspapers", "newspapers", "newspaper"},
	} {
		for _, transcription := range transcriptions {
			description := "Segment " + document.name + " into lines and assign their text in one full-page " + transcription.label + " request."
			if transcription.provider == "chandra" || transcription.provider == "lighton" {
				description = "Segment " + document.name + " into lines and transcribe each line with " + transcription.label + "."
			}
			prompt := cfg.LLM.DefaultSystemPrompt
			if transcription.provider == "lighton" {
				prompt = ""
			}
			catalog = append(catalog, store.Context{
				DocumentType:          document.profile,
				Name:                  document.name + " + " + transcription.label,
				Description:           description,
				IsDefault:             len(catalog) == 0,
				SegmentationModel:     document.segmentor,
				TranscriptionProvider: transcription.provider,
				TranscriptionModel:    transcription.model,
				SystemPrompt:          prompt,
			})
			alternate, label := "layout+kraken", "Layout + Kraken"
			if document.segmentor == "newspapers" {
				alternate, label = "kraken", "Kraken"
			}
			if !slices.Contains(cfg.Segmentation.Models, alternate) {
				continue
			}
			catalog = append(catalog, store.Context{
				DocumentType: document.profile, Name: document.name + " + " + label + " + " + transcription.label,
				Description: description, SegmentationModel: alternate, TranscriptionProvider: transcription.provider,
				TranscriptionModel: transcription.model, SystemPrompt: prompt,
			})
		}
	}
	catalog = append(catalog, store.Context{Name: "Medieval manuscripts + Kraken CATMuS", DocumentType: "manuscript", Description: "Full-page BLLA recognition with CATMuS Medieval v1.6.2.", SegmentationModel: "kraken", TranscriptionProvider: "kraken", TranscriptionModel: "catmus-medieval"}, store.Context{Name: "Letters + Kraken McCATMuS", DocumentType: "letter", Description: "Full-page BLLA recognition of 16th–21st century handwriting with McCATMuS.", SegmentationModel: "kraken", TranscriptionProvider: "kraken", TranscriptionModel: "mccatmus"})
	catalog = append(catalog, store.Context{Name: "Printed text + Tesseract", DocumentType: "generic", Description: "Recognize printed text with local Tesseract OCR.", SegmentationModel: "kraken", TranscriptionProvider: "tesseract", TranscriptionModel: "auto"})
	return catalog
}

// EnsureSystemContexts upserts the built-in catalog, promotes its sole default,
// and explicitly retires superseded presets.
func EnsureSystemContexts(ctx context.Context, cfg config.Config, contextStore *store.ContextStore) error {
	catalog := systemContexts(cfg)
	if err := validateSystemContextCatalog(cfg, catalog); err != nil {
		return err
	}
	if contextStore == nil {
		return fmt.Errorf("seed system contexts: context store is not configured")
	}
	if strings.TrimSpace(cfg.LLM.Chandra.URL) != "" {
		if err := contextStore.RenameSystemContext(ctx, "Medieval manuscripts", "Medieval manuscripts + Chandra", "chandra"); err != nil {
			return err
		}
	}
	for _, systemCtx := range catalog {
		if err := contextStore.EnsureSystemContext(ctx, systemCtx); err != nil {
			return err
		}
	}
	var desiredDefault store.Context
	for _, systemCtx := range catalog {
		if systemCtx.IsDefault {
			desiredDefault = systemCtx
			break
		}
	}
	return contextStore.ReplaceSystemDefault(ctx, desiredDefault, retiredSystemContextNames[:])
}

func validateSystemContextCatalog(cfg config.Config, catalog []store.Context) error {
	registry := providerregistry.New(cfg)
	defaultCount := 0
	names := make(map[string]struct{}, len(catalog))
	for _, systemCtx := range catalog {
		name := systemCtx.Name
		if _, exists := names[name]; exists {
			return fmt.Errorf("system context %q is duplicated", name)
		}
		names[name] = struct{}{}
		if systemCtx.IsDefault {
			defaultCount++
		}
		if err := registry.ValidateSegmentation(systemCtx.SegmentationModel); err != nil {
			return fmt.Errorf("system context %q: %w", systemCtx.Name, err)
		}
		if err := registry.ValidateSelection(
			systemCtx.TranscriptionProvider,
			systemCtx.TranscriptionModel,
			systemCtx.SystemPrompt,
			systemCtx.Temperature,
		); err != nil {
			return fmt.Errorf("system context %q: %w", systemCtx.Name, err)
		}
	}
	if defaultCount != 1 {
		return fmt.Errorf("system context catalog must contain exactly one default")
	}
	return nil
}
