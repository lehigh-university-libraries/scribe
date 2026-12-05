package hocr

import "testing"

func TestGroundedPageLinesRequiresUnambiguousPhysicalLines(t *testing.T) {
	boxes := []PageLineBox{{ID: 1, Box: [4]int{10, 10, 80, 10}}, {ID: 2, Box: [4]int{10, 30, 80, 10}}}
	lines, err := GroundedPageLines("![text](0,0,1000,500)\none\ntwo", 100, 100, boxes)
	if err != nil || len(lines) != 2 || *lines[0].Text != "one" || *lines[1].Text != "two" {
		t.Fatalf("lines=%v err=%v", lines, err)
	}
	for _, bad := range []string{"![text](0,0,1000,500)\none two", "![text](0,0,1000,500)\none\ntwo\n![text](0,0,1000,500)\nother\ntext", "invalid"} {
		if _, err := GroundedPageLines(bad, 100, 100, boxes); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
