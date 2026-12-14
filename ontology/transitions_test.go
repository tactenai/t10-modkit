package ontology_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tactenai/t10-modkit/ontology"
	"github.com/tactenai/t10-modkit/ontology/proposals"
	"github.com/tactenai/t10-modkit/ontology/testdata/ledgermod"
	"github.com/tactenai/t10-modkit/ontology/undo"
)

// --- transitions (change add-ontology-transitions) ---

// A box moves along lanes a, b and c. Its kind is the variant: the step from b
// to c is a big box's only, and the step from a to c is closed to agents. A
// guest can't see a box's lane.
type box struct {
	id, kind, lane string
	rev            int64
}

var boxSteps = []ontology.Transition{
	{ID: "ab", Label: "To b", LabelZh: "到b", From: []string{"a"}, To: "b"},
	{ID: "bc", From: []string{"b"}, To: "c", Variant: "big"},
	{ID: "ac", From: []string{"a"}, To: "c", Agent: ontology.Never},
}

type boxWorld struct {
	reg      *ontology.Registry[string]
	boxes    map[string]*box
	narrow   []string // what the module's Open allows, all when nil
	mu       sync.Mutex
	reported []string
}

func newBoxes(t *testing.T) *boxWorld {
	t.Helper()
	w := &boxWorld{boxes: map[string]*box{"b1": {"b1", "small", "a", 1}, "b2": {"b2", "big", "b", 1}, "b3": {"b3", "small", "b", 1}}}
	w.reg = ontology.New(ontology.Options[string]{Module: "yard", Prefix: "yard", Version: 1,
		Authenticate: func(*http.Request) (string, ontology.Token, error) { return "member", ontology.PersonToken, nil },
		Who:          func(c string) ontology.Who { return ontology.Who{Tenant: "t", User: c} },
		Can:          func(string, string) bool { return true },
		Proposals:    &proposals.Memory{}, Undo: &undo.Memory{},
		Report: func(_ context.Context, tenant string, problems []string) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.reported = append(w.reported, problems...)
		}})
	ontology.AddObject(w.reg, ontology.ObjectType[string, *box]{Name: "box", Label: "Box", LabelZh: "箱", Title: "id",
		Properties: map[string]ontology.Property{
			"id":   {Type: ontology.String},
			"kind": {Type: ontology.Enum, Values: []string{"small", "big"}},
			"lane": {Type: ontology.Enum, Values: []string{"a", "b", "c"}},
		},
		VariantBy:   "kind",
		Transitions: map[string][]ontology.Transition{"lane": boxSteps},
		Search:      func(context.Context, string, ontology.Query) ([]*box, error) { return nil, nil },
		Get: func(_ context.Context, _ string, id string) (*box, error) {
			if b, ok := w.boxes[id]; ok {
				return b, nil
			}
			return nil, ontology.ErrNotFound
		},
		View: func(_ context.Context, caller string, b *box) ontology.Object {
			props := map[string]any{"id": b.id, "kind": b.kind}
			if caller != "guest" {
				props["lane"] = b.lane
			}
			return ontology.Object{ID: b.id, Title: b.id, Revision: b.rev, Properties: props}
		}})
	to := func(id string) string {
		for _, s := range boxSteps {
			if s.ID == id {
				return s.To
			}
		}
		return ""
	}
	ontology.AddAction(w.reg, ontology.ActionType[string, *box]{Name: "box.move", Label: "Move", LabelZh: "移动", On: "box", Permission: "yard:box.move", Agent: ontology.Propose,
		Params: map[string]ontology.Param{"step": {Type: ontology.Enum, Required: true, Transition: "lane"}},
		Open: func(context.Context, string, *box) map[string][]string {
			if w.narrow == nil {
				return nil
			}
			return map[string][]string{"step": w.narrow}
		},
		Apply: func(_ context.Context, _ string, b *box, in ontology.Input) (ontology.Result, error) {
			b.lane = to(in.Params["step"].(string))
			b.rev++
			return ontology.Result{ID: b.id}, nil
		}})
	// A buggy action: it takes a step and leaves the lane where it was.
	ontology.AddAction(w.reg, ontology.ActionType[string, *box]{Name: "box.stall", Label: "Stall", LabelZh: "停", On: "box", Permission: "yard:box.move", Agent: ontology.Never,
		Params: map[string]ontology.Param{"step": {Type: ontology.Enum, Required: true, Transition: "lane"}},
		Apply: func(_ context.Context, _ string, b *box, _ ontology.Input) (ontology.Result, error) {
			b.rev++
			return ontology.Result{ID: b.id}, nil
		}})
	if err := w.reg.Check(); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *boxWorld) open(t *testing.T, ctx context.Context, caller, id, action string) ontology.ActionState {
	t.Helper()
	o, err := w.reg.GetObject(ctx, caller, "box", id, "")
	if err != nil {
		t.Fatal(err)
	}
	return stateOf(t, o, action)
}

