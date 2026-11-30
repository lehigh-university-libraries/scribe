package server

import (
	"fmt"
	"github.com/lehigh-university-libraries/htr/pkg/ocrpage"
	"math"
)

const confidenceProperty = "https://github.com/lehigh-university-libraries/scribe/ns#confidence"

func addOCRConfidence(annotation map[string]any, confidence float64) {
	if math.IsNaN(confidence) || math.IsInf(confidence, 0) || confidence <= 0 || confidence > 1 {
		return
	}
	if bodies, ok := annotation["body"].([]any); ok {
		for _, value := range bodies {
			if body, ok := value.(map[string]any); ok && body["type"] == "TextualBody" {
				body[confidenceProperty] = confidence
			}
		}
	}
}

func originalPageJSON(page *ocrpage.Page) string {
	if page == nil {
		return ""
	}
	data, err := ocrpage.WriteJSON(*page)
	if err != nil {
		return ""
	} // Page was validated before canonical persistence.
	return string(data)
}

// pageAnnotations is the canonical geometry boundary for new segmentation.
// Stable Scribe identities and its text-body convention remain application
// policy; polygons, baselines and region classifications come from htr.
func pageAnnotations(scope, canvas string, page ocrpage.Page, levels ...ocrpage.Level) ([]any, error) {
	if len(levels) == 0 {
		levels = []ocrpage.Level{ocrpage.LevelRegion, ocrpage.LevelLine, ocrpage.LevelWord}
	}
	annotations, err := ocrpage.WriteIIIF(page, ocrpage.IIIFWriteOptions{
		CanvasID: canvas,
		ID: func(level ocrpage.Level, id string) string {
			granularity := string(level)
			if level == ocrpage.LevelRegion {
				granularity = "block"
			}
			return annotationID(scope, granularity, id)
		},
		Levels: levels,
	})
	if err != nil {
		return nil, err
	}
	items := make([]any, len(annotations))
	confidenceByID := make(map[string]float64)
	for _, line := range page.Lines() {
		confidenceByID[annotationID(scope, "line", line.ID)] = line.Confidence
		for _, word := range line.Words {
			confidenceByID[annotationID(scope, "word", word.ID)] = word.Confidence
		}
	}
	for i, annotation := range annotations {
		bodies := annotation["body"].([]map[string]any)
		bodyValues := make([]any, len(bodies))
		for j, body := range bodies {
			if body["purpose"] == "transcribing" {
				body["purpose"] = "supplementing"
				body["format"] = "text/plain"
			}
			bodyValues[j] = body
		}
		annotation["body"] = bodyValues
		addOCRConfidence(annotation, confidenceByID[annStringValue(annotation, "id")])
		target := annotation["target"].(map[string]any)
		target["source"] = map[string]any{"id": canvas, "type": "Canvas"}
		if annotation["textGranularity"] == "block" && len(page.Regions) == 2 && page.Regions[0].ID == "letter-page-1" {
			annotation["label"] = map[string]any{"none": []any{fmt.Sprintf("Page %d", i+1)}}
		}
		items[i] = annotation
	}
	return items, nil
}
