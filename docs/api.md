---
title: "t10-modkit API"
audience: consumer
kind: reference
status: current
summary: "t10-modkit's packages, what each exports, and the rules for using them in a module."
---

# t10-modkit API

The reference for t10-modkit's packages: what each exports and the rules for using it. It's a library, with no service. Consumers carry a snapshot in `third_party/t10-modkit` (Go) or `web/src/kit/` (the web kit), made by the workspace's `scripts/sync-modkit.sh`. A Go snapshot holds only the packages its repo imports, with what those import here, so a package's change reaches only the repos that use it; `make check` fails when one drifts, so change it here.

## Go packages

Module `t10-modkit`.

### `ids`

| Name | Does |
| --- | --- |
| `New(prefix string) string` | `prefix_` and 32 random hex characters, such as `usr_3fa9…` |

### `page`

Keyset cursors, so a row added between two reads can't repeat or skip one.

| Name | Does |
| --- | --- |
| `Encode(at time.Time, id string) string` | A cursor after the row with that time and ID |
| `Decode(cursor string) (at time.Time, id string, ok bool, err error)` | Read one back. `ok` is false for an empty cursor |
| `ErrBadCursor` | A cursor this package didn't make |

### `people`

Org reads from `auth-server`'s service routes (`/v1/org/…`), with the module's own service token. Business policy stays in each consumer.

```go
org := people.New(people.Options{URL: authURL, ClientID: "t10-knowledge", ClientSecret: secret})
m, err := org.Member(ctx, tenantID, userID)
if errors.Is(err, people.ErrUnavailable) { /* fail closed */ }
if !m.Active() { /* refuse */ }
```

| Name | Does |
| --- | --- |
| `Options{URL, ClientID, ClientSecret, HTTPClient, Tokens}` | Where `auth-server` is, and this service's account. `HTTPClient` defaults to one with a short timeout. `Tokens`, an `svcauth` source, is shared with the service's other clients; without it one is built from the account |
| `New(Options) *Client` | |
| `(*Client).Member(ctx, tenant, user)` | One member, read fresh. Use this for authorization |
| `(*Client).Reports(ctx, tenant, user)` | Everyone beneath a manager, fresh |
| `(*Client).CachedReports(ctx, tenant, user, transitive)` | Reports for visibility, up to 60 seconds old. A failed read is an error, never an older answer. Not for authorization |
| `(*Client).UnitMembers(ctx, tenant, unit)` | A unit's direct active members, fresh. `ErrNotFound` means the unit was deleted; an empty list means it's empty |
| `(*Client).Members(ctx, tenant)` | Every member, including inactive and suspended ones. Any failed page fails the read |
| `(*Client).Search(ctx, tenant, q, unit, cursor, limit)` | Active members by display name, with the next cursor |
| `(*Client).Units(ctx, tenant)` | The tenant's org units |
| `(*Client).ServiceToken(ctx)` | This service's own token, renewed before it expires, for calls it makes as itself |
| `Member{UserID, Role, Status, UserStatus, ManagerUserID, OrgUnitID, DisplayName, Kind}` | `Active()`, `Departed()` (membership inactive), `Suspended()` (account suspended), `Agent()` (`Kind == "agent"`) |
| `Unit{ID, ParentID, Name, Kind}` | |
| `ValidID(id)`, `IsAgentID(id)`, `AgentPrefix` (`acc_`), `KindAgent` | ID checks |
| `ErrUnavailable`, `ErrNotFound` | `auth-server` couldn't answer; no such member or unit in this tenant |

Act on someone leaving only on an explicit `Departed()`, never on a failed or missing read.

### `websession`

Browser sign-in for a t10 web app's server: the authorization-code flow with PKCE against `auth-server`, sessions in the app's own Postgres table with tokens sealed at rest, refresh, tenant switching and sign-out. Workbench, the console and property's web app use it.

| Name | Does |
| --- | --- |
| `NewManager(Options) (*Manager, error)` | `Options{Pool, Key, Auth, AuthPublicURL, PublicURL, Secure, Name, Table, MaxAge, ReplaceOnSignIn}`. `Name` prefixes the cookies (`wb` gives `wb_session`), and `Table` is the schema-qualified sessions table |
| `(*Manager).Begin(w, next, tenant) string` | Start signing in; answers the address to redirect to |
| `(*Manager).BeginStepUp(w, next) string` | Sign in again for a fresh second factor |
| `(*Manager).Complete(ctx, w, r) (next string, err error)` | Finish at the callback and set the session |
| `(*Manager).Identify(ctx, r) (Identity, error)` | The signed-in `Identity{UserID, Access}`, refreshing the access token when needed |
| `(*Manager).SwitchTenant(ctx, r, tenant)` | Move the session to another tenant |
| `(*Manager).Alive(ctx, r)` | Whether the sign-in still stands at `auth-server` |
| `(*Manager).SignOut(ctx, w, r) string`, `Logout(ctx, w, r)` | End this session; `SignOut` answers where to send the browser to end the person's other web sessions |
| `(*Manager).OnPublicHost(w, r) bool` | Redirects a request on another host name to the public one |
| `(*Manager).Prune(ctx)` | Delete expired sessions |
| `AuthClient` | `Redeem`, `Refresh`, `Revoke`, and `Call(ctx, method, path, bearer, body)` for any `auth-server` route |
| `SignInHints(target, reason, lang)`, `SafeNext(next)`, `IsSecure(publicURL)` | Helpers |
| `NewSealer(key)`, `Sealer.Seal(plain, purpose)`, `Open` | The same AES-256-GCM sealing for a caller with its own store, such as `module`'s session cookie |
| `TokenError{Status, Code}` | A refusal from the token endpoint, wrapping the error it means, with its status |
| `ErrSignedOut`, `ErrTenantRequired`, `ErrTenantDenied`, `ErrMFARequired`, `ErrUnavailable` | Why `Identify` or `Complete` failed. Map them to `401 signed_out`, `403 tenant_denied`, `403 mfa_required` and `503` |

