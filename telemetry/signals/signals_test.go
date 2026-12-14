package signals

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/tactenai/t10-modkit/telemetry"
)

func TestExportersOffWithoutEndpoint(t *testing.T) {
	prevMeter := otel.GetMeterProvider()
	shutdown, err := Setup(context.Background(), telemetry.Config{Name: "t10-test"}, Options{Metrics: true, Logs: true})
	if err != nil {
		t.Fatal(err)
	}
	defer shutdown(context.Background())
	if otel.GetMeterProvider() != prevMeter {
		t.Fatalf("meter provider changed with no endpoint: %T", otel.GetMeterProvider())
	}
	_, span := telemetry.Tracer().Start(context.Background(), "x")
	defer span.End()
	if !span.SpanContext().IsValid() {
		t.Fatal("no trace ID without an endpoint")
	}
}

func TestExportersOnWithEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	prevMeter, prevTrace := otel.GetMeterProvider(), otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetMeterProvider(prevMeter); otel.SetTracerProvider(prevTrace) })
	shutdown, err := Setup(context.Background(), telemetry.Config{Name: "t10-test", Endpoint: srv.URL}, Options{Metrics: true, Logs: true})
	if err != nil {
		t.Fatal(err)
	}
	defer shutdown(context.Background())
	if _, real := otel.GetMeterProvider().(*sdkmetric.MeterProvider); !real {
		t.Fatalf("meter provider %T", otel.GetMeterProvider())
	}
}
