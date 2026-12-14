// Package module is what every business module's service answers, so a module's own code is
// only its tools and its web app: /readyz, /v1/module (the manifest workbench reads),
// /v1/access, /v1/me/nav, /v1/notifications, its tools at /mcp, and its web app's sign-in and
// frame, with a person's token and an agent's delegated token checked against auth-server
// (platform/docs/module.md in the project).
//
// Modules made from t10-template require it at the tag the template pins (T10_MODKIT).
package module

import (
	"context"
	"errors"
	"net/http"

	"github.com/tactenai/t10-modkit/frame"
	"github.com/tactenai/t10-modkit/httpjson"
	"github.com/tactenai/t10-modkit/ontology"
)

// Module is one module's service: who it is, how it checks callers, and its tools.
type Module struct {
	// ID is the MODULE_ID, the prefix of its actions; Service is its Compose service and account.
	ID, Service string
	// Label is its name in workbench, LabelZH its Chinese name (Label when empty); PublicURL
	// its web app's address.
	Label, LabelZH, PublicURL string
	// Sections are its web app's pages, under /t/<tenant>/, for its rail and Workbench's menu.
	Sections []Section
	// Notifier answers Workbench's bell; nil answers that there are none.
	Notifier Notifier
	Access   Access
	// Ping reports whether what it needs, such as its database, answers; nil means nothing.
	Ping  func(context.Context) error
	Tools []Tool
	// Ontology is the module's ontology, from NewOntology; nil when it has none.
	Ontology *ontology.Registry[Caller]
}

// Register adds the routes every module answers to mux. The module adds its own beside them.
func (m *Module) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", Healthz)
	mux.HandleFunc("GET /readyz", Readyz(m.Ping, m.Access.Ready))
	mux.HandleFunc("GET /v1/module", m.manifest)
	mux.HandleFunc("GET /v1/access", m.access)
	mux.HandleFunc("POST /mcp", m.mcp)
	mux.HandleFunc("GET /v1/me/nav", m.nav)
	mux.HandleFunc("GET /v1/notifications", m.notifications)
	mux.HandleFunc("POST /v1/notifications/read", m.markRead)
	mux.HandleFunc("GET /auth/login", m.login)
	mux.HandleFunc("GET /auth/callback", m.callback)
	mux.HandleFunc("POST /auth/logout", m.logout)
	mux.HandleFunc("GET /signed-out", m.signedOut)
	mux.HandleFunc("POST /frame/language", m.savePreference("lang", validLang))
	mux.HandleFunc("POST /frame/theme", m.savePreference("theme", frame.ValidTheme))
	if m.Ontology != nil {
		if err := m.Ontology.Check(); err != nil {
			panic("the " + m.ID + " ontology: " + err.Error())
		}
		ontology.Mount(mux, m.Ontology.Routes())
	}
}

// manifest is what workbench reads to show the module.
func (m *Module) manifest(w http.ResponseWriter, r *http.Request) {
	if _, ok := m.Person(w, r); !ok {
		return
	}
	doc := m.Manifest().Document()
	if _, ok := doc["app"]; !ok {
		doc["app"] = map[string]any{"url": "", "label": "", "label_zh": ""}
	}
	Reply(w, 200, doc)
}

// Manifest is the module's manifest part, as a platform service would register it alone.
// A business module always has an app.
func (m *Module) Manifest() *Manifest {
	return &Manifest{
		ID: m.ID, Label: m.Label, LabelZH: m.LabelZH, PublicURL: m.PublicURL, Sections: m.Sections,
		Features: m.features(), Ping: m.Ping, AuthReady: m.Access.Ready,
		Person: func(ctx context.Context, header string) error { _, err := m.Access.Person(ctx, header); return err },
	}
}

// access tells a signed-in person what they may do here.
func (m *Module) access(w http.ResponseWriter, r *http.Request) {
	c, ok := m.Person(w, r)
	if !ok {
		return
	}
	Reply(w, 200, map[string]any{"tenant_id": c.TenantID, "user_id": c.UserID, "tenant_admin": c.TenantAdmin, "permissions": c.Permissions})
}

// Person is the signed-in person a request is for (from an Authorization header or the web
// session cookie), or false after answering 401, 403 or 503. A module's own API uses it the
// same way.
func (m *Module) Person(w http.ResponseWriter, r *http.Request) (Caller, bool) {
	hdr, err := m.bearerOrSession(r)
	if err != nil {
		Refuse(w, err)
		return Caller{}, false
	}
	c, err := m.Access.Person(r.Context(), hdr)
	if err != nil {
		Refuse(w, err)
		return Caller{}, false
	}
	return c, true
}

// Refuse answers an Access error: 401, 403, or 503 when access couldn't be checked, in the
// error body every t10 API answers with.
func Refuse(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrUnauthorized):
		w.Header().Set("WWW-Authenticate", "Bearer")
		httpjson.Error(w, 401, "unauthorized", "")
	case errors.Is(err, ErrForbidden):
		httpjson.Error(w, 403, "forbidden", "")
	default:
		httpjson.Error(w, 503, "authorization_unavailable", "")
	}
}

// Reply answers with v as JSON, never cached (httpjson.Write).
func Reply(w http.ResponseWriter, status int, v any) { httpjson.Write(w, status, v) }
