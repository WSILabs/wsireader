/* Internal helpers shared by the cgo files of libwsireader. Not public. */
#ifndef WR_INTERNAL_H
#define WR_INTERNAL_H
#include <stddef.h>
#include "wsireader.h"

/* errors.c: per-thread last error. */
void wr__set_error(int code, const char* msg, size_t n);
int wr__error_code(void);
const char* wr__error_msg(size_t* n);

/* ---- frozen API 2.0 struct layouts ----
 *
 * The smallest struct_size the library accepts is a struct's API 2.0
 * sizeof (API 2.0 reset the 1.x minimums: its layouts differ). These are
 * frozen copies of the 2.0 layouts. NEVER edit them: append new fields to
 * the public struct in wsireader.h instead (header_test.go checks that each
 * frozen copy is a prefix of its public struct).
 *
 * Rules for a field appended in a later minor version:
 *  - It must start at or after the previous version's sizeof, never in
 *    that version's tail padding: an older caller's struct_size covers its
 *    padding bytes, which hold garbage. Add a _Static_assert below, e.g.
 *      _Static_assert(offsetof(wr_open_opts, new_field) >= sizeof(wr__open_opts_v2_0), "...");
 *  - Input fields: the library reads the caller's struct through a zeroed
 *    copy of its prefix (readIn in capi.go), so a field an older caller
 *    doesn't have reads as 0. 0 must therefore mean "default".
 *  - Output fields: writeOut copies only the prefix the caller has room for.
 *    wr_pixels is written field by field: write a new output field only when
 *    struct_size >= offsetof(field) + sizeof(field).
 *  - A struct added after 2.0 is frozen at the version that added it
 *    (wr__<name>_v2_<minor>).
 *  - The one exception: a reserved field may name a version's tail
 *    padding (wr_pyramid_info.reserved0, 2.6's), so that the next field
 *    starts past it. Such a field is always 0 and never carries meaning.
 */
typedef struct {
    uint32_t struct_size;
    int32_t  tile_w, tile_h;
    int64_t  memory_budget;
    int32_t  backing;
    int32_t  corrupt_tile_policy;
    int32_t  ndpi_no_synthesized_label;
    const char* dicom_series_uid;
} wr__open_opts_v2_0;

typedef struct {
    uint32_t struct_size;
    int32_t  format;
    int32_t  pyramid_count;
    int32_t  associated_count;
    double   magnification;
    double   mpp_x, mpp_y;
    uint64_t icc_size;
} wr__slide_info_v2_0;

typedef struct {
    uint32_t struct_size;
    int32_t  level_count;
    int32_t  channel_count;
    int32_t  focal_plane_count;
    int32_t  nominal_focal_plane;
    int32_t  width, height;
} wr__pyramid_info_v2_0;

typedef struct {
    uint32_t struct_size;
    char     name[64];
    int32_t  samples;
    int32_t  bits_stored;
    int32_t  has_color;
    uint8_t  color_rgb[3];
    int32_t  component;
} wr__channel_info_v2_0;

typedef struct {
    uint32_t struct_size;
    double   offset_microns;
} wr__focal_plane_info_v2_0;

typedef struct {
    uint32_t struct_size;
    int32_t  pyramid, c, z;
    int32_t  samples, bits;
    int32_t  level_count;
} wr__plane_info_v2_0;

typedef struct {
    uint32_t struct_size;
    int32_t  width, height;
    int32_t  tile_w, tile_h;
    int32_t  grid_w, grid_h;
    int32_t  stitched_grid_w, stitched_grid_h;
    int32_t  overlap_mode;
    int32_t  tile_overlap_x, tile_overlap_y;
    int32_t  compression;
    double   downsample;
    double   mpp_x, mpp_y;
    uint64_t tile_max_bytes;
} wr__level_info_v2_0;

typedef struct {
    uint32_t struct_size;
    char     type[32];
    int32_t  width, height;
    int32_t  compression;
    int32_t  color_source;
    uint64_t icc_size;
} wr__associated_info_v2_0;

typedef struct {
    uint32_t struct_size;
    int32_t  samples;
    int32_t  bits;
    uint32_t flags;
    int32_t  scale;
    int32_t  kernel;
} wr__decode_opts_v2_0;

typedef struct {
    uint32_t struct_size;
    uint8_t* data;
    size_t   capacity;
    int32_t  stride;
    int32_t  width, height;
    int32_t  samples, bits;
    int32_t  color_managed;
} wr__pixels_v2_0;

typedef struct {
    uint32_t struct_size;
    int32_t  source;
    int64_t  offset;
    int64_t  length;
} wr__tile_location_v2_0;

