package ontology_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/tactenai/t10-modkit/ontology"
	"github.com/tactenai/t10-modkit/ontology/search"
)

// hinted is a registry with one type declaring the given notes and searches.
func hinted(notes string, searches map[string]ontology.NamedSearch, ops []ontology.Op) *ontology.Registry[string] {
	reg := ontology.New(ontology.Options[string]{Module: "m", Prefix: "m", Version: 1,
		Authenticate: func(*http.Request) (string, ontology.Token, error) { return "u", ontology.PersonToken, nil },
		Who:          func(string) ontology.Who { return ontology.Who{Tenant: "t", User: "u"} },
		Can:          func(string, string) bool { return true }})
	ontology.AddObject(reg, ontology.ObjectType[string, thing]{Name: "thing", Label: "Thing", LabelZh: "物", Title: "name",
		Properties: map[string]ontology.Property{
			"name":  {Type: ontology.String},
			"state": {Type: ontology.Enum, Values: []string{"open", "done"}},
			"owner": {Type: ontology.Ref, To: "auth:user"},
			"phone": {Type: ontology.String, Sensitivity: ontology.Contact},
		},
		AgentNotes: notes, Searches: searches, Ops: ops,
		Search: func(context.Context, string, ontology.Query) ([]thing, error) { return nil, nil },
		Count:  func(context.Context, string, ontology.Query, int) (int, error) { return 0, nil },
		Get:    func(_ context.Context, _ string, id string) (thing, error) { return thing{ID: id}, nil },
		View: func(_ context.Context, _ string, r thing) ontology.Object {
			return ontology.Object{ID: r.ID, Revision: 1}
		}})
	return reg
}

func named(body string) ontology.NamedSearch {
	return ontology.NamedSearch{Label: "L", LabelZh: "标", Description: "d", Body: json.RawMessage(body)}
}

