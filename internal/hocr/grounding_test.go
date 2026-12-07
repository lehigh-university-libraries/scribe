package hocr

import "testing"

func TestGroundedTextAcceptsBlocksAndPlainLineCrops(t *testing.T) {
	for response, want := range map[string]string{
		"![text](0,0,1000,500)\none\n![image](0,500,1000,1000)\n![text](0,600,1000,900)\ntwo": "one\ntwo",
		"  plain line text \n": "plain line text",
	} {
		if got, err := GroundedText(response); err != nil || got != want {
			t.Fatalf("GroundedText(%q) = %q, %v; want %q", response, got, err, want)
		}
	}
	if _, err := GroundedText("![text](0,0,0,0)\nbad box"); err == nil {
		t.Fatal("accepted an invalid grounding box")
	}
}
