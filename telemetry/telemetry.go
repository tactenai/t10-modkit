// Package telemetry exports a service's request traces over OTLP/HTTP and puts
// their IDs on its log lines. Spans carry routes, statuses and identifiers only,
// never a query string or a body, because those hold people's words. With no
// endpoint it exports nothing, but every request still gets a trace ID, and each
// line logged with a request's context carries it.
package telemetry

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sync/atomic"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// SessionHeader names the chat session a request belongs to. The tool gateway
// and Workbench send it; its value goes on the span as t10.session.id.
const SessionHeader = "X-Session-ID"

// SessionAttribute is the span attribute that finds every span of one chat.
const SessionAttribute = "t10.session.id"

var service atomic.Value // string

func init() { service.Store("t10") }

// Service is the name Setup was given, for a service that starts its own spans.
func Service() string { return service.Load().(string) }

// Tracer is the service's tracer.
func Tracer() trace.Tracer { return otel.Tracer(Service()) }

// Setup names the service, installs the log handler that puts trace and tenant
// IDs on lines, starts the exporter and returns a shutdown that flushes it.
// Without an endpoint, or with a bad one, it installs a tracer provider that
// exports nothing, so requests still get trace IDs for their log lines. Options
// reach the tracer provider, such as an ID generator.
func Setup(ctx context.Context, name, endpoint string, options ...sdktrace.TracerProviderOption) (func(context.Context) error, error) {
	service.Store(name)
	// Without this, otelhttp drops an incoming traceparent.
	otel.SetTextMapPropagator(propagation.TraceContext{})
	InstallLogHandler()
	res, err := resource.New(ctx, resource.WithAttributes(attribute.String("service.name", name)))
	if err != nil {
		return nil, fmt.Errorf("build otel resource: %w", err)
	}
	local := func() (func(context.Context) error, error) {
		// IDs only: no exporter, so it keeps and sends nothing.
		provider := sdktrace.NewTracerProvider(append([]sdktrace.TracerProviderOption{sdktrace.WithResource(res)}, options...)...)
		otel.SetTracerProvider(provider)
		return provider.Shutdown, nil
	}
	if endpoint == "" {
		return local()
	}
	target, err := url.Parse(endpoint)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		// Tracing never stops a service, but this has to be visible.
		slog.Error("traces are off: OTEL_EXPORTER_OTLP_ENDPOINT must be a URL such as http://collector:4318")
		return local()
	}
	exporter, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(target.JoinPath("v1/traces").String()))
	if err != nil {
		return nil, fmt.Errorf("start otlp exporter at %q: %w", endpoint, err)
	}
	options = append([]sdktrace.TracerProviderOption{sdktrace.WithBatcher(exporter), sdktrace.WithResource(res)}, options...)
	provider := sdktrace.NewTracerProvider(options...)
	otel.SetTracerProvider(provider)
	return provider.Shutdown, nil
}

// Wrap traces one route, named by its pattern so that IDs stay out of the name,
// and marks the span with the request's chat session.
func Wrap(pattern string, next http.Handler, options ...otelhttp.Option) http.Handler {
	return otelhttp.NewHandler(WithSession(next), pattern, options...)
}

// WrapAll traces every request through one handler, such as a whole mux, and
// renames each span after the route that matched, once it has.
func WrapAll(next http.Handler) http.Handler {
	return otelhttp.NewHandler(WithSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if r.Pattern != "" {
			trace.SpanFromContext(r.Context()).SetName(r.Pattern)
		}
	})), "request")
}

// Inject puts the trace on ctx into an outgoing request's headers as a W3C
// traceparent, so the service it calls continues it. Outside a span it adds nothing.
func Inject(ctx context.Context, h http.Header) {
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(h))
}

// Continue starts a span under a traceparent that came inside a message, as MCP
// sends it, instead of in a header. When the request's own span is already in
// that trace, as behind the tool gateway, it stays the parent. The name must hold
// no record text.
func Continue(ctx context.Context, traceparent, name string) (context.Context, func()) {
	sent := trace.SpanContextFromContext(otel.GetTextMapPropagator().Extract(context.Background(), propagation.MapCarrier{"traceparent": traceparent}))
	if current := trace.SpanContextFromContext(ctx); sent.IsValid() && sent.TraceID() != current.TraceID() {
		ctx = trace.ContextWithRemoteSpanContext(ctx, sent)
	}
	ctx, span := Tracer().Start(ctx, name)
	return ctx, func() { span.End() }
}

// spanValue is what may go on a span from a request: an identifier, never free text.
var spanValue = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// SpanValue reports whether s may go on a span: an identifier, never free text.
func SpanValue(s string) bool { return spanValue.MatchString(s) }

// WithSession marks the request's span with the chat session it names, so the
// work shows up when someone looks at that session.
func WithSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if session := r.Header.Get(SessionHeader); SpanValue(session) {
			trace.SpanFromContext(r.Context()).SetAttributes(attribute.String(SessionAttribute, session))
		}
		next.ServeHTTP(w, r)
	})
}

type tenantKey struct{}

// WithTenant marks ctx with the tenant a request acts in, once its auth knows
// it, so every line logged with ctx carries tenant_id. Only an identifier is
// kept.
func WithTenant(ctx context.Context, tenant string) context.Context {
	if !SpanValue(tenant) {
		return ctx
	}
	return context.WithValue(ctx, tenantKey{}, tenant)
}

// Tenant is the tenant WithTenant put on ctx, or "".
func Tenant(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	tenant, _ := ctx.Value(tenantKey{}).(string)
	return tenant
}

// LogHandler wraps next so that each record logged with a context carries
// trace_id, from the context's span, and tenant_id, from WithTenant. Lines
// logged without a context (slog.Info rather than slog.InfoContext) carry
// neither.
func LogHandler(next slog.Handler) slog.Handler {
	if h, ok := next.(logHandler); ok {
		return h
	}
	return logHandler{next}
}

type logHandler struct{ next slog.Handler }

func (h logHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h logHandler) Handle(ctx context.Context, r slog.Record) error {
	if ctx != nil {
		// A line that carries an ID itself keeps its own, so no key appears twice.
		has := map[string]bool{}
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "trace_id" || a.Key == "tenant_id" {
				has[a.Key] = true
			}
			return true
		})
		var ids []slog.Attr
		if span := trace.SpanContextFromContext(ctx); span.HasTraceID() && !has["trace_id"] {
			ids = append(ids, slog.String("trace_id", span.TraceID().String()))
		}
		if tenant := Tenant(ctx); tenant != "" && !has["tenant_id"] {
			ids = append(ids, slog.String("tenant_id", tenant))
		}
		if len(ids) > 0 {
			r = r.Clone()
			r.AddAttrs(ids...)
		}
	}
	return h.next.Handle(ctx, r)
}

func (h logHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return logHandler{h.next.WithAttrs(attrs)}
}

func (h logHandler) WithGroup(name string) slog.Handler {
	return logHandler{h.next.WithGroup(name)}
}

// InstallLogHandler makes the default logger put trace and tenant IDs on its
// lines. A handler the service set itself is kept and wrapped; slog's built-in
// one becomes a text handler on stderr, since wrapping it would loop through
// the log package.
func InstallLogHandler() {
	current := slog.Default().Handler()
	if _, ok := current.(logHandler); ok {
		return
	}
	if fmt.Sprintf("%T", current) == "*slog.defaultHandler" {
		current = slog.NewTextHandler(os.Stderr, nil)
	}
	slog.SetDefault(slog.New(LogHandler(current)))
}