func TestHintsAreCheckedAtRegistration(t *testing.T) {
	good := map[string]ontology.NamedSearch{
		"mine":     named(`{"filter":{"and":[{"property":"owner","op":"eq","value":"$me"},{"property":"state","op":"ne","value":"done"}]}}`),
		"by_state": named(`{"count_by":"state","limit":0}`),
	}
	if err := hinted("Mine is owner eq $me.", good, search.All).Check(); err != nil {
		t.Fatalf("good hints refused: %v", err)
	}
	for want, reg := range map[string]*ontology.Registry[string]{
		"more than 600":        hinted(strings.Repeat("a", ontology.MaxAgentNotes+1), nil, search.All),
		"lowercase words":      hinted("", map[string]ontology.NamedSearch{"Mine": named(`{}`)}, search.All),
		"needs label":          hinted("", map[string]ontology.NamedSearch{"x": {Body: json.RawMessage(`{}`)}}, search.All),
		"doesn't take exists":  hinted("", map[string]ontology.NamedSearch{"x": named(`{"filter":{"property":"owner","op":"exists","value":false}}`)}, nil),
		"sensitive":            hinted("", map[string]ontology.NamedSearch{"x": named(`{"filter":{"property":"phone","op":"eq","value":"1"}}`)}, search.All),
		"isn't a property":     hinted("", map[string]ontology.NamedSearch{"x": named(`{"filter":{"property":"colour","op":"eq","value":"1"}}`)}, search.All),
		"can't count by value": hinted("", map[string]ontology.NamedSearch{"x": named(`{"count_by":"state","limit":0}`)}, nil),
	} {
		err := reg.Check()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

// Describe answers a type's notes and searches in full, in the asked
// language, and only search names in the index.
func TestDescribeGivesNotesAndSearches(t *testing.T) {
	w := newWorld(t)
	index := toolData(t, first(w.tool("sales_describe", w.rep, map[string]any{})))
	if got := texts(get(index, "types", "deal", "searches")); strings.Join(got, ",") != "by_band,large" || get(index, "types", "deal", "agent_notes") != nil {
		t.Fatalf("index: %v", get(index, "types", "deal"))
	}
	d := toolData(t, first(w.tool("sales_describe", w.rep, map[string]any{"types": []string{"deal"}, "language": "zh"})))
	if !strings.Contains(get(d, "types", "deal", "agent_notes").(string), "count_by") ||
		get(d, "types", "deal", "searches", "large", "label") != "大额商机" || get(d, "types", "deal", "searches", "by_band", "body", "count_by") != "band" {
		t.Fatalf("deal in full: %v", get(d, "types", "deal"))
	}
}

// A named search runs as declared, a filter beside it narrows it, and an
// unknown name lists the type's searches; the tool takes count_by and limit 0.
func TestNamedSearches(t *testing.T) {
	w := newWorld(t)
	w.m.AddDeal(w.rep, w.account, "Big one", 500_000_00, "")
	w.m.AddDeal(w.rep, w.account, "Huge one", 900_000_00, "")
	agent := grantOf("sales:read")
	out, isErr := w.toolAs(agent, "sales_search", w.rep, map[string]any{"type": "deal", "named": "large"})
	if isErr {
		t.Fatal(toolText(out))
	}
	objs := toolData(t, out)["objects"].([]any)
	if len(objs) != 3 || objs[0].(map[string]any)["title"] != "Huge one" {
		t.Fatalf("large, largest first: %s", toolText(out))
	}
	out, _ = w.toolAs(agent, "sales_search", w.rep, map[string]any{"type": "deal", "named": "large", "filter": map[string]any{"property": "name", "op": "contains", "value": "one"}})
	if n := len(toolData(t, out)["objects"].([]any)); n != 2 {
		t.Fatalf("narrowed: %s", toolText(out))
	}
	out, _ = w.toolAs(agent, "sales_search", w.rep, map[string]any{"type": "deal", "named": "by_band"})
	if d := toolData(t, out); len(d["objects"].([]any)) != 0 || d["counts"] == nil {
		t.Fatalf("by_band: %s", toolText(out))
	}
	// count_by and limit 0 straight through the tool.
	out, isErr = w.toolAs(agent, "sales_search", w.rep, map[string]any{"type": "deal", "count_by": "band", "limit": 0})
	if isErr || toolData(t, out)["counts"] == nil {
		t.Fatalf("count_by through the tool: %s", toolText(out))
	}
	out, isErr = w.toolAs(agent, "sales_search", w.rep, map[string]any{"type": "deal", "named": "late"})
	if !isErr || !strings.HasPrefix(toolText(out), "unknown_search") || !strings.Contains(toolText(out), `"allowed":["by_band","large"]`) {
		t.Fatalf("unknown: %s", toolText(out))
	}
	// The HTTP route takes named too.
	a := w.call("POST", "/v1/objects/deal/search", w.as(w.rep), map[string]any{"named": "large", "limit": 1})
	a.want(t, 200, "")
	if len(a.body["objects"].([]any)) != 1 || a.body["total"].(float64) != 3 {
		t.Fatalf("route: %s", a.raw)
	}
}

// check on act validates as an apply would and changes nothing.
func TestActCheckChangesNothing(t *testing.T) {
	w := newWorld(t)
	ref := dealRef(w.deal)
	agent := grantOf("sales:read", "sales:propose", "sales:act")
	before := w.revision(w.rep, ref)
	out, isErr := w.toolAs(agent, "sales_act", w.rep, map[string]any{"action": "record.add", "object": ref, "revision": before,
		"params": map[string]any{"kind": "拜访", "summary": "met"}, "check": true})
	if isErr || toolData(t, out)["valid"] != true {
		t.Fatalf("valid check: %s", toolText(out))
	}
	if after := w.revision(w.rep, ref); after != before {
		t.Fatalf("a check changed the deal: %d to %d", before, after)
	}
	out, isErr = w.toolAs(agent, "sales_act", w.rep, map[string]any{"action": "record.add", "object": ref, "revision": before, "params": map[string]any{"kind": "nope"}, "check": true})
	if d := toolData(t, out); isErr || d["valid"] != false || len(d["errors"].([]any)) == 0 {
		t.Fatalf("invalid check: %s", toolText(out))
	}
	out, isErr = w.toolAs(agent, "sales_act", w.rep, map[string]any{"action": "deal.set_discount", "object": ref, "params": map[string]any{"percent": "5"}, "check": true})
	if !isErr || !strings.HasPrefix(toolText(out), "not_allowed_for_agents") {
		t.Fatalf("never tier: %s", toolText(out))
	}
	// Without check, request_id is still required.
	out, isErr = w.toolAs(agent, "sales_act", w.rep, map[string]any{"action": "record.add", "object": ref, "revision": before, "params": map[string]any{"kind": "拜访", "summary": "met"}})
	if !isErr || !strings.HasPrefix(toolText(out), "invalid_arguments") {
		t.Fatalf("no request_id: %s", toolText(out))
	}
}
