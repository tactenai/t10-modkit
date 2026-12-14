package events

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tactenai/t10-modkit/pgdb"
	"github.com/tactenai/t10-modkit/svcauth"
)

func TestEncodeKeepsEnvelope(t *testing.T) {
	at := time.Date(2026, 12, 12, 1, 2, 3, 0, time.UTC)
	raw, err := Encode("t10-collab", "ten_a", "ev1", "work.offered", "collab:work_item:w1", at, json.RawMessage(`{"for":"acc_1","hops":2}`))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal(raw, &got)
	want := map[string]any{"id": "ev1", "source": "t10-collab", "tenant": "ten_a", "kind": "work.offered",
		"ref": "collab:work_item:w1", "at": "2026-12-12T01:02:03Z", "for": "acc_1", "hops": float64(2)}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("extra fields: %v", got)
	}
}

func TestMigrationRefusesBadSchema(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("want a panic")
		}
	}()
	Migration("bad;schema")
}

// Database tests.

func testPool(t *testing.T, schema string) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL not set")
		}
		t.Skip("set TEST_DATABASE_URL")
	}
	ctx := context.Background()
	pool, err := pgdb.Open(ctx, url, 4)
	if err != nil {
		t.Fatal(err)
	}
	drop := func() { _, _ = pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE") }
	drop()
	t.Cleanup(func() { drop(); pool.Close() })
	name, sql := Migration(schema)
	if err := pgdb.Migrate(ctx, pool, pgdb.Migrations{Schema: schema, Lock: 7410_9100, Fragments: map[string]string{name: sql}}); err != nil {
		t.Fatal(err)
	}
	return pool
}

