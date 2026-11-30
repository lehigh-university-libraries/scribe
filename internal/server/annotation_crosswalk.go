package server

import (
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/lehigh-university-libraries/htr/pkg/ocrpage"
	"github.com/lehigh-university-libraries/scribe/internal/iiif"
	"github.com/lehigh-university-libraries/scribe/internal/models"
	"github.com/lehigh-university-libraries/scribe/internal/ocradapter"
)

func annotationPageToHOCRLines(pageJSON string) ([]models.HOCRLine, int, int, error) {
	return annotationPageToHOCRLinesWithDimensions(pageJSON, 0, 0)
}

// readExportPage keeps text-less pages (covers, blank leaves, boxes awaiting
// transcription) as empty pages so item exports such as PDF still include them.
func readExportPage(pageJSON string, width, height int) (ocrpage.Page, error) {
	page, _, err := readAnnotationPage(pageJSON, width, height)
	return page, err
}

func readAnnotationPage(pageJSON string, width, height int) (ocrpage.Page, int, error) {
	var raw map[string]any
	if err := iiif.DecodeJSON([]byte(pageJSON), &raw); err != nil {
		return ocrpage.Page{}, 0, fmt.Errorf("invalid annotation page json")
	}
	items, _ := raw["items"].([]any)
	pageLabels := make(map[string]bool)
	for _, value := range items {
		annotation, _ := value.(map[string]any)
		if annStringValue(annotation, "textGranularity") != "block" {
			continue
		}
		label, _ := annotation["label"].(map[string]any)
		values, _ := label["none"].([]any)
		if len(values) == 1 && (values[0] == "Page 1" || values[0] == "Page 2") {
			pageLabels[values[0].(string)] = true
		}
	}
	spread := len(pageLabels) == 2
	// Spread blocks have display labels, not OCR text. Retain their geometry;
	// remove textless lines after Scribe has corrected generic word assignment.
	result, err := ocrpage.ReadIIIF([]byte(pageJSON), ocrpage.IIIFReadOptions{CanvasWidth: width, CanvasHeight: height, InferWords: true, SkipEmptyText: !spread, Limits: ocrpage.Limits{MaxPixelCoordinate: iiif.MaxPixelCoordinate}})
	if err != nil {
		return ocrpage.Page{}, 0, err
	}
	if spread {
		regroupSpreadLines(&result.Page)
	}
	applyScribeWordOwnership(&result.Page, items)
	if spread {
		removeTextlessSpreadLines(&result.Page)
	}
	positions := make(map[string]int, len(items))
	for index, value := range items {
		if annotation, ok := value.(map[string]any); ok {
			positions[annStringValue(annotation, "id")] = index
		}
	}
	rank := func(line ocrpage.Line) int {
		if index, ok := positions[line.ID]; ok {
			return index
		}
		first := len(items)
		for _, word := range line.Words {
			if index, ok := positions[word.ID]; ok {
				first = min(first, index)
			}
		}
		return first
	}
	// Word-only imports have synthetic line IDs. Use their first canonical word
	// position rather than the generic reader's geometric row sort.
	for region := range result.Page.Regions {
		lines := result.Page.Regions[region].Lines
		sort.SliceStable(lines, func(i, j int) bool { return rank(lines[i]) < rank(lines[j]) })
	}

	for _, skipped := range result.Skipped {
		if skipped.Index >= 0 && skipped.Index < len(items) {
			if annotation, ok := items[skipped.Index].(map[string]any); ok {
				slog.Info("Crosswalk skipping annotation", "reason", skipped.Reason, "annotation", annotationDebugSummary(annotation))
			}
		}
	}
	parsedTextlessSpread := spread && result.Ignored == 0 && len(result.Skipped) == 0
	if len(items) > 0 && len(result.Page.Lines()) == 0 && !onlyTextless(result, len(items)) && !parsedTextlessSpread {
		return ocrpage.Page{}, 0, fmt.Errorf("annotation page has no parseable textual annotations")
	}
	result.Page.Width = max(1, result.Page.Width)
	result.Page.Height = max(1, result.Page.Height)
	// Empty canonical pages retain the same implicit export wrapper as box-only pages.
	if len(result.Page.Regions) == 0 {
		result.Page = ocrpage.FromLines(result.Page.Width, result.Page.Height, nil)
	}
	return result.Page, len(items), nil
}

