package main

import (
	"strings"
	"testing"
)

func TestMergeEnvironment(t *testing.T) {
	input := "KEEP=local\nSCRIBE_DATA_GENERATION=existing\nOLLAMA_URL=old\nOLLAMA_URL=duplicate\n"
	values := map[string]string{"SCRIBE_DATA_GENERATION": "canonical-v2", "OLLAMA_URL": "https://new.example", "JSON": `{"text":"$x'\\"}`}
	output, err := mergeEnvironment(input, values)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"KEEP=local\n", "SCRIBE_DATA_GENERATION=existing\n", "OLLAMA_URL='https://new.example'\n", `JSON='{"text":"$x\'\\\\"}'` + "\n"} {
		if !strings.Contains(output, want) {
			t.Fatalf("output %q does not contain %q", output, want)
		}
	}
	if strings.Count(output, "OLLAMA_URL=") != 1 {
		t.Fatalf("duplicate managed variable in %q", output)
	}
	if _, err := mergeEnvironment(input, map[string]string{"BAD": "line\nbreak"}); err == nil {
		t.Fatal("accepted multiline value")
	}
}
