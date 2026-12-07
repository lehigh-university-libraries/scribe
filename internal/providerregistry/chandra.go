package providerregistry

import (
	"context"
	"net"
	"net/url"
	"strings"

	"github.com/lehigh-university-libraries/htr/pkg/openai"
	"github.com/lehigh-university-libraries/htr/pkg/providers"
	"github.com/lehigh-university-libraries/scribe/internal/gcpidentity"
	"github.com/lehigh-university-libraries/scribe/internal/uploadlimits"
)

// Chandra uses the VM's audience-bound Google identity, never a workspace API
// key. Only explicit loopback development can run without that identity.
func newChandraClient(descriptor Provider, model string) (providers.Client, error) {
	endpoint, err := registeredProviderEndpoint(descriptor, model, EndpointExactOrigin)
	if err != nil {
		return nil, err
	}
	audience, err := validateOllamaAudience(endpoint.URL, endpoint.Audience)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(endpoint.URL)
	if err != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, providers.NewError(providers.ErrorInvalidRequest, 0, false, nil)
	}
	key := func(context.Context) (string, error) { return "local-chandra", nil }
	if audience != "" {
		source, err := gcpidentity.Default()
		if err != nil {
			return nil, providers.NewError(providers.ErrorAuthentication, 0, false, nil)
		}
		key = func(ctx context.Context) (string, error) { return source.Token(ctx, audience) }
	} else {
		ip := net.ParseIP(u.Hostname())
		if !strings.EqualFold(u.Hostname(), "localhost") && (ip == nil || !ip.IsLoopback()) {
			return nil, providers.NewError(providers.ErrorInvalidRequest, 0, false, nil)
		}
	}
	client, err := openai.NewClient(openai.Options{Endpoint: strings.TrimRight(endpoint.URL, "/") + "/v1/chat/completions", APIKey: key, HTTPClient: diagnosticHTTPClient(nil), Timeout: descriptor.Limits.Timeout, MaxOutputTokens: 8192, MaxImageBytes: uploadlimits.MaxImageBytes, MaxResponseBytes: descriptor.Limits.MaxResponseBytes})
	return bindRegisteredModel(client, model, err)
}

// LightOn's grounding mode returns page blocks with coordinates.
type lightonClient struct{ providers.Client }

func (lightonClient) Name() string { return "lighton" }
func (c lightonClient) Extract(ctx context.Context, request providers.Request) (providers.Result, error) {
	request.Prompt = "grounding"
	return c.Client.Extract(ctx, request)
}
func newLightonClient(descriptor Provider, model string) (providers.Client, error) {
	client, err := newChandraClient(descriptor, model)
	if err != nil {
		return nil, err
	}
	return lightonClient{client}, nil
}
