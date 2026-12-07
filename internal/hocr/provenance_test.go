package hocr

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func TestAddProvenance(t *testing.T) {
	for _, tc := range []struct {
		provider, model string
		want, absent    string
	}{
		{"ollama", `model<&'`, `tpme.inference_model`, "chatgpt"},
		{"manifest", "imported", "tpme.application_name", "tpme.inference_model"},
		{"", "", "tpme.application_name", "tpme.inference_model"},
	} {
		got := AddProvenance(`<html><head></head><body/></html>`, tc.provider, tc.model)
		if !strings.Contains(got, tc.want) || strings.Contains(strings.ToLower(got), tc.absent) {
			t.Fatalf("metadata = %s", got)
		}
		dec := xml.NewDecoder(strings.NewReader(got))
		for {
			_, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("invalid XML: %v: %s", err, got)
			}
		}
		if tc.provider == "ollama" && (!strings.Contains(got, "Original transcription provider: ollama") || !strings.Contains(got, "model&lt;&amp;&#39;")) {
			t.Fatalf("provenance = %s", got)
		}
	}
}
