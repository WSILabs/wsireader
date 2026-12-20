package testutil

import "runtime"

// AllocatedBytes returns how many bytes the Go heap allocated while f ran
// (runtime.MemStats.TotalAlloc, which counts every goroutine: call it from a
// test that doesn't run in parallel with others).
func AllocatedBytes(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}
