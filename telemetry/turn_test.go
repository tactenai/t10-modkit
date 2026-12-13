package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestTurnIDBecomesTraceID(t *testing.T) {
	if _, err := SetupConfig(context.Background(), Config{Name: "t10-test", TurnIDs: true}); err != nil {
		t.Fatal(err)
	}
	rec := tracetest.NewSpanRecorder()
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec), sdktrace.WithIDGenerator(TurnIDs{})))
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	var seen trace.TraceID
	h := TurnRoot(Wrap("POST /turn", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = trace.SpanContextFromContext(r.Context()).TraceID()
	})))
	const turn = "4bf92f3577b34da6a3ce929d0e0e4736"
	req := httptest.NewRequest(http.MethodPost, "/turn", nil)
	req.Header.Set(TurnHeader, turn)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if seen.String() != turn {
		t.Fatalf("trace ID %s, want the turn ID %s", seen, turn)
	}
	if spans := rec.Ended(); len(spans) != 1 || spans[0].SpanContext().TraceID().String() != turn {
		t.Fatalf("recorded %v", spans)
	}

	// A turn ID that can't be a trace ID, or a GET, gets a fresh trace.
	for _, c := range []struct{ method, turn string }{{http.MethodPost, "not-hex"}, {http.MethodGet, turn}} {
		req := httptest.NewRequest(c.method, "/turn", nil)
		req.Header.Set(TurnHeader, c.turn)
		h.ServeHTTP(httptest.NewRecorder(), req)
		if seen.String() == turn || !seen.IsValid() {
			t.Fatalf("%s %s: trace %s", c.method, c.turn, seen)
		}
	}
}
