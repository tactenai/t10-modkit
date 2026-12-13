// Package svcauth is a t10 service's own token from auth-server: one
// client_credentials exchange, shared by every client the service builds, so
// renewal and failure rules are the same everywhere. See
// auth-server/docs/guides/service-api.md.
package svcauth

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

// RenewBefore replaces a token this long before it expires, so a request that
// has just left can't arrive with a dead one.
const RenewBefore = 30 * time.Second

const requestTimeout = 5 * time.Second

// ErrNotConfigured means the source has no auth-server address or account.
var ErrNotConfigured = errors.New("svcauth: AUTH_URL, AUTH_CLIENT_ID or AUTH_CLIENT_SECRET not set")

// Tokens is anything that hands out this service's token. *Source is the real
// one; tests pass a Static.
type Tokens interface {
	Token(ctx context.Context) (string, error)
}

// Func adapts a function that returns the service's token, such as an older
// client's ServiceToken method.
type Func func(ctx context.Context) (string, error)

// Token calls f.
func (f Func) Token(ctx context.Context) (string, error) { return f(ctx) }

// Static is a fixed token, for tests and for wiring with no auth-server.
type Static string

// Token returns s, or ErrNotConfigured when it's empty.
func (s Static) Token(context.Context) (string, error) {
	if s == "" {
		return "", ErrNotConfigured
	}
	return string(s), nil
}

// Options configures New.
type Options struct {
	// URL is auth-server's base URL; the token endpoint is URL + /v1/token.
	URL          string
	ClientID     string
	ClientSecret string
	// HTTPClient defaults to one with a short timeout.
	HTTPClient *http.Client
	// Now is the clock, for tests.
	Now func() time.Time
}

// Source gets, caches and renews the service's token. It is safe for
// concurrent use: callers that ask while a request is out wait for its answer,
// so auth-server sees one request however many ask. A failure is returned to
// every waiter and isn't kept: the next call asks again.
type Source struct {
	opts Options

	mu      sync.Mutex
	token   string
	expires time.Time
	flight  *flight
}

type flight struct {
	done  chan struct{}
	token string
	err   error
}

// New builds a Source.
func New(opts Options) *Source {
	opts.URL = strings.TrimRight(opts.URL, "/")
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: requestTimeout}
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Source{opts: opts}
}

// FromEnv builds a Source from AUTH_URL (or AUTH_ISSUER), AUTH_CLIENT_ID and
// AUTH_CLIENT_SECRET, the names every t10 service uses for its own account.
// defaultID is used when AUTH_CLIENT_ID is unset, usually the service's name.
func FromEnv(defaultID string) *Source {
	return New(Options{
		URL:          cmp.Or(os.Getenv("AUTH_URL"), os.Getenv("AUTH_ISSUER")),
		ClientID:     cmp.Or(os.Getenv("AUTH_CLIENT_ID"), defaultID),
		ClientSecret: os.Getenv("AUTH_CLIENT_SECRET"),
	})
}

// Configured reports whether the source has what it needs to ask for a token.
func (s *Source) Configured() bool {
	return s.opts.URL != "" && s.opts.ClientID != "" && s.opts.ClientSecret != ""
}

// ClientID is the service account the source asks as.
func (s *Source) ClientID() string { return s.opts.ClientID }

// Invalidate drops the cached token, so the next Token asks again: for a caller
// whose token a service refused with 401.
func (s *Source) Invalidate() {
	s.mu.Lock()
	s.token, s.expires = "", time.Time{}
	s.mu.Unlock()
}

// Token returns the cached token, or asks auth-server for a new one when it has
// less than RenewBefore left.
func (s *Source) Token(ctx context.Context) (string, error) {
	if !s.Configured() {
		return "", ErrNotConfigured
	}
	s.mu.Lock()
	if s.token != "" && s.expires.Sub(s.opts.Now()) > RenewBefore {
		token := s.token
		s.mu.Unlock()
		return token, nil
	}
	f := s.flight
	if f == nil {
		f = &flight{done: make(chan struct{})}
		s.flight = f
		go s.fetch(context.WithoutCancel(ctx), f)
	}
	s.mu.Unlock()
	select {
	case <-f.done:
		return f.token, f.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// fetch runs one request on behalf of every waiter. It is detached from the
// first caller's cancellation, so one caller giving up doesn't fail the rest;
// the HTTP client's timeout bounds it.
func (s *Source) fetch(ctx context.Context, f *flight) {
	token, expires, err := s.request(ctx)
	s.mu.Lock()
	if err == nil {
		s.token, s.expires = token, expires
	}
	s.flight = nil
	s.mu.Unlock()
	f.token, f.err = token, err
	close(f.done)
}

func (s *Source) request(ctx context.Context) (string, time.Time, error) {
	body, err := json.Marshal(map[string]string{
		"grant_type": "client_credentials", "client_id": s.opts.ClientID, "client_secret": s.opts.ClientSecret,
	})
	if err != nil {
		return "", time.Time{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.opts.URL+"/v1/token", bytes.NewReader(body))
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
	resp, err := s.opts.HTTPClient.Do(req)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("svcauth: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", time.Time{}, fmt.Errorf("svcauth: token status %d", resp.StatusCode)
	}
	var result struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return "", time.Time{}, fmt.Errorf("svcauth: %w", err)
	}
	if result.AccessToken == "" {
		return "", time.Time{}, errors.New("svcauth: empty access_token")
	}
	return result.AccessToken, s.opts.Now().Add(time.Duration(result.ExpiresIn) * time.Second), nil
}
