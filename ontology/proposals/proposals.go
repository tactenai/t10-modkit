// Package proposals stores the drafts agents make through t10-modkit/ontology:
// in memory, for tests and test modules, or in Postgres, in the module's own
// schema. The flow itself (the 7-day expiry, the 50-draft limit, confirming
// under the person's current rights) is ontology's, so every store keeps it.
package proposals

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tactenai/t10-modkit/ontology"
	"github.com/tactenai/t10-modkit/pgdb"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrations are the store's tables in the module's schema, for pgdb.Migrate
// with the module's own lock key. They are recorded in the schema's
// schema_migrations beside the module's own.
func Migrations(schema string, lock int64) pgdb.Migrations {
	return pgdb.Migrations{FS: inSchema(migrations, schema), Schema: schema, Lock: lock}
}

func inSchema(source embed.FS, schema string) fstest.MapFS {
	out := fstest.MapFS{}
	entries, _ := source.ReadDir("migrations")
	for _, e := range entries {
		body, _ := source.ReadFile("migrations/" + e.Name())
		out["migrations/"+e.Name()] = &fstest.MapFile{Data: []byte(strings.ReplaceAll(string(body), "{{schema}}", schema))}
	}
	return out
}

// Memory keeps drafts in memory.
type Memory struct {
	mu   sync.Mutex
	rows []ontology.Proposal
}

func (m *Memory) CreateProposal(ctx context.Context, p ontology.Proposal, limit int, now time.Time) error {
	return m.CreateProposals(ctx, []ontology.Proposal{p}, limit, now)
}

// CreateProposals stores a batch, one person's, all or none.
func (m *Memory) CreateProposals(_ context.Context, ps []ontology.Proposal, limit int, now time.Time) error {
	if len(ps) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	open := 0
	for _, r := range m.rows {
		if r.Tenant == ps[0].Tenant && r.User == ps[0].User && r.State == "open" && now.Before(r.ExpiresAt) {
			open++
		}
	}
	if open+len(ps) > limit {
		return ontology.ErrTooManyProposals
	}
	m.rows = append(m.rows, ps...)
	return nil
}

func (m *Memory) GroupProposals(_ context.Context, tenant, user, group string) ([]ontology.Proposal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []ontology.Proposal{}
	for _, r := range m.rows {
		if r.Tenant == tenant && r.User == user && r.Group != nil && r.Group.ID == group {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *Memory) OpenProposals(_ context.Context, tenant, user string, now time.Time) ([]ontology.Proposal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []ontology.Proposal{}
	for _, r := range slices.Backward(m.rows) {
		if r.Tenant == tenant && r.User == user && r.State == "open" && now.Before(r.ExpiresAt) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *Memory) GetProposal(_ context.Context, tenant, user, id string) (ontology.Proposal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.Tenant == tenant && r.User == user && r.ID == id {
			return r, nil
		}
	}
	return ontology.Proposal{}, ontology.ErrNotFound
}

func (m *Memory) DecideProposal(_ context.Context, tenant, user, id, from, to string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, r := range m.rows {
		if r.Tenant == tenant && r.User == user && r.ID == id {
			if r.State != from {
				return ontology.ErrProposalClosed
			}
			m.rows[i].State = to
			m.rows[i].DecidedAt = nil
			if to != "open" {
				m.rows[i].DecidedAt = &at
			}
			return nil
		}
	}
	return ontology.ErrNotFound
}

func (m *Memory) ClosedProposals(_ context.Context, tenant, user string, since, now time.Time) ([]ontology.Proposal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []ontology.Proposal{}
	for _, r := range m.rows {
		if r.Tenant == tenant && r.User == user && closedSince(r, since, now) {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b ontology.Proposal) int { return closedAt(b).Compare(closedAt(a)) })
	return out, nil
}

// closedSince says whether a draft was decided since a time, or expired open between it and now.
func closedSince(p ontology.Proposal, since, now time.Time) bool {
	if p.State == "open" {
		return !p.ExpiresAt.Before(since) && !p.ExpiresAt.After(now)
	}
	return p.DecidedAt != nil && !p.DecidedAt.Before(since)
}

func closedAt(p ontology.Proposal) time.Time {
	if p.DecidedAt != nil {
		return *p.DecidedAt
	}
	return p.ExpiresAt
}

// Age moves every draft's times back, for a test of expiry.
func (m *Memory) Age(by time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		m.rows[i].CreatedAt = m.rows[i].CreatedAt.Add(-by)
		m.rows[i].ExpiresAt = m.rows[i].ExpiresAt.Add(-by)
	}
}

// Postgres keeps drafts in the module's schema, after Migrations ran.
type Postgres struct {
	Pool   *pgxpool.Pool
	Schema string
}

func (s Postgres) table() string { return s.Schema + ".ontology_proposals" }

func (s Postgres) CreateProposal(ctx context.Context, p ontology.Proposal, limit int, now time.Time) error {
	return s.CreateProposals(ctx, []ontology.Proposal{p}, limit, now)
}

// CreateProposals stores a batch, one person's, all or none, in one transaction.
func (s Postgres) CreateProposals(ctx context.Context, ps []ontology.Proposal, limit int, now time.Time) error {
	if len(ps) == 0 {
		return nil
	}
	p := ps[0]
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// One person's drafts are counted one request at a time.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, s.table()+"|"+p.Tenant+"|"+p.User); err != nil {
			return err
		}
		var open int
		if err := tx.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE tenant_id=$1 AND user_id=$2 AND state='open' AND expires_at>$3`, s.table()),
			p.Tenant, p.User, now).Scan(&open); err != nil {
			return err
		}
		if open+len(ps) > limit {
			return ontology.ErrTooManyProposals
		}
		for _, p := range ps {
			var groupID, groupTitle *string
			if p.Group != nil {
				groupID, groupTitle = &p.Group.ID, &p.Group.Title
			}
			if _, err := tx.Exec(ctx, fmt.Sprintf(`INSERT INTO %s (tenant_id,id,user_id,agent,action,object,revision,params,state,created_at,expires_at,group_id,group_title) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'open',$9,$10,$11,$12)`, s.table()),
				p.Tenant, p.ID, p.User, p.Agent, p.Action, p.Object, p.Revision, string(p.Params), p.CreatedAt, p.ExpiresAt, groupID, groupTitle); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s Postgres) GroupProposals(ctx context.Context, tenant, user, group string) ([]ontology.Proposal, error) {
	return s.list(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE tenant_id=$1 AND user_id=$2 AND group_id=$3 ORDER BY created_at, id`, columns, s.table()), tenant, user, group)
}

