package providerregistry

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
)

type structuredPageKey struct{}

// WithStructuredPageOutput requests Gemini's JSON schema mode for a page.
func WithStructuredPageOutput(ctx context.Context) context.Context {
	return context.WithValue(ctx, structuredPageKey{}, true)
}

// Gemini's HTR adapter does not yet expose response schemas. Add the schema to
// its bounded, server-generated request without changing single-line requests.
type geminiPageTransport struct{ base http.RoundTripper }

func (t geminiPageTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if enabled, _ := request.Context().Value(structuredPageKey{}).(bool); !enabled {
		return t.base.RoundTrip(request)
	}
	const maxRequestBytes = 70 << 20 // matches the adapter's request limit
	if request.Body == nil || request.ContentLength > maxRequestBytes {
		return nil, errors.New("invalid Gemini page request")
	}
	body, err := io.ReadAll(io.LimitReader(request.Body, maxRequestBytes+1))
	_ = request.Body.Close()
	if err != nil || len(body) > maxRequestBytes {
		return nil, errors.New("invalid Gemini page request")
	}
	const marker = `"generationConfig":{`
	position := bytes.LastIndex(body, []byte(marker))
	if position < 0 {
		return nil, errors.New("invalid Gemini page request")
	}
	position += len(marker)
	const fields = `"responseMimeType":"application/json","responseJsonSchema":{"type":"object","properties":{"lines":{"type":"array","items":{"type":"object","properties":{"id":{"type":"integer"},"text":{"type":"string"}},"required":["id","text"]}}},"required":["lines"]},`
	copy := request.Clone(request.Context())
	copy.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body[:position]), bytes.NewBufferString(fields), bytes.NewReader(body[position:])))
	copy.ContentLength = int64(len(body) + len(fields))
	copy.GetBody = nil
	return t.base.RoundTrip(copy)
}

func geminiPageHTTPClient(base *http.Client) *http.Client {
	client := diagnosticHTTPClient(base)
	client.Transport = geminiPageTransport{base: client.Transport}
	return client
}
