package providerregistry

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/lehigh-university-libraries/htr/pkg/classification"
	"github.com/lehigh-university-libraries/htr/pkg/gemini"
	"github.com/lehigh-university-libraries/htr/pkg/openai"
	"github.com/lehigh-university-libraries/htr/pkg/providers"
	"github.com/lehigh-university-libraries/scribe/internal/uploadlimits"
)

// ClassificationModel is a server-owned capability, not a workspace endpoint.
const ClassificationModel = "gemini-3.5-flash-lite"

// NewClassificationClient uses the workspace Gemini credential and the same
// fixed vendor endpoint and request limits as transcription.
func (p Provider) NewClassificationClient() (providers.Client, error) {
	if p.ID != "gemini" {
		return nil, providers.NewError(providers.ErrorInvalidRequest, 0, false, nil)
	}
	endpoint, err := registeredProviderEndpoint(p, ClassificationModel, EndpointVendor)
	if err != nil {
		return nil, err
	}
	client, err := gemini.NewClient(gemini.Options{
		HTTPClient: diagnosticHTTPClient(p.vendorHTTPClient), Endpoint: endpoint.URL,
		APIKey: providerCredentialSource(p), Timeout: p.Limits.Timeout,
		MaxImageBytes: uploadlimits.MaxImageBytes, MaxResponseBytes: p.Limits.MaxResponseBytes,
		ThinkingLevel: "minimal", MaxOutputTokens: 1024, OmitTemperature: true,
		ResponseJSONSchema: json.RawMessage(classification.Schema),
	})
	return bindRegisteredModel(client, ClassificationModel, err)
}

const (
	providerAPIKeyField = "api_key"
	openAIAPIKeyField   = providerAPIKeyField
)

func newOpenAIClient(descriptor Provider, model string) (providers.Client, error) {
	endpoint, err := registeredProviderEndpoint(descriptor, model, EndpointVendor)
	if err != nil {
		return nil, err
	}
	client, err := openai.NewClient(openai.Options{
		HTTPClient:       diagnosticHTTPClient(descriptor.vendorHTTPClient),
		Endpoint:         endpoint.URL,
		APIKey:           providerCredentialSource(descriptor),
		Timeout:          descriptor.Limits.Timeout,
		MaxImageBytes:    uploadlimits.MaxImageBytes,
		MaxResponseBytes: descriptor.Limits.MaxResponseBytes,
	})
	return bindRegisteredModel(client, model, err)
}

func newGeminiClient(descriptor Provider, model string) (providers.Client, error) {
	limit := descriptor.outputTokenLimits[model]
	if limit == 0 {
		limit = 16384
	}
	endpoint, err := registeredProviderEndpoint(descriptor, model, EndpointVendor)
	if err != nil {
		return nil, err
	}
	client, err := gemini.NewClient(gemini.Options{
		HTTPClient:              geminiPageHTTPClient(descriptor.vendorHTTPClient),
		Endpoint:                endpoint.URL,
		APIKey:                  providerCredentialSource(descriptor),
		Timeout:                 descriptor.Limits.Timeout,
		MaxImageBytes:           uploadlimits.MaxImageBytes,
		MaxResponseBytes:        descriptor.Limits.MaxResponseBytes,
		MediaResolutionFallback: false,
		ThinkingLevel:           descriptor.thinkingLevels[model],
		MaxOutputTokens:         limit,
		OmitTemperature:         geminiModelUsesDefaultSampling(model),
	})
	return bindRegisteredModel(client, model, err)
}

type registeredModelClient struct {
	client providers.Client
	model  string
}

func bindRegisteredModel(client providers.Client, model string, err error) (providers.Client, error) {
	if err != nil {
		return nil, err
	}
	return registeredModelClient{client: client, model: model}, nil
}

func (c registeredModelClient) Name() string { return c.client.Name() }

func (c registeredModelClient) Extract(ctx context.Context, request providers.Request) (providers.Result, error) {
	if request.Model != c.model {
		return providers.Result{}, providers.NewError(providers.ErrorInvalidRequest, 0, false, nil)
	}
	return c.client.Extract(ctx, request)
}

func providerCredentialSource(descriptor Provider) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		credential := descriptor.Credential(ctx, providerAPIKeyField)
		if strings.TrimSpace(credential) == "" {
			return "", providers.NewError(providers.ErrorAuthentication, 0, false, nil)
		}
		return credential, nil
	}
}

func registeredProviderEndpoint(descriptor Provider, model string, mode EndpointMode) (EndpointPolicy, error) {
	endpoint := descriptor.EndpointForModel(model)
	if endpoint.Mode != mode || !endpoint.ServerOwned || strings.TrimSpace(endpoint.URL) == "" {
		return EndpointPolicy{}, providers.NewError(providers.ErrorInvalidRequest, 0, false, nil)
	}
	return endpoint, nil
}
