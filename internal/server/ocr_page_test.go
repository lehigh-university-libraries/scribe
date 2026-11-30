package server

import (
	"fmt"
	"testing"

	"github.com/lehigh-university-libraries/htr/pkg/ocrpage"
	"github.com/lehigh-university-libraries/scribe/internal/iiif"
)

func TestSegmentedPageRetainsGeometryThroughCanonicalValidation(t *testing.T) {
	page := ocrpage.Page{Width: 100, Height: 100, Regions: []ocrpage.Region{{
		ID: "heading", Type: ocrpage.RegionHeading, Box: ocrpage.Rect{X1: 5, Y1: 5, X2: 95, Y2: 40},
		Lines: []ocrpage.Line{{ID: "line", Box: ocrpage.Rect{X1: 10, Y1: 10, X2: 90, Y2: 30},
			Polygon:  []ocrpage.Point{{X: 10, Y: 10}, {X: 90, Y: 12}, {X: 90, Y: 30}, {X: 10, Y: 28}},
			Baseline: []ocrpage.Point{{X: 10, Y: 25}, {X: 90, Y: 27}}, Text: "Title"}},
	}}}
	items, err := pageAnnotations("item-image-1", "https://example.org/canvas/1", page)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := iiif.NewAnnotationPage(iiif.PageIdentity{PublicBaseURL: "https://example.org", ItemImageID: 1, CanvasURI: "https://example.org/canvas/1"}, items)
	if err != nil {
		t.Fatal(err)
	}
	if err := iiif.ValidateAnnotationPageGeometry(raw, 100, 100); err != nil {
		t.Fatal(err)
	}
	parsed, err := ocrpage.ReadIIIF(raw, ocrpage.IIIFReadOptions{CanvasWidth: 100, CanvasHeight: 100})
	if err != nil {
		t.Fatal(err)
	}
	lines := parsed.Page.Lines()
	if len(lines) != 1 || len(lines[0].Polygon) != 4 || len(lines[0].Baseline) != 2 || len(parsed.Page.Regions) != 1 || parsed.Page.Regions[0].Type != ocrpage.RegionHeading {
		t.Fatalf("canonical round trip lost geometry: %+v", parsed.Page)
	}
}

func TestLetterSpreadLabelsAreMetadataRatherThanTranscription(t *testing.T) {
	page := ocrpage.Page{Width: 2000, Height: 1400, Regions: []ocrpage.Region{
		{ID: "letter-page-1", Type: ocrpage.RegionText, Box: ocrpage.Rect{X2: 1000, Y2: 1400}, Lines: []ocrpage.Line{{ID: "left", Text: "left", Box: ocrpage.Rect{X1: 900, Y1: 10, X2: 1300, Y2: 30}}}},
		{ID: "letter-page-2", Type: ocrpage.RegionText, Box: ocrpage.Rect{X1: 1000, X2: 2000, Y2: 1400}, Lines: []ocrpage.Line{{ID: "right", Text: "right", Box: ocrpage.Rect{X1: 1100, Y1: 10, X2: 1200, Y2: 30}}}},
	}}
	items, err := pageAnnotations("scope", "https://example.org/canvas/1", page)
	if err != nil {
		t.Fatal(err)
	}
	for i, value := range items[:2] {
		annotation := value.(map[string]any)
		label := annotation["label"].(map[string]any)["none"].([]any)[0]
		if label != fmt.Sprintf("Page %d", i+1) {
			t.Fatalf("unexpected label: %#v", label)
		}
		for _, body := range annotation["body"].([]any) {
			text := body.(map[string]any)
			if text["purpose"] == "supplementing" && text["value"] == label {
				t.Fatalf("label entered OCR content: %#v", text)
			}
			// Segmentation emits empty block text; later line transcription need
			// not rewrite it. Its metadata and geometry must still export.
			if text["purpose"] == "supplementing" {
				text["value"] = ""
			}
		}
	}
	raw, err := iiif.NewAnnotationPage(iiif.PageIdentity{PublicBaseURL: "https://example.org", ItemImageID: 1, CanvasURI: "https://example.org/canvas/1"}, items)
	if err != nil {
		t.Fatalf("label fails canonical validation: %v", err)
	}
	exported, _, err := readAnnotationPage(string(raw), 2000, 1400)
	if err != nil {
		t.Fatal(err)
	}
	if len(exported.Regions) != 2 || len(exported.Regions[0].Lines) != 1 || exported.Regions[0].Lines[0].Text != "left" || exported.PlainText() != "left\nright" {
		t.Fatalf("spread labels lost export blocks or entered text: %#v", exported)
	}
	// A spread awaiting transcription remains an exportable blank image.
	for _, value := range items {
		setAnnotationText(value.(map[string]any), "")
	}
	raw, err = iiif.NewAnnotationPage(iiif.PageIdentity{PublicBaseURL: "https://example.org", ItemImageID: 1, CanvasURI: "https://example.org/canvas/1"}, items)
	if err != nil {
		t.Fatal(err)
	}
	blank, err := readExportPage(string(raw), 2000, 1400)
	if err != nil || len(blank.Lines()) != 0 {
		t.Fatalf("textless spread export: %#v, %v", blank, err)
	}
}

func TestOCRConfidenceProvenance(t *testing.T) {
	page := ocrpage.FromLines(100, 100, []ocrpage.Line{{ID: "line", Text: "word", Box: ocrpage.Rect{X1: 1, Y1: 1, X2: 90, Y2: 20}, Confidence: .8, Words: []ocrpage.Word{{ID: "word", Text: "word", Box: ocrpage.Rect{X1: 1, Y1: 1, X2: 90, Y2: 20}, Confidence: .7}}}})
	items, err := pageAnnotations("scope", "https://example.org/canvas/1", page)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, item := range items {
		annotation := item.(map[string]any)
		if annotation["textGranularity"] != "line" && annotation["textGranularity"] != "word" {
			continue
		}
		body := annotation["body"].([]any)[0].(map[string]any)
		if body[confidenceProperty] != .8 && body[confidenceProperty] != .7 {
			t.Fatalf("missing confidence: %#v", body)
		}
		found++
	}
	if found != 2 {
		t.Fatalf("got %d confidences", found)
	}
}
