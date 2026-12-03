package hocr

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/lehigh-university-libraries/htr/pkg/providers"
	"github.com/lehigh-university-libraries/scribe/internal/config"
	"github.com/lehigh-university-libraries/scribe/internal/providerregistry"
)

func TestDiagnosticResponseRedactsCredentialsAndMarksTruncation(t *testing.T) {
	capture := &providerregistry.DiagnosticResponse{Secrets: []string{"private-key"}, Truncated: true}
	capture.Body.WriteString(`{"error":"private-key rejected","finishReason":"SAFETY"}`)
	got := diagnosticResponse(context.Background(), capture)
	if strings.Contains(got, "private-key") || !strings.Contains(got, "REDACTED") || !json.Valid([]byte(got)) || !strings.Contains(got, `"truncated":true`) {
		t.Fatalf("unsafe diagnostic: %s", got)
	}
	if !safeAuditFailure("provider returned an invalid response") || safeAuditFailure("provider returned document secret") {
		t.Fatal("unsafe audit message classification")
	}
}

type diagnosticRoundTripper func(*http.Request) (*http.Response, error)

func (f diagnosticRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFailedGeminiResponseCaptureIsOptIn(t *testing.T) {
	previous := config.Get()
	t.Cleanup(func() { config.Init(previous) })
	for _, enabled := range []bool{false, true} {
		for _, output := range []string{"", "not legible", "readable transcription"} {
			runtime := previous
			runtime.Config.Audit.ProviderFailureDiagnostics = enabled
			config.Init(runtime)
			service := NewService(providerregistry.WithVendorHTTPClient(&http.Client{Transport: diagnosticRoundTripper(func(r *http.Request) (*http.Response, error) {
				body := `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"` + output + `"}]}}],"debug":"private-key"}`
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})}))
			descriptor, err := service.registry.ResolveProvider("gemini")
			if err != nil {
				t.Fatal(err)
			}
			client, err := descriptor.NewClient("gemini-3.1-pro-preview")
			if err != nil {
				t.Fatal(err)
			}
			ctx := providerregistry.WithCredential(context.Background(), "gemini", "api_key", "private-key")
			var audit ProviderCallAuditRecord
			service.SetProviderCallAuditLogger(func(_ context.Context, record ProviderCallAuditRecord) { audit = record })
			_, err = service.extractTextWithProvider(ctx, client, "gemini", providers.Config{Model: "gemini-3.1-pro-preview", Prompt: "Transcribe"}, providers.Image{Data: []byte("image"), MediaType: "image/png"}, "test")
			if (err != nil) != (output != "readable transcription") {
				t.Fatalf("unexpected result: %v", err)
			}
			wantCapture := enabled && output != "readable transcription"
			if (audit.DiagnosticResponse != "") != wantCapture {
				t.Fatalf("capture enabled=%v output=%q audit=%+v", enabled, output, audit)
			}
			if strings.Contains(audit.DiagnosticResponse, "private-key") {
				t.Fatal("credential leaked")
			}
			if output == "not legible" && audit.ErrorMessage != "provider returned no transcription" {
				t.Fatalf("lost no-transcription classification: %q", audit.ErrorMessage)
			}
			if output == "" && audit.ErrorMessage != "provider returned an invalid response" {
				t.Fatalf("lost classification: %q", audit.ErrorMessage)
			}
		}
	}
}
