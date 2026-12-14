// Package events is a module's emitter of module events to t10-automations'
// POST /v1/events (the workspace's contracts/module/README.md, "events").
//
// An event is written in the caller's own transaction, into an outbox table in
// the module's own schema, so it commits with the change it reports or not at
// all. A Poster sends due rows at least once, in order per record, retrying
// with backoff; t10-automations drops repeats by source and ID. A row not
// delivered within a day is dropped with an error line. With no automations
// address, rows are marked sent on the next pass, so nothing piles up.
//
// The kit owns the envelope (id, source, tenant, kind, ref, at). What else an
// event carries is the module's: Body's fields are posted beside the envelope's.
package events

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tactenai/t10-modkit/svcauth"
)

const (
	batch = 100
	// DefaultInterval is how often a Poster looks for due rows.
	DefaultInterval = 2 * time.Second
	// MaxBackoff caps the wait after repeated failures.
	MaxBackoff = 5 * time.Minute
	// DropAfter is how long an undelivered event is tried before it's dropped.
	DropAfter = 24 * time.Hour
	// KeepSent is how long a posted row stays, for a look at what was sent.
	KeepSent = 7 * 24 * time.Hour
)

var identifier = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// envelope names the fields the kit sets; a Body can't replace them.
var envelope = []string{"id", "source", "tenant", "kind", "ref", "at"}

// Event is one event to post. Ref names the record as <module>:<type>:<id>,
// and events with the same tenant and Ref are posted in the order written.
type Event struct {
	ID     string
	Tenant string
	Kind   string
	Ref    string
	// Body holds the module's own fields, a JSON object, posted beside the
	// envelope's. It should hold IDs only: an automation's run reads records
	// through its tools, under its own rights.
	Body any
}

