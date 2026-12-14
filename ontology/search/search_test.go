package search_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tactenai/t10-modkit/ontology"
	"github.com/tactenai/t10-modkit/ontology/search"
	"github.com/tactenai/t10-modkit/pgdb"
)

// rec is a test record. Opt is missing when nil.
type rec struct {
	ID, Title string
	N         int64
	Flag      bool
	At        time.Time
	Opt       *string
}

func s(v string) *string { return &v }

var base = time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)

// records have ties on every property, missing values and text to escape.
var records = []rec{
	{"r01", "Alpha", 3, true, base, s("b")},
	{"r02", "alpha", 1, false, base, nil},
	{"r03", "Beta", 3, false, base.Add(time.Hour), s("a")},
	{"r04", "50% off", 2, true, base.Add(time.Hour), nil},
	{"r05", "500 off", 2, false, base.Add(2 * time.Hour), s("b")},
	{"r06", "a_b", 5, true, base.Add(-time.Hour), s("c")},
	{"r07", "ab", 3, true, base, nil},
	{"r08", `back\slash`, 4, false, base.Add(time.Hour), s("a")},
	{"r09", "Beta", 0, true, base.Add(3 * time.Hour), s("c")},
}

func facts(r rec) map[string]any {
	var opt any
	if r.Opt != nil {
		opt = *r.Opt
	}
	return map[string]any{"title": r.Title, "n": r.N, "flag": r.Flag, "at": r.At.Format(time.RFC3339), "opt": opt}
}

func id(r rec) string { return r.ID }

var cols = search.Columns{
	"title": {Expr: "title"},
	"n":     {Expr: "n"},
	"flag":  {Expr: "flag"},
	"at":    {Expr: "at"},
	"opt":   {Expr: "opt", Sort: "COALESCE(opt, '')", Null: "''"},
	"body":  {Expr: "title", Unsorted: true},
}

// cursor is the position after r, as the registry decodes it from a cursor:
// a timestamp as time.Time.
func cursor(r rec, sort ontology.Sort) *ontology.Position {
	p := &ontology.Position{ID: r.ID}
	switch sort.Property {
	case "at":
		p.Value = r.At
	case "":
	default:
		p.Value = facts(r)[sort.Property]
	}
	return p
}

func ids(rs []rec) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.ID
	}
	return out
}

// pages reads every page of q through run, limit 2 at a time.
func pages(t *testing.T, q ontology.Query, run func(ontology.Query) []rec) [][]string {
	t.Helper()
	q.Limit = 2
	var out [][]string
	for range 20 {
		got := run(q)
		more := len(got) > q.Limit
		got = got[:min(len(got), q.Limit)]
		out = append(out, ids(got))
		if !more {
			return out
		}
		q.After = cursor(got[len(got)-1], q.Sort)
	}
	t.Fatal("too many pages")
	return nil
}

func memory(q ontology.Query) []rec { return search.Rows(records, id, facts, q) }

func TestTiesGoByIDInTheSortsDirection(t *testing.T) {
	got := memory(ontology.Query{Sort: ontology.Sort{Property: "at", Desc: true}, Filter: &ontology.Filter{Property: "at", Op: ontology.Eq, Value: base}})
	if want := []string{"r07", "r02", "r01"}; !slices.Equal(ids(got), want) {
		t.Errorf("descending ties: %v, want %v", ids(got), want)
	}
	got = memory(ontology.Query{})
	if !slices.IsSorted(ids(got)) || len(got) != len(records) {
		t.Errorf("no sort is by ID: %v", ids(got))
	}
}

func TestMissingValuesSortFirst(t *testing.T) {
	got := pages(t, ontology.Query{Sort: ontology.Sort{Property: "opt"}}, memory)
	flat := slices.Concat(got...)
	if want := []string{"r02", "r04", "r07", "r03", "r08", "r01", "r05", "r06", "r09"}; !slices.Equal(flat, want) {
		t.Errorf("missing first, paged: %v, want %v", flat, want)
	}
}

// A record edited between pages moves to the top: the next page neither
// repeats nor skips what the first held.
func TestEditBetweenPages(t *testing.T) {
	rows := slices.Clone(records)
	q := ontology.Query{Sort: ontology.Sort{Property: "at", Desc: true}, Limit: 2}
	first := search.Rows(rows, id, facts, q)[:2]
	for i := range rows {
		if rows[i].ID == first[1].ID {
			rows[i].At = base.Add(10 * time.Hour)
		}
	}
	q.After = cursor(first[1], q.Sort)
	next := search.Rows(rows, id, facts, q)
	for _, r := range next {
		if r.ID == first[0].ID || r.ID == first[1].ID {
			t.Errorf("the next page repeats %s", r.ID)
		}
	}
	if len(next) != 3 || next[0].ID != "r08" {
		t.Errorf("the next page: %v", ids(next))
	}
}

