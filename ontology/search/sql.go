// Package search runs an ontology search, its filter, sort, cursor and free text,
// either as SQL over the module's own query (Compile) or over rows it holds in
// memory (Rows), in the same order: by the sort property, then by ID, both in
// the sort's direction, and by ID ascending with no sort. A page holds up to
// Limit+1 records after the cursor's sort value and ID, so a record that
// changed, went or left the caller's scope since the last page moves nothing.
//
// Scope stays the module's: it goes in the module's own WHERE, beside what
// Compile answers, so a search never sees what a get would refuse.
package search

import (
	"fmt"
	"strings"
	"time"

	"github.com/tactenai/t10-modkit/ontology"
)

// Column is a property as SQL. Expr is what filters and free text read, and
// Sort (Expr when empty) what orders. Null is the SQL literal a missing value
// sorts as, matching Sort's COALESCE, so a cursor on one can be compared; give
// the lowest value (such as ” or '-infinity') to order as Rows does, missing
// first. Cast types a placeholder, such as ::numeric. Unsorted refuses a sort.
type Column struct {
	Expr, Sort, Null, Cast string
	Unsorted               bool
}

func (c Column) sortExpr() string {
	if c.Sort != "" {
		return c.Sort
	}
	return c.Expr
}

// Columns are the properties a module can filter or sort on. A property left
// out answers filter_not_allowed. A missing value is SQL NULL, which ne,
// not_in and exists false match: map a column that keeps ” for none with
// NULLIF in its Expr.
type Columns map[string]Column

// All are the operators of ontology.ExtraOps this package runs, in SQL and
// in memory: a module on it declares ObjectType.Ops as All.
var All = ontology.ExtraOps

// Args numbers placeholders from First, after the module's own.
type Args struct {
	First  int
	Values []any
}

// Add holds v and answers its placeholder.
func (a *Args) Add(v any) string {
	if a.First == 0 {
		a.First = 1
	}
	a.Values = append(a.Values, v)
	return fmt.Sprintf("$%d", a.First+len(a.Values)-1)
}

// SQL is a compiled search: Where (the filter, free text and cursor) goes
// beside the module's scope, and OrderBy is the whole ORDER BY.
type SQL struct {
	Where, OrderBy string
}

