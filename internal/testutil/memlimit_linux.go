//go:build linux

package testutil

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// LimitMemory caps this process's data memory (RLIMIT_DATA) at n bytes;
// past it, allocations fail. Since Linux 4.7 the limit counts private
// writable mappings, so it bounds what malloc and the Go heap map, not
// address space that is only reserved. It sets the soft limit and leaves
// the hard one as it was, so RaiseMemoryLimit can raise the cap again.
func LimitMemory(n uint64) error {
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_DATA, &old); err != nil {
		return err
	}
	return syscall.Setrlimit(syscall.RLIMIT_DATA, &syscall.Rlimit{Cur: n, Max: old.Max})
}

// RaiseMemoryLimit sets the cap LimitMemory set to n bytes, which may be
// more than before, up to the hard limit.
func RaiseMemoryLimit(n uint64) error {
	return LimitMemory(n)
}

// CommittedMemory is this process's data memory (VmData), the amount
// LimitMemory caps.
func CommittedMemory() (uint64, error) {
	f, err := os.Open("/proc/self/status")
	if err != nil {
		return 0, err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if v, ok := strings.CutPrefix(s.Text(), "VmData:"); ok {
			kb, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 10, 64)
			if err != nil {
				return 0, fmt.Errorf("VmData: %w", err)
			}
			return kb << 10, nil
		}
	}
	return 0, fmt.Errorf("no VmData in /proc/self/status")
}

// CommittedMemoryPeak is implemented for Windows only: Linux keeps no peak
// of VmData (VmPeak is address space, VmHWM resident memory).
func CommittedMemoryPeak() (now, peak uint64, err error) {
	return 0, 0, errors.ErrUnsupported
}