func regroupSpreadLines(page *ocrpage.Page) {
	if len(page.Regions) != 2 {
		return
	}

	// Geometry edits can cross the fold. HTR uses overlap area here;
	// detected spreads and editor headings instead use the line's left edge.
	groups := make([][]ocrpage.Line, 2)
	for source, region := range page.Regions {
		for _, line := range region.Lines {
			target := source
			for index, candidate := range page.Regions {
				if line.Box.X1 >= candidate.Box.X1 && line.Box.X1 < candidate.Box.X2 {
					target = index
					break
				}
			}
			groups[target] = append(groups[target], line)
		}
	}
	for index := range page.Regions {
		page.Regions[index].Lines = groups[index]
	}
}

func applyScribeWordOwnership(page *ocrpage.Page, items []any) {
	// HTR's generic word matcher only considers vertical overlap. Scribe owns
	// full spatial and explicit-ID ownership, which matters for side-by-side pages.
	wordsByID := make(map[string]ocrpage.Word)
	for _, line := range page.Lines() {
		for _, word := range line.Words {
			wordsByID[word.ID] = word
		}
	}
	owned := assignSpatialWordsToLines(items, nil)
	canonicalLines := make(map[string]bool)
	hasCanonicalWords := false
	for _, value := range items {
		if annotation, ok := value.(map[string]any); ok {
			switch annStringValue(annotation, "textGranularity") {
			case "line":
				canonicalLines[annStringValue(annotation, "id")] = true
			case "word":
				hasCanonicalWords = true
			}
		}
	}
	for region := range page.Regions {
		for lineIndex := range page.Regions[region].Lines {
			line := &page.Regions[region].Lines[lineIndex]
			// Synthetic word-only rows retain their grouping. On line-only pages,
			// all words are inferred from each line's own text, so cannot be borrowed.
			if !canonicalLines[line.ID] || !hasCanonicalWords {
				continue
			}
			words := make([]ocrpage.Word, 0, len(owned[line.ID]))
			for _, value := range owned[line.ID] {
				if word, ok := wordsByID[annStringValue(value.annotation, "id")]; ok {
					words = append(words, word)
				}
			}
			sort.SliceStable(words, func(i, j int) bool { return words[i].Box.X1 < words[j].Box.X1 })
			line.Words = words
		}
	}
}

func removeTextlessSpreadLines(page *ocrpage.Page) {
	for region := range page.Regions {
		lines := page.Regions[region].Lines
		textual := lines[:0]
		for _, line := range lines {
			if strings.TrimSpace(line.PlainText()) != "" {
				textual = append(textual, line)
			}
		}
		page.Regions[region].Lines = textual
	}
}

// onlyTextless reports whether every annotation was well formed but awaiting
// text, as opposed to ignored or structurally invalid.
func onlyTextless(result ocrpage.IIIFReadResult, items int) bool {
	if result.Ignored > 0 || len(result.Skipped) != items {
		return false
	}
	for _, skipped := range result.Skipped {
		if skipped.Reason != "missing text" {
			return false
		}
	}
	return true
}

func annotationPageToHOCRLinesWithDimensions(pageJSON string, width, height int) ([]models.HOCRLine, int, int, error) {
	p, items, err := readAnnotationPage(pageJSON, width, height)
	if err != nil {
		return nil, 0, 0, err
	}
	if items > 0 && len(p.Lines()) == 0 {
		return nil, 0, 0, fmt.Errorf("annotation page has no parseable textual annotations")
	}
	return ocradapter.ToLines(p), p.Width, p.Height, nil
}
func linesToPlainText(lines []models.HOCRLine) string {
	return ocradapter.FromLines(lines, 0, 0).PlainText()
}
func minInt(a, b int) int { return min(a, b) }
