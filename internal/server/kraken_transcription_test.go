package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/lehigh-university-libraries/htr/pkg/remoteocr"
	"github.com/lehigh-university-libraries/scribe/internal/config"
	"github.com/lehigh-university-libraries/scribe/internal/providerregistry"
	"github.com/lehigh-university-libraries/scribe/internal/store"
)

func TestRecognizeKrakenJobPageAppliesOnlyLetterLayout(t *testing.T) {
	var lines []remoteocr.Line
	for i := 0; i < 3; i++ {
		for _, x := range []int{100, 1150} {
			text := fmt.Sprintf("word-%d-%d", x, i)
			lines = append(lines, remoteocr.Line{Box: remoteocr.Box{X: x, Y: 100 + i*100, Width: 750, Height: 50, Text: text}, Words: []remoteocr.Box{{X: x, Y: 100 + i*100, Width: 100, Height: 50, Text: text}}})
		}
	}
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/ocr" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if err := json.NewEncoder(w).Encode(remoteocr.OCRResult{Provider: "kraken", Model: "mccatmus", Lines: lines}); err != nil {
			t.Error(err)
		}
	}))
	defer endpoint.Close()
	cfg := config.Config{}
	cfg.Segmentation.URL = endpoint.URL
	registry := providerregistry.New(cfg)
	path := t.TempDir() + "/image.png"
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	handler := &Handler{imageRegionFetcher: func(context.Context, string, int, int, int, int) (string, func(), error) { return path, func() {}, nil }}
	image := store.ItemImage{Width: 2000, Height: 1400, CanvasURI: "https://example.test/canvas"}
	job := &store.TranscriptionJob{ID: 9}
	for _, profile := range []string{"letter", "manuscript", "generic"} {
		t.Run(profile, func(t *testing.T) {
			got, err := handler.recognizeKrakenJobPage(context.Background(), job, store.Context{DocumentType: profile, TranscriptionModel: "mccatmus"}, image, registry)
			if err != nil {
				t.Fatal(err)
			}
			if profile != "letter" {
				if want := krakenAnnotations("transcription-job-9-recognition", image.CanvasURI, lines); !reflect.DeepEqual(got, want) {
					t.Fatal("non-letter recognition changed")
				}
				return
			}
			if len(got) != 14 {
				t.Fatalf("lost annotations: got %d, want 14", len(got))
			}
			for i := 0; i < 2; i++ {
				block := got[i].(map[string]any)
				if block["textGranularity"] != "block" || block["label"] == nil {
					t.Fatalf("blocks must precede lines: %#v", got[:2])
				}
				if text := extractAnnotationText(block); text == "Page 1" || text == "Page 2" {
					t.Fatal("display label entered transcription")
				}
			}
			expected := []string{"word-100-0", "word-100-1", "word-100-2", "word-1150-0", "word-1150-1", "word-1150-2"}
			seen := make(map[string]bool)
			for i, text := range expected {
				line := got[2+i*2].(map[string]any)
				word := got[3+i*2].(map[string]any)
				if extractAnnotationText(line) != text || extractAnnotationText(word) != text {
					t.Fatalf("wrong reading order at %d: %#v", i, got)
				}
				if parent := word["partOf"].(map[string]any); parent["id"] != line["id"] {
					t.Fatalf("wrong word owner: %#v", word)
				}
				seen[annStringValue(word, "id")] = true
			}
			if len(seen) != 6 {
				t.Fatal("lost or duplicated native words")
			}
		})
	}
}
