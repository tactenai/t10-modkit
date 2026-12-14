package proposals_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/tactenai/t10-modkit/ontology"
	"github.com/tactenai/t10-modkit/ontology/proposals"
	"github.com/tactenai/t10-modkit/pgdb"
)

func testPostgres(t *testing.T) proposals.Postgres {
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
	t.Cleanup(pool.Close)
	drop := func() { _, _ = pool.Exec(ctx, "DROP SCHEMA IF EXISTS ontology_proposals_test CASCADE") }
	drop()
	t.Cleanup(drop)
	if err := pgdb.Migrate(ctx, pool, proposals.Migrations("ontology_proposals_test", 9_100_001)); err != nil {
		t.Fatal(err)
	}
	// A second run applies nothing again.
	if err := pgdb.Migrate(ctx, pool, proposals.Migrations("ontology_proposals_test", 9_100_001)); err != nil {
		t.Fatal(err)
	}
	return proposals.Postgres{Pool: pool, Schema: "ontology_proposals_test"}
}

func TestMemory(t *testing.T) { exercise(t, &proposals.Memory{}) }

func TestPostgres(t *testing.T) { exercise(t, testPostgres(t)) }

// exercise holds every store to the same rules.
func exercise(t *testing.T, s ontology.ProposalStore) {
	ctx := context.Background()
	now := time.Date(2026, 11, 26, 8, 0, 0, 0, time.UTC)
	draft := func(id, user string, at time.Time) ontology.Proposal {
		return ontology.Proposal{ID: id, Tenant: "t1", User: user, Agent: "agent:a", Action: "ticket.send", Object: "sales:deal:d1", Revision: 3,
			Params: []byte(`{"title":"x"}`), State: "open", CreatedAt: at, ExpiresAt: at.Add(ontology.ProposalLife)}
	}
	// An old draft has expired, so it neither lists nor counts toward the limit.
	if err := s.CreateProposal(ctx, draft("p_old", "u1", now.Add(-8*24*time.Hour)), 2, now); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"p_1", "p_2"} {
		if err := s.CreateProposal(ctx, draft(id, "u1", now.Add(time.Duration(i)*time.Minute)), 2, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateProposal(ctx, draft("p_3", "u1", now), 2, now); !errors.Is(err, ontology.ErrTooManyProposals) {
		t.Fatalf("over the limit: %v", err)
	}
	// Another person's limit is their own.
	if err := s.CreateProposal(ctx, draft("p_other", "u2", now), 2, now); err != nil {
		t.Fatal(err)
	}
	open, err := s.OpenProposals(ctx, "t1", "u1", now)
	if err != nil || len(open) != 2 || open[0].ID != "p_2" || open[1].ID != "p_1" || string(open[0].Params) != `{"title": "x"}` && string(open[0].Params) != `{"title":"x"}` {
		t.Fatalf("open, newest first: %+v %v", open, err)
	}
	if _, err := s.GetProposal(ctx, "t1", "u2", "p_1"); !errors.Is(err, ontology.ErrNotFound) {
		t.Fatalf("someone else's draft: %v", err)
	}
	if _, err := s.GetProposal(ctx, "t2", "u1", "p_1"); !errors.Is(err, ontology.ErrNotFound) {
		t.Fatalf("another tenant's draft: %v", err)
	}
	if err := s.DecideProposal(ctx, "t1", "u1", "p_1", "open", "confirmed", now); err != nil {
		t.Fatal(err)
	}
	if err := s.DecideProposal(ctx, "t1", "u1", "p_1", "open", "dismissed", now); !errors.Is(err, ontology.ErrProposalClosed) {
		t.Fatalf("deciding twice: %v", err)
	}
	if err := s.DecideProposal(ctx, "t1", "u1", "p_nope", "open", "dismissed", now); !errors.Is(err, ontology.ErrNotFound) {
		t.Fatalf("an unknown draft: %v", err)
	}
	// A failed confirm reopens it.
	if err := s.DecideProposal(ctx, "t1", "u1", "p_1", "confirmed", "open", now); err != nil {
		t.Fatal(err)
	}
	p, err := s.GetProposal(ctx, "t1", "u1", "p_1")
	if err != nil || p.State != "open" || p.Agent != "agent:a" || p.Object != "sales:deal:d1" || p.Revision != 3 || p.DecidedAt != nil {
		t.Fatalf("reopened: %+v %v", p, err)
	}

	// Closed drafts: decided since a time, or expired open between it and now.
	week := now.Add(-7 * 24 * time.Hour)
	if err := s.DecideProposal(ctx, "t1", "u1", "p_1", "open", "dismissed", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.DecideProposal(ctx, "t1", "u1", "p_2", "open", "withdrawn", now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProposal(ctx, draft("p_long_gone", "u1", now.Add(-20*24*time.Hour)), 50, now); err != nil {
		t.Fatal(err)
	}
	later := now.Add(3 * time.Hour)
	closed, err := s.ClosedProposals(ctx, "t1", "u1", week, later)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range closed {
		got = append(got, p.ID+":"+p.State)
	}
	// p_old expired a day ago; p_long_gone expired before the week.
	if fmt.Sprint(got) != "[p_2:withdrawn p_1:dismissed p_old:open]" {
		t.Fatalf("closed, newest first: %v", got)
	}
	if closed[0].DecidedAt == nil || !closed[0].DecidedAt.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("decided at: %+v", closed[0])
	}
	if other, _ := s.ClosedProposals(ctx, "t1", "u2", week, later); len(other) != 0 {
		t.Fatalf("someone else's closed drafts: %+v", other)
	}
	// A dismissal older than the window is left out.
	if old, _ := s.ClosedProposals(ctx, "t1", "u1", now.Add(90*time.Minute), later); len(old) != 1 || old[0].ID != "p_2" {
		t.Fatalf("since: %+v", old)
	}
	// A batch is stored all or none, and reads back with its group.
	group := &ontology.ProposalGroup{ID: "grp_1", Title: "Close these"}
	batch := []ontology.Proposal{draft("pg_1", "u3", now), draft("pg_2", "u3", now.Add(time.Second)), draft("pg_3", "u3", now.Add(2*time.Second))}
	for i := range batch {
		batch[i].Group = group
	}
	if err := s.CreateProposals(ctx, batch, 2, now); !errors.Is(err, ontology.ErrTooManyProposals) {
		t.Fatalf("a batch over the limit: %v", err)
	}
	if open, _ := s.OpenProposals(ctx, "t1", "u3", now); len(open) != 0 {
		t.Fatalf("an over-limit batch stored %d", len(open))
	}
	if err := s.CreateProposals(ctx, batch, 50, now); err != nil {
		t.Fatal(err)
	}
	open, _ = s.OpenProposals(ctx, "t1", "u3", now)
	if len(open) != 3 || open[0].Group == nil || *open[0].Group != *group {
		t.Fatalf("open with group: %+v", open)
	}
	members, err := s.GroupProposals(ctx, "t1", "u3", "grp_1")
	if err != nil || len(members) != 3 || members[0].ID != "pg_1" || members[2].ID != "pg_3" {
		t.Fatalf("group, oldest first: %+v %v", members, err)
	}
	if other, _ := s.GroupProposals(ctx, "t1", "u1", "grp_1"); len(other) != 0 {
		t.Fatalf("someone else's group: %+v", other)
	}
	if err := s.DecideProposal(ctx, "t1", "u3", "pg_1", "open", "dismissed", later); err != nil {
		t.Fatal(err)
	}
	if closed, _ := s.ClosedProposals(ctx, "t1", "u3", week, later); len(closed) != 1 || closed[0].Group == nil || closed[0].Group.Title != "Close these" {
		t.Fatalf("closed with group: %+v", closed)
	}

	// A withdrawn draft can't be confirmed.
	if err := s.DecideProposal(ctx, "t1", "u1", "p_2", "open", "confirmed", later); !errors.Is(err, ontology.ErrProposalClosed) {
		t.Fatalf("confirming a withdrawn draft: %v", err)
	}
}