func TestOpenTransitionsFollowStateVariantAndModule(t *testing.T) {
	w := newBoxes(t)
	ctx := context.Background()
	// A small box in a: ab, and ac for a person.
	if s := w.open(t, ctx, "member", "b1", "box.move"); !s.Allowed || !slices.Equal(s.Open["step"], []string{"ab", "ac"}) {
		t.Fatalf("b1: %+v", s)
	}
	// A big box in b: bc, its variant's own.
	if s := w.open(t, ctx, "member", "b2", "box.move"); !slices.Equal(s.Open["step"], []string{"bc"}) {
		t.Fatalf("b2: %+v", s)
	}
	// A small box in b: nothing, so the action isn't allowed.
	if s := w.open(t, ctx, "member", "b3", "box.move"); s.Allowed || s.Reason != "wrong_state" {
		t.Fatalf("b3: %+v", s)
	}
	// A guest, who can't see the lane, is offered nothing.
	if s := w.open(t, ctx, "guest", "b1", "box.move"); s.Allowed || s.Open != nil {
		t.Fatalf("a guest: %+v", s)
	}
	// The module narrows, and can't widen.
	w.narrow = []string{"ac", "bc"}
	if s := w.open(t, ctx, "member", "b1", "box.move"); !slices.Equal(s.Open["step"], []string{"ac"}) {
		t.Fatalf("narrowed: %+v", s)
	}
	w.narrow = nil
	// Another transition is refused with the open ones.
	errs, _ := w.reg.Validate(ctx, "member", "box.move", ontology.ActionRequest{Object: "yard:box:b1", Params: json.RawMessage(`{"step":"bc"}`)})
	if len(errs) != 1 || errs[0].Code != "not_allowed" || !slices.Equal(errs[0].Allowed, []string{"ab", "ac"}) {
		t.Fatalf("bc on b1: %+v", errs)
	}
	// Applying one leaves the lane at its to.
	out, err := w.reg.Apply(ctx, "member", "box.move", ontology.ActionRequest{Object: "yard:box:b1", Revision: 1, Params: json.RawMessage(`{"step":"ab"}`)}, ontology.Input{Via: "person"})
	if err != nil || out.Object.Properties["lane"] != "b" {
		t.Fatalf("apply ab: %v %+v", err, out.Object)
	}
}

func TestATransitionMustLeaveItsTo(t *testing.T) {
	w := newBoxes(t)
	_, err := w.reg.Apply(context.Background(), "member", "box.stall", ontology.ActionRequest{Object: "yard:box:b1", Revision: 1, Params: json.RawMessage(`{"step":"ab"}`)}, ontology.Input{Via: "person"})
	var e *ontology.Error
	if !errors.As(err, &e) || e.Status != 500 || e.Code != "transition_not_held" {
		t.Fatalf("a stalled step: %v", err)
	}
	if len(w.reported) != 1 || !strings.Contains(w.reported[0], `transition "ab" left lane at a, not "b"`) {
		t.Fatalf("reported: %v", w.reported)
	}
}