// Compile compiles q over cols, with id the SQL of the record's ID. The module
// runs SELECT ... WHERE <scope> AND <Where> ORDER BY <OrderBy> LIMIT q.Limit+1,
// with a.Values as the arguments after its own.
func Compile(q ontology.Query, cols Columns, id string, a *Args) (SQL, error) {
	filter, err := Where(q.Filter, cols, a)
	if err != nil {
		return SQL{}, err
	}
	match := Text(q, cols, a)
	orderBy, after, err := Order(q.Sort, q.After, cols, id, a)
	if err != nil {
		return SQL{}, err
	}
	return SQL{Where: filter + " AND " + match + " AND " + after, OrderBy: orderBy}, nil
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

func notAllowed(what, property string) error {
	return ontology.Fail(400, ontology.ErrFilterNotAllowed.Code, "this module doesn't "+what+" on "+property)
}

// Where compiles a filter, true when there's none. Values go only in
// placeholders.
func Where(f *ontology.Filter, cols Columns, a *Args) (string, error) {
	if f == nil {
		return "true", nil
	}
	if f.And != nil || f.Or != nil {
		group, join := f.And, " AND "
		if f.Or != nil {
			group, join = f.Or, " OR "
		}
		parts := make([]string, len(group))
		for i := range group {
			part, err := Where(&group[i], cols, a)
			if err != nil {
				return "", err
			}
			parts[i] = part
		}
		return "(" + strings.Join(parts, join) + ")", nil
	}
	col, ok := cols[f.Property]
	if !ok {
		return "", notAllowed("filter", f.Property)
	}
	switch f.Op {
	case ontology.Eq:
		return fmt.Sprintf("(%s = %s%s)", col.Expr, a.Add(f.Value), col.Cast), nil
	case ontology.Lt:
		return fmt.Sprintf("(%s < %s%s)", col.Expr, a.Add(f.Value), col.Cast), nil
	case ontology.Gt:
		return fmt.Sprintf("(%s > %s%s)", col.Expr, a.Add(f.Value), col.Cast), nil
	case ontology.Contains:
		s, _ := f.Value.(string)
		return fmt.Sprintf("(%s ILIKE '%%' || %s || '%%')", col.Expr, a.Add(likeEscaper.Replace(s))), nil
	case ontology.In, ontology.NotIn:
		values, _ := f.Value.([]any)
		cast := ""
		if col.Cast != "" {
			cast = col.Cast + "[]"
		}
		if f.Op == ontology.NotIn {
			return fmt.Sprintf("(%s IS NULL OR NOT (%s = ANY(%s%s)))", col.Expr, col.Expr, a.Add(array(values)), cast), nil
		}
		return fmt.Sprintf("(%s = ANY(%s%s))", col.Expr, a.Add(array(values)), cast), nil
	case ontology.Ne:
		return fmt.Sprintf("(%s IS DISTINCT FROM %s%s)", col.Expr, a.Add(f.Value), col.Cast), nil
	case ontology.Exists:
		if set, _ := f.Value.(bool); set {
			return fmt.Sprintf("(%s IS NOT NULL)", col.Expr), nil
		}
		return fmt.Sprintf("(%s IS NULL)", col.Expr), nil
	}
	return "", ontology.Fail(400, "invalid_request", "unknown op "+string(f.Op))
}

// array is a list of filter values as a slice Postgres takes.
func array(values []any) any {
	if len(values) == 0 {
		return []string{}
	}
	switch values[0].(type) {
	case int64:
		return typed[int64](values)
	case bool:
		return typed[bool](values)
	case time.Time:
		return typed[time.Time](values)
	}
	return typed[string](values)
}

func typed[T any](values []any) []T {
	out := make([]T, len(values))
	for i, v := range values {
		out[i], _ = v.(T)
	}
	return out
}

// Order is the ORDER BY for a sort, ending with id, and the condition for the
// page after a position, true when there's none.
func Order(s ontology.Sort, after *ontology.Position, cols Columns, id string, a *Args) (orderBy, cursor string, err error) {
	if s.Property == "" {
		if after != nil {
			return id, id + " > " + a.Add(after.ID), nil
		}
		return id, "true", nil
	}
	col, ok := cols[s.Property]
	if !ok || col.Unsorted {
		return "", "", notAllowed("sort", s.Property)
	}
	dir, cmp := "ASC", ">"
	if s.Desc {
		dir, cmp = "DESC", "<"
	}
	orderBy = fmt.Sprintf("%s %s, %s %s", col.sortExpr(), dir, id, dir)
	if after == nil {
		return orderBy, "true", nil
	}
	value := ""
	if after.Value == nil && col.Null != "" {
		value = col.Null
	} else {
		value = a.Add(after.Value) + col.Cast
	}
	return orderBy, fmt.Sprintf("((%s, %s) %s (%s, %s))", col.sortExpr(), id, cmp, value, a.Add(after.ID)), nil
}

// Text is the condition for q's free text: any of its TextSearch properties
// holds it, ignoring case. True when there's none, false when the module maps
// none of them.
func Text(q ontology.Query, cols Columns, a *Args) string {
	if q.Q == "" {
		return "true"
	}
	value := a.Add(likeEscaper.Replace(q.Q))
	var parts []string
	for _, name := range q.TextSearch {
		if col, ok := cols[name]; ok {
			parts = append(parts, fmt.Sprintf("(%s ILIKE '%%' || %s || '%%')", col.Expr, value))
		}
	}
	if len(parts) == 0 {
		return "false"
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}