func TestTextIsLiteral(t *testing.T) {
	for q, want := range map[string][]string{"50%": {"r04"}, "a_b": {"r06"}, `k\s`: {"r08"}, "ALPHA": {"r01", "r02"}} {
		got := memory(ontology.Query{Q: q, TextSearch: []string{"title"}})
		if !slices.Equal(ids(got), want) {
			t.Errorf("q %q: %v, want %v", q, ids(got), want)
		}
		got = memory(ontology.Query{Filter: &ontology.Filter{Property: "title", Op: ontology.Contains, Value: q}})
		if !slices.Equal(ids(got), want) {
			t.Errorf("contains %q: %v, want %v", q, ids(got), want)
		}
	}
}

func TestOnlyMappedPropertiesFilterAndSort(t *testing.T) {
	var a search.Args
	_, err := search.Compile(ontology.Query{Filter: &ontology.Filter{Property: "secret", Op: ontology.Eq, Value: "x"}}, cols, "id", &a)
	var e *ontology.Error
	if !errors.As(err, &e) || e.Status != 400 || e.Code != "filter_not_allowed" || !strings.Contains(e.Message, "secret") {
		t.Errorf("an unmapped filter: %v", err)
	}
	_, err = search.Compile(ontology.Query{Sort: ontology.Sort{Property: "body"}}, cols, "id", &a)
	if !errors.As(err, &e) || e.Code != "filter_not_allowed" || !strings.Contains(e.Message, "body") {
		t.Errorf("an unsortable sort: %v", err)
	}
	a = search.Args{First: 3}
	sql, err := search.Compile(ontology.Query{Filter: &ontology.Filter{Property: "title", Op: ontology.Eq, Value: "x' OR '1'='1"}}, cols, "id", &a)
	if err != nil || strings.Contains(sql.Where, "OR '1'") || !strings.Contains(sql.Where, "$3") || len(a.Values) != 1 {
		t.Errorf("a value goes in a placeholder: %v %v %v", sql, a.Values, err)
	}
}

func TestLinksPage(t *testing.T) {
	rows := []ontology.LinkRow{{ID: "c"}, {ID: "a"}, {ID: "d"}, {ID: "b"}}
	got := search.Links(rows, ontology.Page{Limit: 1, After: "a"})
	if len(got) != 2 || got[0].ID != "b" || got[1].ID != "c" || rows[0].ID != "c" {
		t.Errorf("links: %v", got)
	}
}

// queries are run both ways in TestSQLAndMemoryAgree.
func queries() []ontology.Query {
	var out []ontology.Query
	filters := []*ontology.Filter{
		nil,
		{Property: "n", Op: ontology.Gt, Value: int64(1)},
		{Property: "n", Op: ontology.In, Value: []any{int64(2), int64(3)}},
		{Property: "flag", Op: ontology.Eq, Value: true},
		{Property: "at", Op: ontology.Lt, Value: base.Add(90 * time.Minute)},
		{Property: "title", Op: ontology.Eq, Value: "Beta"},
		{Property: "opt", Op: ontology.In, Value: []any{"a", "c"}},
		{And: []ontology.Filter{{Property: "flag", Op: ontology.Eq, Value: false}, {Property: "title", Op: ontology.Contains, Value: "a"}}},
		{Property: "opt", Op: ontology.Ne, Value: "a"},
		{Property: "opt", Op: ontology.NotIn, Value: []any{"a", "c"}},
		{Property: "n", Op: ontology.NotIn, Value: []any{int64(2), int64(3)}},
		{Property: "opt", Op: ontology.Exists, Value: true},
		{Property: "opt", Op: ontology.Exists, Value: false},
		{Or: []ontology.Filter{{Property: "title", Op: ontology.Eq, Value: "Beta"}, {Property: "n", Op: ontology.Gt, Value: int64(3)}}},
		{And: []ontology.Filter{
			{Or: []ontology.Filter{{Property: "opt", Op: ontology.Eq, Value: "a"}, {Property: "opt", Op: ontology.Exists, Value: false}}},
			{Property: "at", Op: ontology.Lt, Value: base.Add(90 * time.Minute)},
		}},
	}
	for _, f := range filters {
		for _, p := range []string{"", "title", "n", "flag", "at", "opt"} {
			for _, desc := range []bool{false, true} {
				if p == "" && desc {
					continue
				}
				out = append(out, ontology.Query{Filter: f, Sort: ontology.Sort{Property: p, Desc: desc}})
			}
		}
	}
	for _, q := range []string{"50%", "a_b", "ALPHA", "o"} {
		out = append(out, ontology.Query{Q: q, TextSearch: []string{"title"}, Sort: ontology.Sort{Property: "at", Desc: true}})
	}
	return out
}