func TestCheckRefusesBadTransitions(t *testing.T) {
	base := func(steps []ontology.Transition, params map[string]ontology.Param) error {
		reg := ontology.New(ontology.Options[string]{Module: "x", Prefix: "x", Version: 1,
			Authenticate: func(*http.Request) (string, ontology.Token, error) { return "", 0, nil },
			Who:          func(string) ontology.Who { return ontology.Who{} }, Can: func(string, string) bool { return true }})
		thing := thingType()
		thing.Properties = map[string]ontology.Property{"name": {Type: ontology.String}, "state": {Type: ontology.Enum, Values: []string{"a", "b"}},
			"secret": {Type: ontology.Enum, Values: []string{"a"}, Sensitivity: ontology.Personal}}
		thing.Transitions = map[string][]ontology.Transition{"state": steps}
		ontology.AddObject(reg, thing)
		ontology.AddAction(reg, ontology.ActionType[string, string]{Name: "thing.go", Label: "Go", LabelZh: "走", On: "thing", Permission: "x:go", Agent: ontology.Never, Params: params,
			Apply: func(context.Context, string, string, ontology.Input) (ontology.Result, error) {
				return ontology.Result{}, nil
			}})
		return reg.Check()
	}
	good := []ontology.Transition{{ID: "go", From: []string{"a"}, To: "b"}}
	pick := map[string]ontology.Param{"step": {Type: ontology.Enum, Transition: "state"}}
	if err := base(good, pick); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		steps  []ontology.Transition
		params map[string]ontology.Param
		want   string
	}{
		"an unknown to":       {[]ontology.Transition{{ID: "go", From: []string{"a"}, To: "z"}}, pick, `to "z" isn't one of its values`},
		"an empty from":       {[]ontology.Transition{{ID: "go", To: "b"}}, pick, `"go" has no from`},
		"a duplicate ID":      {append(slices.Clone(good), good[0]), pick, `"go" is declared twice`},
		"a variant":           {[]ontology.Transition{{ID: "go", From: []string{"a"}, To: "b", Variant: "v"}}, pick, "no variant_by"},
		"an agent tier":       {[]ontology.Transition{{ID: "go", From: []string{"a"}, To: "b", Agent: ontology.Propose}}, pick, "may only be closed to agents"},
		"with label":          {good, map[string]ontology.Param{"step": {Type: ontology.Enum, Transition: "state", Label: true}}, `isn't "label": true`},
		"with values":         {good, map[string]ontology.Param{"step": {Type: ontology.Enum, Transition: "state", Values: []string{"go"}}}, "not declared ones"},
		"two parameters":      {good, map[string]ontology.Param{"step": {Type: ontology.Enum, Transition: "state"}, "other": {Type: ontology.Enum, Transition: "state"}}, "at most one"},
		"a sensitive one":     {good, map[string]ontology.Param{"step": {Type: ontology.Enum, Transition: "secret"}}, "without a sensitivity"},
		"not an enum":         {good, map[string]ontology.Param{"step": {Type: ontology.String, Transition: "state"}}, "so it's an enum"},
		"an unknown property": {good, map[string]ontology.Param{"step": {Type: ontology.Enum, Transition: "phase"}}, `"phase" isn't one of thing's core enum properties`},
	}
	for name, tc := range cases {
		if err := base(tc.steps, tc.params); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %q, got %v", name, tc.want, err)
		}
	}
}

// --- the sales pack's stages as transitions ---

