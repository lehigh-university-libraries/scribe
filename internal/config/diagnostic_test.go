package config

import (
	"errors"
	"testing"
)

func TestDiagnosticDoesNotExposeConfigValues(t *testing.T) {
	for _, test := range []struct{ input, want string }{
		{"pagination.signing_key must contain between 32 and 1024 non-whitespace bytes", "pagination.signing_key must contain between 32 and 1024 non-whitespace bytes"},
		{"llm.lighton.url contains secret-value", "llm.lighton"},
		{"parse config: secret-value", "parse config"},
		{"secret-value", "unclassified configuration error"},
	} {
		if got := Diagnostic(errors.New(test.input)); got != test.want {
			t.Errorf("Diagnostic(%q) = %q; want %q", test.input, got, test.want)
		}
	}
}
