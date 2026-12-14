package ontology

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tactenai/t10-modkit/docsmcp"
)

// Tool is one generated MCP tool. The module's MCP server lists Tool, checks
// that the agent's grant holds Tool.Action, builds the caller for the person
// the grant acts for, narrowed by it, and calls Run with the agent's name.
type Tool[C any] struct {
	docsmcp.Tool
	// Meta is the tool's MCP _meta: OntologyMeta names its module and role.
	// A module's MCP list passes it on.
	Meta map[string]any
	// Run answers an MCP tools/call result: content marked as data, or
	// isError with "code: message".
	Run func(ctx context.Context, c C, agent string, args json.RawMessage) map[string]any
}

// agentGrantKey holds what the agent's grant allows, from WithAgentGrant.
type agentGrantKey struct{}

// WithAgentGrant tells the generated tools which grant actions the calling
// agent holds. The MCP server that runs a tool passes its verified token's
// check, such as the verifier's Identity.Allows. Without it, the tools take
// the agent to hold no <prefix>:apply, so they draft every propose action.
func WithAgentGrant(ctx context.Context, allows func(action string) bool) context.Context {
	return context.WithValue(ctx, agentGrantKey{}, allows)
}

func agentAllows(ctx context.Context, action string) bool {
	allows, _ := ctx.Value(agentGrantKey{}).(func(string) bool)
	return allows != nil && allows(action)
}

// agentApplies reports whether the calling agent may apply an action through
// <prefix>_act: an undoable one under <prefix>:act, and a propose one under
// <prefix>:act and <prefix>:apply, which the person chose to grant.
func (r *Registry[C]) agentApplies(ctx context.Context, tier Tier) bool {
	p := r.opts.Prefix
	switch tier {
	case Undoable:
		return agentAllows(ctx, p+":act")
	case Propose:
		return agentAllows(ctx, p+":act") && agentAllows(ctx, p+":apply")
	}
	return false
}

