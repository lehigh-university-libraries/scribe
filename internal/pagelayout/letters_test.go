package pagelayout

import (
	"github.com/lehigh-university-libraries/htr/pkg/ocrpage"
	"testing"
)

func TestLetterSpread(t *testing.T) {
	for _, tc := range []struct {
		name             string
		width, height    int
		crossing, margin bool
		want             bool
	}{
		{name: "two pages", width: 2000, height: 1400, want: true},
		{name: "portrait", width: 1400, height: 2000},
		{name: "crossing fold", width: 2000, height: 1400, crossing: true},
		{name: "margin note", width: 2000, height: 1400, margin: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lines []ocrpage.Line
			for i := 0; i < 4; i++ {
				lines = append(lines, ocrpage.Line{ID: string(rune('a' + i)), Box: ocrpage.Rect{X1: 100, Y1: 100 + i*100, X2: 850, Y2: 150 + i*100}})
				if !tc.margin || i == 0 {
					lines = append(lines, ocrpage.Line{ID: string(rune('e' + i)), Box: ocrpage.Rect{X1: 1150, Y1: 100 + i*100, X2: 1900, Y2: 150 + i*100}})
				}
			}
			if tc.crossing {
				lines = append(lines, ocrpage.Line{Box: ocrpage.Rect{X1: 700, Y1: 700, X2: 1300, Y2: 750}})
			}
			page := ocrpage.FromLines(tc.width, tc.height, lines)
			got := LetterSpread(page)
			detected := len(got.Regions) == 2 && got.Regions[0].ID == "letter-page-1"
			if detected != tc.want {
				t.Fatalf("detected=%v, want %v", detected, tc.want)
			}
			if detected && (got.Lines()[0].ID != "a" || got.Lines()[4].ID != "e") {
				t.Fatalf("interleaved order: %#v", got.Lines())
			}
		})
	}
}
