package svcauth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeAuth struct {
	calls   atomic.Int32
	fail    atomic.Bool
	release chan struct{}
}

func (f *fakeAuth) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := f.calls.Add(1)
		if f.release != nil {
			<-f.release
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/v1/token" || body["grant_type"] != "client_credentials" || body["client_id"] != "svc" || body["client_secret"] != "s3" {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		if f.fail.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok" + string(rune('0'+n)), "expires_in": 300})
	}))
	t.Cleanup(srv.Close)
	return srv
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func TestReuseUntilNearExpiry(t *testing.T) {
	f := &fakeAuth{}
	srv := f.server(t)
	c := &clock{t: time.Unix(1_000_000, 0)}
	s := New(Options{URL: srv.URL, ClientID: "svc", ClientSecret: "s3", Now: c.now})
	for i := 0; i < 100; i++ {
		if _, err := s.Token(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("100 asks in a token's life made %d requests, want 1", n)
	}
	c.add(300*time.Second - RenewBefore - time.Second) // 31s left
	if _, err := s.Token(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("31s left: %d requests, want 1", n)
	}
	c.add(2 * time.Second) // 29s left
	tok, err := s.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n := f.calls.Load(); n != 2 || tok != "tok2" {
		t.Fatalf("29s left: %d requests, token %q; want 2, tok2", n, tok)
	}
}

func TestConcurrentCallersShareOneRequest(t *testing.T) {
	f := &fakeAuth{release: make(chan struct{})}
	srv := f.server(t)
	s := New(Options{URL: srv.URL, ClientID: "svc", ClientSecret: "s3"})
	var wg sync.WaitGroup
	tokens := make([]string, 50)
	errs := make([]error, 50)
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tokens[i], errs[i] = s.Token(context.Background())
		}()
	}
	// Let every goroutine queue behind the one request, then answer it.
	for f.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	close(f.release)
	wg.Wait()
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("50 concurrent callers made %d requests, want 1", n)
	}
	for i := range 50 {
		if errs[i] != nil || tokens[i] != "tok1" {
			t.Fatalf("caller %d got %q, %v", i, tokens[i], errs[i])
		}
	}
}

func TestFailureIsNotKept(t *testing.T) {
	f := &fakeAuth{}
	f.fail.Store(true)
	srv := f.server(t)
	s := New(Options{URL: srv.URL, ClientID: "svc", ClientSecret: "s3"})
	if _, err := s.Token(context.Background()); err == nil {
		t.Fatal("want an error while auth-server fails")
	}
	f.fail.Store(false)
	tok, err := s.Token(context.Background())
	if err != nil || tok != "tok2" {
		t.Fatalf("after a failure got %q, %v; want a new request's token", tok, err)
	}
	if n := f.calls.Load(); n != 2 {
		t.Fatalf("%d requests, want 2", n)
	}
}

func TestNotConfigured(t *testing.T) {
	if _, err := New(Options{}).Token(context.Background()); err != ErrNotConfigured {
		t.Fatalf("got %v", err)
	}
	if _, err := Static("").Token(context.Background()); err != ErrNotConfigured {
		t.Fatalf("got %v", err)
	}
}

func TestCallerCancelDoesNotFailOthers(t *testing.T) {
	f := &fakeAuth{release: make(chan struct{})}
	srv := f.server(t)
	s := New(Options{URL: srv.URL, ClientID: "svc", ClientSecret: "s3"})
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { _, err := s.Token(ctx); first <- err }()
	for f.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	second := make(chan string, 1)
	go func() { tok, _ := s.Token(context.Background()); second <- tok }()
	cancel()
	if err := <-first; err != context.Canceled {
		t.Fatalf("first caller: %v", err)
	}
	close(f.release)
	if tok := <-second; tok != "tok1" {
		t.Fatalf("second caller got %q", tok)
	}
}
