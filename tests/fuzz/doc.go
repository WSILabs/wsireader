// Package fuzz holds the module's fuzz targets for files from untrusted
// sources: FuzzOpen opens fuzzed bytes as a slide and makes the reads a
// caller would, and the path formats' targets (path_test.go) do the same
// from a folder. FuzzJPEGXLArchive and FuzzJPEGSplice (jxl_test.go) fuzz
// the calls that store a JPEG tile as JPEG XL and get it back. See
// fuzz_test.go for how to run them.
package fuzz
