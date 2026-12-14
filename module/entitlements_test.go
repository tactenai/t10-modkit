package module

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tactenai/t10-modkit/svcauth"
)

func entitlementsServer(t *testing.T, status int, body string) *Entitlements {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer svc" || r.URL.Query().Get("module") != "collab" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &Entitlements{URL: srv.URL, Module: "collab", Prefix: "work", Tokens: svcauth.Static("svc")}
}

func TestEntitlementsRead(t *testing.T) {
	ok := `{"tenant_id":"ten_a","tenant_status":"active","module":"collab","users":[{"user_id":"usr_1","active":true,"account_status":"active","membership_status":"active","tenant_admin":false,"grants":[{"permission":"work:admin"},{"permission":"crm:read"}]}]}`
	e, err := entitlementsServer(t, 200, ok).Read(context.Background(), "ten_a", "usr_1")
	if err != nil || !e.InGoodStanding() || !e.Holds("work:admin") || len(e.Permissions) != 1 {
		t.Fatalf("got %+v %v; want work:admin only, under the prefix", e, err)
	}
	for _, c := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"unknown module", `{"error":"unknown_module"}`, 404, ErrUnknownModule},
		{"no such member", `{"error":"not_found"}`, 404, ErrNoStanding},
		{"refused", `{"error":"forbidden"}`, 403, ErrForbidden},
		{"down", ``, 503, ErrUnavailable},
		{"someone else", `{"tenant_id":"ten_a","module":"collab","users":[{"user_id":"usr_2"}]}`, 200, ErrUnavailable},
	} {
		if _, err := entitlementsServer(t, c.status, c.body).Read(context.Background(), "ten_a", "usr_1"); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	suspended := `{"tenant_id":"ten_a","tenant_status":"suspended","module":"collab","users":[{"user_id":"usr_1","active":true,"account_status":"active","membership_status":"active"}]}`
	if e, err := entitlementsServer(t, 200, suspended).Read(context.Background(), "ten_a", "usr_1"); err != nil || e.InGoodStanding() {
		t.Fatalf("a suspended tenant: %+v %v", e, err)
	}
}

func TestManifestExtraCantReplaceFields(t *testing.T) {
	m := &Manifest{ID: "collab", Prefix: "work", Extra: map[string]any{"trigger_events": []string{"work.offered"}, "id": "spoof"}}
	doc := m.Document()
	if doc["id"] != "collab" || doc["action_prefix"] != "work" || doc["trigger_events"] == nil {
		t.Fatalf("document %v", doc)
	}
}
