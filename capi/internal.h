/* Internal helpers shared by the cgo files of libwsireader. Not public. */
#ifndef WR_INTERNAL_H
#define WR_INTERNAL_H
#include <stddef.h>
#include "wsireader.h"

/* errors.c: per-thread last error. */
void wr__set_error(int code, const char* msg, size_t n);
int wr__error_code(void);
const char* wr__error_msg(size_t* n);

/* ---- frozen API 1.0 struct layouts ----
 *
 * The smallest struct_size the library accepts is a struct's API 1.0
 * sizeof. These are frozen copies of the 1.0 layouts. NEVER edit them:
 * append new fields to the public struct in wsireader.h instead.
 *
 * Rules for a field appended in a later minor version:
 *  - It must start at or after the previous version's sizeof, never in
 *    that version's tail padding: an older caller's struct_size covers its
 *    padding bytes, which hold garbage. Add a _Static_assert below, e.g.
 *      _Static_assert(offsetof(wr_open_opts, new_field) >= sizeof(wr__open_opts_v1_0), "...");
 *  - Input fields: the library reads the caller's struct through a zeroed
 *    copy of its prefix (readIn in capi.go), so a field an older caller
 *    doesn't have reads as 0. 0 must therefore mean "default".
 *  - Output fields: writeOut copies only the prefix the caller has room for.
 *    wr_image is written field by field: write a new output field only when
 *    struct_size >= offsetof(field) + sizeof(field).
 */
typedef struct {
    uint32_t struct_size;
    int32_t  tile_w, tile_h;
    int64_t  memory_budget;
    int32_t  backing;
    int32_t  corrupt_tile_policy;
    int32_t  ndpi_no_synthesized_label;
} wr__open_opts_v1_0;

typedef struct {
    uint32_t struct_size;
    int32_t  format;
    int32_t  pyramid_count;
    int32_t  associated_count;
    double   magnification;
    double   mpp_x, mpp_y;
    uint64_t icc_size;
} wr__slide_info_v1_0;

typedef struct {
    uint32_t struct_size;
    int32_t  level_count;
} wr__pyramid_info_v1_0;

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
    double   focal_plane;
    uint64_t tile_max_bytes;
} wr__level_info_v1_0;

typedef struct {
    uint32_t struct_size;
    char     type[32];
    int32_t  width, height;
    int32_t  compression;
} wr__associated_info_v1_0;

typedef struct {
    uint32_t struct_size;
    int32_t  pixel_format;
    uint32_t flags;
    int32_t  scale;
    int32_t  kernel;
} wr__decode_opts_v1_0;

typedef struct {
    uint32_t struct_size;
    uint8_t* data;
    size_t   capacity;
    int32_t  stride;
    int32_t  width, height;
    int32_t  pixel_format;
    int32_t  color_managed;
} wr__image_v1_0;

/* Structs added after 1.0 are frozen at the version that added them. */
typedef struct {
    uint32_t struct_size;
    int32_t  source;
    int64_t  offset;
    int64_t  length;
} wr__tile_location_v1_4;

/* Fields appended in API 1.2. */
_Static_assert(offsetof(wr_associated_info, color_source) >= sizeof(wr__associated_info_v1_0),
               "wr_associated_info.color_source must follow the API 1.0 layout");

/* The public structs only ever grow: each keeps its 1.0 layout as a prefix. */
#define WR__SAME_PREFIX(pub, v1, last) \
    _Static_assert(sizeof(pub) >= sizeof(v1) && \
                   offsetof(pub, last) == offsetof(v1, last), \
                   #pub " must keep its API 1.0 layout as a prefix")
WR__SAME_PREFIX(wr_open_opts, wr__open_opts_v1_0, ndpi_no_synthesized_label);
WR__SAME_PREFIX(wr_slide_info, wr__slide_info_v1_0, icc_size);
WR__SAME_PREFIX(wr_pyramid_info, wr__pyramid_info_v1_0, level_count);
WR__SAME_PREFIX(wr_level_info, wr__level_info_v1_0, tile_max_bytes);
WR__SAME_PREFIX(wr_associated_info, wr__associated_info_v1_0, compression);
WR__SAME_PREFIX(wr_decode_opts, wr__decode_opts_v1_0, kernel);
WR__SAME_PREFIX(wr_image, wr__image_v1_0, color_managed);
WR__SAME_PREFIX(wr_tile_location, wr__tile_location_v1_4, length);

/* API 1.2 fields start past the 1.0 size (never in its tail padding). */
_Static_assert(offsetof(wr_open_opts, dicom_series_uid) >= sizeof(wr__open_opts_v1_0),
               "wr_open_opts.dicom_series_uid must not overlap the API 1.0 layout");

#endif