// Migration is the outbox table in schema, as a pgdb fragment:
// pgdb.Migrations{Fragments: map[string]string{name: sql}}.
func Migration(schema string) (name, sql string) {
	if !identifier.MatchString(schema) {
		panic(fmt.Sprintf("events: schema %q isn't a plain identifier", schema))
	}
	return "kit/events/0001_outbox.sql", fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS %[1]s.event_outbox (
    tenant_id  text NOT NULL,
    id         text NOT NULL,
    seq        bigint GENERATED ALWAYS AS IDENTITY,
    kind       text NOT NULL,
    ref        text NOT NULL DEFAULT '',
    body       jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    attempts   integer NOT NULL DEFAULT 0,
    next_at    timestamptz NOT NULL DEFAULT now(),
    sent_at    timestamptz,
    PRIMARY KEY (tenant_id, id)
);
CREATE INDEX IF NOT EXISTS event_outbox_due ON %[1]s.event_outbox (seq) WHERE sent_at IS NULL;
CREATE INDEX IF NOT EXISTS event_outbox_ref ON %[1]s.event_outbox (tenant_id, ref, seq) WHERE sent_at IS NULL;
`, schema)
}

// Outbox is one module's outbox table.
type Outbox struct {
	// Schema is the module's schema, which holds the table.
	Schema string
	// Table defaults to event_outbox, Migration's table. A module whose own
	// outbox predates the kit names it here once its columns match.
	Table string
}

func (o Outbox) table() string {
	table := o.Table
	if table == "" {
		table = "event_outbox"
	}
	if !identifier.MatchString(o.Schema) || !identifier.MatchString(table) {
		panic(fmt.Sprintf("events: %q.%q isn't a plain identifier", o.Schema, table))
	}
	return o.Schema + "." + table
}

// Write adds an event in the caller's transaction.
func (o Outbox) Write(ctx context.Context, tx pgx.Tx, e Event) error {
	if e.ID == "" || e.Tenant == "" || e.Kind == "" {
		return errors.New("events: an event needs an ID, a tenant and a kind")
	}
	body := []byte("{}")
	if e.Body != nil {
		var err error
		if body, err = json.Marshal(e.Body); err != nil {
			return fmt.Errorf("events: body: %w", err)
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(body, &fields) != nil {
			return errors.New("events: body must be a JSON object")
		}
		for _, k := range envelope {
			if _, ok := fields[k]; ok {
				return fmt.Errorf("events: body sets the envelope's %q", k)
			}
		}
	}
	_, err := tx.Exec(ctx,
		"INSERT INTO "+o.table()+" (tenant_id, id, kind, ref, body) VALUES ($1, $2, $3, $4, $5)",
		e.Tenant, e.ID, e.Kind, e.Ref, body)
	return err
}

// Poster sends an outbox's due rows to t10-automations.
type Poster struct {
	Pool   *pgxpool.Pool
	Outbox Outbox
	// Source is the module's service account, which automations checks
	// against EVENT_SOURCES and the token.
	Source string
	// URL is t10-automations' base URL. Empty: rows are marked sent unposted.
	URL    string
	Tokens svcauth.Tokens
	// HTTP defaults to a client with a 10-second timeout.
	HTTP *http.Client
	// Interval defaults to DefaultInterval.
	Interval time.Duration
	// Logged, if set, is called for each event posted or retried, for the
	// module's own log fields (such as its tenant attribute).
	Logged func(ctx context.Context, tenant string) context.Context
	// LogFields names Body fields, IDs only, that go on each event's log line
	// beside its ID, kind and ref, such as "for", so a search for a record or an
	// account finds what it caused.
	LogFields []string
}

// Run posts until ctx ends.
func (p *Poster) Run(ctx context.Context) {
	interval := p.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := p.Once(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "post events", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type row struct {
	tenant, id, kind, ref string
	body                  json.RawMessage
	at                    time.Time
	attempts              int
}

// Once prunes, then posts one batch of due rows.
func (p *Poster) Once(ctx context.Context) error {
	t := p.Outbox.table()
	if _, err := p.Pool.Exec(ctx, "DELETE FROM "+t+" WHERE sent_at < now() - make_interval(secs => $1)", KeepSent.Seconds()); err != nil {
		return fmt.Errorf("prune outbox: %w", err)
	}
	if p.URL == "" {
		_, err := p.Pool.Exec(ctx, "UPDATE "+t+" SET sent_at = now() WHERE sent_at IS NULL")
		return err
	}
	var dropped []row
	err := pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			"DELETE FROM "+t+" WHERE sent_at IS NULL AND created_at < now() - make_interval(secs => $1) RETURNING tenant_id, id, kind, ref", DropAfter.Seconds())
		if err != nil {
			return err
		}
		dropped, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
			var x row
			return x, r.Scan(&x.tenant, &x.id, &x.kind, &x.ref)
		})
		return err
	})
	if err != nil {
		return fmt.Errorf("drop old events: %w", err)
	}
	for _, d := range dropped {
		slog.ErrorContext(p.logCtx(ctx, d.tenant), "event dropped undelivered", "source", p.Source, "event", d.id, "kind", d.kind, "ref", d.ref, "after", DropAfter)
	}
	return pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		// A row waits while an earlier one for the same record is unsent, so a
		// record's events arrive in order even when one is backing off.
		rows, err := tx.Query(ctx,
			`SELECT o.tenant_id, o.id, o.kind, o.ref, o.body, o.created_at, o.attempts
			 FROM `+t+` o
			 WHERE o.sent_at IS NULL AND o.next_at <= now()
			   AND (o.ref = '' OR NOT EXISTS (
			     SELECT 1 FROM `+t+` e WHERE e.tenant_id = o.tenant_id AND e.ref = o.ref
			       AND e.sent_at IS NULL AND e.seq < o.seq AND e.next_at > now()))
			 ORDER BY o.seq LIMIT $1 FOR UPDATE OF o SKIP LOCKED`, batch)
		if err != nil {
			return fmt.Errorf("read outbox: %w", err)
		}
		due, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
			var x row
			return x, r.Scan(&x.tenant, &x.id, &x.kind, &x.ref, &x.body, &x.at, &x.attempts)
		})
		if err != nil || len(due) == 0 {
			return err
		}
		keys := make([]string, len(due))
		for i, d := range due {
			keys[i] = d.tenant + "/" + d.id
		}
		if postErr := p.post(ctx, due); postErr != nil {
			_, err := tx.Exec(ctx,
				`UPDATE `+t+` SET attempts = attempts + 1,
				   next_at = now() + LEAST(make_interval(secs => 2 ^ LEAST(attempts, 12)), make_interval(secs => $2))
				 WHERE tenant_id || '/' || id = ANY($1)`, keys, MaxBackoff.Seconds())
			if err != nil {
				return err
			}
			slog.WarnContext(ctx, "t10-automations didn't take events; retrying", "count", len(due), "error", postErr)
			p.log(ctx, due, false)
			return nil
		}
		if _, err := tx.Exec(ctx, "UPDATE "+t+" SET sent_at = now() WHERE tenant_id || '/' || id = ANY($1)", keys); err != nil {
			return err
		}
		p.log(ctx, due, true)
		return nil
	})
}

func (p *Poster) logCtx(ctx context.Context, tenant string) context.Context {
	if p.Logged != nil {
		return p.Logged(ctx, tenant)
	}
	return ctx
}

// log names each event by its IDs and kind, so a search for a record finds
// what it caused.
func (p *Poster) log(ctx context.Context, due []row, posted bool) {
	for _, d := range due {
		ctx := p.logCtx(ctx, d.tenant)
		args := []any{"event", d.id, "kind", d.kind, "ref", d.ref}
		if len(p.LogFields) > 0 {
			var fields map[string]any
			_ = json.Unmarshal(d.body, &fields)
			for _, k := range p.LogFields {
				if v, ok := fields[k]; ok {
					args = append(args, k, v)
				}
			}
		}
		args = append(args, "attempt", d.attempts+1)
		if posted {
			slog.InfoContext(ctx, "event posted", args...)
		} else {
			slog.WarnContext(ctx, "event retry", args...)
		}
	}
}

// Encode is the posted form of one event: the body's fields with the
// envelope's beside them.
func Encode(source, tenant, id, kind, ref string, at time.Time, body json.RawMessage) (json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &fields); err != nil {
			return nil, err
		}
	}
	set := func(k string, v any) {
		raw, _ := json.Marshal(v)
		fields[k] = raw
	}
	set("id", id)
	set("source", source)
	set("tenant", tenant)
	set("kind", kind)
	if ref != "" {
		set("ref", ref)
	}
	set("at", at.UTC())
	return json.Marshal(fields)
}

func (p *Poster) post(ctx context.Context, due []row) error {
	if p.Tokens == nil {
		return svcauth.ErrNotConfigured
	}
	token, err := p.Tokens.Token(ctx)
	if err != nil {
		return err
	}
	list := make([]json.RawMessage, len(due))
	for i, d := range due {
		if list[i], err = Encode(p.Source, d.tenant, d.id, d.kind, d.ref, d.at, d.body); err != nil {
			return fmt.Errorf("event %s: %w", d.id, err)
		}
	}
	body, err := json.Marshal(map[string]any{"events": list})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL+"/v1/events", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	client := p.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("t10-automations answered %d", resp.StatusCode)
	}
	return nil
}
