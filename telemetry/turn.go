package telemetry

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// TurnHeader names the turn a request belongs to. A turn's trace ID is its
// turn ID, so every service a turn reaches files its spans under one trace.
const TurnHeader = "X-Turn-ID"

// Config is Setup's settings, for a service that needs more than a name and
// an endpoint. telemetry/signals takes the same Config to add metrics and logs.
type Config struct {
	// Name is the service's name on its spans.
	Name string
	// Endpoint is the OTLP/HTTP base URL, such as http://collector:4318.
	// Empty exports nothing.
	Endpoint string
	// TurnIDs gives a root span the trace ID WithRootTrace put on its context,
	// so a turn's first span starts the turn's trace.
	TurnIDs bool
	// HostResource adds host and SDK attributes to the resource.
	HostResource bool
}

// SetupConfig is Setup with a Config.
func SetupConfig(ctx context.Context, cfg Config, options ...sdktrace.TracerProviderOption) (func(context.Context) error, error) {
	if cfg.TurnIDs {
		options = append(options, sdktrace.WithIDGenerator(TurnIDs{}))
	}
	if cfg.HostResource {
		res, err := Resource(ctx, cfg)
		if err != nil {
			return nil, err
		}
		options = append(options, sdktrace.WithResource(res))
	}
	return Setup(ctx, cfg.Name, cfg.Endpoint, options...)
}

// Resource is the OpenTelemetry resource Config describes.
func Resource(ctx context.Context, cfg Config) (*resource.Resource, error) {
	options := []resource.Option{resource.WithAttributes(attribute.String("service.name", cfg.Name))}
	if cfg.HostResource {
		options = append(options, resource.WithTelemetrySDK(), resource.WithHost())
	}
	res, err := resource.New(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("build otel resource: %w", err)
	}
	return res, nil
}

// EndpointURL is the endpoint when it's usable: an http or https URL with a
// host. Empty is false without a word; a bad one is logged, since telemetry
// never stops a service but this has to be visible.
func EndpointURL(endpoint string) (*url.URL, bool) {
	if endpoint == "" {
		return nil, false
	}
	target, err := url.Parse(endpoint)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		slog.Error("telemetry is off: OTEL_EXPORTER_OTLP_ENDPOINT must be a URL such as http://collector:4318")
		return nil, false
	}
	return target, true
}

// rootKey is the context key for the trace a new root span must start.
type rootKey struct{}

// WithRootTrace makes a root span started under ctx use this trace ID, when
// the tracer provider was set up with TurnIDs.
func WithRootTrace(ctx context.Context, id trace.TraceID) context.Context {
	return context.WithValue(ctx, rootKey{}, id)
}

// RootTrace is the trace ID WithRootTrace put on ctx.
func RootTrace(ctx context.Context) (trace.TraceID, bool) {
	id, ok := ctx.Value(rootKey{}).(trace.TraceID)
	return id, ok
}

// HasRootTrace reports whether a request's first span starts the trace
// WithRootTrace named, for otelhttp.WithPublicEndpointFn: such a request
// doesn't continue a parent the client sent.
func HasRootTrace(r *http.Request) bool {
	_, ok := RootTrace(r.Context())
	return ok
}

// TurnIDs gives a root span the trace ID from WithRootTrace, when there is one,
// and a random one otherwise.
type TurnIDs struct{}

func (TurnIDs) NewIDs(ctx context.Context) (trace.TraceID, trace.SpanID) {
	id, ok := RootTrace(ctx)
	if !ok {
		_, _ = rand.Read(id[:])
	}
	return id, TurnIDs{}.NewSpanID(ctx, id)
}

func (TurnIDs) NewSpanID(context.Context, trace.TraceID) trace.SpanID {
	var id trace.SpanID
	_, _ = rand.Read(id[:])
	return id
}

// TurnRoot marks a POST that names a turn so its first span starts the turn's
// trace. Put it outside the handler that starts the span (Wrap, WrapAll). A
// turn ID that can't be a trace ID is ignored.
func TurnRoot(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if id, err := trace.TraceIDFromHex(r.Header.Get(TurnHeader)); err == nil {
				r = r.WithContext(WithRootTrace(r.Context(), id))
			}
		}
		next.ServeHTTP(w, r)
	})
}
