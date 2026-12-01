//go:build !darwin && !linux

package supervisorstore

import (
	"errors"
	"os"
)

func openWriterLock(string, func() error) (*os.File, error) {
	return nil, errors.New("writer locking is unsupported on this platform")
}

func unlockWriterLock(*os.File) error { return nil }

func linkCount(string) (uint64, error) { return 1, nil }
