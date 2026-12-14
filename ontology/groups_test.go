package ontology_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tactenai/t10-modkit/ontology"
)

// Drafts made in one batch are a group, confirmed or dismissed together or
// one by one (specs: ontology/actions, ontology/agent-tools).

func send(object, title string) ontology.BatchDraft {
	params, _ := json.Marshal(map[string]any{"title": title})
	return ontology.BatchDraft{Action: "ticket.send", Object: object, Params: params}
}

func TestABatchIsStoredAllOrNone(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	ref := dealRef(w.deal)
	group, drafts, err := w.m.Registry.ProposeBatch(ctx, w.rep, "agent:a", "Send two tickets", []ontology.BatchDraft{send(ref, "One"), send(ref, "Two")})
	if err != nil || len(drafts) != 2 || drafts[0].Group.ID != group.ID || group.Title != "Send two tickets" {
		t.Fatalf("batch: %+v %+v %v", group, drafts, err)
	}
	listed, _ := w.m.Registry.Proposals(ctx, w.rep)
	if len(listed) != 2 || listed[0].Group == nil || listed[0].Group.ID != group.ID {
		t.Fatalf("listed: %+v", listed)
	}

	// One refused draft: nothing is stored, and the refusal names it by index.
	bad := send(ref, "x")
	bad.Params = json.RawMessage(`{}`)
	_, _, err = w.m.Registry.ProposeBatch(ctx, w.rep, "agent:a", "Mixed", []ontology.BatchDraft{send(ref, "Fine"), bad, {Action: "deal.set_discount", Object: ref, Params: json.RawMessage(`{"percent":"5"}`)}})
	var e *ontology.Error
	if !errors.As(err, &e) || e.Code != "invalid_params" || len(e.Drafts) != 2 || e.Drafts[0].Index != 1 || e.Drafts[0].Errors[0].Code != "required" ||
		e.Drafts[1].Index != 2 || e.Drafts[1].Code != "not_allowed_for_agents" {
		t.Fatalf("refused batch: %+v", err)
	}
	if listed, _ := w.m.Registry.Proposals(ctx, w.rep); len(listed) != 2 {
		t.Fatalf("a refused batch stored drafts: %d", len(listed))
	}

	// Too few, too many, no title.
	for _, b := range [][]ontology.BatchDraft{{send(ref, "Alone")}, make([]ontology.BatchDraft, 21)} {
		if _, _, err := w.m.Registry.ProposeBatch(ctx, w.rep, "agent:a", "T", b); !errors.As(err, &e) || e.Code != "invalid_arguments" {
			t.Errorf("%d drafts: %v", len(b), err)
		}
	}
	if _, _, err := w.m.Registry.ProposeBatch(ctx, w.rep, "agent:a", " ", []ontology.BatchDraft{send(ref, "A"), send(ref, "B")}); !errors.As(err, &e) || e.Code != "invalid_arguments" {
		t.Errorf("no title: %v", err)
	}
}

func TestABatchThatDoesntFitStoresNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	ref := dealRef(w.deal)
	for range ontology.ProposalLimit - 1 {
		if _, _, err := w.m.Registry.Propose(ctx, w.rep, "agent:a", "ticket.send", ontology.ActionRequest{Object: ref, Params: json.RawMessage(`{"title":"x"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := w.m.Registry.ProposeBatch(ctx, w.rep, "agent:a", "Two more", []ontology.BatchDraft{send(ref, "A"), send(ref, "B")})
	if !errors.Is(err, ontology.ErrTooManyProposals) {
		t.Fatalf("over the limit: %v", err)
	}
	if listed, _ := w.m.Registry.Proposals(ctx, w.rep); len(listed) != ontology.ProposalLimit-1 {
		t.Fatalf("stored %d", len(listed))
	}
}

func TestConfirmAGroup(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	ref := dealRef(w.deal)
	other := w.m.AddDeal(w.rep, w.account, "Spare parts", 1, "")
	// Two sends to one deal: the second is compared with the revision the first left.
	group, _, err := w.m.Registry.ProposeBatch(ctx, w.rep, "agent:a", "Three tickets", []ontology.BatchDraft{send(ref, "One"), send(ref, "Two"), send(dealRef(other), "Three")})
	if err != nil {
		t.Fatal(err)
	}
	// Someone changes the other deal after the drafts were made.
	w.call("POST", "/v1/actions/ticket.send/apply", w.as(w.rep), map[string]any{"object": dealRef(other), "revision": w.revision(w.rep, dealRef(other)), "params": map[string]any{"title": "Meanwhile"}}).want(t, 200, "")

	// Someone else's group is not found.
	if _, err := w.m.Registry.ConfirmGroup(ctx, w.rival, group.ID); !errors.Is(err, ontology.ErrNotFound) {
		t.Fatalf("rival: %v", err)
	}
	results, err := w.m.Registry.ConfirmGroup(ctx, w.rep, group.ID)
	if err != nil || len(results) != 3 {
		t.Fatalf("confirm: %+v %v", results, err)
	}
	if results[0].Object == nil || results[1].Object == nil || results[2].Error == nil || results[2].Error.Code != "stale_revision" {
		t.Fatalf("results: %+v", results)
	}
	// The stale one stays open, and confirming it alone against the current revision applies it.
	open, _ := w.m.Registry.Proposals(ctx, w.rep)
	if len(open) != 1 || open[0].ID != results[2].Proposal {
		t.Fatalf("open after: %+v", open)
	}
	if _, err := w.m.Registry.Confirm(ctx, w.rep, open[0].ID, ontology.ConfirmRequest{Revision: w.revision(w.rep, dealRef(other))}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.m.Registry.ConfirmGroup(ctx, w.rep, group.ID); !errors.Is(err, ontology.ErrProposalClosed) {
		t.Fatalf("a group with nothing open: %v", err)
	}
}

func TestDismissAGroupAfterOneWasConfirmedAlone(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	ref := dealRef(w.deal)
	group, drafts, err := w.m.Registry.ProposeBatch(ctx, w.rep, "agent:a", "Three", []ontology.BatchDraft{send(ref, "A"), send(ref, "B"), send(ref, "C")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.m.Registry.Confirm(ctx, w.rep, drafts[0].ID, ontology.ConfirmRequest{}); err != nil {
		t.Fatal(err)
	}
	dismissed, err := w.m.Registry.DismissGroup(ctx, w.rep, group.ID)
	if err != nil || len(dismissed) != 2 {
		t.Fatalf("dismissed: %v %v", dismissed, err)
	}
	if open, _ := w.m.Registry.Proposals(ctx, w.rep); len(open) != 0 {
		t.Fatalf("open: %+v", open)
	}
	if _, err := w.m.Registry.DismissGroup(ctx, w.rep, group.ID); !errors.Is(err, ontology.ErrProposalClosed) {
		t.Fatalf("again: %v", err)
	}
}

// The tools and routes, as an agent and a person reach groups.
func TestBatchesThroughToolsAndRoutes(t *testing.T) {
	w := newWorld(t)
	ref := dealRef(w.deal)
	agent := grantOf("sales:read", "sales:propose", "sales:act")
	batch := []any{
		map[string]any{"action": "ticket.send", "object": ref, "params": map[string]any{"title": "One"}},
		map[string]any{"action": "ticket.send", "object": ref, "params": map[string]any{"title": "Two"}},
	}
	out, isErr := w.toolAs(agent, "sales_propose", w.rep, map[string]any{"title": "Send two tickets", "drafts": batch})
	if isErr {
		t.Fatal(toolText(out))
	}
	made := toolData(t, out)
	groupID := get(made, "group", "id").(string)
	if len(made["proposals"].([]any)) != 2 {
		t.Fatalf("made: %v", made)
	}

	// Refused: each refused draft by its index, as data; nothing stored.
	out, isErr = w.toolAs(agent, "sales_propose", w.rep, map[string]any{"title": "Bad", "drafts": []any{batch[0], map[string]any{"action": "ticket.send", "object": ref, "params": map[string]any{}}}})
	if !isErr || !strings.HasPrefix(toolText(out), "invalid_params") || !strings.Contains(toolText(out), `"drafts":[{"index":1`) {
		t.Fatalf("refused batch: %s", toolText(out))
	}
	for _, args := range []map[string]any{
		{"action": "ticket.send", "object": ref, "drafts": batch},
		{"action": "ticket.send", "object": ref, "title": "No drafts", "params": map[string]any{"title": "x"}},
	} {
		if out, isErr := w.toolAs(agent, "sales_propose", w.rep, args); !isErr || !strings.HasPrefix(toolText(out), "invalid_arguments") {
			t.Errorf("%v: %s", args, toolText(out))
		}
	}

	// The person sees the group, and confirms it with one route.
	listed := w.call("GET", "/v1/proposals", w.as(w.rep), nil)
	if ps := listed.body["proposals"].([]any); len(ps) != 2 || get(ps[0].(map[string]any), "group", "title") != "Send two tickets" {
		t.Fatalf("listed: %s", listed.raw)
	}
	w.call("POST", "/v1/proposals/groups/"+groupID+"/confirm", w.as(w.rival), nil).want(t, 404, "not_found")
	confirmed := w.call("POST", "/v1/proposals/groups/"+groupID+"/confirm", w.as(w.rep), nil)
	confirmed.want(t, 200, "")
	if rs := confirmed.body["results"].([]any); len(rs) != 2 || rs[0].(map[string]any)["object"] == nil || rs[1].(map[string]any)["object"] == nil {
		t.Fatalf("confirmed: %s", confirmed.raw)
	}
	w.call("POST", "/v1/proposals/groups/"+groupID+"/dismiss", w.as(w.rep), nil).want(t, 409, "proposal_closed")

	// The agent withdraws a second batch; activity shows it closed, with its group.
	out, _ = w.toolAs(agent, "sales_propose", w.rep, map[string]any{"title": "Never mind", "drafts": batch})
	second := get(toolData(t, out), "group", "id").(string)
	out, isErr = w.toolAs(agent, "sales_withdraw", w.rep, map[string]any{"group_id": second})
	if isErr || len(toolData(t, out)["withdrawn"].([]any)) != 2 {
		t.Fatalf("withdraw group: %s", toolText(out))
	}
	out, _ = w.toolAs(agent, "sales_activity", w.rep, map[string]any{})
	withdrawn := 0
	for _, e := range toolData(t, out)["closed"].([]any) {
		e := e.(map[string]any)
		if e["status"] == "withdrawn" && get(e, "group", "id") == second {
			withdrawn++
		}
	}
	if withdrawn != 2 {
		t.Fatalf("activity: %s", toolText(out))
	}
	if out, isErr := w.toolAs(agent, "sales_withdraw", w.rep, map[string]any{"group_id": second, "proposal_id": "x"}); !isErr || !strings.HasPrefix(toolText(out), "invalid_arguments") {
		t.Errorf("two ids: %s", toolText(out))
	}
}
