package providerregistry

import (
	"context"
	"errors"
	"net"
	"net/url"
	"regexp"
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
	bound, err := bindRegisteredModel(client, model, err)
	if err != nil {
		return nil, err
	}
	return blankCropClient{bound}, nil
}

// blankCropClient reports a successful reply with empty content as empty text.
// The OpenAI-compatible adapter calls that an invalid response, but for an OCR
// model reading one line crop it means the crop is blank; the caller then
// isolates it as an unreadable line instead of failing the whole job. A reply
// that did not decode has no effective model and stays an error.
type blankCropClient struct{ providers.Client }

func (c blankCropClient) Extract(ctx context.Context, request providers.Request) (providers.Result, error) {
	result, err := c.Client.Extract(ctx, request)
	var providerErr *providers.Error
	if errors.As(err, &providerErr) && providerErr.Kind == providers.ErrorInvalidResponse && result.EffectiveModel != "" && strings.TrimSpace(result.Text) == "" {
		return result, nil
	}
	return result, err
}

// LightOn's transcription mode accepts an image without a text prompt.
type lightonClient struct{ providers.Client }

// LightOn may describe illustrations in figure elements rather than read text.
// An unfinished opening element consumes the rest of that crop.
var lightonFigure = regexp.MustCompile(`(?is)<figure(?:\s[^>]*)?>.*?(?:</figure\s*>|$)|</figure\s*>`)

func (lightonClient) Name() string { return "lighton" }
func (c lightonClient) Extract(ctx context.Context, request providers.Request) (providers.Result, error) {
	request.Prompt = ""
	request.ImageOnly = true
	request.Temperature = 0
	result, err := c.Client.Extract(ctx, request)
	if err == nil {
		result.Text = lightonFigure.ReplaceAllString(result.Text, " ")
		if strings.TrimSpace(result.Text) == "" {
			result.Text = ""
		}
	}
	return result, err
}
func newLightonClient(descriptor Provider, model string) (providers.Client, error) {
	endpoint, err := registeredProviderEndpoint(descriptor, model, EndpointExactOrigin)
	if err != nil {
		return nil, err
	}
	if endpoint.Audience != "" {
		client, err := newChandraClient(descriptor, model)
		if err != nil {
			return nil, err
		}
		return lightonClient{client}, nil
	}
	u, err := url.Parse(endpoint.URL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || endpoint.Audience != "" {
		return nil, providers.NewError(providers.ErrorInvalidRequest, 0, false, nil)
	}
	ip := net.ParseIP(u.Hostname())
	loopback := strings.EqualFold(u.Hostname(), "localhost") || (ip != nil && ip.IsLoopback())
	if !strings.EqualFold(u.Scheme, "https") && (!strings.EqualFold(u.Scheme, "http") || !loopback) {
		return nil, providers.NewError(providers.ErrorInvalidRequest, 0, false, nil)
	}
	client, err := openai.NewClient(openai.Options{Endpoint: strings.TrimRight(endpoint.URL, "/") + "/v1/chat/completions", APIKey: func(context.Context) (string, error) { return "local-lighton", nil }, HTTPClient: diagnosticHTTPClient(nil), Timeout: descriptor.Limits.Timeout, MaxOutputTokens: 8192, MaxImageBytes: uploadlimits.MaxImageBytes, MaxResponseBytes: descriptor.Limits.MaxResponseBytes})
	bound, err := bindRegisteredModel(client, model, err)
	if err != nil {
		return nil, err
	}
	return lightonClient{blankCropClient{bound}}, nil
}
