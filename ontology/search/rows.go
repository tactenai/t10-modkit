package search

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/tactenai/t10-modkit/ontology"
)

// Rows runs q over rows already in the caller's scope: the filter and free
// text over facts, then the sort, the cursor and the page, answering up to
// q.Limit+1 rows. facts are a row's property values as the caller sees them,
// as View answers them (timestamps as RFC 3339 strings or time.Time), so an
// agent never finds a row by its masked text. A missing value (nil) sorts
// first.
func Rows[R any](rows []R, id func(R) string, facts func(R) map[string]any, q ontology.Query) []R {
	type row struct {
		r     R
		id    string
		facts map[string]any
	}
	var out []row
	for _, r := range rows {
		f := facts(r)
		if (q.Filter == nil || Match(*q.Filter, f)) && matchText(q, f) {
			out = append(out, row{r, id(r), f})
		}
	}
	key := func(f map[string]any) any {
		if q.Sort.Property == "" {
			return nil
		}
		return f[q.Sort.Property]
	}
	order := func(ak any, aid string, bk any, bid string) int {
		c := cmp.Or(Compare(ak, bk), cmp.Compare(aid, bid))
		if q.Sort.Desc && q.Sort.Property != "" {
			c = -c
		}
		return c
	}
	slices.SortFunc(out, func(a, b row) int { return order(key(a.facts), a.id, key(b.facts), b.id) })
	if q.After != nil {
		out = slices.DeleteFunc(out, func(r row) bool { return order(key(r.facts), r.id, q.After.Value, q.After.ID) <= 0 })
	}
	if q.Limit > 0 {
		out = out[:min(len(out), q.Limit+1)]
	}
	answer := make([]R, len(out))
	for i, r := range out {
		answer[i] = r.r
	}
	return answer
}

// Count is how many of rows match q's filter and free text, as Rows would
// answer them with no page, stopping at limit: a type's Count over rows in memory.
func Count[R any](rows []R, facts func(R) map[string]any, q ontology.Query, limit int) int {
	n := 0
	for _, r := range rows {
		f := facts(r)
		if (q.Filter == nil || Match(*q.Filter, f)) && matchText(q, f) {
			if n++; n >= limit {
				break
			}
		}
	}
	return n
}

// Links orders a link's rows by ID and cuts them after p.After, one more than
// p.Limit.
func Links(rows []ontology.LinkRow, p ontology.Page) []ontology.LinkRow {
	rows = slices.Clone(rows)
	slices.SortFunc(rows, func(x, y ontology.LinkRow) int { return cmp.Compare(x.ID, y.ID) })
	if p.After != "" {
		rows = slices.DeleteFunc(rows, func(r ontology.LinkRow) bool { return r.ID <= p.After })
	}
	if p.Limit > 0 {
		rows = rows[:min(len(rows), p.Limit+1)]
	}
	return rows
}

// matchText says whether q's free text is in one of its TextSearch properties, ignoring case.
func matchText(q ontology.Query, facts map[string]any) bool {
	if q.Q == "" {
		return true
	}
	want := strings.ToLower(q.Q)
	return slices.ContainsFunc(q.TextSearch, func(prop string) bool {
		s, _ := facts[prop].(string)
		return strings.Contains(strings.ToLower(s), want)
	})
}

// Match says whether facts pass a filter, as Where would in SQL.
// A missing value (nil) matches ne, not_in and exists false, and nothing else.
func Match(f ontology.Filter, facts map[string]any) bool {
	if f.And != nil {
		for _, sub := range f.And {
			if !Match(sub, facts) {
				return false
			}
		}
		return true
	}
	if f.Or != nil {
		return slices.ContainsFunc(f.Or, func(sub ontology.Filter) bool { return Match(sub, facts) })
	}
	v := normal(facts[f.Property])
	switch f.Op {
	case ontology.Ne:
		return v == nil || Compare(v, f.Value) != 0
	case ontology.NotIn:
		list, _ := f.Value.([]any)
		return v == nil || !slices.ContainsFunc(list, func(x any) bool { return Compare(v, x) == 0 })
	case ontology.Exists:
		set, _ := f.Value.(bool)
		return (v != nil) == set
	case ontology.Eq:
		return v != nil && Compare(v, f.Value) == 0
	case ontology.In:
		list, _ := f.Value.([]any)
		return v != nil && slices.ContainsFunc(list, func(x any) bool { return Compare(v, x) == 0 })
	case ontology.Lt:
		return v != nil && Compare(v, f.Value) < 0
	case ontology.Gt:
		return v != nil && Compare(v, f.Value) > 0
	case ontology.Contains:
		s, _ := v.(string)
		sub, _ := f.Value.(string)
		return v != nil && strings.Contains(strings.ToLower(s), strings.ToLower(sub))
	}
	return false
}

// Compare orders two property values: nil first, then numbers, booleans (false
// first), times (a string side read as RFC 3339) and strings.
func Compare(a, b any) int {
	a, b = normal(a), normal(b)
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	if ta, ok := a.(time.Time); ok {
		if tb, ok := asTime(b); ok {
			return ta.Compare(tb)
		}
	}
	if tb, ok := b.(time.Time); ok {
		if ta, ok := asTime(a); ok {
			return ta.Compare(tb)
		}
	}
	switch x := a.(type) {
	case float64:
		if y, ok := b.(float64); ok {
			return cmp.Compare(x, y)
		}
	case bool:
		if y, ok := b.(bool); ok {
			switch {
			case x == y:
				return 0
			case !x:
				return -1
			}
			return 1
		}
	case string:
		if y, ok := b.(string); ok {
			return cmp.Compare(x, y)
		}
	}
	return 0
}

// normal turns every number into a float64.
func normal(v any) any {
	switch x := v.(type) {
	case int:
		return float64(x)
	case int32:
		return float64(x)
	case int64:
		return float64(x)
	case uint:
		return float64(x)
	case uint32:
		return float64(x)
	case uint64:
		return float64(x)
	case float32:
		return float64(x)
	case *string:
		if x == nil {
			return nil
		}
		return *x
	}
	return v
}

func asTime(v any) (time.Time, bool) {
	switch x := v.(type) {
	case time.Time:
		return x, true
	case string:
		t, err := time.Parse(time.RFC3339Nano, x)
		return t, err == nil
	}
	return time.Time{}, false
}
