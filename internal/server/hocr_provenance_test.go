package server

import (
	"os"
	"strings"
	"testing"

	"github.com/lehigh-university-libraries/scribe/internal/store"
)

func TestCanonicalHOCRProvenance(t *testing.T) {
	pageJSON, err := os.ReadFile("testdata/crosswalk/annotation_page.json")
	if err != nil {
		t.Fatal(err)
	}
	page := canonicalExportPage{Page: store.AnnotationPage{Payload: string(pageJSON)}, OCRRun: &store.OCRRun{Provider: "ollama", Model: "glm-ocr:bf16"}}
	content, _, _, err := renderCanonicalExportPage(page, "hocr")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"content='Scribe'", "name='tpme.application_name' content='Scribe'", "name='tpme.inference_model' content='glm-ocr:bf16'", "Original transcription provider: ollama"} {
		if !strings.Contains(content, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(content, "custom-word-detection-with-chatgpt") {
		t.Fatal("misleading OCR system")
	}
	page.OCRRun = &store.OCRRun{Provider: "manifest", Model: "imported"}
	content, _, _, err = renderCanonicalExportPage(page, "hocr")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(content, "tpme.inference_model") {
		t.Fatal("imported source incorrectly attributed to a model")
	}
}
