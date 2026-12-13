package config

import (
	"strings"
	"testing"
)

func TestRemoved(t *testing.T) {
	if err := Removed("T10_TEST_OLD", "T10_TEST_NEW"); err != nil {
		t.Fatalf("unset: %v", err)
	}
	t.Setenv("T10_TEST_OLD", "")
	err := Removed("T10_TEST_OLD", "T10_TEST_NEW")
	if err == nil || err.Error() != "T10_TEST_OLD was removed: set T10_TEST_NEW instead" {
		t.Fatalf("set but empty: %v", err)
	}
	err = Removed("T10_TEST_OLD", "")
	if err == nil || err.Error() != "T10_TEST_OLD was removed and has no replacement: unset it" {
		t.Fatalf("no replacement: %v", err)
	}
}

func TestRemovedAll(t *testing.T) {
	t.Setenv("T10_TEST_A", "x")
	t.Setenv("T10_TEST_B", "y")
	err := RemovedAll(map[string]string{"T10_TEST_A": "T10_TEST_C", "T10_TEST_B": "", "T10_TEST_UNSET": "Z"})
	if err == nil || !strings.Contains(err.Error(), "T10_TEST_A") || !strings.Contains(err.Error(), "T10_TEST_B") || strings.Contains(err.Error(), "UNSET") {
		t.Fatalf("got %v", err)
	}
}
