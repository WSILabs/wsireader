//go:build linux

package testutil

import (
	"syscall"
	"testing"
)

// TestRaiseMemoryLimit: LimitMemory sets the soft limit and leaves the hard
// one, so RaiseMemoryLimit can raise the cap again (TestOutOfMemory's child
// does before its last decodes). The limits are restored after.
func TestRaiseMemoryLimit(t *testing.T) {
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_DATA, &old); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Setrlimit(syscall.RLIMIT_DATA, &old); err != nil {
			t.Errorf("restoring RLIMIT_DATA: %v", err)
		}
	})
	mem, err := CommittedMemory()
	if err != nil {
		t.Fatal(err)
	}
	low, high := mem+1<<30, mem+2<<30
	if old.Max < high {
		t.Skipf("the hard limit, %d bytes, is below %d", old.Max, high)
	}
	check := func(what string, want uint64) {
		var got syscall.Rlimit
		if err := syscall.Getrlimit(syscall.RLIMIT_DATA, &got); err != nil {
			t.Fatal(err)
		}
		if got.Cur != want || got.Max != old.Max {
			t.Errorf("after %s: soft %d, hard %d; want %d, %d", what, got.Cur, got.Max, want, old.Max)
		}
	}
	if err := LimitMemory(low); err != nil {
		t.Fatal(err)
	}
	check("LimitMemory", low)
	if err := RaiseMemoryLimit(high); err != nil {
		t.Fatalf("RaiseMemoryLimit: %v", err)
	}
	check("RaiseMemoryLimit", high)
}
