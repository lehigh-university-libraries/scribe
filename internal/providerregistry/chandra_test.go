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

func TestLightonUsesGroundingAndRegisteredEndpoint(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var payload struct {
			Model    string `json:"model"`
			Messages []struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, message := range payload.Messages {
			for _, part := range message.Content {
				if part.Type == "text" && part.Text == "grounding" {
					found = true
				}
			}
		}
		if payload.Model != "lightonocr3-4b-bf16" || !found {
			t.Errorf("payload=%+v", payload)
		}
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"![text](0,0,1000,1000)\none"}}]}`))
	}))
	defer server.Close()
	cfg := config.Config{}
	cfg.LLM.Lighton.URL = server.URL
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
	result, err := client.Extract(context.Background(), providers.Request{Model: "lightonocr3-4b-bf16", Prompt: "ignored", Image: providers.Image{Data: []byte("image"), MediaType: "image/png"}})
	if err != nil || calls != 1 || result.Text == "" {
		t.Fatalf("result=%+v calls=%d err=%v", result, calls, err)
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