// Tools are the generated tools: describe, search, get, links, propose,
// activity and withdraw always, and act exactly when the core declares an
// undoable or a propose action. Their names, descriptions and schemas depend
// on no tenant.
func (r *Registry[C]) Tools() []Tool[C] {
	p := r.opts.Prefix
	read, propose, act := p+":read", p+":propose", p+":act"
	refText := "A reference, " + r.opts.Module + ":<type>:<id>, from an earlier result."
	tools := []Tool[C]{
		{
			Tool: docsmcp.Tool{Name: p + "_describe", Action: read,
				InputSchema: schema(nil, map[string]any{
					"types": map[string]any{"type": "array", "minItems": 1, "maxItems": MaxDescribeTypes, "items": map[string]any{"type": "string", "maxLength": 100},
						"description": "The object types to describe in full. Leave it out to list the module's types."},
					"language": map[string]any{"type": "string", "enum": []string{"en", "zh"}, "description": "The user's language: labels come in it only."},
				}),
				Description: "Describe what this module holds for the user's company. With no types: each object type, what it's for and its action names. With types: those types in full, with this company's own values, fields and steps folded in: what each property means (sensitive ones are always masked for you), value_info (which variant each value belongs to; a property with a variant is only on objects of that variant), links, transitions (how an enum property moves; a parameter with transition picks one, and only those in an object's open can be taken now), filter_ops and count_by (how a search on it can filter and count), and the actions on them you may propose or take, with when (the state each needs) and agent_applies. language gives labels in the user's language. tool_prefix names the tools that read this module's references. Call it before searching a type or proposing an action for the first time."},
			Run: r.toolDescribe,
		},
		{
			Tool: docsmcp.Tool{Name: p + "_search", Action: read,
				Description: "Search one object type, with the user's rights: only what they may see comes back, and sensitive values are masked. named runs one of the type's named searches. To count, give count_by and limit 0 instead of paging. filter is one condition {property, op, value} or {and: [conditions]}; op is eq, in, lt, gt or contains (for text). q finds free text in the type's text_search properties. You can't filter or sort on a sensitive property. total counts every match, not just this page; titles name the objects a result's references point at. Each result lists only the actions the user may take on it now, with open naming the values a parameter can take on it now. Page with next_cursor. A refused call's error lists what would fit, such as allowed names or values.",
				InputSchema: schema([]string{"type"}, map[string]any{
					"type":     text("An object type from " + p + "_describe."),
					"filter":   map[string]any{"type": "object", "description": "One condition, or {and: [conditions]}."},
					"q":        map[string]any{"type": "string", "maxLength": MaxQ, "description": "Free text to find in the type's text_search properties."},
					"named":    text("One of the type's named searches from " + p + "_describe, run as it's declared; filter, sort and the rest given beside it narrow or replace its own."),
					"count_by": text("An enum or boolean property to count matches by; with limit 0, only the counts."),
					"sort": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
						"property": text("A property of the type."), "desc": map[string]any{"type": "boolean"}}},
					"limit":  map[string]any{"type": "integer", "minimum": 0, "maximum": MaxLimit, "description": "Up to 100; 0 with count_by for only the counts."},
					"cursor": text("next_cursor from the page before."),
				})},
			Run: r.toolSearch,
		},
		{
			Tool: docsmcp.Tool{Name: p + "_get", Action: read,
				Description: "Read one object with the user's rights: its properties, titles naming what its references point at, each link with its total and first objects (what it's connected to), and the actions on it with whether each is allowed now: open names the values a parameter can take on it now, and needs says what a refused one needs. Sensitive values are masked. sources names a derived property, such as a score, to get the records its value came from, which you can cite.",
				InputSchema: schema([]string{"ref"}, map[string]any{"ref": text(refText), "sources": text("A derived property whose sources you want.")})},
			Run: r.toolGet,
		},
		{
			Tool: docsmcp.Tool{Name: p + "_links", Action: read,
				Description: "List the objects one link of an object leads to, such as a task's comments or owners, with the user's rights. " + p + "_get shows each link's first few; page the rest with next_cursor.",
				InputSchema: schema([]string{"ref", "link"}, map[string]any{
					"ref":    text(refText),
					"link":   text("A link of the object's type, from " + p + "_describe or " + p + "_get."),
					"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": MaxLimit},
					"cursor": text("next_cursor from the page before."),
				})},
			Run: r.toolLinks,
		},
		{
			Tool: docsmcp.Tool{Name: p + "_propose", Action: propose,
				Description: "Draft an action for the user to confirm. Nothing changes until they do, so never say it's done: say it's drafted and waiting for them. action is one from " + p + "_describe; object is the reference it acts on, left out for one that creates; params as the action declares them, picking a value from the object's open when it lists one. For several changes the user asked for together, such as marking several tasks done, give a title saying what they do and drafts, a list of 2 to 20 {action, object, params}, instead of action: they're drafted as one batch the user confirms with one tap, or not at all if any is refused, the error listing each refused draft by its index. If it's refused, correct it from the error's allowed, expected or needs. Money, consent and access actions can't be drafted.",
				InputSchema: schema(nil, map[string]any{
					"action": text("An action from " + p + "_describe."),
					"object": text(refText),
					"params": map[string]any{"type": "object", "description": "The action's parameters."},
					"title":  map[string]any{"type": "string", "maxLength": MaxBatchTitle, "description": "With drafts: what the batch does, as the user will read it."},
					"drafts": map[string]any{"type": "array", "minItems": MinBatch, "maxItems": MaxBatch, "description": "A batch, instead of action: each {action, object, params}.",
						"items": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"action"}, "properties": map[string]any{
							"action": text("An action from " + p + "_describe."),
							"object": text(refText),
							"params": map[string]any{"type": "object"},
						}}},
				})},
			Run: r.toolPropose,
		},
		{
			Tool: docsmcp.Tool{Name: p + "_activity", Action: read, InputSchema: schema(nil, map[string]any{}),
				Description: "What you and other agents left for the user here: drafts still waiting for them to confirm; closed, the drafts that ended in the last 7 days, each with its status (confirmed, dismissed by the user, withdrawn by an agent, or expired unanswered); and what agents did for them in the last 7 days, with an undo_id while it can still be undone. Check it before drafting something again, and don't draft again what the user dismissed unless they ask; check it too when the user asks what's waiting or what was done."},
			Run: r.toolActivity,
		},
		{
			Tool: docsmcp.Tool{Name: p + "_withdraw", Action: propose,
				Description: "Take back what an agent did for the user, when they ask: undo_id undoes an action an agent took through " + p + "_act, within its undo window; proposal_id drops a draft still waiting for them; group_id drops a batch's drafts still waiting. Give exactly one. Never use it for something the user did themselves.",
				InputSchema: schema(nil, map[string]any{
					"undo_id":     text("The undo ID from " + p + "_act's answer or " + p + "_activity."),
					"proposal_id": text("A draft's ID from " + p + "_propose or " + p + "_activity."),
					"group_id":    text("A batch's group ID from " + p + "_propose or " + p + "_activity."),
				})},
			Run: r.toolWithdraw,
		},
	}
	core := r.Core()
	if slices.ContainsFunc(sortedKeys(core.ActionTypes), func(k string) bool { return core.ActionTypes[k].Agent != Never }) {
		tools = append(tools, Tool[C]{
			Tool: docsmcp.Tool{Name: p + "_act", Action: act,
				Description: "Take an action for the user, under their rights, with no draft. Only actions " + p + "_describe marks agent_applies: undoable ones, and others only when the user lets you act without asking. Give the object's revision from your last read, and a request_id of your own: retrying with the same request_id never applies it twice. Say what you did; say they can undo it only when the answer has an undo ID. With check: true it only checks the call, answering valid and errors, and changes nothing; use it when unsure, then act.",
				InputSchema: schema([]string{"action"}, map[string]any{
					"action":     text("An action from " + p + "_describe marked agent_applies."),
					"object":     text(refText),
					"revision":   map[string]any{"type": "integer", "minimum": 1, "description": "The object's revision from your last read."},
					"params":     map[string]any{"type": "object", "description": "The action's parameters."},
					"request_id": map[string]any{"type": "string", "minLength": 8, "maxLength": 100, "description": "Your own ID for this request, the same on a retry. Required unless check."},
					"check":      map[string]any{"type": "boolean", "description": "Only check the call, as validate does, and change nothing."},
				})},
			Run: r.toolAct,
		})
	}
	for i := range tools {
		tools[i].Meta = r.toolMeta(strings.TrimPrefix(tools[i].Name, p+"_"))
	}
	return tools
}

