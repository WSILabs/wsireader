package fuzz

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"
)

// saveCrashes keeps what a fuzz worker prints when it dies. go test -fuzz
// discards a worker's output, so a fatal error outside a failing test —
// running out of memory, a data race the runtime catches, a panic on
// another goroutine, a stack overflow — leaves only "fuzzing process hung
// or terminated unexpectedly" and an input that may pass when replayed
// alone.
//
// Each worker sends its crash output (debug.SetCrashOutput) to
// <dir>/<target>-<coordinator pid>-<worker pid>.log, where dir is
// WSIREADER_FUZZ_CRASHDIR or wsireader-fuzz-crashes in the system temp
// folder. When fuzzing ends, the coordinator names each log that holds
// anything and removes the empty ones.
func saveCrashes(f *testing.F) {
	dir := os.Getenv("WSIREADER_FUZZ_CRASHDIR")
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "wsireader-fuzz-crashes")
	}
	if fuzzWorker() {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			f.Logf("crash output not saved: %v", err)
			return
		}
		name := filepath.Join(dir, fmt.Sprintf("%s-%d-%d.log", f.Name(), os.Getppid(), os.Getpid()))
		file, err := os.Create(name)
		if err != nil {
			f.Logf("crash output not saved: %v", err)
			return
		}
		// SetCrashOutput duplicates the file's descriptor.
		defer file.Close()
		if err := debug.SetCrashOutput(file, debug.CrashOptions{}); err != nil {
			f.Logf("crash output not saved: %v", err)
		}
		return
	}
	if fl := flag.Lookup("test.fuzz"); fl == nil || fl.Value.String() == "" {
		return // not fuzzing: inputs run in this process, which prints its own crash
	}
	// The workers have exited by the time the fuzz test's cleanup runs.
	pattern := filepath.Join(dir, fmt.Sprintf("%s-%d-*.log", f.Name(), os.Getpid()))
	f.Cleanup(func() {
		logs, _ := filepath.Glob(pattern)
		for _, p := range logs {
			st, err := os.Stat(p)
			switch {
			case err != nil:
			case st.Size() == 0:
				os.Remove(p)
			default:
				f.Logf("a fuzz worker crashed; what it printed is in %s", p)
			}
		}
	})
}
