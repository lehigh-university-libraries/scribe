package providerregistry

import (
	"context"
	"sync"

	"github.com/lehigh-university-libraries/scribe/internal/config"
)

type workerNumberKey struct{}

func WithWorkerNumber(ctx context.Context, number int) context.Context {
	return context.WithValue(ctx, workerNumberKey{}, number)
}

func cloneHostedReplicas(routes map[string][]config.ModelEndpoint) map[string][]config.ModelEndpoint {
	if len(routes) == 0 {
		return nil
	}
	cloned := make(map[string][]config.ModelEndpoint, len(routes))
	for base, replicas := range routes {
		cloned[base] = append([]config.ModelEndpoint(nil), replicas...)
	}
	return cloned
}

// ForWorker keeps approved capabilities unchanged and selects the matching
// Cloud Run URL and identity-token audience from administrator configuration.
func (r Registry) ForWorker(ctx context.Context) Registry {
	number, _ := ctx.Value(workerNumberKey{}).(int)
	if number < 1 || len(r.hostedReplicas) == 0 {
		return r
	}
	route := func(endpoint EndpointPolicy) EndpointPolicy {
		replicas := r.hostedReplicas[endpoint.URL]
		if number <= len(replicas) {
			replica := replicas[number-1]
			return exactEndpoint(replica.URL, replica.Audience)
		}
		return endpoint
	}
	providers := make(map[string]Provider, len(r.providers))
	for id, provider := range r.providers {
		original := provider
		provider.Endpoint = route(original.Endpoint)
		provider.resolveEndpoint = func(model string) EndpointPolicy {
			return route(original.EndpointForModel(model))
		}
		providers[id] = provider
	}
	r.providers = providers
	segmentation := r.segmentationEndpoints
	segmentation.ModelEndpoints = snapshotModelEndpoints(segmentation.ModelEndpoints)
	endpoint := route(exactEndpoint(segmentation.URL, segmentation.Audience))
	segmentation.URL, segmentation.Audience = endpoint.URL, endpoint.Audience
	for model, configured := range segmentation.ModelEndpoints {
		endpoint := route(exactEndpoint(configured.URL, configured.Audience))
		configured.URL, configured.Audience = endpoint.URL, endpoint.Audience
		segmentation.ModelEndpoints[model] = configured
	}
	r.segmentationEndpoints = segmentation
	return r
}

// IsHostedRoute reports whether calls share a single inference slot per audience.
func (endpoint EndpointPolicy) IsHostedRoute() bool {
	return endpoint.Audience != "" && endpoint.Mode == EndpointExactOrigin
}

// AcquireHostedRoute serializes calls to the same authenticated Cloud Run
// origin in this process. Cloud Run also enforces the limit across processes.
func AcquireHostedRoute(ctx context.Context, endpoint EndpointPolicy) (func(), error) {
	if !endpoint.IsHostedRoute() {
		return func() {}, nil
	}
	slotValue, _ := hostedRouteSlots.LoadOrStore(endpoint.Audience, make(chan struct{}, 1))
	slot := slotValue.(chan struct{})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case slot <- struct{}{}:
		return func() { <-slot }, nil
	}
}

var hostedRouteSlots sync.Map