// OntologyMeta is the _meta key a generated tool names its module and role
// under, so a gateway finds a module's get tool without a naming convention.
const OntologyMeta = "t10/ontology"

// ReservedPrefix is the prefix no module may take: the gateway's own tools,
// such as object_get, use it.
const ReservedPrefix = "object"

func (r *Registry[C]) toolMeta(role string) map[string]any {
	return map[string]any{OntologyMeta: map[string]any{"module": r.opts.Module, "tool": role}}
}

func schema(required []string, properties map[string]any) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

func text(description string) map[string]any {
	return map[string]any{"type": "string", "maxLength": 300, "description": description}
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// toolResult marks a result as data, because people wrote the text in it.
// json.Marshal escapes <, so text can't close the tag. The text is the whole
// result, with no structuredContent: a client that has it, such as Claude
// Code, shows it in place of the text.
func (r *Registry[C]) toolResult(out any) map[string]any {
	encoded, err := json.Marshal(out)
	if err != nil {
		return r.toolFailure(errUnavailable)
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": "<module_record module=\"" + r.opts.Module + "\">\n" + string(encoded) + "\n</module_record>"}},
	}
}

// toolFailure answers a refusal: its first line is "code: message", and its
// details (errors, revision, needs, allowed) follow as JSON inside
// <module_record>, because tenants wrote some of the values in them.
// json.Marshal escapes <, so a value can't close the tag.
func (r *Registry[C]) toolFailure(err error) map[string]any {
	e := asError(err)
	text := e.Code
	if e.Message != "" {
		text += ": " + e.Message
	}
	if details := e.details(); len(details) > 0 {
		encoded, _ := json.Marshal(details)
		text += "\n<module_record module=\"" + r.opts.Module + "\">\n" + string(encoded) + "\n</module_record>"
	}
	return map[string]any{"isError": true, "content": []map[string]any{{"type": "text", "text": text}}}
}

