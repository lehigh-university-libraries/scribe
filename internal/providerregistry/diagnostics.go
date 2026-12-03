package providerregistry

import (
	"context"
	"io"
	"net/http"
	"strings"
)

// DiagnosticResponse is private to a single provider attempt. Headers and
// request data are deliberately never captured.
type DiagnosticResponse struct {
	Body      strings.Builder
	Truncated bool
	Secrets   []string
}

type diagnosticResponseKey struct{}

func WithDiagnosticResponse(ctx context.Context) (context.Context, *DiagnosticResponse) {
	capture := &DiagnosticResponse{}
	return context.WithValue(ctx, diagnosticResponseKey{}, capture), capture
}

const MaxDiagnosticResponseBytes = 4 << 10

type diagnosticTransport struct{ base http.RoundTripper }

func (t diagnosticTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	response, err := t.base.RoundTrip(req)
	capture, _ := req.Context().Value(diagnosticResponseKey{}).(*DiagnosticResponse)
	if err == nil && response != nil && response.Body != nil && capture != nil {
		for _, header := range []string{"Authorization", "X-Goog-Api-Key", "Api-Key", "X-Api-Key"} {
			value := req.Header.Get(header)
			if value != "" {
				capture.Secrets = append(capture.Secrets, value, strings.TrimPrefix(value, "Bearer "))
			}
		}
		for key, values := range req.URL.Query() {
			if strings.Contains(strings.ToLower(key), "key") || strings.Contains(strings.ToLower(key), "token") {
				capture.Secrets = append(capture.Secrets, values...)
			}
		}
		response.Body = &diagnosticBody{ReadCloser: response.Body, capture: capture}
	}
	return response, err
}

type diagnosticBody struct {
	io.ReadCloser
	capture *DiagnosticResponse
}

func (b *diagnosticBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	remaining := MaxDiagnosticResponseBytes - b.capture.Body.Len()
	count := min(n, remaining)
	b.capture.Body.Write(p[:count])
	if count < n {
		b.capture.Truncated = true
	}
	return n, err
}

func diagnosticHTTPClient(client *http.Client) *http.Client {
	copy := http.Client{}
	if client != nil {
		copy = *client
	}
	base := copy.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	copy.Transport = diagnosticTransport{base: base}
	return &copy
}