func TestSQLAndMemoryAgree(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL not set")
		}
		t.Skip("set TEST_DATABASE_URL")
	}
	ctx := context.Background()
	pool, err := pgdb.Open(ctx, url, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	const table = "ontology_search_test"
	drop := func() { _, _ = pool.Exec(ctx, "DROP TABLE IF EXISTS "+table) }
	drop()
	t.Cleanup(drop)
	if _, err := pool.Exec(ctx, "CREATE TABLE "+table+" (id text PRIMARY KEY, title text NOT NULL, n bigint NOT NULL, flag boolean NOT NULL, at timestamptz NOT NULL, opt text)"); err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if _, err := pool.Exec(ctx, "INSERT INTO "+table+" VALUES ($1, $2, $3, $4, $5, $6)", r.ID, r.Title, r.N, r.Flag, r.At, r.Opt); err != nil {
			t.Fatal(err)
		}
	}
	db := func(q ontology.Query) []rec {
		// $1 is the module's own scope argument, as a real query has.
		a := search.Args{First: 2}
		c, err := search.Compile(q, cols, "id", &a)
		if err != nil {
			t.Fatal(err)
		}
		sql := fmt.Sprintf("SELECT id, title, n, flag, at, opt FROM %s WHERE id <> $1 AND %s ORDER BY %s LIMIT %d", table, c.Where, c.OrderBy, q.Limit+1)
		rows, err := pool.Query(ctx, sql, append([]any{"none"}, a.Values...)...)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		defer rows.Close()
		var out []rec
		for rows.Next() {
			var r rec
			if err := rows.Scan(&r.ID, &r.Title, &r.N, &r.Flag, &r.At, &r.Opt); err != nil {
				t.Fatal(err)
			}
			r.At = r.At.UTC()
			out = append(out, r)
		}
		return out
	}
	for _, q := range queries() {
		name := fmt.Sprintf("filter %v sort %v q %q", q.Filter, q.Sort, q.Q)
		inSQL, inMemory := pages(t, q, db), pages(t, q, memory)
		if fmt.Sprint(inSQL) != fmt.Sprint(inMemory) {
			t.Errorf("%s:\n SQL    %v\n memory %v", name, inSQL, inMemory)
		}
	}
	injected := db(ontology.Query{Filter: &ontology.Filter{Property: "title", Op: ontology.Eq, Value: "x' OR '1'='1"}, Limit: 10})
	if len(injected) != 0 {
		t.Errorf("an injected value found %v", ids(injected))
	}
	// Under ne, the same text is only a value: every record differs from it.
	notInjected := db(ontology.Query{Filter: &ontology.Filter{Property: "title", Op: ontology.Ne, Value: "x' OR '1'='1"}, Limit: 100})
	if len(notInjected) != len(records) {
		t.Errorf("ne with an injected value found %v", ids(notInjected))
	}
	// Counting by value agrees, missing values apart.
	count := func(f ontology.Filter) (int, int) {
		a := search.Args{First: 1}
		where, err := search.Where(&f, cols, &a)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE "+where, a.Values...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n, search.Count(records, facts, ontology.Query{Filter: &f}, 1000)
	}
	for _, f := range []ontology.Filter{
		{Property: "opt", Op: ontology.Eq, Value: "a"}, {Property: "opt", Op: ontology.Eq, Value: "b"},
		{Property: "opt", Op: ontology.Eq, Value: "c"}, {Property: "opt", Op: ontology.Exists, Value: false},
	} {
		if inSQL, inMemory := count(f); inSQL != inMemory {
			t.Errorf("count %v: SQL %d, memory %d", f, inSQL, inMemory)
		}
	}
	if _, none := count(ontology.Filter{Property: "opt", Op: ontology.Exists, Value: false}); none != 3 {
		t.Errorf("records with no opt: %d", none)
	}
}

func TestMissingValuesAndNewOperatorsInMemory(t *testing.T) {
	q := func(f ontology.Filter) []string {
		return ids(memory(ontology.Query{Filter: &f, Limit: 100}))
	}
	if got := q(ontology.Filter{Property: "opt", Op: ontology.NotIn, Value: []any{"a", "c"}}); fmt.Sprint(got) != "[r01 r02 r04 r05 r07]" {
		t.Errorf("not_in keeps missing values: %v", got)
	}
	if got := q(ontology.Filter{Property: "opt", Op: ontology.Exists, Value: false}); fmt.Sprint(got) != "[r02 r04 r07]" {
		t.Errorf("exists false: %v", got)
	}
	if got := q(ontology.Filter{Or: []ontology.Filter{{Property: "title", Op: ontology.Eq, Value: "ab"}, {Property: "n", Op: ontology.Eq, Value: int64(0)}}}); fmt.Sprint(got) != "[r07 r09]" {
		t.Errorf("or: %v", got)
	}
	if n := search.Count(records, facts, ontology.Query{}, 4); n != 4 {
		t.Errorf("count stops at its limit: %d", n)
	}
	if !slices.Equal(search.All, []ontology.Op{ontology.Ne, ontology.NotIn, ontology.Exists, ontology.Or}) {
		t.Errorf("All %v", search.All)
	}
}