const columns = `id,tenant_id,user_id,agent,action,object,revision,params,state,created_at,expires_at,decided_at,group_id,group_title`

func scan(row pgx.Row) (ontology.Proposal, error) {
	var p ontology.Proposal
	var params []byte
	var groupID, groupTitle *string
	err := row.Scan(&p.ID, &p.Tenant, &p.User, &p.Agent, &p.Action, &p.Object, &p.Revision, &params, &p.State, &p.CreatedAt, &p.ExpiresAt, &p.DecidedAt, &groupID, &groupTitle)
	if groupID != nil {
		p.Group = &ontology.ProposalGroup{ID: *groupID}
		if groupTitle != nil {
			p.Group.Title = *groupTitle
		}
	}
	p.Params = params
	return p, err
}

func (s Postgres) OpenProposals(ctx context.Context, tenant, user string, now time.Time) ([]ontology.Proposal, error) {
	return s.list(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE tenant_id=$1 AND user_id=$2 AND state='open' AND expires_at>$3 ORDER BY created_at DESC, id DESC LIMIT 100`, columns, s.table()), tenant, user, now)
}

func (s Postgres) ClosedProposals(ctx context.Context, tenant, user string, since, now time.Time) ([]ontology.Proposal, error) {
	return s.list(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE tenant_id=$1 AND user_id=$2
		AND ((state<>'open' AND decided_at>=$3) OR (state='open' AND expires_at>=$3 AND expires_at<=$4))
		ORDER BY COALESCE(decided_at, expires_at) DESC, id DESC LIMIT 100`, columns, s.table()), tenant, user, since, now)
}

func (s Postgres) list(ctx context.Context, query string, args ...any) ([]ontology.Proposal, error) {
	rows, err := s.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ontology.Proposal{}
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s Postgres) GetProposal(ctx context.Context, tenant, user, id string) (ontology.Proposal, error) {
	p, err := scan(s.Pool.QueryRow(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE tenant_id=$1 AND user_id=$2 AND id=$3`, columns, s.table()), tenant, user, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return ontology.Proposal{}, ontology.ErrNotFound
	}
	return p, err
}

func (s Postgres) DecideProposal(ctx context.Context, tenant, user, id, from, to string, at time.Time) error {
	tag, err := s.Pool.Exec(ctx, fmt.Sprintf(`UPDATE %s SET state=$5, decided_at=CASE WHEN $5='open' THEN NULL ELSE $6::timestamptz END WHERE tenant_id=$1 AND user_id=$2 AND id=$3 AND state=$4`, s.table()), tenant, user, id, from, to, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		if _, err := s.GetProposal(ctx, tenant, user, id); err != nil {
			return err
		}
		return ontology.ErrProposalClosed
	}
	return nil
}