func TestThePacksStagesAreTransitions(t *testing.T) {
	w := newWorld(t)
	ref := dealRef(w.deal)
	d := w.call("GET", "/v1/ontology", w.as(w.rep), nil)
	steps := get(d.body, "tenant", "object_types", "deal", "transitions", "stage").([]any)
	if len(steps) != 4 || get(steps[0].(map[string]any), "from") == nil || steps[0].(map[string]any)["to"] != "商机" {
		t.Fatalf("transitions: %v", steps)
	}
	// At 商机, the step to 在跟 is the one open; one from 在跟 is refused with it.
	w.advance(ref, "商机")
	o := w.call("GET", "/v1/objects/deal/"+w.deal, w.as(w.rep), nil)
	if !strings.Contains(o.raw, `{"action":"deal.set_stage","allowed":true,"open":{"to":["在跟"]}}`) {
		t.Fatalf("at 商机: %s", o.raw)
	}
	v := w.call("POST", "/v1/actions/deal.set_stage/validate", w.as(w.rep), map[string]any{"object": ref, "params": map[string]any{"to": "中标待签"}})
	if !strings.Contains(v.raw, `{"param":"to","code":"not_allowed","allowed":["在跟"]}`) {
		t.Fatalf("a step from 在跟: %s", v.raw)
	}
	// Applying it leaves the stage at its to, citing the stage record written.
	a := w.call("POST", "/v1/actions/deal.set_stage/apply", w.as(w.rep), map[string]any{"object": ref, "revision": w.revision(w.rep, ref), "params": map[string]any{"to": "在跟"}})
	a.want(t, 200, "")
	if get(a.body, "object", "properties", "stage") != "在跟" {
		t.Fatalf("stage: %s", a.raw)
	}
	s := w.call("GET", "/v1/objects/deal/"+w.deal+"?sources=stage", w.as(w.rep), nil)
	records := w.m.Records()
	if want := "sales:record:" + records[len(records)-1].ID; !slices.Contains(toStrings(get(s.body, "sources", "stage")), want) {
		t.Fatalf("sources: %s, want %s", s.raw, want)
	}
}

func TestAStepClosedToAgents(t *testing.T) {
	w := newWorld(t)
	ref := dealRef(w.deal)
	// 交付 is people-only in this pack.
	closed := pack
	closed.PeopleOnly = []string{"交付"}
	if err := w.m.SetPack("t1", closed); err != nil {
		t.Fatal(err)
	}
	tools := func() string { raw, _ := json.Marshal(w.m.Registry.Tools()); return string(raw) }
	before := tools()
	w.advance(ref, "商机", "在跟", "中标待签")
	// The person is offered it; an agent isn't, and the action isn't allowed for it.
	o := w.call("GET", "/v1/objects/deal/"+w.deal, w.as(w.rep), nil)
	if !strings.Contains(o.raw, `"open":{"to":["交付"]}`) {
		t.Fatalf("the person: %s", o.raw)
	}
	got := toolData(t, first(w.tool("sales_get", w.rep, map[string]any{"ref": ref})))
	if strings.Contains(mustJSON(got["actions"]), "交付") || !strings.Contains(mustJSON(got["actions"]), `{"action":"deal.set_stage","allowed":false,"reason":"not_allowed_for_agents"}`) {
		t.Fatalf("the agent's get: %v", got["actions"])
	}
	described := toolData(t, first(w.tool("sales_describe", w.rep, map[string]any{"types": []string{"deal"}})))
	for _, raw := range get(described, "types", "deal", "transitions", "stage").([]any) {
		if raw.(map[string]any)["id"] == "交付" {
			t.Fatal("describe names a step closed to agents")
		}
	}
	// Propose, and act with auto-apply on and off, refuse it; nothing is drafted.
	drafts := len(w.call("GET", "/v1/proposals", w.as(w.rep), nil).body["proposals"].([]any))
	if out, isErr := w.tool("sales_propose", w.rep, map[string]any{"action": "deal.set_stage", "object": ref, "params": map[string]any{"to": "交付"}}); !isErr || !strings.HasPrefix(toolText(out), "not_allowed_for_agents") {
		t.Fatalf("propose: %s", toolText(out))
	}
	for i, grant := range []context.Context{grantOf("sales:read", "sales:propose", "sales:act", "sales:apply"), grantOf("sales:read", "sales:propose", "sales:act")} {
		out, _ := w.toolAs(grant, "sales_act", w.rep, map[string]any{"action": "deal.set_stage", "object": ref, "revision": w.revision(w.rep, ref), "params": map[string]any{"to": "交付"}, "request_id": "req-closed-0" + string(rune('1'+i))})
		if !strings.HasPrefix(toolText(out), "not_allowed_for_agents") {
			t.Fatalf("act %d: %s", i, toolText(out))
		}
	}
	if n := len(w.call("GET", "/v1/proposals", w.as(w.rep), nil).body["proposals"].([]any)); n != drafts {
		t.Fatal("a draft was stored")
	}
	// The person takes it through the route.
	w.advance(ref, "交付")
	// The tool list didn't change with the tenant's transitions.
	if tools() != before {
		t.Fatal("the tool list changed")
	}
}

