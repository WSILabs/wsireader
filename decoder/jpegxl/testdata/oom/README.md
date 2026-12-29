# JPEG XL out-of-memory test files (#161)

libjxl allocates some structures with `std::vector`, outside the memory
manager that the memory budget (#158) bounds. Each file here makes libjxl
allocate far more than its size that way. `TestOutOfMemory` decodes them
with libjxl alone in a child process under a 256 MiB memory cap. Each must
fail with `ErrMemoryLimit` and leave the process running.

`Decode` refuses the four codestreams before libjxl runs (#161,
`walk.go`), also with `ErrMemoryLimit`: the spline files because a frame
draws splines, `tree-8x8-f8192x4096.jxl` because its frame is more than 4
times the image's area. `TestOutOfMemory`'s child checks those refusals
through `Decode` first, and `TestCheckHeadersCrafted` without libjxl.
`jpeg8192.jxl` passes them: its one frame is the image, and its JPEG
coefficients follow the image size, which the caller accepts.

The four codestreams were written by hand with `mkcrafted.go`. From the
repository root:

```sh
go run ./decoder/jpegxl/testdata/oom/mkcrafted.go decoder/jpegxl/testdata/oom
```

`jpeg8192.jxl` is a uniform 8192×8192 JPEG made with Go 1.26's
`image/jpeg` (quality 90, 4:2:0, Y 200, Cb 120, Cr 140). It was recompressed
with `cjxl` 0.13.0 (MSYS2) at its defaults: a lossless transcode, effort 7.

Without a cap, libjxl 0.12 committed this much for each file (measured for
#161):

| File | Bytes | Declares | Committed |
|---|---|---|---|
| `splines-1024.jxl` | 83 | a 1024×1024 image with 2^19 − 2 splines | 683 MiB |
| `splines-8x8-f2048x1024.jxl` | 94 | an 8×8 header, a 2048×1024 frame, 2^20 − 2 splines (libjxl's cap) | 1,361 MiB, 4.1 s |
| `longspline-8x8.jxl` | 106 | an 8×8 image with one spline 8,000,000 pixels long | 546 MiB, 3.8 s |
| `tree-8x8-f8192x4096.jxl` | 134 | an 8×8 header, an 8192×4096 frame, an MA tree of 2^22 nodes (libjxl's cap) | 493 MiB |
| `jpeg8192.jxl` | 2,842 | a real 8192×8192 JPEG, rebuilt | 1,050 MiB, 853 MiB of it through the memory manager; its JPEG coefficients (192 MiB) are outside it |

The test builds one more file itself. It is a 64×40 codestream after a
`jbrd` box that declares 8,000 APP markers of 64 KiB and then ends. libjxl
sizes each marker's buffer as it reads the box: 504 MiB.
`ReconstructJPEG` refuses that box before libjxl runs (#156), so the test
calls libjxl directly.
