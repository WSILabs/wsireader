- **Project:** dcmjs-commands, <https://github.com/dcmjs-org/dcmjs-commands>
- **Status:** draft
- **Priority:** low
- **Found:** 2026-12-28. #181's coded-color `Inspect` found it on the
  wsitools#185 samples in `formats/dicom/testdata/jxl/jxl-dcmjs-xyb/` (#184).
- **Owner:** wsireader

Notes, not part of the issue:
- **No workaround is needed.** wsireader decodes these frames correctly,
  because PS3.5 8.2.15 says the stream's own characteristics control
  decoding. `Inspect` reports them as `ColorXYB`.
- **Not settled:** we haven't decided whether XYB coded and labeled RGB is
  invalid DICOM, so the issue asks rather than asserts.
- **Before filing:** the encoder option may also need an issue on
  cornerstonejs/codecs (<https://github.com/cornerstonejs/codecs>). Check
  whether one already exists.

---

**Title:** `transcode --to jxl --lossy`: frames are coded in XYB but labeled RGB

**What happens**

`dcmjs transcode <series> --to jxl --lossy` writes JPEG XL frames
(`1.2.840.10008.1.2.4.112`) whose codestreams are coded in XYB, libjxl's
perceptual color space. It sets Photometric Interpretation (0028,0004) to
`RGB`. There is no option to encode lossy frames without XYB.

**Versions:** @dcmjs-org/commands 1.2.0, @cornerstonejs/codec-libjxl 1.2.1,
Node v24.20.0.

**To reproduce**

1. Transcode a JPEG Baseline series:
   `dcmjs transcode <in> --to jxl --lossy -d <out>`. We used a small crop of
   3DHISTECH-1 from the openslide-testdata DICOM corpus (CC0).
2. The output's Transfer Syntax UID is `1.2.840.10008.1.2.4.112`, and its
   Photometric Interpretation is `RGB`.
3. Save one frame's codestream (an item of Pixel Data after the Basic Offset
   Table) and run libjxl's `jxlinfo` on it:

   ```
   JPEG XL image, 128x96, lossy, 8-bit RGB
   ```

   `jxlinfo` prints `lossy` when the codestream is coded in XYB
   (`JxlBasicInfo.uses_original_profile` is false). For comparison, the same
   series transcoded with `--to jxl-lossless` gives `(possibly) lossless`,
   which means it isn't XYB.

`dcmjs validate` accepts the output.

**What we expected, and why**

We aren't sure `RGB` is the intended label for these frames, so this is
partly a question.

- PS3.5 Table 8.2.15-1 allows `XYB`, `YBR_RCT` and `RGB` for three samples
  under `.112`, so `XYB` is available as a label for frames coded in XYB.
- Some objects don't allow `XYB`. For the Whole Slide Microscopy Image
  module, PS3.3 C.8.12.4.1.5 lists `MONOCHROME2`, `RGB`, `YBR_FULL_422`,
  `YBR_ICT` and `YBR_RCT`. There, no label names an XYB coding, whereas a
  lossy frame coded in RGB, without XYB, would fit `RGB`.

**Suggestions**

1. Label frames coded in XYB as `XYB` where the object allows it.
2. Offer lossy encoding without XYB, for objects that don't list `XYB`, such
   as whole-slide images. In libjxl's API that is `JxlBasicInfo`'s
   `uses_original_profile = JXL_TRUE`. The encoder in
   @cornerstonejs/codec-libjxl exposes `setLossless`, `setDistance`,
   `setEffort` and `setProgressive`, so this may need a change there too.
