package ontology

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tactenai/t10-modkit/ids"
)

type agentKey struct{}

// IsAgent reports whether a call came through the agent tools, so a module's
// View or Search may treat it as an agent's.
func IsAgent(ctx context.Context) bool { v, _ := ctx.Value(agentKey{}).(bool); return v }

// Masked is what an agent sees in place of a sensitive value.
const Masked = "***"

// ActionState is one entry of an object's actions list.
type ActionState struct {
	Action  string `json:"action"`
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
	// Open, on an allowed action, names for an enum parameter the values that
	// can be taken on this object by this caller now.
	Open map[string][]string `json:"open,omitempty"`
	// Needs, on an action refused by its When, is what it needs.
	Needs *Needs `json:"needs,omitempty"`
}

// ObjectAnswer is one object as the routes and tools answer it.
type ObjectAnswer struct {
	Ref        string              `json:"ref"`
	Type       string              `json:"type"`
	Title      string              `json:"title"`
	Revision   int64               `json:"revision"`
	Properties map[string]any      `json:"properties"`
	Actions    []ActionState       `json:"actions"`
	Link       map[string]any      `json:"link,omitempty"`
	Sources    map[string][]string `json:"sources,omitempty"`
	// Titles names the objects its reference properties point at, where the
	// module can name them and the caller may see them.
	Titles map[string]string `json:"titles,omitempty"`
	// Links is set only in <prefix>_get's answer: each link's total and first
	// objects.
	Links map[string]LinkSummary `json:"links,omitempty"`
}

// LinkSummary is one link of an object as <prefix>_get shows it.
type LinkSummary struct {
	Total       int        `json:"total"`
	TotalCapped bool       `json:"total_capped,omitempty"`
	Objects     []LinkItem `json:"objects"`
	Error       string     `json:"error,omitempty"`
}

// LinkItem is one linked object in a LinkSummary.
type LinkItem struct {
	Ref   string         `json:"ref"`
	Title string         `json:"title,omitempty"`
	Link  map[string]any `json:"link,omitempty"`
}

// Resolved is one object in a resolve answer.
type Resolved struct {
	Ref     string        `json:"ref"`
	Type    string        `json:"type"`
	Title   string        `json:"title"`
	Actions []ActionState `json:"actions"`
}

// SearchAnswer is a page of objects.
type SearchAnswer struct {
	Objects    []ObjectAnswer `json:"objects"`
	NextCursor string         `json:"next_cursor,omitempty"`
	// Total is how many match in the caller's scope, whatever the page, up to
	// MaxTotal; TotalCapped says there are more.
	Total       int  `json:"total"`
	TotalCapped bool `json:"total_capped"`
	// Counts are the matches by each value of the search's count_by, only
	// when it has one.
	Counts []ValueCount `json:"counts,omitempty"`
}

// MaxTotal is where a search's total stops counting.
const MaxTotal = 1000

// ActionRequest is the body of validate and apply.
type ActionRequest struct {
	Object   string          `json:"object,omitempty"`
	Revision int64           `json:"revision,omitempty"`
	Params   json.RawMessage `json:"params,omitempty"`
}