/* Added in API 2.1. */
typedef struct {
    uint32_t struct_size;
    int32_t  channel;
    uint8_t  color_rgb[3];
    int32_t  visible;
    double   start, end;
    double   min, max;
} wr__channel_display_v2_1;

/* No tail padding, so a field a later version appends can't land in bytes
 * a 2.1 caller's struct_size covers. */
_Static_assert(sizeof(wr__channel_display_v2_1) == offsetof(wr__channel_display_v2_1, max) + sizeof(double),
               "wr_channel_display 2.1 has tail padding");

/* Added in API 2.7. */
typedef struct {
    uint32_t struct_size;
    int32_t  x, y;
    int32_t  width, height;
} wr__region_info_v2_7;

_Static_assert(sizeof(wr__region_info_v2_7) == offsetof(wr__region_info_v2_7, height) + sizeof(int32_t),
               "wr_region_info 2.7 has tail padding");

/* Fields appended in API 2.2. */
_Static_assert(offsetof(wr_pyramid_info, extended_depth_of_field) >= sizeof(wr__pyramid_info_v2_0),
               "wr_pyramid_info 2.2 field inside the 2.0 layout");

/* Fields appended in API 2.3. */
_Static_assert(offsetof(wr_slide_info, slide_rotation) >= sizeof(wr__slide_info_v2_0),
               "wr_slide_info 2.3 fields inside the 2.0 layout");

/* Fields appended in API 2.4: past the 2.2 field, and no tail padding, so
 * a later field can't land in bytes a 2.4 caller's struct_size covers. */
_Static_assert(offsetof(wr_pyramid_info, edf_focal_planes) >=
                   offsetof(wr_pyramid_info, extended_depth_of_field) + sizeof(int32_t),
               "wr_pyramid_info 2.4 fields inside the 2.2 layout");

/* Field appended in API 2.6: where the 2.4 layout ended (it had no tail
 * padding). 2.6 ends with 4 bytes of tail padding, so a later field starts
 * at sizeof(wr_pyramid_info) of 2.6, not in that padding. */
_Static_assert(offsetof(wr_pyramid_info, focal_plane_spacing_unknown) ==
                   offsetof(wr_pyramid_info, edf_focal_plane_spacing_microns) + sizeof(double),
               "wr_pyramid_info 2.6 field not where the 2.4 layout ended");

/* Fields appended in API 2.7: reserved0 names the 2.6 layout's tail
 * padding, so region_count starts at 2.6's sizeof (56); reserved1 leaves
 * 2.7 without tail padding, so the next field can follow at its sizeof. */
_Static_assert(offsetof(wr_pyramid_info, reserved0) ==
                   offsetof(wr_pyramid_info, focal_plane_spacing_unknown) + sizeof(int32_t),
               "wr_pyramid_info reserved0 isn't the 2.6 tail padding");
_Static_assert(offsetof(wr_pyramid_info, region_count) == 56,
               "wr_pyramid_info 2.7 field not at the 2.6 sizeof");
_Static_assert(sizeof(wr_pyramid_info) == offsetof(wr_pyramid_info, reserved1) + sizeof(int32_t),
               "wr_pyramid_info 2.7 has tail padding");

/* The public structs only ever grow: each keeps its first layout (2.0, or
 * the version that added it) as a prefix. */
#define WR__SAME_PREFIX(pub, frozen, last) \
    _Static_assert(sizeof(pub) >= sizeof(frozen) && \
                   offsetof(pub, last) == offsetof(frozen, last), \
                   #pub " must keep its first layout as a prefix")
WR__SAME_PREFIX(wr_open_opts, wr__open_opts_v2_0, dicom_series_uid);
WR__SAME_PREFIX(wr_slide_info, wr__slide_info_v2_0, icc_size);
WR__SAME_PREFIX(wr_pyramid_info, wr__pyramid_info_v2_0, height);
WR__SAME_PREFIX(wr_channel_info, wr__channel_info_v2_0, component);
WR__SAME_PREFIX(wr_focal_plane_info, wr__focal_plane_info_v2_0, offset_microns);
WR__SAME_PREFIX(wr_plane_info, wr__plane_info_v2_0, level_count);
WR__SAME_PREFIX(wr_level_info, wr__level_info_v2_0, tile_max_bytes);
WR__SAME_PREFIX(wr_associated_info, wr__associated_info_v2_0, icc_size);
WR__SAME_PREFIX(wr_decode_opts, wr__decode_opts_v2_0, kernel);
WR__SAME_PREFIX(wr_pixels, wr__pixels_v2_0, color_managed);
WR__SAME_PREFIX(wr_tile_location, wr__tile_location_v2_0, length);
WR__SAME_PREFIX(wr_channel_display, wr__channel_display_v2_1, max);
WR__SAME_PREFIX(wr_region_info, wr__region_info_v2_7, height);

#endif
