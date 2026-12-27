//go:build !race && !asan && !msan

package testutil

// Sanitized reports whether this build runs under the race detector, ASan
// or MSan, which reserve memory a test's memory cap would refuse.
const Sanitized = false
