package hocr

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/lehigh-university-libraries/scribe/internal/config"
	"github.com/lehigh-university-libraries/scribe/internal/providerregistry"
)

func providerDiagnosticsEnabled() bool {
	return config.Get().Config.Audit.ProviderFailureDiagnostics
}

// Only fixed application messages may bypass the untrusted error boundary.
func safeAuditFailure(message string) bool {
	switch message {
	case "provider request failed", "provider request canceled", "provider request timed out",
		"provider request was rejected", "provider authentication failed",
		"provider response exceeded configured limit", "provider request was rate limited",
		"provider returned an invalid response", "provider output token limit reached",
		"provider repeated transcription instructions", "provider returned no transcription":
		return true
	}
	return false
}

func diagnosticResponse(ctx context.Context, capture *providerregistry.DiagnosticResponse) string {
	if capture == nil || capture.Body.Len() == 0 {
		return ""
	}
	body := capture.Body.String()
	// Remove configured provider credentials even when the provider echoes them.
	for _, secret := range providerAPIKeysFromContext(ctx) {
		if secret != "" {
			body = strings.ReplaceAll(body, secret, "[REDACTED]")
		}
	}
	for _, secret := range capture.Secrets {
		if secret != "" {
			body = strings.ReplaceAll(body, secret, "[REDACTED]")
		}
	}
	body = strings.ToValidUTF8(body, "�")
	truncated := capture.Truncated
	if len(body) > providerregistry.MaxDiagnosticResponseBytes {
		body = strings.ToValidUTF8(body[:providerregistry.MaxDiagnosticResponseBytes], "�")
		truncated = true
	}
	// A JSON envelope keeps truncation explicit even for malformed remote JSON.
	encoded, _ := json.Marshal(struct {
		Response  string `json:"response"`
		Truncated bool   `json:"truncated"`
	}{body, truncated})
	return string(encoded)
}
