// Package config holds the setting rules every t10 service's internal/config
// shares. A removed setting fails the start, naming what replaces it, since a
// value left behind would otherwise be ignored without a word.
package config

import (
	"errors"
	"fmt"
	"os"
)

// Removed is an error when old is set in the environment: a start error naming
// replacement, or saying the setting has no replacement when it's empty.
func Removed(old, replacement string) error {
	if _, set := os.LookupEnv(old); !set {
		return nil
	}
	if replacement == "" {
		return fmt.Errorf("%s was removed and has no replacement: unset it", old)
	}
	return fmt.Errorf("%s was removed: set %s instead", old, replacement)
}

// RemovedAll checks each old name in renames (old to replacement, "" for none)
// and joins the errors, so one start lists every leftover.
func RemovedAll(renames map[string]string) error {
	var errs []error
	for old, replacement := range renames {
		if err := Removed(old, replacement); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