### `frame`

The frame of every server-drawn page, such as the console and `auth-server`'s account page, matching the web kit's.

| Name | Does |
| --- | --- |
| `Templates` | Defines `frame-apps`, `frame-account` and `frame-icon`. Parse it into the page's template set, which must have a `t` function |
| `CSS` | The rail, Apps list and account menu, in the web kit's tokens |
| `Homes`, `Tenant`, `App`, `Link` | `auth-server`'s `GET /v1/me/homes` |
| `Places(homes, tenant, current, zh) []Place` | The Apps list, in the same order in every app |
| `Menu` | The account menu, with `Initial()`. It offers no language or theme: those are on the account page |
| `AccountLink(account, back)` | The account page, coming back to `back` |
| `ValidTheme(theme)` | `system`, `light` or `dark` |

### `docsmcp`

Serves the image's own docs to coding agents over MCP at `/docs/mcp`, as the workspace's [docs contract](../../contracts/docs/README.md) describes. It serves only docs whose front matter says `audience: consumer` and that aren't records, because the route takes no token.

```go
// docs/docs.go in the module's repo, so the binary carries its docs.
package docs

import "embed"

//go:embed *.md openapi.yaml
var FS embed.FS
```

```go
h, err := docsmcp.New(docsmcp.Options{
	Component: "t10-collab", Summary: "Work items, offers and lists…", Version: version,
	Docs: docs.FS, AgentTools: func() []docsmcp.Tool { … },
})
mux.Handle(docsmcp.Route, h)
```

| Name | Does |
| --- | --- |
| `Route` | `/docs/mcp` |
| `Options{Component, Summary, Version, Docs, AgentTools}` | The image's name, one sentence on what it offers, the commit it was built from, its `docs/` folder, and optionally its agent tools |
| `New(Options) (*Handler, error)` | Reads every doc once. Broken front matter or a broken `openapi.yaml` is an error, so a test that calls `New` keeps the docs servable |
| `(*Handler).ServeHTTP` | MCP over Streamable HTTP: one JSON-RPC message per `POST`, no session, no token. Refuses other methods with `405` and a browser's request with `403` |
| `(*Handler).Docs() []Doc` | What it serves, in overview order |
| `(*Handler).Wrap(next) http.Handler` | Answers `Route` with the docs and passes everything else to `next`, so `main` mounts the docs in front of the image's own handler |
| `DocsOnly(os.Args, h) (bool, error)` | Serves only `Route` when the command runs as `<command> docs <addr>`, with no database, for the contract's suite. Call it first in `main` |
| `Versions`, `Negotiate(params)` | The MCP protocol versions t10's servers speak, newest first, and the one to answer an `initialize` with |
| `(*Handler).ServeStdio(in, out)` | The same messages over stdio, one per line, for a command-line tool |
| `(*Handler).Answer(method, params)` | One request in process: the result, or a JSON-RPC error code and message. `t10-docs` uses it for the docs it carries |
| `Tool{Name, Description, Action, InputSchema}` | One agent tool, as `docs_agent_tools` lists it |

### `svcauth`

