package module

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestManifestOnlyService(t *testing.T) {
	down := false
	m := &Manifest{
		ID: "automations", Features: []string{"events"},
		Person: func(_ context.Context, header string) error {
			switch header {
			case "Bearer person":
				return nil
			case "":
				return ErrUnauthorized
			default:
				return ErrForbidden
			}
		},
		Ping: func(context.Context) error {
			if down {
				return errors.New("down")
			}
			return nil
		},
	}
	mux := http.NewServeMux()
	m.Register(mux)
	call := func(path, auth string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, body
	}

	code, body := call("/v1/module", "Bearer person")
	if code != 200 || body["id"] != "automations" || body["action_prefix"] != "automations" || body["api_version"] != float64(1) || body["enabled"] != true {
		t.Fatalf("manifest %d %v", code, body)
	}
	if f, _ := body["features"].([]any); len(f) != 1 || f[0] != "events" {
		t.Fatalf("features %v", body["features"])
	}
	if _, ok := body["app"]; ok {
		t.Fatal("a service with no app announced one")
	}
	if code, body := call("/v1/module", ""); code != 401 || body["error"] != "unauthorized" {
		t.Fatalf("no token: %d %v", code, body)
	}
	if code, body := call("/v1/module", "Bearer service"); code != 403 || body["error"] != "forbidden" {
		t.Fatalf("service token: %d %v", code, body)
	}
	if code, _ := call("/healthz", ""); code != 200 {
		t.Fatalf("healthz %d", code)
	}
	if code, _ := call("/readyz", ""); code != 200 {
		t.Fatalf("readyz %d", code)
	}
	down = true
	if code, body := call("/readyz", ""); code != 503 || body["error"] != "database_unavailable" {
		t.Fatalf("readyz while down: %d %v", code, body)
	}
}

func TestModuleManifestBody(t *testing.T) {
	code, body := serve(t, testModule(Fake{Caller: admin}), "GET", "/v1/module", "person", "")
	raw, _ := json.Marshal(body)
	want := `{"action_prefix":"crm","api_version":1,"app":{"label":"CRM","label_zh":"CRM","url":"http://app.example"},"enabled":true,"features":["notifications","agent_tools"],"id":"crm"}`
	if code != 200 || string(raw) != want {
		t.Fatalf("manifest %d\n got %s\nwant %s", code, raw, want)
	}
}
