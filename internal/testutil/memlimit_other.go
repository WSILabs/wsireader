//go:build !windows && !linux

package testutil

import "errors"

// LimitMemory is implemented for Windows and Linux only. (macOS doesn't
// enforce RLIMIT_DATA.)
func LimitMemory(uint64) error {
	return errors.ErrUnsupported
}

// CommittedMemory is implemented for Windows and Linux only.
func CommittedMemory() (uint64, error) {
	return 0, errors.ErrUnsupported
}
