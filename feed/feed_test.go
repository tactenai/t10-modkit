package feed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tactenai/t10-modkit/svcauth"
)

type doc struct {
	Version int `json:"version"`
}

func decode(raw []byte) (doc, error) {
	var d doc
	if err := json.Unmarshal(raw, &d); err != nil {
		return doc{}, err
	}
	if d.Version == 0 {
		return doc{}, errors.New("no version")
	}
	return d, nil
}

// server serves body with an ETag, 304 when it matches, and status when set.
type server struct {
	mu      sync.Mutex
	body    string
	status  int
	decodes atomic.Int32
}

func (s *server) start(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no token", http.StatusUnauthorized)
			return
		}
		if s.status != 0 {
			w.WriteHeader(s.status)
			return
		}
		etag := `"` + s.body + `"`
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		w.Write([]byte(s.body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (s *server) set(body string, status int) {
	s.mu.Lock()
	s.body, s.status = body, status
	s.mu.Unlock()
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }

func reader(url, cache string, c *clock, decodes *atomic.Int32) *Reader[doc] {
	return &Reader[doc]{
		Name: "test", URL: url, Tokens: svcauth.Static("tok"), Cache: cache, Now: c.now,
		Decode: func(raw []byte) (doc, error) { decodes.Add(1); return decode(raw) },
	}
}

func TestUnchangedFeedSkipsDecoder(t *testing.T) {
	s := &server{body: `{"version":1}`}
	srv := s.start(t)
	c := &clock{t: time.Unix(1_000_000, 0)}
	r := reader(srv.URL, "", c, &s.decodes)
	ctx := context.Background()
	if !r.Poll(ctx) || !r.Poll(ctx) {
		t.Fatal("poll failed")
	}
	if n := s.decodes.Load(); n != 1 {
		t.Fatalf("decoder called %d times for one document, want 1", n)
	}
	if d, ok := r.Get(); !ok || d.Version != 1 {
		t.Fatalf("got %+v %v", d, ok)
	}
	r.ForgetETag()
	r.Poll(ctx)
	if n := s.decodes.Load(); n != 2 {
		t.Fatalf("after ForgetETag the decoder ran %d times, want 2", n)
	}
	s.set(`{"version":2}`, 0)
	r.Poll(ctx)
	if d, _ := r.Get(); d.Version != 2 || s.decodes.Load() != 3 {
		t.Fatalf("new document not taken: %+v", d)
	}
}

func TestRefusedDocumentKeepsPrevious(t *testing.T) {
	s := &server{body: `{"version":1}`}
	srv := s.start(t)
	cache := filepath.Join(t.TempDir(), "feed.json")
	c := &clock{t: time.Unix(1_000_000, 0)}
	r := reader(srv.URL, cache, c, &s.decodes)
	var changes atomic.Int32
	r.OnChange = func(doc) { changes.Add(1) }
	r.Poll(context.Background())
	logs := capture(t)
	s.set(`{"version":0}`, 0)
	if r.Poll(context.Background()) {
		t.Fatal("a refused document counted as an answer")
	}
	if d, _ := r.Get(); d.Version != 1 {
		t.Fatalf("previous document replaced: %+v", d)
	}
	if raw, _ := os.ReadFile(cache); string(raw) != `{"version":1}` {
		t.Fatalf("copy on disk replaced: %s", raw)
	}
	if !strings.Contains(logs.String(), "document refused") {
		t.Fatalf("refusal not logged: %s", logs)
	}
	if changes.Load() != 1 {
		t.Fatalf("OnChange called %d times", changes.Load())
	}
}

func TestFeedDownAtStartServesCopy(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(cache, []byte(`{"version":7}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{}
	srv := s.start(t)
	srv.Close() // down
	c := &clock{t: time.Now()}
	r := reader(srv.URL, cache, c, &s.decodes)
	if err := r.Ready(); !errors.Is(err, ErrNoDocument) {
		t.Fatalf("ready before load: %v", err)
	}
	r.LoadCopy()
	r.Poll(context.Background())
	if d, ok := r.Get(); !ok || d.Version != 7 {
		t.Fatalf("copy not served: %+v %v", d, ok)
	}
	if err := r.Ready(); err != nil {
		t.Fatalf("not ready with a copy: %v", err)
	}
	if st, ok := r.Status(); !ok || !st.FromDisk {
		t.Fatalf("status %+v %v, want from disk", st, ok)
	}
}

func TestStaleAlertRepeats(t *testing.T) {
	s := &server{body: `{"version":1}`}
	srv := s.start(t)
	c := &clock{t: time.Unix(1_000_000, 0)}
	r := reader(srv.URL, "", c, &s.decodes)
	ctx := context.Background()
	r.Poll(ctx)
	s.set("", http.StatusServiceUnavailable)
	logs := capture(t)

	errorsLogged := func() int { return strings.Count(logs.String(), "level=ERROR") }
	for range 89 { // 14m50s of failed polls every 10s
		c.add(10 * time.Second)
		r.Poll(ctx)
	}
	if n := errorsLogged(); n != 0 {
		t.Fatalf("%d errors before 15 minutes", n)
	}
	c.add(10 * time.Second) // 15m
	r.Poll(ctx)
	if n := errorsLogged(); n != 1 {
		t.Fatalf("%d errors at 15 minutes, want 1", n)
	}
	if !strings.Contains(logs.String(), "feed=test") || !strings.Contains(logs.String(), "age_seconds=900") || !strings.Contains(logs.String(), `msg="control feed stale"`) {
		t.Fatalf("error doesn't name the feed and age: %s", logs)
	}
	if d, ok := r.Get(); !ok || d.Version != 1 {
		t.Fatal("stale copy not served")
	}
	for range 89 {
		c.add(10 * time.Second)
		r.Poll(ctx)
	}
	if n := errorsLogged(); n != 1 {
		t.Fatalf("%d errors before 30 minutes, want 1", n)
	}
	c.add(10 * time.Second)
	r.Poll(ctx)
	if n := errorsLogged(); n != 2 {
		t.Fatalf("%d errors at 30 minutes, want 2", n)
	}
	if r.Age() != 30*time.Minute {
		t.Fatalf("age %v", r.Age())
	}
	// An answer resets it.
	s.set(`{"version":1}`, 0)
	r.Poll(ctx)
	if r.Age() != 0 {
		t.Fatalf("age after an answer %v", r.Age())
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func capture(t *testing.T) *syncBuffer {
	buf := &syncBuffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return buf
}

type invalidating struct {
	svcauth.Static
	dropped atomic.Int32
}

func (i *invalidating) Invalidate() { i.dropped.Add(1) }

func TestUnauthorizedDropsTokenAndHeadersGo(t *testing.T) {
	var instance atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		instance.Store(r.Header.Get("T10-Instance"))
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	tokens := &invalidating{Static: "tok"}
	r := &Reader[doc]{Name: "test", URL: srv.URL, Tokens: tokens, Decode: decode, Header: http.Header{"T10-Instance": {"pod-1"}}}
	if err := r.Fetch(context.Background()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("fetch: %v", err)
	}
	if tokens.dropped.Load() != 1 {
		t.Fatal("a 401 didn't drop the cached token")
	}
	if instance.Load() != "pod-1" {
		t.Fatalf("header sent: %v", instance.Load())
	}
}