func decodeArgs(raw json.RawMessage, into any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(into) != nil {
		return Fail(http.StatusBadRequest, "invalid_arguments", "the arguments don't fit this tool")
	}
	return nil
}

// required refuses arguments that leave out what the tool's schema requires, as invalid_arguments,
// the same as a module's own tools.
func required(fields map[string]string) error {
	for _, name := range sortedKeys(fields) {
		if fields[name] == "" {
			return Fail(http.StatusBadRequest, "invalid_arguments", name+" is required")
		}
	}
	return nil
}

func asAgent(ctx context.Context) context.Context { return context.WithValue(ctx, agentKey{}, true) }

func (r *Registry[C]) toolDescribe(ctx context.Context, c C, _ string, args json.RawMessage) map[string]any {
	var a struct {
		Types    *[]string `json:"types"`
		Language string    `json:"language"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return r.toolFailure(err)
	}
	if a.Types != nil && (len(*a.Types) == 0 || len(*a.Types) > MaxDescribeTypes) {
		return r.toolFailure(Fail(http.StatusBadRequest, "invalid_arguments", "types lists 1 to 20 object types"))
	}
	if a.Language != "" && a.Language != "en" && a.Language != "zh" {
		return r.toolFailure(Fail(http.StatusBadRequest, "invalid_arguments", "language is en or zh"))
	}
	var types []string
	if a.Types != nil {
		types = *a.Types
	}
	d, err := r.Describe(asAgent(ctx), c)
	if err != nil {
		return r.toolFailure(err)
	}
	// Only what an agent may propose or act on is described, each saying
	// whether this agent may apply it now.
	for name, a := range d.ActionTypes {
		if a.Agent == Never {
			delete(d.ActionTypes, name)
			delete(d.Tenant.ActionTypes, name)
			continue
		}
		applies := r.agentApplies(ctx, a.Agent)
		a.AgentApplies = &applies
		d.ActionTypes[name] = a
	}
	// Transitions closed to agents aren't described to them.
	for name, t := range d.ObjectTypes {
		t.Transitions = forAgents(t.Transitions)
		d.ObjectTypes[name] = t
	}
	for name, t := range d.Tenant.ObjectTypes {
		t.Transitions = forAgents(t.Transitions)
		d.Tenant.ObjectTypes[name] = t
	}
	out, e := agentDescription(d, r.opts.Prefix, types, a.Language)
	if e != nil {
		return r.toolFailure(e)
	}
	return r.toolResult(out)
}

// forAgents leaves out the transitions closed to agents.
func forAgents(byProperty map[string][]Transition) map[string][]Transition {
	if byProperty == nil {
		return nil
	}
	out := map[string][]Transition{}
	for prop, ts := range byProperty {
		for _, t := range ts {
			if t.Agent != Never {
				out[prop] = append(out[prop], t)
			}
		}
	}
	return out
}

func (r *Registry[C]) toolSearch(ctx context.Context, c C, _ string, args json.RawMessage) map[string]any {
	var a struct {
		Type    string          `json:"type"`
		Named   string          `json:"named"`
		Filter  json.RawMessage `json:"filter"`
		CountBy string          `json:"count_by"`
		Q       string          `json:"q"`
		Sort    json.RawMessage `json:"sort"`
		Limit   *int            `json:"limit"`
		Cursor  string          `json:"cursor"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return r.toolFailure(err)
	}
	if err := required(map[string]string{"type": a.Type}); err != nil {
		return r.toolFailure(err)
	}
	body := map[string]any{}
	if a.Cursor != "" {
		body["cursor"] = a.Cursor
	}
	if a.Named != "" {
		body["named"] = a.Named
	}
	if a.CountBy != "" {
		body["count_by"] = a.CountBy
	}
	if len(a.Filter) > 0 {
		body["filter"] = a.Filter
	}
	if len(a.Sort) > 0 {
		body["sort"] = a.Sort
	}
	if a.Limit != nil {
		body["limit"] = *a.Limit
	}
	if a.Q != "" {
		body["q"] = a.Q
	}
	raw, _ := json.Marshal(body)
	out, err := r.Search(asAgent(ctx), c, a.Type, raw)
	if err != nil {
		return r.toolFailure(err)
	}
	return r.toolResult(out)
}

