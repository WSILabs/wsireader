/* wsireader.h — libwsireader: the C API over wsireader.
 *
 * Reads tiles, regions and metadata from whole-slide images (SVS, NDPI,
 * Philips-TIFF, OME-TIFF, BIF, Leica-SCN, generic-TIFF, COG-WSI, IFE, SZI,
 * DICOM-WSI, DZI, MIRAX, QPTIFF) and decodes them with native codecs.
 *
 * Conventions (docs/superpowers/specs/2026-11-23-capi-design.md):
 *   - Every function returns an int status: WR_OK (0) or a negative WR_ERR_*.
 *     wr_last_error() / wr_last_error_code() give the calling thread's most
 *     recent failure; success does not clear them.
 *   - Handles: wr_slide (wr_open), wr_plane (wr_plane_get, wr_default_plane)
 *     and wr_level (wr_level_get); 0 is never valid, and no handle value is
 *     ever reused. Plane and level handles belong to their slide: there is
 *     nothing to free, they stay valid until wr_close of the slide, and any
 *     call with one after that returns WR_ERR_HANDLE. Asking for the same
 *     plane or level again returns the same handle.
 *   - The model: a slide holds pyramids (imaged areas; most slides have one,
 *     multi-image OME-TIFF several). A pyramid holds planes, one per channel
 *     (c) and focal plane (z), which share one level geometry; a plane holds
 *     levels (resolutions). A brightfield slide has one RGB plane per
 *     pyramid; wr_default_plane is pyramid 0's plane of channel 0 at the
 *     nominal focal plane.
 *   - The library never allocates memory for the caller. Byte/string outputs
 *     take (dst, capacity, out_len): dst == NULL is a size query; a too-small
 *     buffer returns WR_ERR_BUFFER with *out_len set. Strings are UTF-8 and
 *     NUL-terminated (capacity must be >= *out_len + 1). Pixels go through
 *     wr_pixels (see below).
 *   - Every struct starts with struct_size: set it to sizeof(the struct).
 *     Structs only grow, by appending fields in minor versions. A library
 *     accepts any struct_size from the struct's API 2.0 size up (for a
 *     struct added later, its size in the version that added it): it reads
 *     and writes only the prefix both sides know, an input field the
 *     caller's struct lacks counts as 0 (its default), and the tail of a
 *     struct newer than the library is zeroed on output and ignored on
 *     input. In an array of structs, set struct_size in every element; the
 *     library steps through the array by that size. API 1.x layouts are not
 *     accepted: check wr_api_version's major first.
 *   - Enum values are int32_t constants, frozen once released.
 *   - All functions are safe to call concurrently from any thread.
 *     wr_close blocks until calls in flight on that slide have returned,
 *     including calls through its plane and level handles.
 *   - Do not unload the library (FreeLibrary/dlclose): the Go runtime it
 *     contains cannot be torn down.
 *
 * Inside the library this header is included with WR_NO_PROTOTYPES defined
 * (types only), because cgo generates its own prototypes.
 */
#ifndef WSIREADER_H
#define WSIREADER_H

#include <stddef.h>
#include <stdint.h>

#if defined(_WIN32) && !defined(WR_STATIC)
#  ifdef WR_BUILDING
#    define WR_API __declspec(dllexport)
#  else
#    define WR_API __declspec(dllimport)
#  endif
#elif defined(__GNUC__)
#  define WR_API __attribute__((visibility("default")))
#else
#  define WR_API
#endif