// UndoRef is how an applied action is undone.
type UndoRef struct {
	ID        string    `json:"id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ApplyAnswer is what apply, confirm and undo answer.
type ApplyAnswer struct {
	Object *ObjectAnswer `json:"object"`
	Undo   *UndoRef      `json:"undo,omitempty"`
}

// UndoAnswer is an applied action as the person's list of what they can still
// undo shows it. Agent is set when an agent applied it through its _act tool.
type UndoAnswer struct {
	ID        string    `json:"id"`
	Action    string    `json:"action"`
	Object    string    `json:"object,omitempty"`
	Agent     string    `json:"agent,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// DoneAnswer is one thing an agent did for the person, as GET /v1/done shows
// it. UndoID and UndoExpiresAt are there while it can still be undone.
type DoneAnswer struct {
	ID            string     `json:"id"`
	Action        string     `json:"action"`
	Object        string     `json:"object,omitempty"`
	Agent         string     `json:"agent"`
	CreatedAt     time.Time  `json:"created_at"`
	UndoID        string     `json:"undo_id,omitempty"`
	UndoExpiresAt *time.Time `json:"undo_expires_at,omitempty"`
	// UndoneAt is when its undo finished; never there with UndoID.
	UndoneAt *time.Time `json:"undone_at,omitempty"`
}

// ProposalAnswer is a draft as the person's list shows it.
type ProposalAnswer struct {
	ID        string          `json:"id"`
	Action    string          `json:"action"`
	Object    string          `json:"object,omitempty"`
	Revision  int64           `json:"revision,omitempty"`
	Params    json.RawMessage `json:"params"`
	Agent     string          `json:"agent"`
	CreatedAt time.Time       `json:"created_at"`
	ExpiresAt time.Time       `json:"expires_at"`
	// Group is the batch it was drafted in, if it was.
	Group *ProposalGroup `json:"group,omitempty"`
}

// SplitRef splits <module>:<type>:<id>.
func SplitRef(ref string) (module, objectType, id string, ok bool) {
	parts := strings.SplitN(ref, ":", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

func (r *Registry[C]) ref(objectType, id string) string {
	return r.opts.Module + ":" + objectType + ":" + id
}

func (r *Registry[C]) objectType(name string) (*objectEntry[C], *Error) {
	t, ok := r.types[name]
	if !ok {
		return nil, withAllowed(Fail(http.StatusNotFound, "unknown_type", "the descriptor declares no type "+name), sortedKeys(r.types))
	}
	return t, nil
}

// unknownAction refuses an action the descriptor doesn't declare, naming the
// ones it does: for an agent, only those an agent may propose or take.
func (r *Registry[C]) unknownAction(ctx context.Context, name string) *Error {
	known := []string{}
	for _, n := range r.actionOrder {
		if !IsAgent(ctx) || r.actions[n].info.Agent != Never {
			known = append(known, n)
		}
	}
	return withAllowed(Fail(http.StatusNotFound, "unknown_action", "the descriptor declares no action "+name), known)
}

func (r *Registry[C]) states(ctx context.Context, c C, d Descriptor, objectType string, rec any) []ActionState {
	out := []ActionState{}
	view := r.viewOnce(ctx, c, objectType, rec)
	for _, name := range r.actionOrder {
		a := r.actions[name]
		if a.info.On != objectType {
			continue
		}
		out = append(out, r.state(ctx, c, d, name, a, rec, view))
	}
	return out
}

// viewOnce reads an object's view the first time it's needed, for the When
// checks of its actions.
func (r *Registry[C]) viewOnce(ctx context.Context, c C, objectType string, rec any) func() Object {
	var once sync.Once
	var o Object
	return func() Object {
		once.Do(func() {
			if t, ok := r.types[objectType]; ok && rec != nil {
				o = t.view(ctx, c, rec)
			}
		})
		return o
	}
}

// state is whether the caller may take an action on rec now: the permission,
// then the declared When on the caller's view, then the module's Available,
// then its Open, which leaves the action not allowed when a required
// parameter has no open value.
func (r *Registry[C]) state(ctx context.Context, c C, d Descriptor, name string, a *actionEntry[C], rec any, view func() Object) ActionState {
	if !r.opts.Can(c, a.info.Permission) {
		return ActionState{Action: name, Reason: "forbidden"}
	}
	if w := a.info.When; w != nil && a.info.On != "" {
		is, seen := view().Properties[w.Property].(string)
		if !seen {
			// A caller who can't see the property isn't told its value.
			return ActionState{Action: name, Reason: ErrWrongState.Code}
		}
		if !w.holds(is) {
			return ActionState{Action: name, Reason: ErrWrongState.Code, Needs: &Needs{Property: w.Property, Is: is, In: w.In, NotIn: w.NotIn}}
		}
	}
	if a.available != nil {
		if reason := a.available(ctx, c, rec); reason != "" {
			return ActionState{Action: name, Reason: reason}
		}
	}
	s := ActionState{Action: name, Allowed: true}
	if a.info.On == "" {
		return s
	}
	var moduleOpen map[string][]string
	if a.open != nil {
		moduleOpen = a.open(ctx, c, rec)
	}
	for _, param := range sortedKeys(a.info.Params) {
		p := a.info.Params[param]
		if p.Type != Enum {
			continue
		}
		var values []string
		closedToAgents := false
		if p.Transition != "" {
			values, closedToAgents = r.openTransitions(ctx, d, a.info.On, p.Transition, view(), moduleOpen, param)
		} else if v, ok := moduleOpen[param]; ok {
			values = v
		} else {
			continue
		}
		if len(values) == 0 && p.Required {
			if closedToAgents {
				return ActionState{Action: name, Reason: ErrNotAllowedForAgent.Code}
			}
			return ActionState{Action: name, Reason: ErrWrongState.Code}
		}
		if s.Open == nil {
			s.Open = map[string][]string{}
		}
		s.Open[param] = nonNil(slices.Clone(values))
	}
	return s
}

// openTransitions are the IDs of a property's transitions open on an object:
// its variant's, whose From holds the value the caller sees, narrowed to the
// module's Open for the parameter when it answers one. For an agent, those
// closed to agents are left out, and closedToAgents says some were.
func (r *Registry[C]) openTransitions(ctx context.Context, d Descriptor, objectType, property string, o Object, moduleOpen map[string][]string, param string) (open []string, closedToAgents bool) {
	open = []string{}
	value, seen := o.Properties[property].(string)
	if !seen {
		// A caller who can't see the property is offered no transition of it.
		return open, false
	}
	variant, _ := o.Properties[d.ObjectTypes[objectType].VariantBy].(string)
	narrowed, narrows := moduleOpen[param]
	for _, t := range d.TransitionsFrom(objectType, property, variant, value) {
		if narrows && !slices.Contains(narrowed, t.ID) || slices.Contains(open, t.ID) {
			continue
		}
		if t.Agent == Never && IsAgent(ctx) {
			closedToAgents = true
			continue
		}
		open = append(open, t.ID)
	}
	return open, closedToAgents
}

// transitionOf is the transition an ID names for an object's variant.
func transitionOf(d Descriptor, objectType, property, variant, id string) (Transition, bool) {
	for _, t := range d.Transitions(objectType)[property] {
		if t.ID == id && (t.Variant == "" || t.Variant == variant) {
			return t, true
		}
	}
	return Transition{}, false
}

// maskTitle is a title as an agent sees it: masked when its property is sensitive,
// such as a person's name.
func maskTitle(title string, p Property) string {
	if p.Sensitivity != "" && title != "" {
		return Masked
	}
	return title
}

// asError is a module's error as the contract's, through the module's own Errors.
func (r *Registry[C]) asError(err error) *Error {
	var e *Error
	if err != nil && !errors.As(err, &e) && r.opts.Errors != nil {
		err = r.opts.Errors(err)
	}
	return asError(err)
}

// mask replaces every sensitive value with Masked, for an agent.
func mask(values map[string]any, props map[string]Property) map[string]any {
	out := make(map[string]any, len(values))
	for k, v := range values {
		if props[k].Sensitivity != "" && v != nil {
			v = Masked
		}
		out[k] = v
	}
	return out
}

func (r *Registry[C]) answer(ctx context.Context, c C, d Descriptor, objectType string, rec any) ObjectAnswer {
	t := r.types[objectType]
	o := t.view(ctx, c, rec)
	props := o.Properties
	if props == nil {
		props = map[string]any{}
	}
	title := o.Title
	all := d.Properties(objectType)
	props = dropOtherVariants(props, all, t.info.VariantBy)
	if IsAgent(ctx) {
		props = mask(props, all)
		title = maskTitle(title, all[t.info.Title])
	}
	return ObjectAnswer{Ref: r.ref(objectType, o.ID), Type: objectType, Title: title, Revision: o.Revision, Properties: props, Actions: r.states(ctx, c, d, objectType, rec)}
}

// dropOtherVariants leaves out the properties of variants the object isn't.
func dropOtherVariants(values map[string]any, props map[string]Property, variantBy string) map[string]any {
	if variantBy == "" {
		return values
	}
	is, _ := values[variantBy].(string)
	out := make(map[string]any, len(values))
	for k, v := range values {
		if variant := props[k].Variant; variant != "" && variant != is {
			continue
		}
		out[k] = v
	}
	return out
}

// leanActions is an agent's actions list in a search or link answer: only
// what the person may do now, among what an agent may propose or act on.
func (r *Registry[C]) leanActions(states []ActionState) []ActionState {
	out := []ActionState{}
	for _, s := range states {
		if s.Allowed && r.actions[s.Action].info.Agent != Never {
			out = append(out, s)
		}
	}
	return out
}

// agentActions is an agent's actions list in a get answer: every action an
// agent may propose or act on, with whether it's allowed now and why not.
func (r *Registry[C]) agentActions(states []ActionState) []ActionState {
	out := []ActionState{}
	for _, s := range states {
		if r.actions[s.Action].info.Agent != Never {
			out = append(out, s)
		}
	}
	return out
}

// fillTitles names the objects the answers' reference properties point at:
// the module's own through their type's Get, as the caller may see them, and
// other modules' through the module's Titles. What can't be named is left out.
func (r *Registry[C]) fillTitles(ctx context.Context, c C, d Descriptor, answers []*ObjectAnswer) {
	var own, other []string
	seen := map[string]bool{}
	for _, a := range answers {
		props := d.Properties(a.Type)
		for name, v := range a.Properties {
			ref, ok := v.(string)
			if !ok || props[name].Type != Ref || seen[ref] {
				continue
			}
			module, _, _, ok := SplitRef(ref)
			if !ok {
				continue
			}
			seen[ref] = true
			if module == r.opts.Module {
				own = append(own, ref)
			} else {
				other = append(other, ref)
			}
		}
	}
	titles := r.titlesOf(ctx, c, d, own, other)
	for _, a := range answers {
		for _, v := range a.Properties {
			if ref, ok := v.(string); ok && titles[ref] != "" {
				if a.Titles == nil {
					a.Titles = map[string]string{}
				}
				a.Titles[ref] = titles[ref]
			}
		}
	}
}

// titlesOf names own references through Get and others through Titles.
func (r *Registry[C]) titlesOf(ctx context.Context, c C, d Descriptor, own, other []string) map[string]string {
	titles := map[string]string{}
	for _, ref := range own {
		_, objectType, id, _ := SplitRef(ref)
		t, ok := r.types[objectType]
		if !ok {
			continue
		}
		rec, err := t.get(ctx, c, id)
		if err != nil {
			continue
		}
		title := t.view(ctx, c, rec).Title
		if IsAgent(ctx) {
			title = maskTitle(title, d.Properties(objectType)[t.info.Title])
		}
		if title != "" {
			titles[ref] = title
		}
	}
	if len(other) > 0 && r.opts.Titles != nil {
		for ref, title := range r.opts.Titles(ctx, c, other) {
			if title != "" && slices.Contains(other, ref) {
				titles[ref] = title
			}
		}
	}
	return titles
}

func (r *Registry[C]) describe(ctx context.Context, c C) (Descriptor, *Error) {
	d, err := r.Describe(ctx, c)
	if err != nil {
		return Descriptor{}, r.asError(err)
	}
	return d, nil
}

// GetObject answers one object, with the sources of a derived property when
// sources names one.
func (r *Registry[C]) GetObject(ctx context.Context, c C, objectType, id, sources string) (ObjectAnswer, error) {
	t, e := r.objectType(objectType)
	if e != nil {
		return ObjectAnswer{}, e
	}
	if sources != "" && !t.info.Properties[sources].Sources {
		return ObjectAnswer{}, invalid("%s.%s has no sources", objectType, sources)
	}
	d, e := r.describe(ctx, c)
	if e != nil {
		return ObjectAnswer{}, e
	}
	rec, err := t.get(ctx, c, id)
	if err != nil {
		return ObjectAnswer{}, r.asError(err)
	}
	out := r.answer(ctx, c, d, objectType, rec)
	r.fillTitles(ctx, c, d, []*ObjectAnswer{&out})
	if IsAgent(ctx) {
		out.Actions = r.agentActions(out.Actions)
	}
	if sources != "" {
		refs, err := t.sources(ctx, c, rec, sources)
		if err != nil {
			return ObjectAnswer{}, r.asError(err)
		}
		out.Sources = map[string][]string{sources: nonNil(refs)}
	}
	return out, nil
}

// Search answers a page of objects for a search body.
func (r *Registry[C]) Search(ctx context.Context, c C, objectType string, body []byte) (SearchAnswer, error) {
	t, e := r.objectType(objectType)
	if e != nil {
		return SearchAnswer{}, e
	}
	d, e := r.describe(ctx, c)
	if e != nil {
		return SearchAnswer{}, e
	}
	props := d.Properties(objectType)
	body, e = withNamed(objectType, t.info.Searches, body)
	if e != nil {
		return SearchAnswer{}, e
	}
	q, e := DecodeSearch(body, props, SearchRules{DefaultSort: t.defaultSort, Agent: IsAgent(ctx), TextSearch: t.info.TextSearch,
		Ops: t.ops, User: r.opts.Who(c).User, CountBy: t.info.CountBy})
	if e != nil {
		return SearchAnswer{}, e
	}
	if q.Limit == 0 {
		// Only the counts: no page, and a total with them.
		out := SearchAnswer{Objects: []ObjectAnswer{}}
		var err error
		if out.Total, err = r.count(ctx, c, t, q); err != nil {
			return SearchAnswer{}, r.asError(err)
		}
		if out.Counts, err = r.countBy(ctx, c, t, q, props[q.CountBy]); err != nil {
			return SearchAnswer{}, r.asError(err)
		}
		out.TotalCapped = out.Total > MaxTotal
		out.Total = min(out.Total, MaxTotal)
		return out, nil
	}
	rows, err := t.search(ctx, c, q)
	if err != nil {
		return SearchAnswer{}, r.asError(err)
	}
	out := SearchAnswer{Objects: []ObjectAnswer{}}
	more := len(rows) > q.Limit
	if more {
		rows = rows[:q.Limit]
	}
	var last Object
	for _, rec := range rows {
		o := r.answer(ctx, c, d, objectType, rec)
		if IsAgent(ctx) {
			o.Actions = r.leanActions(o.Actions)
		}
		out.Objects = append(out.Objects, o)
		last = t.view(ctx, c, rec)
	}
	r.fillTitles(ctx, c, d, pointers(out.Objects))
	if more {
		var value any
		if q.Sort.Property != "" {
			value = last.Properties[q.Sort.Property]
		}
		out.NextCursor = encodeCursor(q.Sort, value, last.ID)
	}
	if q.After == nil && !more {
		out.Total = len(out.Objects)
	} else if out.Total, err = r.count(ctx, c, t, q); err != nil {
		return SearchAnswer{}, r.asError(err)
	}
	if q.CountBy != "" {
		if out.Counts, err = r.countBy(ctx, c, t, q, props[q.CountBy]); err != nil {
			return SearchAnswer{}, r.asError(err)
		}
	}
	out.TotalCapped = out.Total > MaxTotal
	out.Total = min(out.Total, MaxTotal)
	return out, nil
}

// withNamed expands a search body's named into the type's named search: the
// named body's filter and the call's under and, and the call's sort, q, limit,
// count_by and cursor in place of the named body's. A body without named is
// answered as it is.
func withNamed(objectType string, searches map[string]NamedSearch, raw []byte) ([]byte, *Error) {
	call := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &call) != nil {
		return raw, nil // DecodeSearch says what's wrong with it
	}
	nameRaw, ok := call["named"]
	if !ok {
		return raw, nil
	}
	var name string
	_ = json.Unmarshal(nameRaw, &name)
	s, found := searches[name]
	if !found {
		return nil, withAllowed(Fail(http.StatusBadRequest, "unknown_search", fmt.Sprintf("%s has no search named %q", objectType, name)), sortedKeys(searches))
	}
	delete(call, "named")
	out := map[string]json.RawMessage{}
	_ = json.Unmarshal(s.Body, &out)
	for k, v := range call {
		if k == "filter" && len(out["filter"]) > 0 {
			out["filter"], _ = json.Marshal(map[string]any{"and": []json.RawMessage{out["filter"], v}})
			continue
		}
		out[k] = v
	}
	merged, _ := json.Marshal(out)
	return merged, nil
}

// ValueCount is how many matches of a search have one value of its count_by
// property, Value nil for those with none. Count stops at MaxTotal, with Capped.
type ValueCount struct {
	Value  any  `json:"value"`
	Count  int  `json:"count"`
	Capped bool `json:"capped,omitempty"`
}

// countBy counts a search's matches by each value of its count_by property,
// and those with no value, through the type's Count, leaving out values with
// none. DecodeSearch has checked that the type can count and takes exists.
func (r *Registry[C]) countBy(ctx context.Context, c C, t *objectEntry[C], q Query, p Property) ([]ValueCount, error) {
	conds := []Filter{}
	for _, v := range CountValues(p) {
		conds = append(conds, Filter{Property: q.CountBy, Op: Eq, Value: v})
	}
	conds = append(conds, Filter{Property: q.CountBy, Op: Exists, Value: false})
	out := []ValueCount{}
	for _, cond := range conds {
		sub := q
		sub.After = nil
		if q.Filter == nil {
			sub.Filter = &cond
		} else {
			sub.Filter = &Filter{And: []Filter{*q.Filter, cond}}
		}
		n, err := t.count(ctx, c, sub, MaxTotal+1)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			continue
		}
		vc := ValueCount{Value: cond.Value, Count: min(n, MaxTotal), Capped: n > MaxTotal}
		if cond.Op == Exists {
			vc.Value = nil
		}
		out = append(out, vc)
	}
	return out, nil
}

// count is how many records match a search in the caller's scope, up to one
// past MaxTotal: the type's Count, or else its Search paged from the start.
func (r *Registry[C]) count(ctx context.Context, c C, t *objectEntry[C], q Query) (int, error) {
	q.After = nil
	if t.count != nil {
		return t.count(ctx, c, q, MaxTotal+1)
	}
	q.Limit = MaxTotal
	rows, err := t.search(ctx, c, q)
	return len(rows), err
}

func pointers(objects []ObjectAnswer) []*ObjectAnswer {
	out := make([]*ObjectAnswer, len(objects))
	for i := range objects {
		out[i] = &objects[i]
	}
	return out
}

type linkCursor struct {
	Link string `json:"l"`
	ID   string `json:"id"`
}

// Follow answers a page of a link's objects, under the same scope and masking.
func (r *Registry[C]) Follow(ctx context.Context, c C, objectType, id, link string, limit int, cursor string) (SearchAnswer, error) {
	t, e := r.objectType(objectType)
	if e != nil {
		return SearchAnswer{}, e
	}
	l, ok := t.info.Links[link]
	if !ok {
		return SearchAnswer{}, withAllowed(Fail(http.StatusNotFound, "unknown_link", objectType+" declares no link "+link), sortedKeys(t.info.Links))
	}
	if limit == 0 {
		limit = DefaultLimit
	}
	if limit < 1 || limit > MaxLimit {
		return SearchAnswer{}, invalid("limit is from 1 to %d", MaxLimit)
	}
	p := Page{Limit: limit}
	if cursor != "" {
		raw, err := decodeBase64JSON[linkCursor](cursor)
		if err != nil || raw.Link != link || raw.ID == "" {
			return SearchAnswer{}, invalid("the cursor isn't one this module issued for this link")
		}
		p.After = raw.ID
	}
	d, e := r.describe(ctx, c)
	if e != nil {
		return SearchAnswer{}, e
	}
	rec, err := t.get(ctx, c, id)
	if err != nil {
		return SearchAnswer{}, r.asError(err)
	}
	rows, err := t.follow(ctx, c, rec, link, p)
	if err != nil {
		return SearchAnswer{}, r.asError(err)
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	linkProps := d.LinkProperties(objectType, link)
	module, target, _ := strings.Cut(l.To, ":")
	out := SearchAnswer{Objects: []ObjectAnswer{}}
	var foreign []string
	if module != r.opts.Module {
		for _, row := range rows {
			foreign = append(foreign, row.Ref)
		}
	}
	names := r.titlesOf(ctx, c, d, nil, foreign)
	for _, row := range rows {
		values := row.Link
		if IsAgent(ctx) {
			values = mask(values, linkProps)
		}
		if module != r.opts.Module {
			out.Objects = append(out.Objects, ObjectAnswer{Ref: row.Ref, Type: target, Title: names[row.Ref], Properties: map[string]any{}, Actions: []ActionState{}, Link: values})
			continue
		}
		linked, err := r.types[target].get(ctx, c, row.ID)
		if err != nil {
			if e := r.asError(err); !errors.Is(e, ErrNotFound) {
				return SearchAnswer{}, e
			}
			continue
		}
		o := r.answer(ctx, c, d, target, linked)
		if IsAgent(ctx) {
			o.Actions = r.leanActions(o.Actions)
		}
		o.Link = values
		out.Objects = append(out.Objects, o)
	}
	r.fillTitles(ctx, c, d, pointers(out.Objects))
	if more && len(rows) > 0 {
		last := rows[len(rows)-1]
		after := last.ID
		if after == "" {
			after = last.Ref
		}
		out.NextCursor = encodeBase64JSON(linkCursor{Link: link, ID: after})
	}
	if p.After == "" && !more {
		out.Total = len(out.Objects)
	} else {
		all, err := t.follow(ctx, c, rec, link, Page{Limit: MaxTotal})
		if err != nil {
			return SearchAnswer{}, r.asError(err)
		}
		out.Total = len(all)
	}
	out.TotalCapped = out.Total > MaxTotal
	out.Total = min(out.Total, MaxTotal)
	return out, nil
}

// LinkLimit is how many objects of each link <prefix>_get shows.
const LinkLimit = 5

// linkSummaries are an object's links as <prefix>_get shows them: each link's
// total and first objects, read concurrently. A link that fails says so.
func (r *Registry[C]) linkSummaries(ctx context.Context, c C, objectType, id string) map[string]LinkSummary {
	links := r.types[objectType].info.Links
	if len(links) == 0 {
		return nil
	}
	out := make(map[string]LinkSummary, len(links))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name := range links {
		wg.Add(1)
		go func() {
			defer wg.Done()
			page, err := r.Follow(ctx, c, objectType, id, name, LinkLimit, "")
			s := LinkSummary{Objects: []LinkItem{}}
			if err != nil {
				s.Error = asError(r.asError(err)).Code
			} else {
				s.Total, s.TotalCapped = page.Total, page.TotalCapped
				for _, o := range page.Objects {
					s.Objects = append(s.Objects, LinkItem{Ref: o.Ref, Title: o.Title, Link: o.Link})
				}
			}
			mu.Lock()
			out[name] = s
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// Resolve answers the references the caller can see, in the order given, and
// leaves out the rest with no error.
func (r *Registry[C]) Resolve(ctx context.Context, c C, refs []string) ([]Resolved, error) {
	if len(refs) > MaxLimit {
		return nil, invalid("resolve takes at most %d references", MaxLimit)
	}
	out := []Resolved{}
	d, e := r.describe(ctx, c)
	if e != nil {
		return nil, e
	}
	for _, ref := range refs {
		module, objectType, id, ok := SplitRef(ref)
		t, known := r.types[objectType]
		if !ok || module != r.opts.Module || !known {
			continue
		}
		rec, err := t.get(ctx, c, id)
		if err != nil {
			if e := r.asError(err); !errors.Is(e, ErrNotFound) {
				return nil, e
			}
			continue
		}
		o := t.view(ctx, c, rec)
		if IsAgent(ctx) {
			o.Title = maskTitle(o.Title, d.Properties(objectType)[t.info.Title])
		}
		out = append(out, Resolved{Ref: ref, Type: objectType, Title: o.Title, Actions: r.states(ctx, c, d, objectType, rec)})
	}
	return out, nil
}

type prepared[C any] struct {
	name    string
	action  *actionEntry[C]
	rec     any
	view    Object
	current int64
	params  map[string]any
	// transition is the one its transition parameter picked, which apply
	// must leave its property at.
	transition         *Transition
	transitionProperty string
}

// prepare checks an action as validate and apply do. A refusal of the whole
// request (unknown action, invisible object) is the *Error; the rest are field
// errors, with Param "" for forbidden, wrong_state and stale_revision.
func (r *Registry[C]) prepare(ctx context.Context, c C, name string, req ActionRequest, needRevision bool) (*prepared[C], []FieldError, *Error) {
	a, ok := r.actions[name]
	if !ok {
		return nil, nil, r.unknownAction(ctx, name)
	}
	p := &prepared[C]{name: name, action: a}
	if a.info.On != "" {
		module, objectType, id, ok := SplitRef(req.Object)
		if !ok || module != r.opts.Module || objectType != a.info.On {
			return nil, nil, invalid("object must be a %s:%s reference", r.opts.Module, a.info.On)
		}
		rec, err := r.types[objectType].get(ctx, c, id)
		if err != nil {
			return nil, nil, r.asError(err)
		}
		p.rec = rec
		p.view = r.types[objectType].view(ctx, c, rec)
		p.current = p.view.Revision
	} else if req.Object != "" {
		return nil, nil, invalid("%s creates an object, so it takes no object", name)
	}
	// A stale revision is told first, with the current one: the caller re-reads
	// before anything else.
	if a.info.On != "" && req.Revision != 0 && req.Revision != p.current {
		current := p.current
		return p, []FieldError{{Code: ErrStaleRevision.Code, Revision: &current}}, nil
	}
	d, e := r.describe(ctx, c)
	if e != nil {
		return nil, nil, e
	}
	s := r.state(ctx, c, d, name, a, p.rec, func() Object { return p.view })
	if !s.Allowed {
		return p, []FieldError{{Code: s.Reason, Needs: s.Needs}}, nil
	}
	declared := d.Params(name)
	params, errs := decodeParams(req.Params, declared)
	p.params = params
	if a.info.On != "" {
		variantBy := r.types[a.info.On].info.VariantBy
		variant, _ := p.view.Properties[variantBy].(string)
		for _, param := range sortedKeys(a.info.Params) {
			prop := a.info.Params[param].Transition
			id, ok := params[param].(string)
			if prop == "" || !ok {
				continue
			}
			t, found := transitionOf(d, a.info.On, prop, variant, id)
			if found && t.Agent == Never && IsAgent(ctx) {
				// Closed to agents, whatever the action's tier.
				return nil, nil, ErrNotAllowedForAgent
			}
			if found {
				p.transition, p.transitionProperty = &t, prop
			}
		}
		for i, f := range errs {
			if f.Code != "not_allowed" {
				continue
			}
			if open, ok := s.Open[f.Param]; ok {
				// What is open on this object is what would fit.
				errs[i].Allowed, errs[i].AllowedCapped = capAllowed(open)
			} else if variantBy != "" {
				errs[i].Allowed, errs[i].AllowedCapped = capAllowed(d.VariantValues(a.info.On, f.Param, variant, declared[f.Param].Values))
			}
		}
		// A declared value that isn't open on this object is refused before the
		// module's own checks.
		for _, param := range sortedKeys(s.Open) {
			if v, ok := params[param].(string); ok && !slices.Contains(s.Open[param], v) {
				f := FieldError{Param: param, Code: "not_allowed"}
				f.Allowed, f.AllowedCapped = capAllowed(s.Open[param])
				errs = append(errs, f)
				delete(params, param)
			}
		}
		if req.Revision == 0 && needRevision {
			errs = append(errs, FieldError{Param: "revision", Code: "required"})
		}
	}
	if len(errs) == 0 && a.validate != nil {
		errs = append(errs, a.validate(ctx, c, p.rec, Input{Params: params, Revision: req.Revision})...)
	}
	return p, errs, nil
}

// refusal turns prepare's field errors into apply's answer.
func refusal(errs []FieldError) *Error {
	if len(errs) == 1 && errs[0].Param == "" {
		return reasonError(errs[0])
	}
	e := Fail(http.StatusBadRequest, "invalid_params", "")
	e.Errors = errs
	return e
}

// Validate checks an action and changes nothing.
func (r *Registry[C]) Validate(ctx context.Context, c C, name string, req ActionRequest) ([]FieldError, error) {
	_, errs, e := r.prepare(ctx, c, name, req, false)
	if e != nil {
		return nil, e
	}
	return nonNil(errs), nil
}

func requestHash(name string, req ActionRequest, params map[string]any) string {
	canonical, _ := json.Marshal(struct {
		Action   string         `json:"a"`
		Object   string         `json:"o"`
		Revision int64          `json:"r"`
		Params   map[string]any `json:"p"`
	}{name, req.Object, req.Revision, params})
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}

// replayScope is the action every key is kept under: a key covers the module,
// not one action, so the same key on another action is idempotency_conflict.
const replayScope = "*"

// Apply runs an action for the caller. via is person, agent or proposal.
func (r *Registry[C]) Apply(ctx context.Context, c C, name string, req ActionRequest, in Input) (ApplyAnswer, error) {
	a, ok := r.actions[name]
	if ok && a.info.Idempotent && in.IdempotencyKey == "" {
		return ApplyAnswer{}, Fail(http.StatusBadRequest, "idempotency_key_required", name+" needs an Idempotency-Key")
	}
	who := r.opts.Who(c)
	// Any action given a key replays its answer for it, so an agent's retry of
	// a non-idempotent action never applies it twice.
	keyed := ok && in.IdempotencyKey != "" && r.opts.Undo != nil
	if keyed {
		kept, found, err := r.opts.Undo.GetReplay(ctx, who.Tenant, who.User, replayScope, in.IdempotencyKey)
		if err != nil {
			return ApplyAnswer{}, r.asError(err)
		}
		if found {
			return r.replay(ctx, c, name, req, kept)
		}
	}
	p, errs, e := r.prepare(ctx, c, name, req, true)
	if e != nil {
		return ApplyAnswer{}, e
	}
	if len(errs) > 0 {
		// A retry that looked for its key before the first request claimed it
		// sees the revision that request just changed: it answers as a replay.
		if keyed && errs[0].Code == ErrStaleRevision.Code {
			if kept, found, err := r.opts.Undo.GetReplay(ctx, who.Tenant, who.User, replayScope, in.IdempotencyKey); err == nil && found {
				return r.replay(ctx, c, name, req, kept)
			}
		}
		return ApplyAnswer{}, refusal(errs)
	}
	in.Params, in.Revision = p.params, req.Revision
	hash := requestHash(name, req, p.params)
	// The key is claimed before the action runs, so a retry that arrives while
	// this one is still running can't apply it a second time.
	if keyed {
		kept, reserved, err := r.opts.Undo.ReserveReplay(ctx, Replay{Tenant: who.Tenant, User: who.User, Action: replayScope, Key: in.IdempotencyKey, Hash: hash})
		if err != nil {
			return ApplyAnswer{}, r.asError(err)
		}
		if !reserved {
			return r.replay(ctx, c, name, req, kept)
		}
	}
	res, err := p.action.apply(ctx, c, p.rec, in)
	if err != nil {
		// Nothing changed, so the key is free for a retry.
		if keyed {
			_ = r.opts.Undo.ReleaseReplay(context.WithoutCancel(ctx), who.Tenant, who.User, replayScope, in.IdempotencyKey)
		}
		return ApplyAnswer{}, r.staleWithRevision(ctx, c, a.info.On, req.Object, r.asError(err))
	}
	// From here the change is made: a failure keeps the key claimed, and a
	// retry with it answers request_in_progress instead of applying again.
	// Type and ID default to the object acted on, as Result says.
	if res.Type == "" {
		res.Type = a.info.On
		if res.ID == "" && req.Object != "" {
			_, _, res.ID, _ = SplitRef(req.Object)
		}
	}
	out := ApplyAnswer{Object: r.changed(ctx, c, res.Type, res.ID)}
	// A transition leaves its property at its To. The change is made, so this
	// detects a module's bug rather than guarding against it.
	if t := p.transition; t != nil && out.Object != nil && res.Type == a.info.On {
		if got, ok := out.Object.Properties[p.transitionProperty]; ok && got != t.To {
			problem := fmt.Sprintf("%s: transition %q left %s at %v, not %q", name, t.ID, p.transitionProperty, got, t.To)
			r.report(ctx, who.Tenant, []string{problem})
			return ApplyAnswer{}, Fail(http.StatusInternalServerError, "transition_not_held", problem)
		}
	}
	if a.info.Undo {
		payload, err := json.Marshal(res.Undo)
		if err != nil {
			return ApplyAnswer{}, r.asError(err)
		}
		now := r.opts.Now()
		entry := UndoEntry{ID: ids.New("undo"), Tenant: who.Tenant, User: who.User, Action: name, Object: r.ref(res.Type, res.ID),
			Payload: payload, CreatedAt: now, ExpiresAt: now.Add(a.window)}
		if in.Via == "agent" {
			entry.Agent = in.Agent
		}
		if err := r.opts.Undo.SaveUndo(ctx, entry); err != nil {
			return ApplyAnswer{}, r.asError(err)
		}
		out.Undo = &UndoRef{ID: entry.ID, ExpiresAt: entry.ExpiresAt}
	}
	if in.Via == "agent" && r.opts.Undo != nil {
		done := DoneEntry{ID: ids.New("done"), Tenant: who.Tenant, User: who.User, Action: name, Object: r.ref(res.Type, res.ID),
			Agent: in.Agent, CreatedAt: r.opts.Now()}
		if out.Undo != nil {
			done.UndoID = out.Undo.ID
		}
		if err := r.opts.Undo.SaveDone(ctx, done); err != nil {
			return ApplyAnswer{}, r.asError(err)
		}
	}
	if keyed {
		encoded, _ := json.Marshal(out)
		if err := r.opts.Undo.FinishReplay(ctx, Replay{Tenant: who.Tenant, User: who.User, Action: replayScope, Key: in.IdempotencyKey, Hash: hash, Answer: encoded}); err != nil {
			return ApplyAnswer{}, r.asError(err)
		}
	}
	return out, nil
}

// staleWithRevision adds the object's current revision to a stale_revision the
// module's own command answered, which it found after prepare read it.
func (r *Registry[C]) staleWithRevision(ctx context.Context, c C, objectType, ref string, e *Error) *Error {
	if !errors.Is(e, ErrStaleRevision) || e.Revision != nil || objectType == "" {
		return e
	}
	_, _, id, _ := SplitRef(ref)
	rec, err := r.types[objectType].get(ctx, c, id)
	if err != nil {
		return e
	}
	out := *e
	current := r.types[objectType].view(ctx, c, rec).Revision
	out.Revision = &current
	return &out
}

// changed is the object an apply or undo answers, read again. It is left out
// when the read or the descriptor fails: without the descriptor an agent's
// answer couldn't be masked, and the change is made either way.
func (r *Registry[C]) changed(ctx context.Context, c C, objectType, id string) *ObjectAnswer {
	t, ok := r.types[objectType]
	if !ok || id == "" {
		return nil
	}
	rec, err := t.get(ctx, c, id)
	if err != nil {
		return nil
	}
	d, err := r.Describe(ctx, c)
	if err != nil {
		return nil
	}
	o := r.answer(ctx, c, d, objectType, rec)
	return &o
}

// replay answers a kept answer after checking the person's current rights
// again, and refuses the same key with another body.
func (r *Registry[C]) replay(ctx context.Context, c C, name string, req ActionRequest, kept Replay) (ApplyAnswer, error) {
	a := r.actions[name]
	// The body first, since the key may have been used for another action: the
	// hash names the action, so another one is idempotency_conflict.
	d, e := r.describe(ctx, c)
	if e != nil {
		return ApplyAnswer{}, e
	}
	params, _ := decodeParams(req.Params, d.Params(name))
	if requestHash(name, req, params) != kept.Hash {
		return ApplyAnswer{}, Fail(http.StatusConflict, "idempotency_conflict", "this key was used with another body")
	}
	if !r.opts.Can(c, a.info.Permission) {
		return ApplyAnswer{}, ErrForbidden
	}
	if a.info.On != "" {
		_, objectType, id, _ := SplitRef(req.Object)
		if _, err := r.types[a.info.On].get(ctx, c, id); err != nil || objectType != a.info.On {
			return ApplyAnswer{}, ErrNotFound
		}
	}
	if kept.Answer == nil {
		return ApplyAnswer{}, ErrRequestInProgress
	}
	var out ApplyAnswer
	if err := json.Unmarshal(kept.Answer, &out); err != nil {
		return ApplyAnswer{}, r.asError(err)
	}
	return out, nil
}

// Undo undoes an applied action, for the person it was applied for only.
func (r *Registry[C]) Undo(ctx context.Context, c C, id string) (ApplyAnswer, error) {
	return r.undo(ctx, c, id, "")
}

// UndoForAgent undoes, for the person, an action an agent applied for them
// through <prefix>_act; anything else, such as what they applied themselves,
// is ErrNotFound. agent names the agent undoing it, for the audit.
func (r *Registry[C]) UndoForAgent(ctx context.Context, c C, id, agent string) (ApplyAnswer, error) {
	return r.undo(ctx, c, id, agent)
}

func (r *Registry[C]) undo(ctx context.Context, c C, id, agent string) (ApplyAnswer, error) {
	who := r.opts.Who(c)
	if r.opts.Undo == nil {
		return ApplyAnswer{}, ErrNotFound
	}
	entry, err := r.opts.Undo.GetUndo(ctx, who.Tenant, id)
	if err != nil || entry.User != who.User || (agent != "" && entry.Agent == "") {
		return ApplyAnswer{}, ErrNotFound
	}
	a, ok := r.actions[entry.Action]
	if !ok || a.revert == nil {
		return ApplyAnswer{}, ErrNotFound
	}
	if entry.Reverted {
		return ApplyAnswer{}, ErrUndone
	}
	// An undo that started and never finished (interrupted, or still running) is
	// run again, past its window too: Revert writes its change at most once.
	started := false
	if !entry.Undone {
		if !r.opts.Now().Before(entry.ExpiresAt) {
			return ApplyAnswer{}, Fail(http.StatusConflict, "undo_expired", "the time to undo it has run out")
		}
		err := r.opts.Undo.SetUndone(ctx, who.Tenant, id, true)
		if err != nil && !errors.Is(err, ErrUndone) {
			return ApplyAnswer{}, r.asError(err)
		}
		started = err == nil
	}
	res, err := a.revert(ctx, c, Undoing{ID: entry.ID, Object: entry.Object, Payload: entry.Payload, Agent: agent})
	if errors.Is(err, ErrUndone) {
		// Its change was written before: the undo is done.
		_ = r.opts.Undo.FinishUndo(context.WithoutCancel(ctx), who.Tenant, id)
		return ApplyAnswer{}, ErrUndone
	}
	if err != nil {
		if started {
			_ = r.opts.Undo.SetUndone(context.WithoutCancel(ctx), who.Tenant, id, false)
		}
		return ApplyAnswer{}, r.asError(err)
	}
	if err := r.opts.Undo.FinishUndo(ctx, who.Tenant, id); err != nil {
		return ApplyAnswer{}, r.asError(err)
	}
	_, objectType, objectID, _ := SplitRef(entry.Object)
	if res.Type != "" {
		objectType, objectID = res.Type, res.ID
	}
	return ApplyAnswer{Object: r.changed(ctx, c, objectType, objectID)}, nil
}

// Propose stores a draft for the person an agent acts for, when the action's
// tier allows it and its params validate. It changes nothing else.
func (r *Registry[C]) Propose(ctx context.Context, c C, agent, name string, req ActionRequest) (Proposal, []FieldError, error) {
	draft, errs, err := r.draft(ctx, c, agent, name, req)
	if err != nil || len(errs) > 0 {
		return Proposal{}, errs, err
	}
	if err := r.opts.Proposals.CreateProposal(ctx, draft, ProposalLimit, r.opts.Now()); err != nil {
		return Proposal{}, nil, r.asError(err)
	}
	return draft, nil, nil
}

// draft checks one proposal as validate does and builds the draft, storing nothing.
func (r *Registry[C]) draft(ctx context.Context, c C, agent, name string, req ActionRequest) (Proposal, []FieldError, error) {
	a, ok := r.actions[name]
	if !ok {
		return Proposal{}, nil, r.unknownAction(ctx, name)
	}
	if a.info.Agent != Propose && a.info.Agent != Undoable {
		return Proposal{}, nil, ErrNotAllowedForAgent
	}
	p, errs, e := r.prepare(ctx, c, name, req, false)
	if e != nil {
		return Proposal{}, nil, e
	}
	if len(errs) > 0 {
		if len(errs) == 1 && errs[0].Param == "" {
			return Proposal{}, nil, reasonError(errs[0])
		}
		return Proposal{}, errs, nil
	}
	params, _ := json.Marshal(p.params)
	who := r.opts.Who(c)
	now := r.opts.Now()
	return Proposal{ID: ids.New("proposal"), Tenant: who.Tenant, User: who.User, Agent: agent, Action: name, Object: req.Object,
		Revision: p.current, Params: params, State: "open", CreatedAt: now, ExpiresAt: now.Add(ProposalLife)}, nil, nil
}

// BatchDraft is one draft of a batch: its action and request.
type BatchDraft struct {
	Action string          `json:"action"`
	Object string          `json:"object,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Batch limits: a batch holds MinBatch to MaxBatch drafts, under a title of
// at most MaxBatchTitle characters.
const (
	MinBatch      = 2
	MaxBatch      = 20
	MaxBatchTitle = 200
)

// ProposeBatch checks every draft of a batch as Propose does, and stores them
// as one group only when all are valid and the person has room for all of
// them; otherwise it stores none, and a refusal lists each refused draft by
// its index. Drafts are made a second apart, so a group's order holds.
func (r *Registry[C]) ProposeBatch(ctx context.Context, c C, agent, title string, batch []BatchDraft) (ProposalGroup, []Proposal, error) {
	if n := utf8.RuneCountInString(strings.TrimSpace(title)); n == 0 || n > MaxBatchTitle || len(batch) < MinBatch || len(batch) > MaxBatch {
		return ProposalGroup{}, nil, Fail(http.StatusBadRequest, "invalid_arguments", fmt.Sprintf("a batch has a title of 1 to %d characters and %d to %d drafts", MaxBatchTitle, MinBatch, MaxBatch))
	}
	group := ProposalGroup{ID: ids.New("group"), Title: strings.TrimSpace(title)}
	var drafts []Proposal
	var refused []DraftError
	for i, b := range batch {
		d, errs, err := r.draft(ctx, c, agent, b.Action, ActionRequest{Object: b.Object, Params: b.Params})
		if err == nil && len(errs) > 0 {
			err = refusal(errs)
		}
		if err != nil {
			e := asError(r.asError(err))
			refused = append(refused, DraftError{Index: i, Code: e.Code, Message: e.Message, Errors: e.Errors, Revision: e.Revision, Needs: e.Needs,
				Allowed: e.Allowed, AllowedCapped: e.AllowedCapped})
			continue
		}
		d.Group = &group
		d.CreatedAt = d.CreatedAt.Add(time.Duration(i) * time.Millisecond)
		drafts = append(drafts, d)
	}
	if len(refused) > 0 {
		e := Fail(http.StatusBadRequest, "invalid_params", fmt.Sprintf("%d of %d drafts can't be proposed; nothing was drafted", len(refused), len(batch)))
		e.Drafts = refused
		return ProposalGroup{}, nil, e
	}
	if err := r.opts.Proposals.CreateProposals(ctx, drafts, ProposalLimit, r.opts.Now()); err != nil {
		return ProposalGroup{}, nil, r.asError(err)
	}
	return group, drafts, nil
}

// GroupResult is one draft's outcome when its group is confirmed: the
// applied object, or the refusal it got, after which it stays open.
type GroupResult struct {
	Proposal string        `json:"proposal"`
	Object   *ObjectAnswer `json:"object,omitempty"`
	Error    *GroupError   `json:"error,omitempty"`
}

// GroupError is a draft's refusal in a group confirm, as its single confirm answers it.
type GroupError struct {
	Code     string       `json:"code"`
	Message  string       `json:"message,omitempty"`
	Errors   []FieldError `json:"errors,omitempty"`
	Revision *int64       `json:"revision,omitempty"`
	Needs    *Needs       `json:"needs,omitempty"`
}

// groupDrafts are the caller's drafts of a group still open, oldest first:
// ErrNotFound when the caller has no such group, and ErrProposalClosed when
// none of it is open.
func (r *Registry[C]) groupDrafts(ctx context.Context, c C, id string) ([]Proposal, error) {
	if r.opts.Proposals == nil {
		return nil, ErrNotFound
	}
	who := r.opts.Who(c)
	all, err := r.opts.Proposals.GroupProposals(ctx, who.Tenant, who.User, id)
	if err != nil {
		return nil, r.asError(err)
	}
	if len(all) == 0 {
		return nil, ErrNotFound
	}
	now := r.opts.Now()
	var open []Proposal
	for _, p := range all {
		if p.State == "open" && now.Before(p.ExpiresAt) {
			open = append(open, p)
		}
	}
	if len(open) == 0 {
		return nil, ErrProposalClosed
	}
	slices.SortStableFunc(open, func(a, b Proposal) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return open, nil
}

// ConfirmGroup confirms a group's open drafts one after another, oldest
// first, each exactly as Confirm does with no body. It isn't all or nothing:
// each draft is its module's own command, so a refused one stays open with its
// refusal, and the others still apply.
func (r *Registry[C]) ConfirmGroup(ctx context.Context, c C, id string) ([]GroupResult, error) {
	open, err := r.groupDrafts(ctx, c, id)
	if err != nil {
		return nil, err
	}
	out := []GroupResult{}
	// Drafts of one group on one object were made against the same revision.
	// Once an earlier one applied, a later one is compared with the revision
	// that left, so the group's own changes don't make it stale while anyone
	// else's still do.
	type step struct{ drafted, left int64 }
	applied := map[string]step{}
	for _, p := range open {
		body := ConfirmRequest{}
		if s, ok := applied[p.Object]; ok && p.Object != "" && p.Revision == s.drafted {
			body.Revision = s.left
		}
		answer, err := r.Confirm(ctx, c, p.ID, body)
		if err != nil {
			e := asError(r.asError(err))
			if e.Code == errUnavailable.Code {
				return nil, err
			}
			out = append(out, GroupResult{Proposal: p.ID, Error: &GroupError{Code: e.Code, Message: e.Message, Errors: e.Errors, Revision: e.Revision, Needs: e.Needs}})
			continue
		}
		// The answer may be another object, such as one the action created,
		// so the revision it left is read from the object itself.
		if left, ok := r.revisionOf(ctx, c, p.Object); ok {
			drafted := p.Revision
			if s, ok := applied[p.Object]; ok {
				drafted = s.drafted
			}
			applied[p.Object] = step{drafted: drafted, left: left}
		}
		out = append(out, GroupResult{Proposal: p.ID, Object: answer.Object})
	}
	return out, nil
}

// revisionOf is an object's current revision as the caller reads it.
func (r *Registry[C]) revisionOf(ctx context.Context, c C, ref string) (int64, bool) {
	_, objectType, id, ok := SplitRef(ref)
	if !ok {
		return 0, false
	}
	t, ok := r.types[objectType]
	if !ok {
		return 0, false
	}
	rec, err := t.get(ctx, c, id)
	if err != nil {
		return 0, false
	}
	return t.view(ctx, c, rec).Revision, true
}

// DismissGroup dismisses a group's open drafts, answering their IDs.
func (r *Registry[C]) DismissGroup(ctx context.Context, c C, id string) ([]string, error) {
	return r.closeGroup(ctx, c, id, "dismissed")
}

// WithdrawGroup closes a group's open drafts as an agent taking them back.
func (r *Registry[C]) WithdrawGroup(ctx context.Context, c C, id string) ([]string, error) {
	return r.closeGroup(ctx, c, id, "withdrawn")
}

func (r *Registry[C]) closeGroup(ctx context.Context, c C, id, state string) ([]string, error) {
	open, err := r.groupDrafts(ctx, c, id)
	if err != nil {
		return nil, err
	}
	who := r.opts.Who(c)
	closed := []string{}
	for _, p := range open {
		if err := r.opts.Proposals.DecideProposal(ctx, who.Tenant, who.User, p.ID, "open", state, r.opts.Now()); err != nil {
			if errors.Is(err, ErrProposalClosed) {
				continue // confirmed or closed meanwhile
			}
			return nil, r.asError(err)
		}
		closed = append(closed, p.ID)
	}
	return closed, nil
}

// Proposals are the caller's own open drafts, newest first.
// Undos are the caller's applied actions that can still be undone, newest
// first: what GET /v1/undo answers. An action no longer declared is left out,
// since its undo can't run.
func (r *Registry[C]) Undos(ctx context.Context, c C) ([]UndoAnswer, error) {
	out := []UndoAnswer{}
	if r.opts.Undo == nil {
		return out, nil
	}
	who := r.opts.Who(c)
	list, err := r.opts.Undo.OpenUndos(ctx, who.Tenant, who.User, r.opts.Now())
	if err != nil {
		return nil, r.asError(err)
	}
	for _, u := range list {
		if a, ok := r.actions[u.Action]; !ok || a.revert == nil {
			continue
		}
		out = append(out, UndoAnswer{ID: u.ID, Action: u.Action, Object: u.Object, Agent: u.Agent, CreatedAt: u.CreatedAt, ExpiresAt: u.ExpiresAt})
	}
	return out, nil
}

// DoneWindow is how far back GET /v1/done lists what agents did.
const DoneWindow = 7 * 24 * time.Hour

// Done is what agents applied for the caller in the last DoneWindow, newest
// first, each with its undo ID and window while it can still be undone.
func (r *Registry[C]) Done(ctx context.Context, c C) ([]DoneAnswer, error) {
	out := []DoneAnswer{}
	if r.opts.Undo == nil {
		return out, nil
	}
	who := r.opts.Who(c)
	now := r.opts.Now()
	list, err := r.opts.Undo.RecentDone(ctx, who.Tenant, who.User, now.Add(-DoneWindow), now)
	if err != nil {
		return nil, r.asError(err)
	}
	for _, d := range list {
		answer := DoneAnswer{ID: d.ID, Action: d.Action, Object: d.Object, Agent: d.Agent, CreatedAt: d.CreatedAt}
		if a, ok := r.actions[d.Action]; ok && a.revert != nil && d.UndoID != "" && d.UndoOpen {
			expires := d.UndoExpiresAt
			answer.UndoID, answer.UndoExpiresAt = d.UndoID, &expires
		} else if !d.UndoneAt.IsZero() {
			undone := d.UndoneAt
			answer.UndoneAt = &undone
		}
		out = append(out, answer)
	}
	return out, nil
}

func (r *Registry[C]) Proposals(ctx context.Context, c C) ([]ProposalAnswer, error) {
	out := []ProposalAnswer{}
	if r.opts.Proposals == nil {
		return out, nil
	}
	who := r.opts.Who(c)
	list, err := r.opts.Proposals.OpenProposals(ctx, who.Tenant, who.User, r.opts.Now())
	if err != nil {
		return nil, r.asError(err)
	}
	for _, p := range list {
		out = append(out, ProposalAnswer{ID: p.ID, Action: p.Action, Object: p.Object, Revision: p.Revision, Params: p.Params, Agent: p.Agent, CreatedAt: p.CreatedAt, ExpiresAt: p.ExpiresAt, Group: p.Group})
	}
	return out, nil
}

// ConfirmRequest is a confirm's body: edited params replace the draft's, and
// revision, when given, is the one the person saw. Without it the draft's own
// revision is compared, so a draft whose object changed since is refused with
// stale_revision and stays open, for the person to review again.
type ConfirmRequest struct {
	Params   json.RawMessage `json:"params,omitempty"`
	Revision int64           `json:"revision,omitempty"`
}

func (r *Registry[C]) openProposal(ctx context.Context, c C, id string) (Proposal, error) {
	if r.opts.Proposals == nil {
		return Proposal{}, ErrNotFound
	}
	who := r.opts.Who(c)
	p, err := r.opts.Proposals.GetProposal(ctx, who.Tenant, who.User, id)
	if err != nil {
		return Proposal{}, r.asError(err)
	}
	if p.State != "open" {
		return Proposal{}, ErrProposalClosed
	}
	if !r.opts.Now().Before(p.ExpiresAt) {
		return Proposal{}, Fail(http.StatusConflict, "proposal_expired", "the draft is more than 7 days old")
	}
	return p, nil
}

// Confirm applies a draft under the person's current rights, with via proposal.
func (r *Registry[C]) Confirm(ctx context.Context, c C, id string, body ConfirmRequest) (ApplyAnswer, error) {
	p, err := r.openProposal(ctx, c, id)
	if err != nil {
		return ApplyAnswer{}, err
	}
	params := map[string]json.RawMessage{}
	_ = json.Unmarshal(p.Params, &params)
	if len(body.Params) > 0 {
		edited := map[string]json.RawMessage{}
		if json.Unmarshal(body.Params, &edited) != nil {
			return ApplyAnswer{}, invalid("params must be an object")
		}
		for k, v := range edited {
			params[k] = v
		}
	}
	merged, _ := json.Marshal(params)
	req := ActionRequest{Object: p.Object, Revision: body.Revision, Params: merged}
	if req.Revision == 0 {
		req.Revision = p.Revision
	}
	// A draft kept from before drafts had a revision is confirmed against the current one.
	if a := r.actions[p.Action]; a != nil && a.info.On != "" && req.Revision == 0 {
		_, objectType, objectID, _ := SplitRef(p.Object)
		if t, ok := r.types[objectType]; ok {
			rec, err := t.get(ctx, c, objectID)
			if err != nil {
				return ApplyAnswer{}, r.asError(err)
			}
			req.Revision = t.view(ctx, c, rec).Revision
		}
	}
	who := r.opts.Who(c)
	if err := r.opts.Proposals.DecideProposal(ctx, who.Tenant, who.User, id, "open", "confirmed", r.opts.Now()); err != nil {
		return ApplyAnswer{}, r.asError(err)
	}
	out, err := r.Apply(ctx, c, p.Action, req, Input{Via: "proposal", Agent: p.Agent, ProposalID: p.ID, IdempotencyKey: "proposal:" + p.ID})
	if err != nil {
		_ = r.opts.Proposals.DecideProposal(context.WithoutCancel(ctx), who.Tenant, who.User, id, "confirmed", "open", r.opts.Now())
		return ApplyAnswer{}, err
	}
	return out, nil
}

// Dismiss closes a draft for the person, with no other effect.
func (r *Registry[C]) Dismiss(ctx context.Context, c C, id string) error {
	return r.closeProposal(ctx, c, id, "dismissed")
}

// Withdraw closes a draft as an agent taking it back, so the person's own
// dismissal stays distinct.
func (r *Registry[C]) Withdraw(ctx context.Context, c C, id string) error {
	return r.closeProposal(ctx, c, id, "withdrawn")
}

func (r *Registry[C]) closeProposal(ctx context.Context, c C, id, state string) error {
	if _, err := r.openProposal(ctx, c, id); err != nil {
		return err
	}
	who := r.opts.Who(c)
	return r.opts.Proposals.DecideProposal(ctx, who.Tenant, who.User, id, "open", state, r.opts.Now())
}

// ClosedWindow is how far back <prefix>_activity reports closed drafts.
const ClosedWindow = 7 * 24 * time.Hour

// ClosedProposals are the caller's drafts closed in the last ClosedWindow,
// newest first, each with State expired for an open one past its expiry.
func (r *Registry[C]) ClosedProposals(ctx context.Context, c C) ([]Proposal, error) {
	if r.opts.Proposals == nil {
		return []Proposal{}, nil
	}
	who := r.opts.Who(c)
	now := r.opts.Now()
	list, err := r.opts.Proposals.ClosedProposals(ctx, who.Tenant, who.User, now.Add(-ClosedWindow), now)
	if err != nil {
		return nil, r.asError(err)
	}
	for i, p := range list {
		if p.State == "open" {
			list[i].State = "expired"
		}
	}
	return list, nil
}

func encodeBase64JSON(v any) string {
	raw, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeBase64JSON[T any](s string) (T, error) {
	var out T
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(raw, &out)
	return out, err
}