func (r *Registry[C]) toolGet(ctx context.Context, c C, _ string, args json.RawMessage) map[string]any {
	var a struct {
		Ref     string `json:"ref"`
		Sources string `json:"sources"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return r.toolFailure(err)
	}
	if err := required(map[string]string{"ref": a.Ref}); err != nil {
		return r.toolFailure(err)
	}
	module, objectType, id, ok := SplitRef(a.Ref)
	if !ok || module != r.opts.Module {
		return r.toolFailure(ErrNotFound)
	}
	ctx = asAgent(ctx)
	out, err := r.GetObject(ctx, c, objectType, id, a.Sources)
	if err != nil {
		return r.toolFailure(err)
	}
	out.Links = r.linkSummaries(ctx, c, objectType, id)
	return r.toolResult(out)
}

func (r *Registry[C]) toolLinks(ctx context.Context, c C, _ string, args json.RawMessage) map[string]any {
	var a struct {
		Ref    string `json:"ref"`
		Link   string `json:"link"`
		Limit  int    `json:"limit"`
		Cursor string `json:"cursor"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return r.toolFailure(err)
	}
	if err := required(map[string]string{"ref": a.Ref, "link": a.Link}); err != nil {
		return r.toolFailure(err)
	}
	module, objectType, id, ok := SplitRef(a.Ref)
	if !ok || module != r.opts.Module {
		return r.toolFailure(ErrNotFound)
	}
	out, err := r.Follow(asAgent(ctx), c, objectType, id, a.Link, a.Limit, a.Cursor)
	if err != nil {
		return r.toolFailure(err)
	}
	return r.toolResult(out)
}

