package providerregistry

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDiagnosticTransportBoundedAndTransparent(t *testing.T) {
	body := strings.Repeat("x", MaxDiagnosticResponseBytes+100)
	base := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	for _, enabled := range []bool{false, true} {
		ctx := context.Background()
		var capture *DiagnosticResponse
		if enabled {
			ctx, capture = WithDiagnosticResponse(ctx)
		}
		req, _ := http.NewRequestWithContext(ctx, "POST", "https://example.test?key=query-secret", nil)
		req.Header.Set("Authorization", "Bearer secret")
		response, err := diagnosticHTTPClient(base).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || string(got) != body {
			t.Fatal("capture changed provider response")
		}
		if enabled && (capture.Body.Len() != MaxDiagnosticResponseBytes || !capture.Truncated || len(capture.Secrets) != 3) {
			t.Fatalf("unexpected capture: %+v", capture)
		}
	}
	if base.Transport == nil {
		t.Fatal("mutated supplied HTTP client")
	}
}