A service's own token from `auth-server`: one `client_credentials` exchange the service's other clients share, so renewal and failure rules are the same everywhere. Every Go service in the workspace gets its token here, never with a request of its own (the workspace's `make check` holds that).

```go
tokens := svcauth.FromEnv("t10-knowledge") // AUTH_URL, AUTH_CLIENT_ID, AUTH_CLIENT_SECRET
token, err := tokens.Token(ctx)
```

| Name | Does |
| --- | --- |
| `Options{URL, ClientID, ClientSecret, HTTPClient, Now}`, `New(Options) *Source` | Where `auth-server` is and the service's account. The token endpoint is `URL` + `/v1/token` |
| `FromEnv(defaultID)` | A `Source` from `AUTH_URL` (or `AUTH_ISSUER`), `AUTH_CLIENT_ID` (or `defaultID`) and `AUTH_CLIENT_SECRET` |
| `(*Source).Token(ctx)` | The cached token, renewed when it has less than `RenewBefore` (30 seconds) left. Callers asking while a request is out wait for it, so `auth-server` sees one request; a failure reaches every waiter and isn't kept |
| `(*Source).Configured()`, `ClientID()` | Whether it can ask, and the account it asks as |
| `Tokens`, `Static` | The interface clients take, and a fixed token for tests |
| `ErrNotConfigured` | No auth-server address. An empty account or secret is sent, for auth-server to refuse |

### `feed`

A reader for a versioned document another service publishes, such as `t10-agent-control`'s runtime directory or route table. Requests never wait on the feed: they read the last good document, kept on disk with no time limit so a restart while the feed is down starts from it.

```go
routes := &feed.Reader[Table]{Name: "routes", URL: controlURL + "/v1/routes", Tokens: tokens,
	Decode: parseTable, Cache: "/var/cache/gateway/routes.json"}
go routes.Run(ctx)
table, ok := routes.Get()
```

| Name | Does |
| --- | --- |
| `Reader[T]{Name, URL, Tokens, Decode, OnChange, Cache, Interval, HTTP, Now}` | One feed. `Decode` turns a document into the value and refuses a bad one, which leaves the previous one in memory and on disk. `OnChange` sees each new value. `Interval` defaults to `DefaultInterval` (10 seconds) |
| `Run(ctx)`, `LoadCopy()`, `Poll(ctx)` | Start from the copy on disk, then poll with `If-None-Match` until `ctx` ends; or one step at a time, in tests. A 304 doesn't call `Decode`. The copy is written beside the file, then renamed |
| `Get()`, `Age()`, `Ready()` | The current value; how long since the feed last answered (or the copy was saved); and nil once there's a document, however old, for `/readyz` |

A failed poll logs a warning while the copy is fresh. After `StaleAfter` (15 minutes) with no answer, it logs one error naming the feed and the copy's age, and again every 15 minutes until the feed answers: that line is what alerts. A document `Decode` refuses doesn't count as an answer.

### `events`

A module's emitter of module events to `t10-automations`' `POST /v1/events` (the workspace's `contracts/module/README.md`, "Events"). An event is written in the caller's own transaction, into an outbox in the module's own schema, so it commits with the change it reports.

```go
name, sql := events.Migration("knowledge")
pgdb.Migrate(ctx, pool, pgdb.Migrations{FS: migrations, Schema: "knowledge", Lock: 7410_0010, Fragments: map[string]string{name: sql}})

outbox := events.Outbox{Schema: "knowledge"}
outbox.Write(ctx, tx, events.Event{ID: id, Tenant: tenant, Kind: "knowledge.indexed", Ref: "knowledge:document:" + doc, Body: map[string]any{"actor": user}})

poster := &events.Poster{Pool: pool, Outbox: outbox, Source: "t10-knowledge", URL: automationsURL, Tokens: tokens}
go poster.Run(ctx)
```

| Name | Does |
| --- | --- |
| `Migration(schema)` | The outbox table, `<schema>.event_outbox`, as a `pgdb` fragment |
| `Outbox{Schema, Table}`, `Write(ctx, tx, Event)` | Adds an event in the caller's transaction. `Table` names a module's own outbox once its columns match |
| `Event{ID, Tenant, Kind, Ref, Body}` | The kit sets the envelope (`id`, `source`, `tenant`, `kind`, `ref`, `at`); `Body`, a JSON object of IDs, is posted beside it and may not set the envelope's fields |
| `Poster{Pool, Outbox, Source, URL, Tokens, HTTP, Interval, Logged}`, `Run(ctx)`, `Once(ctx)` | Posts due rows at least once, in order per tenant and `Ref` (a row waits while an earlier one for the same record is backing off), retrying with backoff up to `MaxBackoff` (5 minutes). A row not delivered within `DropAfter` (a day) is dropped with an error line. With no `URL`, rows are marked sent on the next pass, so nothing piles up. Posted rows are kept `KeepSent` (7 days) |
| `Encode(...)` | One event's posted JSON |

### `config`

The rules every service's `internal/config` shares.

| Name | Does |
| --- | --- |
| `Removed(old, replacement)` | An error when `old` is set, even empty: `OLD was removed: set NEW instead`, or that it has no replacement. A service returns it from its config load, so a setting left behind stops the start instead of being ignored |
| `RemovedAll(map[old]replacement)` | Each of them, joined, so one start lists every leftover |

### `pgdb`

Opens a service's Postgres pool and applies its embedded migrations. A service keeps a few lines of its own in `internal/db`: its schema, its lock key and the embed.

```go
//go:embed migrations/*.sql
var migrations embed.FS

func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	return pgdb.Migrate(ctx, pool, pgdb.Migrations{FS: migrations, Schema: "collab", Lock: 7410_0002})
}
```

| Name | Does |
| --- | --- |
| `Open(ctx, url, maxConns)` | A pool, pinged once. `maxConns` zero keeps pgx's default |
| `Migrations{FS, Schema, Lock, Fragments}` | The files at `migrations/*.sql`, the schema that holds `schema_migrations`, the advisory lock key, and migrations a kit package supplies by name, such as `events.Migration`. Fragments are applied and recorded like files, in one name order with them: kit names start with `kit/`, so they run first |
| `Migrate(ctx, pool, Migrations)` | Applies, in name order, every file not yet in `<schema>.schema_migrations`, each in its own transaction, under the lock so replicas take turns. A recorded name is the file's path, such as `migrations/0001_init.sql`, so files are never renamed |
| `IsUniqueViolation(err, constraint)` | Whether `err` broke that unique index |

Lock keys only need to differ within one database, but each service has its own so a shared database stays safe: auth-server `7410_0001`, t10-collab `0002`, workbench `0003`, t10-agent-control `0005`, t10-console and t10-automations `0008`, t10-knowledge `0010`, t10-property `0011`, t10-sessions `0012`, t10-memory `0013`.

### `telemetry`

Request traces over OTLP/HTTP, and their IDs on log lines, as [ARCHITECTURE.md](../../ARCHITECTURE.md#telemetry) asks of every service. Spans and lines carry routes and identifiers, never a query string or a body. With no endpoint it exports nothing, but still gives every request a trace ID and puts it on the lines logged with the request's context.

| Name | Does |
| --- | --- |
| `Setup(ctx, service, endpoint, options...)` | Names the service, sets the W3C propagator, installs the log handler as the default and starts the exporter at `endpoint` + `/v1/traces`. Returns a shutdown that flushes. With no endpoint, or a bad one (which it logs), it installs a tracer provider with no exporter, so requests still get trace IDs; it never stops the service. Options reach the tracer provider |
| `LogHandler(next)`, `InstallLogHandler()` | A `slog.Handler` that adds `trace_id` from the span in a record's context and `tenant_id` from `WithTenant` to each line logged with a context (`slog.InfoContext`, not `slog.Info`). `InstallLogHandler`, which `Setup` calls, wraps the default logger's handler, or slog's built-in one as a text handler on stderr |
| `WithTenant(ctx, tenant)`, `Tenant(ctx)` | Marks a context with the tenant a request acts in, once its auth knows it, for the log handler. Only an identifier is kept |
| `Wrap(pattern, handler, options...)` | Traces one route, registered on a mux so the span is named by its pattern, and marks `t10.session.id` from `X-Session-ID` |
| `WrapAll(handler)` | The same around a whole mux: each span is renamed after the route that matched |
| `Inject(ctx, header)` | Puts the trace into an outgoing request as `traceparent` |
| `Continue(ctx, traceparent, name)` | A span under a traceparent that came inside a message, as MCP sends it |
| `WithSession(handler)`, `SpanValue(s)` | The session marking on its own, and the check that a value is an identifier, not free text |
| `Service()`, `Tracer()` | The name given to `Setup`, and its tracer |
| `SetupConfig(ctx, Config{Name, Endpoint, TurnIDs, HostResource}, options...)` | `Setup` with more: `TurnIDs` makes a root span take the trace ID `WithRootTrace` put on its context; `HostResource` adds host and SDK attributes. `Resource(ctx, cfg)` and `EndpointURL(endpoint)` are its parts, for `telemetry/signals` |
| `signals.Setup(ctx, Config, signals.Options{Metrics, Logs}, options...)` | In `telemetry/signals`: `SetupConfig`, then metrics and OpenTelemetry log records exported to `Endpoint` + `/v1/metrics` and `/v1/logs`. With no endpoint none start, and they stay on OpenTelemetry's no-op providers. Its own package, so a service that exports only traces carries no metric or log exporter |
| `TurnHeader`, `TurnRoot(handler)` | `X-Turn-ID`, and a wrapper, outside `Wrap`, that makes a POST naming a turn start the turn's trace: a turn's trace ID is its turn ID |
| `WithRootTrace(ctx, id)`, `RootTrace(ctx)`, `TurnIDs` | The trace a new root span starts, for a service with its own turn rules, and the ID generator `SetupConfig` installs |

### `ontology`

A module's ontology, as the workspace's [`contracts/ontology/README.md`](../../contracts/ontology/README.md) defines it: the descriptor at `GET /v1/ontology`, the object, action, undo and proposal routes, and the generated agent tools, all built from one set of declarations so they can't drift. It owns plumbing and never truth: it opens no database connection and decides no authority, and every read and write goes through functions the module supplies, which apply its own scope, field rules and command path. It's generic over the module's own caller type, so `Registry[auth.Caller]` and `Registry[module.Caller]` fit alike.

```go
reg := ontology.New(ontology.Options[Caller]{
	Module: "crm", Prefix: "crm", Version: 1, Restricted: []string{"deal.set_discount"},
	Authenticate: auth, Who: who, Can: can, Tenant: tenantLayer, // Tenant only where tenants configure a schema
	Proposals: proposals.Postgres{Pool: pool, Schema: "crm"}, Undo: undo.Postgres{Pool: pool, Schema: "crm"},
})
ontology.AddObject(reg, ontology.ObjectType[Caller, *Deal]{Name: "deal", Search: …, Get: …, View: …})
ontology.AddAction(reg, ontology.ActionType[Caller, *Deal]{Name: "deal.set_stage", On: "deal", Agent: ontology.Propose, Apply: …})
if err := reg.Check(); err != nil { … } // at startup and in a test
ontology.Mount(mux, reg.Routes())
```

| Name | Does |
| --- | --- |
| `New(Options[C])`, `Options` | A registry. `Authenticate` reads a request's caller and whether its token is a person's or delegated; `Who` names the person; `Can` checks a business permission; `Tenant` answers the caller's tenant layer; `Errors` maps the module's own errors, such as its store's not-found, to the contract's; `Titles`, optional, names other modules' objects (such as `auth:user`) for the `titles` of answers, from what the module already holds |
| `AddObject(reg, ObjectType[C, R])` | An object type over the module's reads. `Transitions`, optional, declare a fixed lifecycle: `{property: []Transition{ID, Label, LabelZh, From, To, Variant, Agent}}` on a core, non-sensitive enum (since v0.8.0). `R` is its record type. `Search` answers up to `Limit+1` records after `After`, scope first; `Get` answers `ErrNotFound` for a record the caller can't reach; `View` is what the caller may see; `Follow` pages a link; `Sources` names a derived value's records; `Count`, optional, counts a search's matches in the caller's scope up to a limit, for `total` (without it the registry pages `Search` to count). `AgentNotes`, optional, is English (at most `MaxAgentNotes`, 600 characters) on how to ask about the type, which the agent's describe answers; `Searches`, optional, are searches by name (`NamedSearch{Label, LabelZh, Description, Body}`), each body checked by `Check` as an agent's search of the core's properties, which a search runs with `named` (the call's `filter` added under `and`, its other fields replacing the body's) and an unknown name answers `unknown_search` (since v0.13.0). `Ops`, optional, lists the operators of `ExtraOps` (`Ne`, `NotIn`, `Exists`, `Or`) its `Search` and `Count` take, beside the base ones; `search.All` is all of them, for a module on `ontology/search`. A search with another is refused with `filter_not_allowed` before `Search` runs, and the descriptor answers them as the type's `filter_ops`, with `count_by: true` when it has a `Count` and takes `Exists` (since v0.10.0). `DefaultSort` must be one of its properties and not a sensitive one, since a page's cursor carries the sort value. `TextSearch` lists the string and text properties a search's `q` matches (the module's `Search` reads `Query.Q` and `Query.TextSearch`), and `VariantBy` the enum property whose value says which tenant properties, by their `Variant`, an object carries; answers leave out the other variants' |
| `AddAction(reg, ActionType[C, R])` | An action over the module's command path: `Available` (a reason code or ""), `Validate`, `Apply` and, for an undo action, `Revert`. `R` is the record type of the type it acts on, `struct{}` for a create. `When`, optional, is the state it needs: `&When{Property, In}` or `{Property, NotIn}` on a core enum property of its type with no sensitivity, checked on the caller's view after the permission and before `Available`, refusing with `wrong_state` and `Needs`, and shown in describe. `Open`, optional, answers for enum parameters the values this caller may take on the record now: they go on the object's action entry as `open`, any other value is refused with `not_allowed` before `Validate`, and an action with no open value for a required parameter is listed not allowed. It runs once per listed action per object, so it uses only what the record holds (since v0.7.0). A `Param` with `Transition: "<property>"` picks one of that property's transitions, core and tenant: its values are their IDs, never `Label` or declared `Values`, one per action. The library opens those of the object's variant whose `From` holds the property's value as the caller sees it, narrowed by `Open` for that parameter, refuses any other, leaves one with `Agent: Never` out of an agent's describe and `open` and refuses it in `_propose` and `_act`, and after `Apply` reads the object again: a property not at the transition's `To` answers 500 `transition_not_held` and is reported (since v0.8.0) |
| `reg.AddEvent(kind, on)` | An event kind the module posts |
| `reg.Check()` | Every mistake in the declarations: the contract's rules on the core (titles, refs, interfaces, `undoable` needing undo and idempotent, `restricted` being `never`, no param setting a derived property) and missing functions or stores |
| `reg.Core()`, `reg.Describe(ctx, c)` | The core, and the caller's descriptor with its tenant layer. A layer that breaks a rule is served without its broken parts, with `Tenant.Partial`, and `Options.Report(ctx, tenant, problems)` receives what was left out, once per tenant and layer revision; an error from the module's `Tenant` function still fails the call (since v0.8.0) |
| `CheckCore(d)`, `CheckTenant(core, layer)`, `SanitizeTenant(core, layer)` | The same rules as `contracts/ontology/descriptor.ts`. A module calls `CheckTenant` when configuration is saved, on the layer it would make, and refuses what breaks a rule; `SanitizeTenant` answers the layer without its broken parts, removed in dependency order (values and properties, then `value_info`, then transitions), and what it left out, never adding anything. Tenant values on a transition parameter are a broken part. `CheckCore` holds a `When` to a core, non-sensitive enum and its values; `CheckTenant` holds `TenantType.ValueInfo` (`{Value, Variant, Label, LabelZh}` per value and variant) to the property's values, and a `Variant` to a type with `VariantBy` and one of its values. `Descriptor.VariantValues` are the values of one variant |
| `reg.Routes()`, `reg.ProposalRoutes()`, `Mount(mux, routes)` | The contract's routes, each traced by its pattern. Every one but `/v1/ontology` refuses a delegated token with `401 person_token_required` |
| `reg.Tools()`, `Tool[C]` | The generated MCP tools, as `docsmcp.Tool` values with a `Run` and a `Meta` `{"t10/ontology": {"module", "tool"}}` naming the module and the tool's role, which ai-gateway's `object_get` reads to find a module's get tool, and which a module's MCP list passes on as `_meta` (since v0.11.0). `Check` refuses the prefix `object` (`ReservedPrefix`), the gateway's own. The tools are: `<prefix>_describe` (an `AgentDescription`: with no input an index of the types, their descriptions and action names; with `types` those types in full, the tenant layer folded into each, with their actions; `language` `en` or `zh` keeps one language's labels; since v0.10.0), `_search` (with `q`, `named`, and `count_by` with `limit` 0, which the tool didn't take before v0.13.0), `_get` (with each link's `total` and first 5 objects), `_links`, `_propose` (one `{action, object, params}`, or a batch `{title, drafts}` of 2 to 20, stored as one group only when all are valid and fit, else none, with each refused draft by `index` under `drafts`; since v0.12.0), `_activity` (open drafts, `closed`: drafts that ended in the last 7 days with their `status` (`confirmed`, `dismissed`, `withdrawn` or `expired`) and `closed_at`, and what agents did, with titles) and `_withdraw` (undo what an agent applied through `_act`, needing `<prefix>:act`, or close a draft as `withdrawn`, or a group's with `group_id`), and `_act` when the core has an `undoable` or `propose` action; `_act` with `check: true` validates under the same tier and grant rules and changes nothing, needing no `request_id` (since v0.13.0). In an agent's search and link answers each object lists only the actions allowed now (since v0.6.0). The module's MCP server checks the grant holds `Tool.Action`, builds the person's caller narrowed by the grant, and calls `Run` with `ontology.WithAgentGrant(ctx, allows)`, the verified token's check, so `_act` applies a `propose` action when the grant also holds `<prefix>:apply` (the person let their assistant act without asking) and `_describe` marks `agent_applies`. Without it, every `propose` action is drafted (since v0.5.0). Results are marked as data, sensitive values masked (a title from a sensitive property too), and filters or sorts on them refused |
| `reg.GetObject`, `Search`, `Follow`, `Resolve`, `Validate`, `Apply`, `Undo`, `UndoForAgent`, `Undos`, `Propose`, `ProposeBatch`, `Proposals`, `ClosedProposals`, `Confirm`, `ConfirmGroup`, `Dismiss`, `DismissGroup`, `Withdraw`, `WithdrawGroup` | What the routes and tools call, for a module's own handlers and tests. Search and link answers carry `total` and `total_capped` (counted up to `MaxTotal`, 1,000), and every object answer `titles` for its references. `UndoForAgent` undoes only an entry an agent applied for the person, passing `Undoing.Agent` to `Revert` for the audit |
| `DecodeSearch(body, props, SearchRules)`, `Query`, `Filter`, `Sort`, `Position` | The filter grammar, typed against a type's properties and the type's `SearchRules` (default sort, agent, text search, `Ops`, the caller's user, whether it counts): what `Search` gets. A `Filter` is `And`, `Or` or one condition. `Ne` and `NotIn` keep objects with no value too, and `Exists` takes a boolean. `"$me"` on a reference to `auth:user` becomes `auth:user:<the caller's user>` before `Search` sees it. `Query.CountBy` names the property a search counts by, answered by the registry through `Count`, once per value and once for no value (`ValueCount`, at most `MaxCountValues` values); `Limit` is 0 when only the counts are wanted (since v0.10.0) |
| `Error`, `Fail(status, code, message)`, `ErrNotFound`, `ErrForbidden`, `ErrWrongState`, `ErrStaleRevision`, `ErrUndoConflict`, `ErrFilterNotAllowed`, … | Refusals with the contract's status and code. A module returns them, or its own `*Error` with the same code, and the routes and tools answer them as they are. They carry what would fit (since v0.7.0): `Errors` (each `FieldError` with `Expected` for `wrong_type`, `Allowed` and `AllowedCapped` for `not_allowed` and `unknown`, capped at `MaxAllowed`, 50), `Revision` on `stale_revision` (the library adds the current one when the module's own `Apply` answers it), `Needs` on a `wrong_state` from `When`, and `Allowed` naming the known types, actions, links or properties for an unknown one (for an agent, no never-tier action or sensitive property). A module's `Validate` may fill `Allowed` on its own errors. A tool error's first line is `code: message`, with these details after it as JSON inside `<module_record>` |
| `IsAgent(ctx)`, `Masked` | Whether a call came through the tools, and what an agent sees in place of a sensitive value |
| `ProposalStore`, `UndoStore`, `ProposalLife`, `ProposalLimit` | Where drafts, undo entries and idempotent answers live, the module's own database. Drafts last 7 days, 50 open per person. An idempotent action claims its key before it runs, so two requests with one key never both apply it: the second answers 409 `request_in_progress` until the first has answered. A failed apply gives the key back; one that failed after its change keeps it claimed. A key covers the module, so on another action it's `idempotency_conflict`. A draft keeps its object's revision, and confirming one whose object changed is `stale_revision` unless the body names the current one. An undo is marked started, then reverted after its compensating change, so one that was interrupted runs again: `Revert` writes its change at most once per `Undoing.ID` and answers `ErrUndone` when it already has. An entry records the agent when an agent applied it with `_act`, and `OpenUndos` lists a person's entries still undoable, for `GET /v1/undo` (since v0.4.0). Any action given a key replays it, not only idempotent ones. Every action an agent applies with `_act` is a `DoneEntry` (`SaveDone`, `RecentDone`), for `GET /v1/done`, 7 days, swept after 30; a registry with any agent action needs the Undo store (since v0.5.0). An entry whose undo finished stays there with `undone_at`, the undo entry's `RevertedAt`, and no undo ID; one that started and stopped has neither (since v0.17.0). `Input.AutoApply` tells the module's `Apply` an agent applied a `propose` action with no draft, for its audit. A draft made in a batch carries `Group` (`{ID, Title}`), and `CreateProposals` stores a batch all or none under the limit; `GroupProposals` reads a person's group. `ConfirmGroup` confirms a group's open drafts oldest first through `Confirm`, answering a `GroupResult` per draft; it isn't all or nothing, and a later draft on an object an earlier one changed is compared with the revision that left (since v0.12.0). `DecideProposal` takes the time a draft closed, kept as `Proposal.DecidedAt`, and `ClosedProposals(since, now)` answers a person's drafts closed since then, decided or expired, for `_activity`'s `closed`; an agent's `_withdraw` closes a draft as `withdrawn`, apart from the person's `dismissed` (since v0.10.0) |

A `Search` over the module's own table, scope first, and one over rows in memory:

```go
Search: func(ctx context.Context, c Caller, q ontology.Query) ([]Deal, error) {
	a := &search.Args{First: 2} // $1 is the tenant
	s, err := search.Compile(q, search.Columns{"name": {Expr: "d.name"}, "updated_at": {Expr: "d.updated_at"}}, "d.id", a)
	if err != nil {
		return nil, err
	}
	return db.Deals(ctx, "d.tenant_id = $1 AND "+s.Where, s.OrderBy, q.Limit+1, append([]any{c.TenantID}, a.Values...)...)
},
// or, for rows already the caller's:
Search: func(_ context.Context, c Caller, q ontology.Query) ([]Note, error) {
	return search.Rows(store.Visible(c), func(n Note) string { return n.ID }, noteFacts, q), nil
},
```

The flows are the registry's: confirming applies under the person's current rights with `via: "proposal"`; only the person an action was applied for can undo it, within its window, once; an idempotent action's replay answers the first result after checking rights again. Each store keeps the same rules.

| Package | Does |
| --- | --- |
| `ontology/proposals` | `Memory`, and `Postgres{Pool, Schema}` over `<schema>.ontology_proposals`. `Migrations(schema, lock)` is its migration for `pgdb.Migrate`, in the module's own schema with the module's lock key; `0003` adds the `withdrawn` state and an index on when drafts closed; `0004` adds `group_id` and `group_title` |
| `ontology/undo` | `Memory`, and `Postgres{Pool, Schema}` over `<schema>.ontology_undo`, `ontology_replays` and `ontology_done`, with `Migrations(schema, lock)` |
| `ontology/search` | A search's filter, sort, cursor and free text, run the same way in SQL or in memory (since v0.9.0): by the sort property, then by ID, both in the sort's direction, by ID ascending with no sort, and up to `Limit+1` records after the cursor. `Compile(q, cols, id, &Args{First: n})` answers `SQL{Where, OrderBy}` over `Columns` (`{Expr, Sort, Null, Cast, Unsorted}` per property), with every value a placeholder numbered from `First`, after the module's own; a filter on a property it leaves out, or a sort on an `Unsorted` one, is 400 `filter_not_allowed`. `Where`, `Order` and `Text` are its parts, for a count. `Where` and `Match` also run `ne`, `not_in`, `exists` and `or` (`All`), a missing value being SQL `NULL` or `nil`, which `ne`, `not_in` and `exists false` match: map a column that keeps `''` for none with `NULLIF` in its `Expr`. `Count(rows, facts, q, limit)` counts over rows in memory, as a type's `Count` (since v0.10.0). `Rows(rows, id, facts, q)` runs the same search over rows already in scope, with `facts` the row's values as `View` gives them; a missing value sorts first, as a column whose `Null` is its lowest value does in SQL. `Links(rows, page)` pages a link's rows by ID. `Match` and `Compare` are its filter and order |
| `ontology/client` | The Go client: `Client{Modules, Versions}` with `Load`, `Describe`, `Search`, `Get`, `Links`, `Resolve` (grouped by module, in the order given, naming the modules that didn't answer), `Validate`, `Apply`, `Undo`, `Undos`, `Proposals`, `Confirm`, `Dismiss`, `ConfirmGroup`, `DismissGroup`. It calls with the person's own token for this request, and refuses a delegated token (`act` or `grant` claim) or a service's own (no session) with `person_token_required` before sending. Errors keep their status and code, and their `Errors`, `Revision`, `Needs` and `Allowed` |

`ontology/testdata/ledgermod` is a small in-memory test module shaped like a sales module: private rows per rep, a pack as its tenant layer (with fields per stakeholder `type`, its variants), a ledger with derived `stage`, `score` and `band`, `record.add` at `undoable`, text search and a `Count` on deals, and `Titles` for collab work items. The package's tests run every scenario the workspace's specs name for sales against it, and `ledgermod/stub` serves it over HTTP for the workspace's conformance suite. `ontology/testdata/client/fixture.json` is answers recorded from it, which both clients replay (`ONTOLOGY_RECORD=1 go test ./ontology/client` records it again). `ontology/testdata/merged/fixture.json` is its descriptor with each type's and action's merged properties, transitions and parameters, which the agent's describe and `web/ontology.ts` are both held to (`ONTOLOGY_RECORD=1 go test ./ontology -run MergedFixture`).

### `module`

What every business module's service answers, for modules made from t10-template: `/healthz`, `/readyz`, `/v1/module`, `/v1/access`, `/v1/me/nav`, `/v1/notifications`, its tools at `/mcp`, and its web app's sign-in and frame. A person's token and an agent's delegated token are checked against auth-server, and the person's standing is read fresh on every request. It moved here from the template's kit (t10kit) with its API unchanged, and is built on this repo's packages: error bodies from `httpjson`, the session cookie's sealing and the calls to auth-server from `websession`, pages in `frame`, MCP versions from `docsmcp`, and the service token and members from `people`.

| Name | Does |
| --- | --- |
| `Module{ID, Service, Label, LabelZH, PublicURL, Sections, Notifier, Access, Ping, Tools, Ontology}`, `Register(mux)` | One module's service, and the routes every module answers. The manifest's `features` lists `notifications` always, `agent_tools` when it has tools, and `ontology` and `auto_apply` when it has an ontology |
| `Manifest{ID, Prefix, Label, LabelZH, PublicURL, Sections, Features, Person, Ping, AuthReady}`, `Register(mux)`, `Document()` | The part of the contract every service behind Workbench's module proxy answers: `/healthz`, `/readyz` and `GET /v1/module` for a person's token. A platform service with its own access checks registers it alone; `Module.Manifest()` is a business module's |
| `Healthz`, `Readyz(ping, authReady)` | The two health routes on their own, with the shared error codes `database_unavailable` and `authorization_unavailable` |
| `m.NewOntology(ontology.Options[Caller])` | The module's ontology, served beside the rest: `Register` mounts its routes (and panics on a descriptor `CheckCore` refuses), and `/mcp` lists its generated tools after `Tools`, each needing its own grant action (`<id>:read`, `<id>:propose`, `<id>:act`). `Module`, `Prefix`, `Authenticate` (a person's token, or for the descriptor an agent's that allows `<id>:read`), `Who` and `Can` (a tenant admin, or the permission held) come from the module when unset |
| `Person(w, r)`, `PersonPage(w, r)`, `Token(r)` | The signed-in person, from a bearer token or the session cookie; a page sends a browser that isn't signed in to sign-in |
| `View`, `Page`, `Styles` | A server-drawn page in the shared frame |
| `Caller` | The person a request is for: tenant, user, whether they administer the tenant, their permissions here, and `Agent`, the runtime account of an agent acting for them |
| `Access`, `Auth`, `NewAuth(module, service)`, `Fake` | Who a request is for: auth-server (`Auth.Tokens` is the `svcauth` source its calls share, which `NewAuth` sets; pass it to the module's other clients), or a stand-in that accepts `Bearer person`, `Bearer person:<perms>`, `Bearer person@<user>[:<perms>]` (another person in the same tenant, for a module whose records are each person's own), `Bearer agent` and `Bearer agent:<perms>` (with `Agent` "agent", whose grant holds no `<id>:apply` unless `Actions` names it), `Bearer agent-read` (only `<id>:read`) and `Bearer agent-apply` (every action, `<id>:apply` too). `Caller.AgentAllows(action)` says whether the agent's whole grant chain holds a grant action |
| `Service`, `Member` | What a module does as itself: its own token, and a tenant's members |
| `Tool`, `Args`, `Schema` | An agent tool, its arguments, and its input schema; `Meta` is listed as `_meta`, which the ontology's generated tools fill. Results are marked as data |
| `Reply`, `Refuse` | A JSON answer, and an Access error as 401, 403 or 503 |

### `verifier`

A copy of `auth-server/verifier`, because Go can't import `t10-auth-server`; the workspace's `make check` keeps the two equal. It verifies a token offline against auth-server's keys and reads a delegated token's grant chain.

| Name | Does |
| --- | --- |
| `New(Config)`, `Verify(ctx, token)` | A verifier, and a token's `Identity`: a person, an agent acting for one, or a service |
| `Identity.Platform`, `PlatformTenant` | True only for a delegated token from a platform grant: the signed `plat` claim, a root grant auth-server reports as `platform`, and the reserved tenant `platform`. Check this, never the tenant string |

### `textsearch`

Word search that needs nothing but Postgres, moved from t10-knowledge when t10-memory needed the same. Chinese, Japanese and Korean text, which has no spaces, becomes overlapping two-character pieces; other text becomes whole lowercase words with simple English plurals folded. A question and the text it's asked of are turned into terms the same way, so a question with no spaces still matches.

| Name | Does |
| --- | --- |
| `Terms(text)` | A text's distinct terms in order: words, and single characters and two-character pieces of Chinese, Japanese and Korean, so a one-character question (税) finds the text it's part of |
| `Vector(text)`, `VectorWithin(text, max)` | The terms as a tsvector literal to cast with `::tsvector`, optionally within `max` bytes, keeping the start |
| `QueryTerms(question)`, `Query(question)` | A question's terms, and the same as a tsquery matching any of them, `""` when it has none |
| `Phrases(question)` | Quoted text and code-like tokens to match exactly, lowercased |
| `Stem(word)` | Folds simple English plurals |
| `Headings(text)` | Lines that look like section titles, with their offsets |

### `groups`

The optional `groups` feature of the module contract (the t10 workspace's `contracts/module/README.md`, "Groups"). A module that keeps groups of members serves `GET /internal/v1/groups/members/{principal}?tenant=` (every group the principal is an active member of, with `role` `owner` or `member`) and `GET /internal/v1/groups/of?tenant=&ref=` (the groups a record belongs to), both answering `{groups: [{ref, name, role?}]}`, only to the services it lists as readers. Membership is read live, never cached.

| Name | Does |
| --- | --- |
| `ParseModules(s)` | Reads `id=url,id=url` (`GROUP_MODULES`) |
| `NewClient(modules, token, httpClient)` | A client asking those modules with the service's own token |
| `Client.MembersOf(ctx, tenant, principal)` | Every group the principal is in, across the configured modules. Any module failing fails the call (`ErrUnavailable`, or `ErrForbidden` for a refused reader), so an outage never reads as having left a group |
| `Client.GroupsOf(ctx, tenant, ref)` | The groups a record belongs to, from the module its reference's first segment names. A module not configured has none and isn't called; one answering `404` has none |
| `ParseReaders(s)`, `Reader(serviceID, readers)` | For the serving module: `GROUP_READERS`, and whether a verified token's service ID (`svc_<name>`) is one of them |
| `MembersRoute`, `OfRoute`, `Feature`, `Owner`, `Member` | The route patterns, the manifest feature and the roles |

An answer's groups whose reference doesn't name the module that answered are dropped. The client never reads a manifest, which takes a person's token: `GROUP_MODULES` names the group modules, and one whose routes answer `404` has no groups.

### `httpjson`

The JSON bodies of t10's APIs, and the one error body they answer with: `{"error": "<snake_case code>", "message": "<optional sentence>"}`. OAuth endpoints and OpenAI-compatible routes keep the shape their protocol fixes.

| Name | Does |
| --- | --- |
| `Write(w, status, body)` | JSON with `Cache-Control: no-store` |
| `Error(w, status, code, message)` | The error body. An empty message is left out |
| `ErrorBody{Error, Message}` | The error body, for clients and tests |
| `Decode(w, r, into)` | Reads one JSON value. On a bad body it answers `400 invalid_request`, or `413 too_large` past a limit the route set with `http.MaxBytesReader`, and returns false |

## The web kit

`web/` is the TypeScript and React every t10 web app shares; [`web/README.md`](../web/README.md) explains each part.

| File | Exports |
| --- | --- |
| `api.ts` | `postJSON`, `ApiError`, `newTurnId`, `onSignedOut`, `announceSignedOut`, `onModuleGone` |
| `session.ts` | `watchSession`, `signIn`, `signInHref`, `keepDraftsFor`, `SignInReason` |
| `preferences.ts` | `useSavedPreferences` |
| `theme.ts` | `useTheme`, `applyTheme`, `applySavedTheme` (the saved preferences' only), `Theme` |
| `i18n.tsx` | `I18nProvider`, `useI18n`, `useApplyLanguage` (the saved preferences' only), `Language`, `LANGUAGES`. Each app passes its own catalog |
| `frame.tsx` | `Frame`, `Rail`, `AccountMenu`, `SectionLinks`, `OtherPlaces`, `groupSections`, `sectionCount`, `accountHref`, `focusMenuButton`, `maskIcon`, `Icon`, `NavSection`, `NavGroup`, `NAV`, `RailApp`, `CONSOLE`, `WORKBENCH` |
| `command.tsx` | `Palette`, `SearchButton`, `useSearchShortcut`, `SHORTCUT`, `Bell`, `BellItem`, `PaletteEntry` |
| `ask.tsx` | `AskPanel`, `AskButton`, `AskTransport`, `AskMessage` |
| `ui.tsx` | `Dialog`, `Menu`, `Segmented`, `Setting`, `Skeleton`, `Empty`, `Avatar`, `CopyButton`, `Logo`, `ErrorBoundary`, `FeedbackProvider`, `useFeedback` |
| `storage.ts` | `load`, `save` |
| `layout.ts` | `useMedia`, `navigateOptions`, `RESULTS` |
| `ontology.ts` | `OntologyClient` (`load`, which also names the modules that list `auto_apply`, `describe`, `search`, `get`, `links`, `resolve`, `validate`, `apply`, `undo`, `undos`, `done`, `proposals`, `confirm`, `dismiss`, `confirmGroup`, `dismissGroup`, the Go client's operations), `workbenchModules`, `splitRef`, `propertiesOf`, `paramsOf`, `typeLabel`, `actionLabel`, `propertyLabel`, `formatValue`, `allowedActions`, `paramValue`, `openValues`, `valueLabel`, `paramChoices`, and the contract's types. Calls go through Workbench's `/api/modules/{id}` or the app's own `/api`, so the page holds no token; errors are `ApiError` with the module's status and code, and the refusal's `errors`, `revision`, `needs` and `allowed` (`OntologyError`) |
| `ontology-ui.tsx` | `RefChip` (a reference that didn't resolve is plain text, with no link), `ObjectCard`, `ObjectTable`, `ActionForm` (given the `object`, an enum offers only its `open` values, labelled from `value_info`), `ProposalCard`, `ProposalGroupCard` (a batch as one card with Confirm all and Dismiss all, opening to each draft, naming the drafts Confirm all left open): any module's objects, actions and drafts, drawn from its descriptor in the reader's language, showing only allowed actions. Their words (Confirm, Dismiss, Cancel, For you to confirm, Confirm all, Dismiss all, Show each, Hide each, {n} drafts, and the error codes) come from the app's catalog |
| `app.css` | The tokens and components |

An app's server answers the routes the kit calls: `GET`, `PUT /api/preferences`, `GET /auth/session`, `POST /auth/logout`, `POST /auth/tenant`, and its own `GET /v1/me/nav` through the module proxy.

Why `module` and `verifier` live here and are published by tag: [module-design.md](module-design.md).
