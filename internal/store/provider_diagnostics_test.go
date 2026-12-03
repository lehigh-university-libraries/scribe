package store

import (
	"strings"
	"testing"
)

func TestProviderDiagnosticStorageIsBoundedAndAccounted(t *testing.T) {
	audit, err := normalizeProviderCallAudit(ProviderCallAudit{
		WorkspaceID: 1, Provider: "gemini", Operation: "transcribe",
		DiagnosticResponse: strings.Repeat("x", 100000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(audit.DiagnosticResponse) != 32<<10 {
		t.Fatalf("unbounded capture: %d", len(audit.DiagnosticResponse))
	}
	if audit.DatabaseBytes != uint64(len(audit.DiagnosticResponse)+len(audit.Provider)+len(audit.Operation)) {
		t.Fatalf("capture not quota accounted: %d", audit.DatabaseBytes)
	}
}
