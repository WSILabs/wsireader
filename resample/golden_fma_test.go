//go:build !amd64 || amd64.v3

package resample

// pinFloatGolden: on arm64 (and amd64 at GOAMD64=v3) Go may fuse x*y+z into
// one FMA instruction, which rounds once instead of twice, so the
// floating-point kernels' bytes can differ from the amd64 v1 recording.
const pinFloatGolden = false
