package providerregistry

import (
	"context"
	"errors"
	"testing"

	"github.com/lehigh-university-libraries/scribe/internal/config"
)

func TestHostedReplicaRouting(t *testing.T) {
	replicas := []string{"https://ocr-1.example", "https://ocr-2.example", "https://ocr-3.example"}
	var cfg config.Config
	cfg.LLM.Ollama.URL, cfg.LLM.Ollama.Audience = replicas[0], replicas[0]
	cfg.Segmentation.URL, cfg.Segmentation.Audience = replicas[0], replicas[0]
	cfg.HostedReplicas = map[string][]string{replicas[0]: replicas}
	registry := New(cfg)
	for i, want := range replicas {
		r := registry.ForWorker(WithWorkerNumber(context.Background(), i+1))
		provider, _ := r.Provider("ollama")
		segmentor, _, _, err := r.ResolveSegmentor("kraken")
		if err != nil {
			t.Fatal(err)
		}
		for _, endpoint := range []EndpointPolicy{provider.EndpointForModel(provider.DefaultModel()), segmentor.Endpoint} {
			if endpoint.URL != want || endpoint.Audience != want {
				t.Fatalf("worker %d has endpoint %+v, want %s", i+1, endpoint, want)
			}
		}
	}
}

func TestHostedRouteSerializesOnlyMatchingEndpoints(t *testing.T) {
	ctx := context.Background()
	first := exactEndpoint("https://ocr-1.example", "https://ocr-1.example")
	second := exactEndpoint("https://ocr-2.example", "https://ocr-2.example")
	release, err := AcquireHostedRoute(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	other, err := AcquireHostedRoute(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	defer other()
	pending, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := AcquireHostedRoute(pending, first); !errors.Is(err, context.Canceled) {
		t.Fatalf("same-route wait = %v, want canceled", err)
	}
}