#ifdef __cplusplus
extern "C" {
#endif

#define WR_API_VERSION_MAJOR 2
#define WR_API_VERSION_MINOR 11

typedef uint64_t wr_slide;
typedef uint64_t wr_plane;                /* since API 2.0 */
typedef uint64_t wr_level;                /* since API 2.0 */

/* ---- status codes ---- */
#define WR_OK                0
#define WR_ERR              -1  /* unclassified failure */
#define WR_ERR_HANDLE       -2  /* unknown or closed handle (slide, plane or level) */
#define WR_ERR_ARG          -3  /* NULL required pointer, bad struct_size/enum/flag/size */
#define WR_ERR_BUFFER       -4  /* destination too small; required size reported */
#define WR_ERR_RANGE        -5  /* pyramid/channel/focal plane/plane/level/tile/associated
                                   index or region out of range */
#define WR_ERR_FORMAT       -6  /* not a readable whole-slide image */
#define WR_ERR_IO           -7  /* file system / read error */
#define WR_ERR_CODEC        -8  /* codec not available in this build, or a
                                   compression wsireader doesn't decode */
#define WR_ERR_CORRUPT      -9  /* corrupt tile or codestream */
#define WR_ERR_UNSUPPORTED -10  /* operation not meaningful for this slide/format,
                                   a pixel format the plane can't produce, or a
                                   tile that needs more memory to decode than
                                   allowed */
#define WR_ERR_SPARSE      -11  /* no stored tile at this position */
#define WR_ERR_NOT_STORED  -12  /* tile not stored as one byte range (since API 1.4) */
#define WR_ERR_CANCELLED   -13  /* stopped by the caller (wr_level_index; since API 2.11) */

/* ---- enums ---- */
#define WR_FORMAT_UNKNOWN       0
#define WR_FORMAT_SVS           1
#define WR_FORMAT_NDPI          2
#define WR_FORMAT_PHILIPS_TIFF  3
#define WR_FORMAT_OME_TIFF      4
#define WR_FORMAT_BIF           5
#define WR_FORMAT_IFE           6
#define WR_FORMAT_GENERIC_TIFF  7
#define WR_FORMAT_LEICA_SCN     8
#define WR_FORMAT_SZI           9
#define WR_FORMAT_COG_WSI      10
#define WR_FORMAT_DICOM        11
#define WR_FORMAT_DZI          12
#define WR_FORMAT_MRXS         13  /* since API 1.3 */
#define WR_FORMAT_QPTIFF       14  /* since API 2.5 */

#define WR_COMPRESSION_UNKNOWN  0
#define WR_COMPRESSION_NONE     1
#define WR_COMPRESSION_JPEG     2
#define WR_COMPRESSION_JP2K     3
#define WR_COMPRESSION_LZW      4
#define WR_COMPRESSION_AVIF     5
#define WR_COMPRESSION_IRIS     6
#define WR_COMPRESSION_DEFLATE  7
#define WR_COMPRESSION_WEBP     8
#define WR_COMPRESSION_JPEGXL   9
#define WR_COMPRESSION_HTJ2K   10
#define WR_COMPRESSION_PNG     11
#define WR_COMPRESSION_BMP     12  /* MIRAX BMP24 tiles (since API 1.5) */

#define WR_OVERLAP_NONE      0  /* Grid tiles Size cleanly */
#define WR_OVERLAP_BORDERED  1  /* tiles carry a redundant border */
#define WR_OVERLAP_STITCHED  2  /* tiles are a stored-tile index, not a partition (BIF, MRXS, multi-region SCN); use stitched/region reads */

#define WR_KERNEL_DEFAULT   0
#define WR_KERNEL_NEAREST   1
#define WR_KERNEL_BILINEAR  2
#define WR_KERNEL_LANCZOS   3
#define WR_KERNEL_BOX       4  /* the exact area average (#200) */

#define WR_BACKING_DEFAULT  0  /* mmap, falling back to pread if mapping fails */
#define WR_BACKING_MMAP     1  /* mmap only */
#define WR_BACKING_PREAD    2  /* positional reads */

#define WR_CORRUPT_TILE_ERROR  0  /* corrupt tiles fail with WR_ERR_CORRUPT */
#define WR_CORRUPT_TILE_BLANK  1  /* corrupt tiles read as blank */

/* How wr_render_composite combines the visible channels' colors (since API
 * 2.1). */
#define WR_COMBINE_ADD  0  /* add per component, saturating at 255 (OMERO) */
#define WR_COMBINE_MAX  1  /* the largest per component ("lighten") */

/* Which ICC profile describes an associated image (wr_associated_info.
 * color_source). */
#define WR_COLOR_SOURCE_UNKNOWN  0  /* not reported */
#define WR_COLOR_SOURCE_NONE     1  /* no profile: WR_DECODE_SRGB returns it unconverted */
#define WR_COLOR_SOURCE_OWN      2  /* its own profile (DICOM instance, TIFF tag 34675) */
#define WR_COLOR_SOURCE_SLIDE    3  /* the slide's profile: built from the pyramid
                                      (an Aperio SVS thumbnail; since wsireader v0.76.0) */

/* Where an advisory display rotation comes from (wr_slide_info.
 * slide_rotation_source and label_rotation_source; since API 2.3). */
#define WR_ROTATION_SOURCE_NONE        0  /* nothing known (no information, or no label); 0 */
#define WR_ROTATION_SOURCE_FILE        1  /* what the file records (MIRAX VIMSLIDE_SLIDE_ROTATION) */
#define WR_ROTATION_SOURCE_CONVENTION  2  /* the format's usual layout, not recorded in the file */

/* Whether a level's tile positions are known (wr_level_index_state; since
 * API 2.11). */
#define WR_INDEX_NOT_NEEDED  0  /* the file gives them: every level of every format
                                   but DICOM, and DICOM levels with an offset table
                                   or native (uncompressed) Pixel Data */
#define WR_INDEX_BUILT       1  /* indexed by an earlier read, or from the DICOM
                                   frame-index cache at wr_open */
#define WR_INDEX_NEEDED      2  /* the first tile read or wr_level_tile_max_bytes
                                   indexes the level first (a DICOM level with no
                                   usable offset table); also while it is indexed */
#define WR_INDEX_FAILED      3  /* indexing ran and failed: the file is damaged, or
                                   couldn't be read at that moment; reads of the
                                   frames it covers fail until the slide is
                                   opened again */

/* Convert decoded pixels to sRGB from the ICC profile that describes them.
 *  - Pyramid pixels (tiles, regions, wr_thumbnail, and the tissue of
 *    wr_macro, whose white background is left at 255): the slide's profile.
 *    A slide with no profile passes through unconverted (taken as sRGB;
 *    color_managed = 0). A profile that can't be applied (no lcms2 in this
 *    build, or one lcms2 can't use) fails the call with WR_ERR_UNSUPPORTED;
 *    wr_srgb_check reports that up front.
 *  - Associated images (wr_associated_decode): the profile color_source
 *    names. An image with its own profile (WR_COLOR_SOURCE_OWN) is
 *    converted with it, and one built from the pyramid
 *    (WR_COLOR_SOURCE_SLIDE) with the slide's, under the same failure rule
 *    (wr_associated_srgb_check); one no profile describes
 *    (WR_COLOR_SOURCE_NONE, or SLIDE on a slide without a profile) is
 *    returned unconverted, color_managed = 0.
 *  - A single-sample plane (a fluorescence channel), read in any format,
 *    and a composite (wr_thumbnail of a fluorescence slide) hold signal,
 *    not colors the profile describes: the flag is a no-op there (no
 *    conversion, no failure, color_managed = 0). */
#define WR_DECODE_SRGB  (1u << 0)

/* ---- structs ---- */
typedef struct {
    uint32_t struct_size;
    int32_t  tile_w, tile_h;              /* caller-chosen tile size; 0 = native */
    int64_t  memory_budget;               /* read-path budget in bytes; 0 = default */
    int32_t  backing;                     /* WR_BACKING_* */
    int32_t  corrupt_tile_policy;         /* WR_CORRUPT_TILE_* */
    int32_t  ndpi_no_synthesized_label;   /* nonzero: don't synthesize an NDPI label */
    /* DICOM Series Instance UID to open (UTF-8, NUL-terminated). NULL or "" =
     * default: a folder opens its dominant series, a DICOM file its own series.
     * Not DICOM -> WR_ERR_FORMAT; no such series (or a DICOM file of another
     * series) -> WR_ERR_RANGE. See wr_dicom_list_series. */
    const char* dicom_series_uid;
} wr_open_opts;                           /* NULL opts = all defaults */

typedef struct {
    uint32_t struct_size;
    int32_t  format;                      /* WR_FORMAT_* */
    int32_t  pyramid_count;
    int32_t  associated_count;
    double   magnification;               /* 0 = unknown */
    double   mpp_x, mpp_y;                /* microns/pixel at base resolution; 0 = unknown */
    uint64_t icc_size;                    /* bytes; 0 = no embedded profile */
    /* Since API 2.3: advisory display turns, degrees clockwise (0, 90, 180
     * or 270), each with a WR_ROTATION_SOURCE_*. wsireader never applies
     * them: pixels, sizes and coordinates stay as stored. slide_rotation
     * is meant to show the slide landscape with its label on the left; a
     * file value is what the file records (MIRAX: its
     * VIMSLIDE_SLIDE_ROTATION, where 360 is 0, else 90 by convention).
     * label_rotation makes the label's text upright (MIRAX: 180 by
     * convention, wrong for some slides). Other formats: 0,
     * WR_ROTATION_SOURCE_NONE. */
    int32_t  slide_rotation, slide_rotation_source;
    int32_t  label_rotation, label_rotation_source;
} wr_slide_info;

/* One pyramid (imaged area). Its name: see wr_metadata_json. */
typedef struct {
    uint32_t struct_size;
    int32_t  level_count;                 /* shared by every plane of the pyramid */
    int32_t  channel_count;               /* wr_channel_info_get; 1 for brightfield */
    int32_t  focal_plane_count;           /* wr_focal_plane_info_get; 1 without Z */
    int32_t  nominal_focal_plane;         /* z of the nominal (in-focus) plane; 0 without Z */
    int32_t  width, height;               /* level-0 size, shared by every plane */
    /* Since API 2.2: 1 for an extended-depth-of-field image, which the
     * scanner combined from several focal planes. A DICOM series may store
     * one beside a Z-stack of the same slide; it is then pyramid 0. */
    int32_t  extended_depth_of_field;
    /* Since API 2.4: how an extended-depth-of-field image was made: the
     * number of focal planes the scanner combined and the distance between
     * them in microns (DICOM 0048,0013 and 0048,0014). 0 when the pyramid
     * isn't EDF, the file doesn't record them, or its levels disagree.
     * Planes the scanner combined, not stored ones (those are
     * focal_plane_count). */
    int32_t  edf_focal_planes;
    double   edf_focal_plane_spacing_microns;
    /* Since API 2.6: 1 when the file gives the focal planes' order but not
     * their spacing: every wr_focal_plane_info.offset_microns is then 0 and
     * means nothing, and planes are told apart by z only (OME-TIFF without
     * PhysicalSizeZ). 0 when the spacing is known, and with one focal
     * plane. */
    int32_t  focal_plane_spacing_unknown;
    int32_t  reserved0;                   /* 0: the 2.6 layout's tail padding, named so
                                             that no later field lands in it */
    /* Since API 2.7: the areas the scanner imaged, for wr_region_info_get;
     * at least 1 (0 from a library older than 2.7). A pyramid scanned as
     * one area has one region covering level 0, as does every format that
     * records no regions; Leica SCN (main scans) and BIF (scanned areas of
     * interest) can report several. */
    int32_t  region_count;
    int32_t  reserved1;                   /* 0: keeps the 2.7 layout free of tail padding */
} wr_pyramid_info;

/* One channel of a pyramid: the RGB samples of a brightfield slide, or one
 * fluorescence channel. */
typedef struct {
    uint32_t struct_size;
    /* The channel's name from the file (UTF-8, NUL-terminated); "" when the
     * file gives none, as for every brightfield slide. A name longer than 63
     * bytes is cut at the last whole UTF-8 character that fits;
     * wr_metadata_json has it in full. */
    char     name[64];
    int32_t  samples;                     /* samples per pixel: 3 brightfield RGB, 1 a
                                             fluorescence channel */
    int32_t  bits_stored;                 /* significant bits per sample: 8 brightfield; for
                                             a channel at most its plane's bits (8 or 16,
                                             wr_plane_info) */
    int32_t  has_color;                   /* 1 if the file gives a display color */
    uint8_t  color_rgb[3];                /* that color (R, G, B) when has_color; else 0 */
    int32_t  component;                   /* -1, or the component of a shared stored image
                                             that holds this channel */
} wr_channel_info;

/* One region of a pyramid (since API 2.7): an area the scanner imaged, as a
 * rectangle in level-0 pixels. With several regions, the rest of level 0
 * was never imaged and region reads return background there. At another
 * level, scale each axis by that level's size over level 0's (not by the
 * downsample alone, the width's ratio): the region's edges then land within
 * about a pixel. Layout: 20 bytes, no tail padding. */
typedef struct {
    uint32_t struct_size;
    int32_t  x, y;                        /* top-left corner in level-0 pixels */
    int32_t  width, height;               /* in level-0 pixels; both positive, and the
                                             rectangle lies inside level 0 */
} wr_region_info;

/* One focal plane (z) of a pyramid. */
typedef struct {
    uint32_t struct_size;
    double   offset_microns;              /* distance from the nominal focal plane; 0 without Z,
                                             and 0 for every plane when the pyramid's
                                             focal_plane_spacing_unknown is set (API 2.6).
                                             Positive is farther from the glass (toward the
                                             coverslip): stated by DICOM, assumed for OME-TIFF */
} wr_focal_plane_info;

typedef struct {
    uint32_t struct_size;
    int32_t  pyramid, c, z;               /* the plane's pyramid, channel and focal plane */
    int32_t  samples, bits;               /* native pixel format: what reads with
                                             wr_decode_opts samples = bits = 0 return */
    int32_t  level_count;
} wr_plane_info;

typedef struct {
    uint32_t struct_size;
    int32_t  width, height;               /* level size (stitched content hull for BIF) */
    int32_t  tile_w, tile_h;              /* stored tile size */
    int32_t  grid_w, grid_h;              /* stored tile grid */
    int32_t  stitched_grid_w, stitched_grid_h; /* grid for wr_tile_stitched */
    int32_t  overlap_mode;                /* WR_OVERLAP_* */
    int32_t  tile_overlap_x, tile_overlap_y;
    int32_t  compression;                 /* WR_COMPRESSION_* */
    double   downsample;                  /* relative to level 0 */
    double   mpp_x, mpp_y;                /* 0 = unknown */
    uint64_t tile_max_bytes;              /* upper bound for wr_tile_raw; 0 = unknown:
                                             since API 2.9, a DICOM level not yet indexed
                                             (wr_level_tile_max_bytes) */
} wr_level_info;

typedef struct {
    uint32_t struct_size;
    char     type[32];                    /* "label", "overview", "thumbnail", "map", ... */
    int32_t  width, height;
    int32_t  compression;                 /* WR_COMPRESSION_* */
    int32_t  color_source;                /* WR_COLOR_SOURCE_* */
    uint64_t icc_size;                    /* bytes of that profile; 0 for NONE, or SLIDE
                                             on a slide without one */
} wr_associated_info;

/* Decode options. samples and bits choose the output pixel format: both 0
 * (the default) = the plane's native format (wr_plane_info; for
 * wr_thumbnail and associated images RGB, 3 x 8; for wr_macro RGB at the
 * default plane's bit depth, so 3 x 16 when that plane is 16-bit). Set both
 * or neither (WR_ERR_ARG otherwise). A format the source can't produce
 * fails with WR_ERR_UNSUPPORTED, for a size query too. Formats only widen,
 * without loss: an RGB plane (3 x 8) also reads as RGBA (4 x 8, alpha =
 * 0xFF); a gray plane (1 x 8, a fluorescence channel) also reads as RGB or
 * RGBA, the gray value replicated; a 16-bit gray plane (1 x 16) also reads
 * as RGB (3 x 16), replicated, and there is no 4 x 16. RGB never reads as
 * gray, 16 bits never as 8, nor 8 bits as 16. */
typedef struct {
    uint32_t struct_size;
    int32_t  samples;                     /* samples per pixel: 1 gray, 3 RGB, 4 RGBA; 0 = native */
    int32_t  bits;                        /* bits per sample: 8 or 16; 0 = native */
    uint32_t flags;                       /* WR_DECODE_* */
    int32_t  scale;                       /* codec-domain downscale: 0/1 = none, 2, 4, 8;
                                             ignored by scaled reads, thumbnail, macro */
    int32_t  kernel;                      /* WR_KERNEL_*: resampling for scaled reads */
} wr_decode_opts;                         /* NULL opts = all defaults */

/* Pixel output. The caller sets struct_size, data, capacity and stride;
 * the library sets width, height, stride, samples, bits and color_managed
 * (also on WR_ERR_BUFFER and on a data == NULL size query). Samples are
 * interleaved, rows top to bottom; 16-bit samples are little-endian.
 * Required bytes: stride * (height - 1) + width * samples * bits / 8. */
typedef struct {
    uint32_t struct_size;
    uint8_t* data;                        /* in: destination, NULL = size query */
    size_t   capacity;                    /* in: bytes available at data */
    int32_t  stride;                      /* in: row pitch, 0 = tight; out: pitch used */
    int32_t  width, height;               /* out */
    int32_t  samples, bits;               /* out: the pixel format */
    int32_t  color_managed;               /* out: 1 if ICC -> sRGB was applied */
} wr_pixels;

/* Where a stored tile's bytes live: length bytes at offset of source file
 * wr_source_path(source). Those bytes, with the JPEG tables prefix spliced
 * in as wsireader's SpliceJPEGTile does, equal wr_tile_raw; see
 * wr_tile_location_get. */
typedef struct {
    uint32_t struct_size;
    int32_t  source;                      /* index for wr_source_path */
    int64_t  offset;                      /* byte offset in that file */
    int64_t  length;                      /* byte count */
} wr_tile_location;

/* How one channel shows in a composite (wr_render_composite); since API
 * 2.1. Each of the channel's samples x maps through the display window onto
 * v = clamp((x - start) / (end - start), 0, 1), or, when end <= start, 1 if
 * x >= end and 0 below; the channel adds v * color_rgb[k] to component k
 * (see wr_render_composite). wr_display_defaults gives one per channel.
 * Layout: 48 bytes, no tail padding (one padding byte after color_rgb). */
typedef struct {
    uint32_t struct_size;
    int32_t  channel;                     /* channel index (wr_channel_info_get) */
    uint8_t  color_rgb[3];                /* color of a sample at or above end (R, G, B) */
    int32_t  visible;                     /* nonzero: included in the composite */
    double   start, end;                  /* display window, in stored sample units
                                             (0-255 for 8-bit samples, 0-65535 for
                                             16-bit) */
    double   min, max;                    /* data range, the bounds a window slider spans
                                             (wr_display_defaults: 0 and 255 for 8 bits,
                                             the coarsest level's minimum and maximum
                                             for 16); not used by wr_render_composite */
} wr_channel_display;

#ifndef WR_NO_PROTOTYPES

/* ---- library ---- */
WR_API int wr_api_version(int32_t* major, int32_t* minor);
WR_API int wr_library_version(char* dst, size_t capacity, size_t* out_len);
WR_API int wr_codec_available(int32_t compression, int32_t* out_available);
WR_API int wr_color_management_available(int32_t* out_available);

/* ---- errors (per calling thread) ---- */
WR_API int wr_last_error_code(void);
WR_API int wr_last_error(char* dst, size_t capacity, size_t* out_len);

/* ---- lifecycle ---- */
WR_API int wr_open(const char* path_utf8, const wr_open_opts* opts, wr_slide* out);
/* Closes the slide and invalidates its plane and level handles. */
WR_API int wr_close(wr_slide s);

/* ---- DICOM ---- */
/* The DICOM WSM series under path_utf8 (a folder, or one DICOM file whose series
 * alone is listed), as a JSON object, without opening a slide:
 *   {"api_version": [2, minor], "series": [ ... ]}
 * one entry per series, sorted by series_uid, with keys series_uid,
 * study_uid, frame_of_reference_uid, container_identifier,
 * specimen_identifiers, accession_number, series_description,
 * series_number, instance_count, volume_level_count, roles, open_path,
 * dominant, manufacturer, model, magnification, duplicate_count, conflicts.
 * Missing strings are "", missing numbers null, arrays never null.
 * open_path is a file wr_open resolves to that series; dominant marks the
 * series wr_open(folder) opens, the one with the most levels.
 * volume_level_count counts the levels of every pyramid of the series: an
 * extended-depth-of-field pyramid and a Z-stack of 10 levels each count 20
 * (API 2.2), and a level split across instances doesn't count when one is
 * found missing (a gap in its frames, fewer parts than its stated total, or
 * a TILED_FULL level short of tiles). A folder without WSM instances lists no
 * series. Unreadable path -> WR_ERR_IO; a file that isn't a DICOM WSM
 * instance -> WR_ERR_FORMAT.
 *
 * DICOM files are found by their DICM preamble, whatever their name (many
 * have no extension); a pyramid level stored as a concatenation of several
 * instances is one level.
 *
 * Duplicates: files that share a SOP Instance UID and describe the same
 * image are copies; one is kept and duplicate_count counts the rest
 * (instance_count excludes them). Files that share a SOP Instance UID but
 * describe different images are listed in conflicts as
 * {"sop_instance_uid": ..., "paths": [...]}; wr_open of that series fails
 * with WR_ERR_FORMAT until the wrong copies are removed.
 *
 * Cost: listing reads only each instance's header, up to its Pixel Data
 * element. wr_open of a DICOM series reads the same headers plus each
 * level's offset table, and reads tiles from the files on demand: it keeps
 * one open file per level, not a copy. A level whose instance has no usable
 * Basic or Extended Offset Table is indexed once, on its first tile read or
 * wr_level_tile_max_bytes call, by reading one 8-byte item header per
 * frame: 0.6 s for a level of 116,000 frames in a 1.2 GB file from the disk
 * cache, longer from a slow disk. Until then wr_level_info_get reports its
 * tile_max_bytes as 0 (unknown) rather than index it (since API 2.9). The
 * index outlives the slide (see wr_dicom_index_cache_memory_set). */
WR_API int wr_dicom_list_series(const char* path_utf8, char* dst, size_t capacity, size_t* out_len);

/* The DICOM frame-index cache (since API 2.10). A level indexed as
 * wr_dicom_list_series describes keeps its index after wr_close, in a cache
 * shared by the process, so opening the file again reads back three of its
 * item headers rather than every frame's, and its tile_max_bytes is known at
 * open. An index is used only for the same file: path, size and
 * modification time, SOP Instance UID and transfer syntax must match, and
 * the headers read back must agree; otherwise the level is indexed again.
 * An index costs 4 bytes per frame: 0.5 MB for 116,000 frames.
 *
 * wr_dicom_index_cache_memory_set sets the bytes the cache may hold, and
 * drops the least recently used indexes first: 0 turns it off and empties
 * it; a negative value restores the default, the
 * WSIREADER_DICOM_INDEX_CACHE_MEMORY environment variable (bytes) when set,
 * else 64 MiB. wr_dicom_index_cache_memory_get gives the limit in effect.
 * wr_dicom_index_cache_clear empties the cache, in memory and on disk (it
 * deletes only the cache's own files); open slides keep their indexes.
 * Safe from any thread.
 *
 * The disk cache (off by default) also writes each index to a folder, one
 * file per instance, so other processes using the folder skip the walk too:
 * a viewer can index slides ahead of time. Entries are checked as in memory;
 * one that fails is deleted. They hold 4 bytes per frame and no path or UID
 * in readable form, only a hash of them; someone who knows a slide's path can
 * still tell it was cached. wr_dicom_index_cache_dir_set(dir) turns it on
 * in dir, created if missing, or off with NULL or ""; WR_ERR_IO when dir
 * can't be created, leaving the setting unchanged. Give it a folder of its
 * own, such as the one wr_dicom_index_cache_default_dir gives:
 * <user cache folder>/wsireader/dicom-index (%LocalAppData% on Windows).
 * wr_dicom_index_cache_dir_get gives the folder in effect ("" = off), with
 * the usual size query.
 * wr_dicom_index_cache_disk_set sets the bytes of entries the folder may
 * keep, deleting the least recently used first: 0 keeps none, and a
 * negative value restores the default, WSIREADER_DICOM_INDEX_CACHE_DISK
 * (bytes) when set, else 256 MiB. WSIREADER_DICOM_INDEX_CACHE_DIR, when
 * set, is the folder until wr_dicom_index_cache_dir_set is called. */
WR_API int wr_dicom_index_cache_memory_set(int64_t bytes);
WR_API int wr_dicom_index_cache_memory_get(int64_t* out);
WR_API int wr_dicom_index_cache_clear(void);
WR_API int wr_dicom_index_cache_dir_set(const char* dir_utf8);
WR_API int wr_dicom_index_cache_dir_get(char* dst, size_t capacity, size_t* out_len);
WR_API int wr_dicom_index_cache_default_dir(char* dst, size_t capacity, size_t* out_len);
WR_API int wr_dicom_index_cache_disk_set(int64_t bytes);
WR_API int wr_dicom_index_cache_disk_get(int64_t* out);

/* ---- slide metadata ---- */
WR_API int wr_slide_info_get(wr_slide s, wr_slide_info* out);
WR_API int wr_metadata_json(wr_slide s, char* dst, size_t capacity, size_t* out_len);
WR_API int wr_icc_profile(wr_slide s, uint8_t* dst, size_t capacity, size_t* out_len);
/* WR_OK when WR_DECODE_SRGB calls will succeed (a usable profile, or none);
 * otherwise the WR_ERR_UNSUPPORTED they would return. Fixed per slide. */
WR_API int wr_srgb_check(wr_slide s);

/* ---- navigation: pyramids, channels, focal planes, planes, levels ---- */
/* pyramid indexes 0 .. wr_slide_info.pyramid_count - 1. */
WR_API int wr_pyramid_info_get(wr_slide s, int32_t pyramid, wr_pyramid_info* out);
/* c indexes 0 .. wr_pyramid_info.channel_count - 1. */
WR_API int wr_channel_info_get(wr_slide s, int32_t pyramid, int32_t c, wr_channel_info* out);
/* z indexes 0 .. wr_pyramid_info.focal_plane_count - 1. */
WR_API int wr_focal_plane_info_get(wr_slide s, int32_t pyramid, int32_t z, wr_focal_plane_info* out);
/* r indexes 0 .. wr_pyramid_info.region_count - 1, in the file's order
 * (since API 2.7). */
WR_API int wr_region_info_get(wr_slide s, int32_t pyramid, int32_t r, wr_region_info* out);
/* The plane of channel c at focal plane z; WR_ERR_RANGE when the pyramid
 * stores no such plane. The brightfield plane is (c = 0, z =
 * nominal_focal_plane). */
WR_API int wr_plane_get(wr_slide s, int32_t pyramid, int32_t c, int32_t z, wr_plane* out);
/* The slide's default plane: pyramid 0, channel 0, the nominal focal plane;
 * for a brightfield slide, the plane of pyramid 0. Every open slide has
 * one. */
WR_API int wr_default_plane(wr_slide s, wr_plane* out);
WR_API int wr_plane_info_get(wr_plane p, wr_plane_info* out);
/* level indexes 0 .. wr_plane_info.level_count - 1 (0 = full resolution). */
WR_API int wr_level_get(wr_plane p, int32_t level, wr_level* out);
WR_API int wr_level_info_get(wr_level l, wr_level_info* out);
/* The level's tile_max_bytes, found even where wr_level_info_get reports 0
 * because finding it reads the file: a DICOM level whose instance has no
 * offset table is indexed (see wr_dicom_list_series). 0 = unknown.
 * Since API 2.9. */
WR_API int wr_level_tile_max_bytes(wr_level l, uint64_t* out);
/* Whether the level's tile positions are known, a WR_INDEX_* value, reading
 * nothing. A caller indexing slides ahead of time skips the levels that
 * aren't WR_INDEX_NEEDED, and indexes the others with
 * wr_level_tile_max_bytes; the states also show its progress. Since API
 * 2.11. */
WR_API int wr_level_index_state(wr_level l, int32_t* out);
/* Indexes the level if it needs it (WR_INDEX_NEEDED), as
 * wr_level_tile_max_bytes does; any other level returns WR_OK at once,
 * reading nothing, whatever *cancel. With cancel not NULL, the walk checks
 * *cancel as it reads (about every 2 ms): set it nonzero from another
 * thread to stop (an atomic store; a volatile one works on common targets),
 * for instance when the user starts viewing tiles, or before wr_close, which
 * waits for calls in flight. A stopped walk returns WR_ERR_CANCELLED and
 * leaves the level WR_INDEX_NEEDED: the next tile read or wr_level_index
 * starts over, except that the files of a concatenation already walked keep
 * their index. A flag already set returns WR_ERR_CANCELLED before any
 * reading. The library reads *cancel only until the call returns. Since API
 * 2.11. */
WR_API int wr_level_index(wr_level l, const volatile int32_t* cancel);
/* WR_ERR_UNSUPPORTED for non-TIFF formats. */
WR_API int wr_tiff_tags_json(wr_level l, char* dst, size_t capacity, size_t* out_len);

/* ---- tiles & regions ---- */
/* Stored (compressed) tile bytes. */
WR_API int wr_tile_raw(wr_level l, int32_t x, int32_t y,
                       uint8_t* dst, size_t capacity, size_t* out_len);
/* Where stored tile (x, y)'s bytes live, for serving it with one range
 * read. The bytes equal wr_tile_raw when the level has no shared JPEG
 * tables; otherwise the tables must be spliced in before the SOS marker
 * (wsireader's Level.TilePrefix / SpliceJPEGTile). Tiles wsireader builds
 * (crops, blank fills: every NDPI level) and bare DZI return
 * WR_ERR_NOT_STORED; empty cells WR_ERR_SPARSE. */
WR_API int wr_tile_location_get(wr_level l, int32_t x, int32_t y, wr_tile_location* out);
/* The level's shared JPEG tables prefix; *out_len = 0 when stored tiles
 * are self-contained. A tile is body[0:sos] + prefix + body[sos:], where
 * sos is the offset of the body's first FF DA. */
WR_API int wr_tile_prefix(wr_level l, uint8_t* dst, size_t capacity, size_t* out_len);
/* The files wr_tile_location.source indexes: the slide file, or the
 * data/instance files of MRXS and DICOM. Paths are UTF-8, relative to the
 * path given to wr_open (its folder, when that is a file), with forward
 * slashes. */
WR_API int wr_source_count(wr_slide s, int32_t* out_count);
WR_API int wr_source_path(wr_slide s, int32_t index, char* dst, size_t capacity, size_t* out_len);
/* Decoded stored tile at full tile size (edge tiles are not cropped). */
WR_API int wr_tile_decoded(wr_level l, int32_t x, int32_t y,
                           const wr_decode_opts* opts, wr_pixels* px);
/* Display tile (x, y) on the level's stitched grid; composites overlapping frames. */
WR_API int wr_tile_stitched(wr_level l, int32_t x, int32_t y,
                            const wr_decode_opts* opts, wr_pixels* px);
/* Region in the level's own pixel coordinates; out-of-bounds pixels are white
 * (0 on a single-sample plane: no signal), here and in wr_read_region_scaled.
 * opts->scale > 1 returns WR_ERR_UNSUPPORTED on every format, as with
 * wr_tile_stitched; use wr_read_region_scaled for scaled reads. */
WR_API int wr_read_region(wr_level l, int64_t x, int64_t y, int32_t w, int32_t h,
                          const wr_decode_opts* opts, wr_pixels* px);
/* Region of the plane in level-0 coordinates, resampled to out_w x out_h from
 * the best level. opts->scale is ignored: the output size is fixed and the
 * codec scale is chosen automatically. An output more than 64 times the
 * region on an axis (64 output pixels per level-0 pixel) -> WR_ERR_UNSUPPORTED. */
WR_API int wr_read_region_scaled(wr_plane p, int64_t x, int64_t y, int64_t w, int64_t h,
                                 int32_t out_w, int32_t out_h,
                                 const wr_decode_opts* opts, wr_pixels* px);

/* ---- channels: display settings and composites (since API 2.1) ---- */
/* Default display settings for focal plane z of a pyramid of fluorescence
 * channels: one per channel, in channel order (out[i].channel = i). color_rgb
 * is the channel's color from the file, else a fixed palette by channel index
 * (blue, green, red, cyan, magenta, yellow, white, cycling); start and end are
 * the 0.1st and 99.9th percentiles of the channel's coarsest level (end =
 * start + 1 for a constant channel); min, max = 0, 255 for an 8-bit channel,
 * and that level's actual minimum and maximum for a 16-bit one; visible = 1.
 * A constant channel's end (start + 1) can sit one above max (an 8-bit
 * channel constant at 255 gets end 256): rendering is unaffected, but a
 * slider over [min, max] should allow for it. Computed once per pyramid and
 * z.
 * *count = the number of channels (wr_pyramid_info.channel_count). out ==
 * NULL is a size query; cap < *count returns WR_ERR_BUFFER with *count set.
 * Set struct_size in each of the first *count elements of out.
 * WR_ERR_RANGE: pyramid or z out of range. WR_ERR_UNSUPPORTED: a channel that
 * isn't gray (1 x 8 or 1 x 16), such as brightfield RGB, which has no display
 * window. */
WR_API int wr_display_defaults(wr_slide s, int32_t pyramid, int32_t z,
                               wr_channel_display* out, int32_t cap, int32_t* count);
/* The composite of focal plane z's channels, RGB (3 x 8): the level-0 region
 * (x, y, w, h) resampled to out_w x out_h. Each visible entry of d[0 .. n-1]
 * reads its channel's plane as wr_read_region_scaled does (Lanczos; 0
 * outside the image), then per pixel and component k, in d's order, in
 * double precision:
 *   acc[k] = 0
 *   for each visible entry e:  c = v(x) * e.color_rgb[k]   (v: see wr_channel_display)
 *       WR_COMBINE_ADD: acc[k] += c;  WR_COMBINE_MAX: acc[k] = max(acc[k], c)
 *   out[k] = min(255, floor(acc[k] + 0.5))
 * No visible entry (or n = 0) renders black. An entry may repeat a channel.
 * The slide's ICC profile doesn't apply (color_managed = 0). Size query and
 * capacity as for wr_read_region_scaled (px->data == NULL: no render).
 * WR_ERR_ARG: non-positive sizes, n < 0, d NULL with n > 0, an unknown mode,
 * a bad struct_size, or a visible entry whose start or end isn't finite.
 * WR_ERR_RANGE: pyramid or z out of range, or an entry's channel (visible or
 * not) out of range. WR_ERR_UNSUPPORTED: a visible channel that isn't gray
 * (1 x 8 or 1 x 16; a 16-bit channel's window is in its stored 16-bit
 * units), or an output more than 64 times the region on an axis. */
WR_API int wr_render_composite(wr_slide s, int32_t pyramid, int32_t z,
                               int64_t x, int64_t y, int64_t w, int64_t h,
                               int32_t out_w, int32_t out_h,
                               const wr_channel_display* d, int32_t n, int32_t mode,
                               wr_pixels* px);

/* ---- rendered & associated images ---- */
/* Thumbnail / macro fitted into max_w x max_h, keeping the aspect ratio.
 * 0 leaves that axis unconstrained; at least one must be positive. A size
 * query (px->data == NULL) does not render. opts->scale is ignored, as for
 * wr_read_region_scaled. The thumbnail is of the default plane on a
 * brightfield slide; on a fluorescence slide it is the composite of pyramid
 * 0's channels (wr_render_composite of the whole slide at the nominal focal
 * plane with wr_display_defaults, WR_COMBINE_ADD for up to 7 channels and
 * WR_COMBINE_MAX for more), RGB, also readable as RGBA. */
WR_API int wr_thumbnail(wr_slide s, int32_t max_w, int32_t max_h,
                        const wr_decode_opts* opts, wr_pixels* px);
WR_API int wr_macro(wr_slide s, int32_t max_w, int32_t max_h,
                    const wr_decode_opts* opts, wr_pixels* px);
WR_API int wr_associated_info_get(wr_slide s, int32_t index, wr_associated_info* out);
/* WR_DECODE_SRGB converts only an image a profile describes; see
 * WR_DECODE_SRGB. */
WR_API int wr_associated_decode(wr_slide s, int32_t index,
                                const wr_decode_opts* opts, wr_pixels* px);
WR_API int wr_associated_raw(wr_slide s, int32_t index,
                             uint8_t* dst, size_t capacity, size_t* out_len);
WR_API int wr_associated_tiff_tags_json(wr_slide s, int32_t index,
                                        char* dst, size_t capacity, size_t* out_len);
/* The ICC profile that describes the associated image (its color_source):
 * its own, or the slide's for WR_COLOR_SOURCE_SLIDE; *out_len = 0 when none
 * does. */
WR_API int wr_associated_icc_profile(wr_slide s, int32_t index,
                                     uint8_t* dst, size_t capacity, size_t* out_len);
/* WR_OK when wr_associated_decode with WR_DECODE_SRGB will succeed for this
 * image (no profile describes it, or the one that does is usable); otherwise the
 * WR_ERR_UNSUPPORTED that call would return. */
WR_API int wr_associated_srgb_check(wr_slide s, int32_t index);

/* ---- JPEG tiles and JPEG XL reconstruction (since API 2.8) ---- */
/* Byte operations for reversible JPEG XL archives, which take no handle:
 * splice a stored tile with the tables it uses, recompress it as JPEG XL
 * with JPEG reconstruction data, and later rebuild the JPEG and take the
 * tables back out, byte for byte. A NULL input with a nonzero length is
 * WR_ERR_ARG; input that isn't a JPEG of the expected layout is
 * WR_ERR_CORRUPT. */

/* body (a stored tile without its level's prefix: wr_tile_location's bytes)
 * with prefix spliced in before its first FF DA, as wr_tile_prefix
 * describes. A prefix_len of 0 copies body. */
WR_API int wr_jpeg_splice(const uint8_t* prefix, size_t prefix_len,
                          const uint8_t* body, size_t body_len,
                          uint8_t* dst, size_t capacity, size_t* out_len);
/* Undoes wr_jpeg_splice: jpeg without prefix, byte for byte. WR_ERR_CORRUPT
 * unless prefix sits right before jpeg's first SOS marker, and when two
 * bodies splice to jpeg (a prefix starting with DA can do that; a prefix of
 * marker segments can't). */
WR_API int wr_jpeg_unsplice(const uint8_t* prefix, size_t prefix_len,
                            const uint8_t* jpeg, size_t jpeg_len,
                            uint8_t* dst, size_t capacity, size_t* out_len);
/* prefix (a level's wr_tile_prefix) with only the DQT and DHT tables the
 * tile's frame and scans use and the tile doesn't define before its frame
 * header; other segments (an Adobe APP14) stay. tile is a stored tile or
 * the JPEG spliced from it: both give the same result. Splice this, not
 * the whole prefix, before recompressing a tile with JPEG reconstruction
 * data: libjxl can't keep it for a JPEG defining an unused quantization
 * table that differs from the used one, as Philips and ImageScope tables
 * do. To restore, compute it again from the reconstructed JPEG and
 * wr_jpeg_unsplice it. */
WR_API int wr_jpeg_referenced_tables(const uint8_t* prefix, size_t prefix_len,
                                     const uint8_t* tile, size_t tile_len,
                                     uint8_t* dst, size_t capacity, size_t* out_len);
/* The JPEG a JPEG XL codestream was recompressed from, from its JPEG
 * reconstruction data (a jbrd box; DICOM's JPEG XL JPEG Recompression frames
 * carry it). width x height is the JPEG's expected size, known apart from
 * src: the stored tile's or frame's (DZI and SZI edge tiles are smaller
 * than the level's tile size), or one recorded when archiving; taking it
 * from src's own header defeats the bound. A codestream declaring another
 * size, or reconstruction data declaring more marker bytes than the JPEG
 * may hold, is refused before libjxl runs.
 *   - WR_ERR_ARG: width or height not 1 to 65535.
 *   - WR_ERR_UNSUPPORTED: no reconstruction data (it never decodes and
 *     re-encodes instead; wr_jpegxl_has_reconstruction tells first), or the
 *     JPEG would be larger than allowed (16 bytes per pixel, 16 per input
 *     byte, 1 MiB).
 *   - WR_ERR_CORRUPT: a damaged codestream, another size than expected, or
 *     a JPEG other than the one the container's digest names.
 *   - WR_ERR_CODEC: a build without JPEG XL, or with a libjxl older than
 *     0.13, which rebuilds some JPEGs wrongly with no error (the release
 *     libraries link 0.13).
 * A container with a JPEG digest (wr_jpegxl_add_digest) is checked against
 * it. The digest guards against accidental damage, not tampering: it
 * isn't keyed. Each size
 * query reconstructs: pass a buffer of a few times src_len first (on the
 * local samples a JPEG was typically 1.2 to 2 times its JPEG XL, and up to
 * 35 times for a near-blank tile). */
WR_API int wr_jpegxl_reconstruct(const uint8_t* src, size_t src_len,
                                 int32_t width, int32_t height,
                                 uint8_t* dst, size_t capacity, size_t* out_len);
/* jxl, a container with JPEG reconstruction data, with a box recording the
 * length and SHA-256 of jpeg, the JPEG it was recompressed from, which
 * wr_jpegxl_reconstruct then checks. The output is jxl_len + 65 bytes: a
 * uuid box (JPEG XL readers skip it) before the codestream:
 *   size 65 (4 bytes, big-endian), "uuid",
 *   b22143d6-8b31-4365-b84e-72841a5354c0 (16 bytes), version 1 (1 byte),
 *   the JPEG's length (8 bytes, big-endian), its SHA-256 (32 bytes).
 * A container with a digest of jpeg already comes back unchanged; one with
 * a digest of another JPEG is WR_ERR_CORRUPT, and one without
 * reconstruction data WR_ERR_UNSUPPORTED. Needs no codec. */
WR_API int wr_jpegxl_add_digest(const uint8_t* jxl, size_t jxl_len,
                                const uint8_t* jpeg, size_t jpeg_len,
                                uint8_t* dst, size_t capacity, size_t* out_len);
/* *out = 1 when src carries JPEG reconstruction data libjxl would look for
 * (one jbrd box before the codestream ends, with an ftyp box second), else
 * 0. Reads only the container's boxes, without libjxl. A jbrd box placed
 * inside the codestream's first frame also gives 1, though libjxl doesn't
 * use it; libjxl's encoder puts it before the frame. */
WR_API int wr_jpegxl_has_reconstruction(const uint8_t* src, size_t src_len, int32_t* out);

#endif /* WR_NO_PROTOTYPES */

#ifdef __cplusplus
}
#endif

#endif /* WSIREADER_H */
