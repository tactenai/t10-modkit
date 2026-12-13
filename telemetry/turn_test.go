package telemetry

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestLogHandlerKeepsALinesOwnTraceID(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(LogHandler(slog.NewJSONHandler(&buf, nil)))
	_, span := sdktrace.NewTracerProvider().Tracer("t").Start(context.Background(), "x")
	defer span.End()
	ctx := trace.ContextWithSpan(context.Background(), span)
	logger.InfoContext(ctx, "own", "trace_id", "mine")
	if n := strings.Count(buf.String(), `"trace_id"`); n != 1 || !strings.Contains(buf.String(), `"trace_id":"mine"`) {
		t.Fatalf("line: %s", buf.String())
	}
	buf.Reset()
	logger.InfoContext(ctx, "plain")
	if !strings.Contains(buf.String(), span.SpanContext().TraceID().String()) {
		t.Fatalf("no trace ID added: %s", buf.String())
	}
}