// --- a broken tenant layer is served partially ---

func TestABrokenLayerIsServedWithoutItsBrokenParts(t *testing.T) {
	core := ledgermod.New(nil).Registry.Core()
	good := ontology.Tenant{Revision: 2, ObjectTypes: map[string]ontology.TenantType{
		"deal": {Values: map[string][]string{"stage": {"open", "won"}},
			ValueInfo:   map[string][]ontology.ValueInfo{"stage": {{Value: "open", Label: "Open"}}},
			Transitions: map[string][]ontology.Transition{"stage": {{ID: "win", From: []string{"open"}, To: "won"}}}},
		"stakeholder": {Properties: map[string]ontology.Property{"hobby": {Type: ontology.Text}, "pet": {Type: ontology.Text}, "club": {Type: ontology.Text}}},
	}, ActionTypes: map[string]ontology.TenantAction{"record.add": {Values: map[string][]string{"kind": {"call"}}}}}
	if kept, problems := ontology.SanitizeTenant(core, good); len(problems) != 0 || mustJSON(kept) != mustJSON(good) {
		t.Fatalf("a sound layer: %v\n%s\n%s", problems, mustJSON(kept), mustJSON(good))
	}
	type breakage struct {
		edit func(*ontology.Tenant)
		want string
		gone func(ontology.Tenant) bool
	}
	clone := func() ontology.Tenant {
		var c ontology.Tenant
		_ = json.Unmarshal([]byte(mustJSON(good)), &c)
		return c
	}
	cases := map[string]breakage{
		"a property under a core name": {func(l *ontology.Tenant) {
			l.ObjectTypes["stakeholder"].Properties["name"] = ontology.Property{Type: ontology.Text}
		},
			"redeclares a core property", func(l ontology.Tenant) bool {
				_, ok := l.ObjectTypes["stakeholder"].Properties["name"]
				return !ok && len(l.ObjectTypes["stakeholder"].Properties) == 3
			}},
		"values on a string": {func(l *ontology.Tenant) { l.ObjectTypes["deal"].Values["name"] = []string{"x"} },
			"not an enum", func(l ontology.Tenant) bool {
				return l.ObjectTypes["deal"].Values["name"] == nil && len(l.ObjectTypes["deal"].Values["stage"]) == 2
			}},
		"values on a transition parameter": {func(l *ontology.Tenant) {
			l.ActionTypes["deal.set_stage"] = ontology.TenantAction{Values: map[string][]string{"to": {"won"}}}
		},
			"picks a transition", func(l ontology.Tenant) bool { return l.ActionTypes["deal.set_stage"].Values["to"] == nil }},
		"value_info for a value it hasn't": {func(l *ontology.Tenant) {
			d := l.ObjectTypes["deal"]
			d.ValueInfo["stage"] = append(d.ValueInfo["stage"], ontology.ValueInfo{Value: "lost"})
		}, `"lost" isn't one of its values`, func(l ontology.Tenant) bool { return len(l.ObjectTypes["deal"].ValueInfo["stage"]) == 1 }},
		"a step to a value it hasn't": {func(l *ontology.Tenant) {
			d := l.ObjectTypes["deal"]
			d.Transitions["stage"] = append(d.Transitions["stage"], ontology.Transition{ID: "lose", From: []string{"open"}, To: "lost"})
		}, `to "lost" isn't one of its values`, func(l ontology.Tenant) bool { return len(l.ObjectTypes["deal"].Transitions["stage"]) == 1 }},
		"a step from a value that was left out": {func(l *ontology.Tenant) {
			// The value "lost" is added to a string, so it's left out, and a step from it goes too.
			l.ObjectTypes["deal"].Values["name"] = []string{"lost"}
			d := l.ObjectTypes["deal"]
			d.Transitions["stage"] = append(d.Transitions["stage"], ontology.Transition{ID: "revive", From: []string{"lost"}, To: "open"})
		}, `from "lost" isn't one of its values`, func(l ontology.Tenant) bool { return len(l.ObjectTypes["deal"].Transitions["stage"]) == 1 }},
		"an added type": {func(l *ontology.Tenant) { l.ObjectTypes["invoice"] = ontology.TenantType{} },
			"isn't a core type", func(l ontology.Tenant) bool { _, ok := l.ObjectTypes["invoice"]; return !ok }},
	}
	for name, tc := range cases {
		broken := clone()
		tc.edit(&broken)
		kept, problems := ontology.SanitizeTenant(core, broken)
		if len(problems) == 0 || !strings.Contains(strings.Join(problems, "; "), tc.want) {
			t.Errorf("%s: problems %v, want %q", name, problems, tc.want)
		}
		if !tc.gone(kept) {
			t.Errorf("%s: kept %s", name, mustJSON(kept))
		}
		// Nothing is ever added: the kept layer is the sound one, or less.
		if strings.Contains(mustJSON(kept), "invoice") || len(kept.ObjectTypes["deal"].Transitions["stage"]) > 1 {
			t.Errorf("%s: something was added: %s", name, mustJSON(kept))
		}
	}
}

