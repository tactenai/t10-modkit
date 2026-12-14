package module

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tactenai/t10-modkit/svcauth"
)

var (
	// ErrUnknownModule means this deployment's permission catalog doesn't name the module, so it
	// has no business roles here and only tenant admins administer it.
	ErrUnknownModule = errors.New("module isn't in this deployment's permission catalog")
	// ErrNoStanding means auth-server knows no such member or tenant.
	ErrNoStanding = errors.New("no such member in this tenant")
)

// Entitlements reads one person's live standing and business permissions in a module from
// auth-server's GET /v1/entitlements, with the service's own token. Every Go module asks it
// through here (the workspace's module conformance spec), so membership, tenant status and
// role checks read alike. Auth uses it for every request; a module with its own access rules,
// such as t10-collab's admin check, uses it alone. Nothing is cached.
type Entitlements struct {
	// URL is auth-server's base URL.
	URL string
	// Module is the module's ID in the permission catalog; Prefix is the start of its
	// permissions, such as work for t10-collab, and Module when empty.
	Module, Prefix string
	Tokens         svcauth.Tokens
	// HTTP defaults to a client with a 5-second timeout.
	HTTP *http.Client
}

// Entitlement is one person's standing in a tenant, and their permissions in the module.
type Entitlement struct {
	TenantStatus, AccountStatus, MembershipStatus string
	Active, TenantAdmin                           bool
	// Permissions are the person's grants under the module's prefix, such as crm:admin.
	Permissions []string
}

// InGoodStanding reports whether the tenant, the account and the membership are all active.
func (e Entitlement) InGoodStanding() bool {
	return e.TenantStatus == "active" && e.Active && e.AccountStatus == "active" && e.MembershipStatus == "active"
}

// Holds reports whether the person holds a permission, such as work:admin.
func (e Entitlement) Holds(permission string) bool {
	for _, p := range e.Permissions {
		if p == permission {
			return true
		}
	}
	return false
}

// Read asks for one person. It answers ErrUnknownModule or ErrNoStanding when auth-server says
// so, ErrUnauthorized or ErrForbidden when it refuses the service, and ErrUnavailable for any
// other failure, including an answer about someone else. A failure is never a yes.
func (e *Entitlements) Read(ctx context.Context, tenant, user string) (Entitlement, error) {
	if e.Tokens == nil {
		return Entitlement{}, ErrUnavailable
	}
	token, err := e.Tokens.Token(ctx)
	if err != nil || token == "" {
		return Entitlement{}, ErrUnavailable
	}
	q := url.Values{"tenant": {tenant}, "user": {user}, "module": {e.Module}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(e.URL, "/")+"/v1/entitlements?"+q.Encode(), nil)
	if err != nil {
		return Entitlement{}, ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := e.HTTP
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return Entitlement{}, ErrUnavailable
	}
	defer res.Body.Close()
	var body struct {
		Error  string `json:"error"`
		Tenant string `json:"tenant_id"`
		Status string `json:"tenant_status"`
		Module string `json:"module"`
		Users  []struct {
			ID         string `json:"user_id"`
			Active     bool   `json:"active"`
			Account    string `json:"account_status"`
			Membership string `json:"membership_status"`
			Admin      bool   `json:"tenant_admin"`
			Grants     []struct {
				Permission string `json:"permission"`
			} `json:"grants"`
		} `json:"users"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&body)
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		if body.Error == "unknown_module" {
			return Entitlement{}, ErrUnknownModule
		}
		return Entitlement{}, ErrNoStanding
	case http.StatusUnauthorized:
		return Entitlement{}, ErrUnauthorized
	case http.StatusForbidden:
		return Entitlement{}, ErrForbidden
	default:
		return Entitlement{}, ErrUnavailable
	}
	if decodeErr != nil || body.Tenant != tenant || body.Module != e.Module || len(body.Users) != 1 || body.Users[0].ID != user {
		return Entitlement{}, ErrUnavailable
	}
	u := body.Users[0]
	out := Entitlement{TenantStatus: body.Status, AccountStatus: u.Account, MembershipStatus: u.Membership,
		Active: u.Active, TenantAdmin: u.Admin, Permissions: []string{}}
	prefix := cmp.Or(e.Prefix, e.Module) + ":"
	for _, g := range u.Grants {
		if strings.HasPrefix(g.Permission, prefix) {
			out.Permissions = append(out.Permissions, g.Permission)
		}
	}
	return out, nil
}
