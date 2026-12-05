package providerregistry

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/lehigh-university-libraries/htr/pkg/httpclient"
	"github.com/lehigh-university-libraries/htr/pkg/providers"
	"github.com/lehigh-university-libraries/scribe/internal/uploadlimits"
)

// mistralClient requests document annotations because ordinary OCR markdown
// cannot safely associate text with Scribe's existing line identities.
type mistralClient struct {
	descriptor Provider
	endpoint   string
	http       *http.Client
}

func newMistralClient(descriptor Provider, model string) (providers.Client, error) {
	endpoint, err := registeredProviderEndpoint(descriptor, model, EndpointVendor)
	if err != nil {
		return nil, err
	}
	client := &mistralClient{descriptor: descriptor, endpoint: endpoint.URL,
		http: httpclient.Secure(diagnosticHTTPClient(descriptor.vendorHTTPClient), descriptor.Limits.Timeout)}
	return bindRegisteredModel(client, model, nil)
}

func (*mistralClient) Name() string { return "mistral-ocr" }

func (c *mistralClient) Extract(ctx context.Context, r providers.Request) (providers.Result, error) {
	if err := providers.ValidateRequest(r, uploadlimits.MaxImageBytes); err != nil {
		return providers.Result{}, err
	}
	media, err := providers.CanonicalMediaType(r.Image.MediaType)
	if err != nil {
		return providers.Result{}, err
	}
	key, err := providerCredentialSource(c.descriptor)(ctx)
	if err != nil {
		return providers.Result{}, err
	}
	// A single text field supports both the selected-line plain-text task and
	// the page task's strictly validated JSON line assignments.
	payload := map[string]any{
		"model":                      r.Model,
		"document":                   map[string]any{"type": "image_url", "image_url": "data:" + media + ";base64," + base64.StdEncoding.EncodeToString(r.Image.Data)},
		"document_annotation_prompt": r.Prompt + " Put the complete requested output in the text field, without changing its format.",
		"document_annotation_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{
			"name": "transcription", "strict": true,
			"schema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}, "required": []string{"text"}, "additionalProperties": false},
		}},
	}
	body, err := json.Marshal(payload)
	if err != nil || len(body) > 28<<20 {
		return providers.Result{}, providers.NewError(providers.ErrorInvalidRequest, 0, false, nil)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return providers.Result{}, providers.NewError(providers.ErrorInvalidRequest, 0, false, nil)
	}
	req.Header.Set("Content-Type", "application/json")
	if err = httpclient.StaticBearer(key).Authorize(ctx, req); err != nil {
		return providers.Result{}, providers.ErrorForAuthentication(ctx, err)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return providers.Result{}, providers.ErrorForRequest(ctx, err)
	}
	defer res.Body.Close()
	raw, err := httpclient.ReadAll(res.Body, c.descriptor.Limits.MaxResponseBytes)
	if err != nil {
		if errors.Is(err, httpclient.ErrResponseTooLarge) {
			return providers.Result{}, providers.NewError(providers.ErrorResponseTooLarge, res.StatusCode, false, nil)
		}
		return providers.Result{}, providers.ErrorForRequest(ctx, err)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return providers.Result{}, providers.ErrorForStatus(res.StatusCode)
	}
	var decoded struct {
		Model      string  `json:"model"`
		Annotation *string `json:"document_annotation"`
		Usage      struct {
			Pages int `json:"pages_processed"`
		} `json:"usage_info"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.Annotation == nil || decoded.Usage.Pages < 0 {
		return providers.Result{}, providers.NewError(providers.ErrorInvalidResponse, res.StatusCode, false, nil)
	}
	var annotation struct {
		Text *string `json:"text"`
	}
	if err := json.Unmarshal([]byte(*decoded.Annotation), &annotation); err != nil || annotation.Text == nil {
		return providers.Result{}, providers.NewError(providers.ErrorInvalidResponse, res.StatusCode, false, nil)
	}
	if strings.TrimSpace(decoded.Model) == "" {
		decoded.Model = r.Model
	}
	return providers.Result{Text: *annotation.Text, EffectiveModel: decoded.Model, Usage: providers.UsageInfo{Pages: decoded.Usage.Pages}}, nil
}