func TestAStoredBrokenPackIsServedPartiallyAndReportedOnce(t *testing.T) {
	w := newWorld(t)
	// A pack whose person field takes a core property's name, stored before packs were checked.
	broken := pack
	broken.Version = 9
	broken.Fields = append(slices.Clone(pack.Fields), ledgermod.Field{Key: "name", Name: "Name again"})
	if err := w.m.SetPack("t1", broken); err == nil || !strings.Contains(err.Error(), "redeclares a core property") {
		t.Fatalf("saving it: %v", err)
	}
	before := w.call("GET", "/v1/ontology", w.as(w.rep), nil)
	if before.body["tenant"].(map[string]any)["partial"] != nil {
		t.Fatal("the refused pack reached the descriptor")
	}
	w.m.LoadPack("t1", broken)
	d := w.call("GET", "/v1/ontology", w.as(w.rep), nil)
	d.want(t, 200, "")
	tenant := d.body["tenant"].(map[string]any)
	props := get(tenant, "object_types", "stakeholder", "properties").(map[string]any)
	if tenant["partial"] != true || props["name"] != nil || props["F"] == nil || props["hobby"] == nil {
		t.Fatalf("partial layer: %v", tenant)
	}
	w.call("POST", "/v1/objects/stakeholder/search", w.as(w.rep), map[string]any{}).want(t, 200, "")
}

func TestReportIsOncePerTenantAndRevision(t *testing.T) {
	var mu sync.Mutex
	var reported []string
	layer := ontology.Tenant{Revision: 1, ObjectTypes: map[string]ontology.TenantType{"thing": {Properties: map[string]ontology.Property{"name": {Type: ontology.Integer}}}}}
	fail := false
	reg := ontology.New(ontology.Options[string]{Module: "x", Prefix: "x", Version: 1,
		Authenticate: func(*http.Request) (string, ontology.Token, error) { return "u", ontology.PersonToken, nil },
		Who:          func(string) ontology.Who { return ontology.Who{Tenant: "t", User: "u"} }, Can: func(string, string) bool { return true },
		Tenant: func(context.Context, string) (ontology.Tenant, error) {
			if fail {
				return ontology.Tenant{}, errors.New("the database is down")
			}
			return layer, nil
		},
		Report: func(_ context.Context, tenant string, problems []string) {
			mu.Lock()
			defer mu.Unlock()
			reported = append(reported, tenant+": "+strings.Join(problems, "; "))
		}})
	ontology.AddObject(reg, thingType())
	for range 3 {
		if _, err := reg.Describe(context.Background(), "u"); err != nil {
			t.Fatal(err)
		}
	}
	if len(reported) != 1 || !strings.HasPrefix(reported[0], "t: tenant: thing.name: redeclares") {
		t.Fatalf("reported: %v", reported)
	}
	layer.Revision = 2
	_, _ = reg.Describe(context.Background(), "u")
	if len(reported) != 2 {
		t.Fatalf("a new revision isn't reported: %v", reported)
	}
	// The module's own error still fails the call.
	fail = true
	if _, err := reg.Describe(context.Background(), "u"); err == nil {
		t.Fatal("a Tenant error was served")
	}
}
