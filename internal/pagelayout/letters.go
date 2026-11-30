// Package pagelayout orders detected letter spreads without splitting their Canvas.
package pagelayout

import (
	"github.com/lehigh-university-libraries/htr/pkg/ocrpage"
	"sort"
)

// LetterSpread returns two text regions only for a clear central gutter with
// substantial text on both sides. Ambiguous pages retain their provider order.
func LetterSpread(page ocrpage.Page) ocrpage.Page {
	if page.Width <= page.Height || page.Width <= 0 {
		return page
	}
	lines := page.Lines()
	if len(lines) < 6 {
		return page
	}
	// Evaluate gaps between line edges, rather than sampling pixels or inferring
	// two pages merely from landscape orientation. This remains O(n log n).
	sorted := append([]ocrpage.Line(nil), lines...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Box.X1 < sorted[j].Box.X1 })
	right := 0
	split := 0
	widest := 0
	for index, line := range sorted {
		gap := line.Box.X1 - right
		middle := (line.Box.X1 + right) / 2
		if index >= 3 && len(sorted)-index >= 3 && gap >= page.Width/25 && middle >= page.Width*35/100 && middle <= page.Width*65/100 && gap > widest {
			widest = gap
			split = middle
		}
		right = max(right, line.Box.X2)
	}
	if split == 0 {
		return page
	}
	regions := []ocrpage.Region{
		{ID: "letter-page-1", Type: ocrpage.RegionText, Box: ocrpage.Rect{X1: 0, Y1: 0, X2: split, Y2: page.Height}},
		{ID: "letter-page-2", Type: ocrpage.RegionText, Box: ocrpage.Rect{X1: split, Y1: 0, X2: page.Width, Y2: page.Height}},
	}
	for _, line := range lines {
		side := 0
		if line.Box.X1 >= split {
			side = 1
		}
		regions[side].Lines = append(regions[side].Lines, line)
	}
	for i := range regions {
		sort.SliceStable(regions[i].Lines, func(a, b int) bool {
			left, right := regions[i].Lines[a].Box, regions[i].Lines[b].Box
			if left.Y1 != right.Y1 {
				return left.Y1 < right.Y1
			}
			return left.X1 < right.X1
		})
	}
	page.Regions = regions
	return page
}
