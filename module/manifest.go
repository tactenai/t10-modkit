package module

import (
	"cmp"
	"context"
	"net/http"
	"time"

	"github.com/tactenai/t10-modkit/httpjson"
)

// Manifest is the part of the module contract every service behind Workbench's module proxy
// answers, whatever its access rules: /healthz, /readyz and GET /v1/module, with the error
// body every t10 API uses. A business module gets it from Module.Register. A platform service
// that keeps its own access checks, such as runner tokens or /v1/me/access, registers a
// Manifest alone.
type Manifest struct {
	// ID is the MODULE_ID; Prefix its action prefix, ID when empty.
	ID, Prefix string
	// Label is its name in workbench, LabelZH its Chinese name (Label when empty); PublicURL
	// its web app's address, empty for a module with no app of its own.
	Label, LabelZH, PublicURL string
	// Sections are its web app's pages, for its rail and Workbench's menu.
	Sections []Section
	// Features are the optional parts it serves, such as notifications, groups or events.
	Features []string
	// Person checks the reader's Authorization header, which must be a person's token: it
	// returns nil, or ErrUnauthorized, ErrForbidden or ErrUnavailable.
	Person func(ctx context.Context, header string) error
	// Ping reports whether what it needs, such as its database, answers; nil means nothing.
	Ping func(context.Context) error
	// AuthReady reports whether it can check tokens; nil means it always can.
	AuthReady func(context.Context) error
	// Extra holds further manifest fields the contract defines, such as trigger_events. It
	// can't replace the ones above.
	Extra map[string]any
}

// Register adds /healthz, /readyz and GET /v1/module to mux.
func (m *Manifest) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", Healthz)
	mux.HandleFunc("GET /readyz", Readyz(m.Ping, m.AuthReady))
	mux.HandleFunc("GET /v1/module", func(w http.ResponseWriter, r *http.Request) {
		if m.Person == nil {
			Refuse(w, ErrUnavailable)
			return
		}
		if err := m.Person(r.Context(), r.Header.Get("Authorization")); err != nil {
			Refuse(w, err)
			return
		}
		Reply(w, 200, m.Document())
	})
}

// Document is the manifest's JSON body.
func (m *Manifest) Document() map[string]any {
	doc := map[string]any{}
	for k, v := range m.Extra {
		doc[k] = v
	}
	for k, v := range map[string]any{
		"id": m.ID, "api_version": 1, "action_prefix": cmp.Or(m.Prefix, m.ID), "enabled": true,
		"features": append([]string{}, m.Features...),
	} {
		doc[k] = v
	}
	if m.PublicURL != "" || m.Label != "" || len(m.Sections) > 0 {
		app := map[string]any{"url": m.PublicURL, "label": m.Label, "label_zh": cmp.Or(m.LabelZH, m.Label)}
		if len(m.Sections) > 0 {
			app["nav"] = m.Sections
		}
		doc["app"] = app
	}
	return doc
}

// Healthz answers that the process runs.
func Healthz(w http.ResponseWriter, _ *http.Request) {
	Reply(w, 200, map[string]string{"status": "ok"})
}

// Readyz answers 503 database_unavailable when ping fails, 503 authorization_unavailable when
// authReady does, and 200 otherwise. Either may be nil.
func Readyz(ping, authReady func(context.Context) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if ping != nil && ping(ctx) != nil {
			httpjson.Error(w, 503, "database_unavailable", "")
			return
		}
		if authReady != nil && authReady(ctx) != nil {
			httpjson.Error(w, 503, "authorization_unavailable", "")
			return
		}
		Reply(w, 200, map[string]string{"status": "ready"})
	}
}
