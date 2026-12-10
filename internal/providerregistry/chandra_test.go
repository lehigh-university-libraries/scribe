package providerregistry

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lehigh-university-libraries/htr/pkg/providers"
	"github.com/lehigh-university-libraries/scribe/internal/config"
)

func TestChandraUsesRegisteredPageModelWithoutWorkspaceSecrets(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer local-chandra" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		var payload struct {
			Model     string `json:"model"`
			MaxTokens int    `json:"max_completion_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.Model != "chandra2-bf16" || payload.MaxTokens != 8192 {
			t.Errorf("payload=%+v", payload)
		}
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"transcription"}}]}`))
	}))
	defer server.Close()
	cfg := config.Config{}
	if _, ok := New(cfg).Provider("chandra"); ok {
		t.Fatal("unconfigured Chandra is executable")
	}
	cfg.LLM.Chandra.URL = server.URL
	descriptor, ok := New(cfg).Provider("chandra")
	if !ok || descriptor.Credentials.Required() {
		t.Fatal("missing Chandra or workspace key required")
	}
	if descriptor.Limits.Timeout != 10*time.Minute {
		t.Fatalf("Chandra timeout = %v, want Cloud Run cold-start budget", descriptor.Limits.Timeout)
	}
	client, err := descriptor.NewClient("chandra2-bf16")
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Extract(context.Background(), providers.Request{Model: "chandra2-bf16", Prompt: "Return line assignments.", Image: providers.Image{Data: []byte("image"), MediaType: "image/png"}})
	if err != nil || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
	if _, err = descriptor.NewClient("unregistered-model"); err == nil {
		t.Fatal("unknown model accepted")
	}
	cfg.LLM.Chandra.URL = "https://remote.example.org"
	descriptor, _ = New(cfg).Provider("chandra")
	if _, err = descriptor.NewClient("chandra2-bf16"); err == nil {
		t.Fatal("remote endpoint accepted without an audience")
	}
}

func TestLightonUsesImageOnlyAndRegisteredEndpoint(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/lighton/v1/chat/completions" {
			t.Errorf("unexpected request path %q", r.URL.Path)
		}
		var payload struct {
			Model       string  `json:"model"`
			Temperature float64 `json:"temperature"`
			Messages    []struct {
				Role    string `json:"role"`
				Content []struct {
					Type     string `json:"type"`
					ImageURL struct {
						URL string `json:"url"`
					} `json:"image_url"`
				} `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.Model != "lightonocr3-4b-bf16" || payload.Temperature != 0 || len(payload.Messages) != 1 || payload.Messages[0].Role != "user" || len(payload.Messages[0].Content) != 1 || payload.Messages[0].Content[0].Type != "image_url" || payload.Messages[0].Content[0].ImageURL.URL != "data:image/png;base64,aW1hZ2U=" {
			t.Errorf("payload=%+v", payload)
		}
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"one"}}]}`))
	}))
	defer server.Close()
	cfg := config.Config{}
	cfg.LLM.Lighton.URL = server.URL + "/lighton"
	descriptor, ok := New(cfg).Provider("lighton")
	if !ok {
		t.Fatal("missing lighton")
	}
	if descriptor.Limits.Timeout != 10*time.Minute {
		t.Fatalf("LightOn timeout = %v, want Cloud Run cold-start budget", descriptor.Limits.Timeout)
	}
	client, err := descriptor.NewClient("lightonocr3-4b-bf16")
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Extract(context.Background(), providers.Request{Model: "lightonocr3-4b-bf16", Prompt: "ignored", Temperature: 0.8, Image: providers.Image{Data: []byte("image"), MediaType: "image/png"}})
	if err != nil || calls != 1 || result.Text == "" {
		t.Fatalf("result=%+v calls=%d err=%v", result, calls, err)
	}
}

func TestLightonRemovesFigureDescriptions(t *testing.T) {
	var reply string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": reply}}}})
	}))
	defer server.Close()
	cfg := config.Config{}
	cfg.LLM.Lighton.URL = server.URL
	descriptor, _ := New(cfg).Provider("lighton")
	client, err := descriptor.NewClient("lightonocr3-4b-bf16")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ input, want string }{
		{"Before<figure>### Figure\nDescription</figure>after", "Before after"},
		{"<FIGURE class=\"image\">first</FIGURE>Text<figure>second</figure>", " Text "},
		{"Visible text <figure>unfinished description", "Visible text  "},
		{"The figure shows the text.", "The figure shows the text."},
		{"<figure>only a description</figure>", ""},
	} {
		reply = tc.input
		got, err := client.Extract(context.Background(), providers.Request{Model: "lightonocr3-4b-bf16", Image: providers.Image{Data: []byte("image"), MediaType: "image/png"}})
		if err != nil || got.Text != tc.want {
			t.Errorf("input %q: text = %q, error = %v; want %q", tc.input, got.Text, err, tc.want)
		}
	}
}

func TestHostedOCRTreatsEmptyReplyAsBlankCrop(t *testing.T) {
	reply := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(reply))
	}))
	defer server.Close()
	cfg := config.Config{}
	cfg.LLM.Chandra.URL = server.URL
	descriptor, _ := New(cfg).Provider("chandra")
	client, err := descriptor.NewClient("chandra2-bf16")
	if err != nil {
		t.Fatal(err)
	}
	request := providers.Request{Model: "chandra2-bf16", Prompt: "Transcribe.", Image: providers.Image{Data: []byte("image"), MediaType: "image/png"}}
	reply = `{"model":"chandra2-bf16","choices":[{"finish_reason":"stop","message":{"content":""}}]}`
	if result, err := client.Extract(context.Background(), request); err != nil || result.Text != "" {
		t.Fatalf("empty reply: result=%+v err=%v", result, err)
	}
	reply = `not json`
	if _, err := client.Extract(context.Background(), request); err == nil {
		t.Fatal("malformed reply accepted")
	}
}

func TestLightonEndpointPolicy(t *testing.T) {
	for _, tc := range []struct {
		url      string
		audience string
		valid    bool
	}{
		{url: "https://isle-microservices.cc.lehigh.edu/lighton", valid: true},
		{url: "http://127.0.0.1:8080/lighton", valid: true},
		{url: "http://remote.example/lighton"},
		{url: "https://remote.example/lighton?token=secret"},
		{url: "https://remote.example/lighton", audience: "https://remote.example"},
	} {
		t.Run(tc.url+tc.audience, func(t *testing.T) {
			cfg := config.Config{}
			cfg.LLM.Lighton.URL, cfg.LLM.Lighton.Audience = tc.url, tc.audience
			descriptor, ok := New(cfg).Provider("lighton")
			if !ok {
				t.Fatal("missing LightOn provider")
			}
			_, err := descriptor.NewClient("lightonocr3-4b-bf16")
			if (err == nil) != tc.valid {
				t.Fatalf("NewClient() error = %v, want valid %v", err, tc.valid)
			}
		})
	}
}
