package main

import (
	"runtime/debug"
)

// API version; must match WR_API_VERSION_* in wsireader.h.
const (
	apiVersionMajor = 2
	apiVersionMinor = 10
)

// version is the wsireader version this library was built from. Release
// builds set it with -ldflags "-X main.version=v0.63.0"; otherwise it comes
// from the module build info ("devel" for an in-repo replace build).
var version = ""

func libraryVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, d := range bi.Deps {
			if d.Path == "github.com/wsilabs/wsireader" && d.Replace == nil && d.Version != "" {
				return d.Version
			}
		}
	}
	return "devel"
}
