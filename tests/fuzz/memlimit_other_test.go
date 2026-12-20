//go:build !windows

package fuzz

import "errors"

// limitMemory is implemented for Windows only. Elsewhere, cap a fuzzing
// run's memory from the shell instead (ulimit -v, or a cgroup).
func limitMemory(uint64) error {
	return errors.ErrUnsupported
}
