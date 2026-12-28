package page_test

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/tactenai/t10-modkit/page"
)

func TestCursorRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   time.Time
		id   string
	}{
		{"microsecond precision", time.Date(2026, 4, 5, 6, 7, 8, 123456789, time.UTC), "row-1"},
		{"separator in ID", time.Date(1969, 12, 31, 23, 59, 59, 987654000, time.UTC), "tenant|row|1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor := page.Encode(tc.at, tc.id)
			at, id, ok, err := page.Decode(cursor)
			if err != nil || !ok || id != tc.id || !at.Equal(tc.at.Truncate(time.Microsecond)) {
				t.Fatalf("Decode(Encode()) = (%v, %q, %t, %v), want (%v, %q, true, nil)",
					at, id, ok, err, tc.at.Truncate(time.Microsecond), tc.id)
			}
		})
	}
}

func TestDecodeEmptyCursor(t *testing.T) {
	at, id, ok, err := page.Decode("")
	if !at.IsZero() || id != "" || ok || err != nil {
		t.Fatalf("Decode(empty) = (%v, %q, %t, %v), want zero values", at, id, ok, err)
	}
}

func TestDecodeBadCursor(t *testing.T) {
	encode := base64.RawURLEncoding.EncodeToString
	for _, tc := range []struct {
		name   string
		cursor string
	}{
		{"bad base64", "%%%"},
		{"missing separator", encode([]byte("123"))},
		{"bad time", encode([]byte("not-a-time|row"))},
		{"empty time", encode([]byte("|row"))},
		{"overflowing time", encode([]byte("9223372036854775808|row"))},
		{"empty ID", encode([]byte("123|"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at, id, ok, err := page.Decode(tc.cursor)
			if !at.IsZero() || id != "" || ok || !errors.Is(err, page.ErrBadCursor) {
				t.Fatalf("Decode(%q) = (%v, %q, %t, %v), want zero cursor and ErrBadCursor",
					tc.cursor, at, id, ok, err)
			}
		})
	}
}
