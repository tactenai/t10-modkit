// Package feed reads a versioned document another t10 service publishes, such
// as t10-agent-control's runtime directory or route table, in the background.
//
// A request is never answered by asking the feed: callers read the last good
// document, which is kept on disk so a restart while the feed is down starts
// from it, with no time limit. The feed is polled with If-None-Match, and the
// reader's decoder sees each new document once. When the feed hasn't answered
// for StaleAfter, one error line is logged, and again every StaleAfter until it
// answers: that line is what alerts.
package feed

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/xiant10/t10-modkit/svcauth"
)

const (
	// DefaultInterval is how often a feed is polled.
	DefaultInterval = 10 * time.Second
	// StaleAfter is the platform's one staleness budget for copies of a feed.
	StaleAfter = 15 * time.Minute
	maxBody    = 8 << 20
)

// ErrNoDocument means the reader has no document yet: none on disk and the
// feed hasn't answered.
var ErrNoDocument = errors.New("feed: no document yet")

// Reader keeps one feed's last good document. Set the fields, then call Run
// (or Poll, in tests). It is safe for concurrent use once running.
type Reader[T any] struct {
	// Name labels the feed in logs, such as "runtimes".
	Name string
	// URL is the feed's full address.
	URL string
	// Tokens is the service's own token source; nil sends no Authorization.
	Tokens svcauth.Tokens
	// Decode turns a document into the reader's value. An error refuses the
	// document: the previous one stays, in memory and on disk.
	Decode func([]byte) (T, error)
	// OnChange, if set, is called with each newly decoded value, after it is
	// current.
	OnChange func(T)
	// Cache is the file the last good document is kept in. Empty keeps it in
	// memory only.
	Cache string
	// Interval defaults to DefaultInterval.
	Interval time.Duration
	// HTTP defaults to a client with a 10-second timeout.
	HTTP *http.Client
	// Now is the clock, for tests.
	Now func() time.Time

	mu      sync.RWMutex
	value   T
	have    bool
	etag    string
	reached time.Time // when the feed last answered, or the copy on disk was saved
	alerted time.Time // when the last stale error was logged
}

func (r *Reader[T]) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Get returns the current value, and false while there is none.
func (r *Reader[T]) Get() (T, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.value, r.have
}

// Age is how long since the feed last answered, or since the copy on disk was
// saved. It is zero with no document.
func (r *Reader[T]) Age() time.Duration {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.reached.IsZero() {
		return 0
	}
	return r.now().Sub(r.reached)
}

// Ready is nil once the reader has a document, from the feed or from disk.
// A stale document is still ready: Age says how stale.
func (r *Reader[T]) Ready() error {
	if _, ok := r.Get(); !ok {
		return fmt.Errorf("%w: %s", ErrNoDocument, r.Name)
	}
	return nil
}

// Run starts from the copy on disk, then polls until ctx ends.
func (r *Reader[T]) Run(ctx context.Context) {
	r.LoadCopy()
	interval := r.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	for {
		r.Poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// Poll reads the feed once and logs a failure. It reports whether the feed
// answered.
func (r *Reader[T]) Poll(ctx context.Context) bool {
	err := r.fetch(ctx)
	if err == nil {
		return true
	}
	if ctx.Err() == nil {
		r.failed(err)
	}
	return false
}

func (r *Reader[T]) fetch(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
	if err != nil {
		return err
	}
	if r.Tokens != nil {
		token, err := r.Tokens.Token(ctx)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	r.mu.RLock()
	etag := r.etag
	r.mu.RUnlock()
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	client := r.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		r.answered()
		return nil
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return err
	}
	if len(raw) > maxBody {
		return fmt.Errorf("document over %d bytes", maxBody)
	}
	value, err := r.Decode(raw)
	if err != nil {
		// The feed answered, but with nothing usable: keep the last good copy
		// and don't count this as an answer, so a feed that only serves bad
		// documents still goes stale.
		return fmt.Errorf("document refused: %w", err)
	}
	r.mu.Lock()
	r.value, r.have, r.etag = value, true, resp.Header.Get("ETag")
	r.mu.Unlock()
	r.answered()
	r.saveCopy(raw)
	if r.OnChange != nil {
		r.OnChange(value)
	}
	return nil
}

func (r *Reader[T]) answered() {
	r.mu.Lock()
	r.reached, r.alerted = r.now(), time.Time{}
	r.mu.Unlock()
}

// LoadCopy starts from the copy on disk, aged from when it was saved. Its ETag
// isn't kept, so the first poll takes the whole document. Run calls it.
func (r *Reader[T]) LoadCopy() {
	if r.Cache == "" {
		return
	}
	raw, err := os.ReadFile(r.Cache)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("saved feed copy can't be read", "feed", r.Name, "file", r.Cache, "error", err)
		}
		return
	}
	value, err := r.Decode(raw)
	if err != nil {
		slog.Warn("saved feed copy isn't valid", "feed", r.Name, "file", r.Cache, "error", err)
		return
	}
	saved := r.now()
	if info, err := os.Stat(r.Cache); err == nil {
		saved = info.ModTime()
	}
	r.mu.Lock()
	r.value, r.have, r.reached = value, true, saved
	r.mu.Unlock()
	slog.Info("feed loaded from disk", "feed", r.Name, "age", r.Age().Round(time.Second))
	if r.OnChange != nil {
		r.OnChange(value)
	}
}

// saveCopy replaces the copy on disk whole: written beside it, then renamed.
func (r *Reader[T]) saveCopy(raw []byte) {
	if r.Cache == "" {
		return
	}
	tmp := r.Cache + ".tmp"
	err := os.WriteFile(tmp, raw, 0o600)
	if err == nil {
		err = os.Rename(tmp, r.Cache)
	}
	if err != nil {
		slog.Warn("feed copy not saved", "feed", r.Name, "file", r.Cache, "error", err)
	}
}

// failed logs a failed poll: a warning while the copy is fresh, and one error
// each StaleAfter once the feed hasn't answered for that long.
func (r *Reader[T]) failed(err error) {
	now := r.now()
	r.mu.Lock()
	reached, alerted := r.reached, r.alerted
	stale := reached.IsZero() || now.Sub(reached) >= StaleAfter
	alert := stale && (alerted.IsZero() || now.Sub(alerted) >= StaleAfter)
	if alert {
		r.alerted = now
	}
	r.mu.Unlock()
	age := time.Duration(0)
	if !reached.IsZero() {
		age = now.Sub(reached).Round(time.Second)
	}
	if alert {
		slog.Error("feed stale", "feed", r.Name, "url", redact(r.URL), "age", age, "error", err)
		return
	}
	slog.Warn("feed unavailable, keeping the last good copy", "feed", r.Name, "age", age, "error", err)
}

// redact drops a query string, which could carry a tenant or a cursor.
func redact(u string) string {
	if i := strings.IndexByte(u, '?'); i >= 0 {
		return u[:i]
	}
	return u
}