// activityItem is a draft or a done entry with its object's title.
type activityItem struct {
	ID            string          `json:"id"`
	Action        string          `json:"action"`
	Object        string          `json:"object,omitempty"`
	Title         string          `json:"title,omitempty"`
	Agent         string          `json:"agent,omitempty"`
	Params        json.RawMessage `json:"params,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	ExpiresAt     *time.Time      `json:"expires_at,omitempty"`
	UndoID        string          `json:"undo_id,omitempty"`
	UndoExpiresAt *time.Time      `json:"undo_expires_at,omitempty"`
	// Status and ClosedAt are a closed draft's: confirmed, dismissed,
	// withdrawn or expired, and when.
	Status   string     `json:"status,omitempty"`
	ClosedAt *time.Time `json:"closed_at,omitempty"`
	// Group is the batch a draft was made in, if it was.
	Group *ProposalGroup `json:"group,omitempty"`
}

func (r *Registry[C]) toolActivity(ctx context.Context, c C, _ string, args json.RawMessage) map[string]any {
	if err := decodeArgs(args, &struct{}{}); err != nil {
		return r.toolFailure(err)
	}
	ctx = asAgent(ctx)
	drafts, err := r.Proposals(ctx, c)
	if err != nil {
		return r.toolFailure(err)
	}
	closed, err := r.ClosedProposals(ctx, c)
	if err != nil {
		return r.toolFailure(err)
	}
	done, err := r.Done(ctx, c)
	if err != nil {
		return r.toolFailure(err)
	}
	var refs []string
	for _, p := range drafts {
		refs = append(refs, p.Object)
	}
	for _, p := range closed {
		refs = append(refs, p.Object)
	}
	for _, d := range done {
		refs = append(refs, d.Object)
	}
	d, err := r.Describe(ctx, c)
	if err != nil {
		return r.toolFailure(err)
	}
	var own []string
	for _, ref := range refs {
		if module, _, _, ok := SplitRef(ref); ok && module == r.opts.Module && !slices.Contains(own, ref) {
			own = append(own, ref)
		}
	}
	titles := r.titlesOf(ctx, c, d, own, nil)
	out := struct {
		Drafts []activityItem `json:"drafts"`
		Closed []activityItem `json:"closed"`
		Done   []activityItem `json:"done"`
	}{Drafts: []activityItem{}, Closed: []activityItem{}, Done: []activityItem{}}
	for _, p := range closed {
		at := p.ExpiresAt
		if p.DecidedAt != nil {
			at = *p.DecidedAt
		}
		out.Closed = append(out.Closed, activityItem{ID: p.ID, Action: p.Action, Object: p.Object, Title: titles[p.Object], Agent: p.Agent,
			Params: p.Params, CreatedAt: p.CreatedAt, Status: p.State, ClosedAt: &at, Group: p.Group})
	}
	for _, p := range drafts {
		expires := p.ExpiresAt
		out.Drafts = append(out.Drafts, activityItem{ID: p.ID, Action: p.Action, Object: p.Object, Title: titles[p.Object], Agent: p.Agent,
			Params: p.Params, CreatedAt: p.CreatedAt, ExpiresAt: &expires, Group: p.Group})
	}
	for _, e := range done {
		out.Done = append(out.Done, activityItem{ID: e.ID, Action: e.Action, Object: e.Object, Title: titles[e.Object], Agent: e.Agent,
			CreatedAt: e.CreatedAt, UndoID: e.UndoID, UndoExpiresAt: e.UndoExpiresAt})
	}
	return r.toolResult(out)
}

func (r *Registry[C]) toolWithdraw(ctx context.Context, c C, agent string, args json.RawMessage) map[string]any {
	var a struct {
		UndoID     string `json:"undo_id"`
		ProposalID string `json:"proposal_id"`
		GroupID    string `json:"group_id"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return r.toolFailure(err)
	}
	given := 0
	for _, v := range []string{a.UndoID, a.ProposalID, a.GroupID} {
		if v != "" {
			given++
		}
	}
	if given != 1 {
		return r.toolFailure(Fail(http.StatusBadRequest, "invalid_arguments", "give exactly one of undo_id, proposal_id and group_id"))
	}
	ctx = asAgent(ctx)
	if a.GroupID != "" {
		withdrawn, err := r.WithdrawGroup(ctx, c, a.GroupID)
		if err != nil {
			return r.toolFailure(err)
		}
		return r.toolResult(map[string]any{"group": a.GroupID, "withdrawn": withdrawn})
	}
	if a.ProposalID != "" {
		if err := r.Withdraw(ctx, c, a.ProposalID); err != nil {
			return r.toolFailure(err)
		}
		return r.toolResult(map[string]any{"proposal": a.ProposalID, "status": "withdrawn"})
	}
	// Undoing changes data, as acting does, so it needs <prefix>:act.
	if !agentAllows(ctx, r.opts.Prefix+":act") {
		return r.toolFailure(ErrForbidden)
	}
	out, err := r.UndoForAgent(ctx, c, a.UndoID, agent)
	if err != nil {
		return r.toolFailure(err)
	}
	return r.toolResult(map[string]any{"undone": a.UndoID, "object": out.Object})
}