func write(t *testing.T, pool *pgxpool.Pool, o Outbox, events ...Event) {
	t.Helper()
	err := pgx.BeginFunc(context.Background(), pool, func(tx pgx.Tx) error {
		for _, e := range events {
			if err := o.Write(context.Background(), tx, e); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// automations records posted event IDs in order, and fails while down is set.
type automations struct {
	mu     sync.Mutex
	got    []string
	bodies []map[string]any
	down   atomic.Bool
}

func (a *automations) start(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path != "/v1/events" || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		var body struct {
			Events []map[string]any `json:"events"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		a.mu.Lock()
		for _, e := range body.Events {
			a.got = append(a.got, e["id"].(string))
			a.bodies = append(a.bodies, e)
		}
		a.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (a *automations) ids() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.got...)
}

func unsent(t *testing.T, pool *pgxpool.Pool, table string) int {
	var n int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM "+table+" WHERE sent_at IS NULL").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDeliveredAfterOutage(t *testing.T) {
	pool := testPool(t, "events_outage")
	o := Outbox{Schema: "events_outage"}
	a := &automations{}
	srv := a.start(t)
	p := &Poster{Pool: pool, Outbox: o, Source: "t10-test", URL: srv.URL, Tokens: svcauth.Static("tok"), LogFields: []string{"for"}}
	ctx := context.Background()
	var logs strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)

	a.down.Store(true)
	write(t, pool, o, Event{ID: "e1", Tenant: "ten_a", Kind: "test.made", Ref: "test:thing:1", Body: map[string]any{"for": "acc_1"}})
	if err := p.Once(ctx); err != nil {
		t.Fatal(err)
	}
	// Ten minutes of outage: the row is retried, never dropped.
	if _, err := pool.Exec(ctx, "UPDATE events_outage.event_outbox SET created_at = now() - interval '10 minutes', next_at = now()"); err != nil {
		t.Fatal(err)
	}
	if err := p.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if unsent(t, pool, "events_outage.event_outbox") != 1 || len(a.ids()) != 0 {
		t.Fatal("event lost or delivered while automations was down")
	}
	a.down.Store(false)
	if _, err := pool.Exec(ctx, "UPDATE events_outage.event_outbox SET next_at = now()"); err != nil {
		t.Fatal(err)
	}
	if err := p.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if ids := a.ids(); len(ids) != 1 || ids[0] != "e1" {
		t.Fatalf("delivered %v", ids)
	}
	if b := a.bodies[0]; b["source"] != "t10-test" || b["for"] != "acc_1" || b["ref"] != "test:thing:1" {
		t.Fatalf("posted %v", b)
	}
	if !strings.Contains(logs.String(), "msg=\"event posted\" event=e1 kind=test.made ref=test:thing:1 for=acc_1") {
		t.Fatalf("log line: %s", logs.String())
	}
	if err := p.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if len(a.ids()) != 1 {
		t.Fatal("an acknowledged event was posted again")
	}
}

func TestDroppedAfterADay(t *testing.T) {
	pool := testPool(t, "events_drop")
	o := Outbox{Schema: "events_drop"}
	a := &automations{}
	a.down.Store(true)
	srv := a.start(t)
	p := &Poster{Pool: pool, Outbox: o, Source: "t10-test", URL: srv.URL, Tokens: svcauth.Static("tok")}
	write(t, pool, o, Event{ID: "old", Tenant: "ten_a", Kind: "test.made"})
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "UPDATE events_drop.event_outbox SET created_at = now() - interval '25 hours'"); err != nil {
		t.Fatal(err)
	}
	if err := p.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if unsent(t, pool, "events_drop.event_outbox") != 0 {
		t.Fatal("a day-old event wasn't dropped")
	}
}

func TestOrderPerRecord(t *testing.T) {
	pool := testPool(t, "events_order")
	o := Outbox{Schema: "events_order"}
	a := &automations{}
	srv := a.start(t)
	p := &Poster{Pool: pool, Outbox: o, Source: "t10-test", URL: srv.URL, Tokens: svcauth.Static("tok")}
	ctx := context.Background()
	write(t, pool, o, Event{ID: "a1", Tenant: "ten_a", Kind: "k", Ref: "test:thing:a"})
	// a1 failed once and is backing off.
	if _, err := pool.Exec(ctx, "UPDATE events_order.event_outbox SET attempts = 1, next_at = now() + interval '1 minute'"); err != nil {
		t.Fatal(err)
	}
	write(t, pool, o,
		Event{ID: "a2", Tenant: "ten_a", Kind: "k", Ref: "test:thing:a"},
		Event{ID: "b1", Tenant: "ten_a", Kind: "k", Ref: "test:thing:b"},
		Event{ID: "a-other-tenant", Tenant: "ten_b", Kind: "k", Ref: "test:thing:a"})
	if err := p.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if ids := a.ids(); len(ids) != 2 || ids[0] != "b1" || ids[1] != "a-other-tenant" {
		t.Fatalf("posted %v; a2 must wait for a1", ids)
	}
	if _, err := pool.Exec(ctx, "UPDATE events_order.event_outbox SET next_at = now()"); err != nil {
		t.Fatal(err)
	}
	if err := p.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if ids := a.ids(); len(ids) != 4 || ids[2] != "a1" || ids[3] != "a2" {
		t.Fatalf("posted %v", ids)
	}
}

func TestNoAddressNoPileUp(t *testing.T) {
	pool := testPool(t, "events_noaddr")
	o := Outbox{Schema: "events_noaddr"}
	p := &Poster{Pool: pool, Outbox: o, Source: "t10-test"}
	write(t, pool, o, Event{ID: "e1", Tenant: "ten_a", Kind: "k"}, Event{ID: "e2", Tenant: "ten_a", Kind: "k"})
	if err := p.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := unsent(t, pool, "events_noaddr.event_outbox"); n != 0 {
		t.Fatalf("%d undelivered rows with no address", n)
	}
}

func TestWriteRefusesEnvelopeInBody(t *testing.T) {
	pool := testPool(t, "events_body")
	o := Outbox{Schema: "events_body"}
	err := pgx.BeginFunc(context.Background(), pool, func(tx pgx.Tx) error {
		return o.Write(context.Background(), tx, Event{ID: "e", Tenant: "t", Kind: "k", Body: map[string]any{"source": "spoof"}})
	})
	if err == nil {
		t.Fatal("a body setting source was written")
	}
}
