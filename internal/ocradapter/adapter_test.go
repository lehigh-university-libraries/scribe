package ocradapter

import (
	"testing"

	"github.com/lehigh-university-libraries/htr/pkg/ocrpage"
)

func TestToLinesPreservesLineOnlyText(t *testing.T) {
	box := ocrpage.Rect{X1: 10, Y1: 20, X2: 100, Y2: 40}
	page := ocrpage.FromLines(200, 100, []ocrpage.Line{{ID: "line-1", Text: "whole line", Box: box}})
	lines := ToLines(page)
	if len(lines) != 1 || len(lines[0].Words) != 1 {
		t.Fatalf("expected one stand-in word, got %+v", lines)
	}
	word := lines[0].Words[0]
	if word.ID != "line-1-text" || word.LineID != "line-1" || word.Text != "whole line" || ocrpage.Rect(word.BBox) != box {
		t.Fatalf("stand-in word lost line identity, text, or geometry: %+v", word)
	}
}