func (r *Registry[C]) toolPropose(ctx context.Context, c C, agent string, args json.RawMessage) map[string]any {
	var a struct {
		Action string          `json:"action"`
		Object string          `json:"object"`
		Params json.RawMessage `json:"params"`
		Title  string          `json:"title"`
		Drafts []BatchDraft    `json:"drafts"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return r.toolFailure(err)
	}
	if a.Drafts != nil {
		if a.Action != "" || a.Object != "" || len(a.Params) > 0 {
			return r.toolFailure(Fail(http.StatusBadRequest, "invalid_arguments", "give action or drafts, not both"))
		}
		group, drafts, err := r.ProposeBatch(asAgent(ctx), c, agent, a.Title, a.Drafts)
		if err != nil {
			return r.toolFailure(err)
		}
		ids := make([]string, len(drafts))
		for i, d := range drafts {
			ids[i] = d.ID
		}
		return r.toolResult(map[string]any{"group": group, "proposals": ids, "expires_at": drafts[0].ExpiresAt})
	}
	if a.Title != "" {
		return r.toolFailure(Fail(http.StatusBadRequest, "invalid_arguments", "title goes with drafts"))
	}
	if err := required(map[string]string{"action": a.Action}); err != nil {
		return r.toolFailure(err)
	}
	p, errs, err := r.Propose(asAgent(ctx), c, agent, a.Action, ActionRequest{Object: a.Object, Params: a.Params})
	if err != nil {
		return r.toolFailure(err)
	}
	if len(errs) > 0 {
		return r.toolFailure(refusal(errs))
	}
	return r.toolResult(map[string]any{"proposal": p.ID, "ref": r.ref("proposal", p.ID), "expires_at": p.ExpiresAt})
}

func (r *Registry[C]) toolAct(ctx context.Context, c C, agent string, args json.RawMessage) map[string]any {
	var a struct {
		Action    string          `json:"action"`
		Object    string          `json:"object"`
		Revision  int64           `json:"revision"`
		Params    json.RawMessage `json:"params"`
		RequestID string          `json:"request_id"`
		Check     bool            `json:"check"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return r.toolFailure(err)
	}
	need := map[string]string{"action": a.Action}
	if !a.Check {
		need["request_id"] = a.RequestID
	}
	if err := required(need); err != nil {
		return r.toolFailure(err)
	}
	action, ok := r.actions[a.Action]
	if !ok {
		return r.toolFailure(r.unknownAction(asAgent(ctx), a.Action))
	}
	if action.info.Agent == Never || (action.info.Agent == Propose && !r.agentApplies(ctx, Propose)) {
		return r.toolFailure(ErrNotAllowedForAgent)
	}
	if a.Check {
		// What an apply would refuse is refused above; this checks the rest and changes nothing.
		errs, err := r.Validate(asAgent(ctx), c, a.Action, ActionRequest{Object: a.Object, Revision: a.Revision, Params: a.Params})
		if err != nil {
			return r.toolFailure(err)
		}
		return r.toolResult(map[string]any{"valid": len(errs) == 0, "errors": errs})
	}
	if len(a.RequestID) < 8 || len(a.RequestID) > 100 {
		return r.toolFailure(Fail(http.StatusBadRequest, "invalid_arguments", "request_id is 8 to 100 characters"))
	}
	out, err := r.Apply(asAgent(ctx), c, a.Action, ActionRequest{Object: a.Object, Revision: a.Revision, Params: a.Params},
		Input{Via: "agent", Agent: agent, IdempotencyKey: a.RequestID, AutoApply: action.info.Agent == Propose})
	if err != nil {
		return r.toolFailure(err)
	}
	return r.toolResult(out)
}
