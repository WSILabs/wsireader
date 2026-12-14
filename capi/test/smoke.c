/* C smoke test for libwsireader: exercises every entry point against one
 * slide. Usage: smoke <slide-path> [dicom-folder]. Exit 0 on success.
 * With a DICOM folder, also lists its series and opens each one by UID.
 * Builds as C99 with gcc/clang/MSVC; links against libwsireader. */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "wsireader.h"

static int failures = 0;

#define CHECK(cond, ...) do { if (!(cond)) { \
    fprintf(stderr, "FAIL %s:%d: ", __FILE__, __LINE__); \
    fprintf(stderr, __VA_ARGS__); fprintf(stderr, "\n"); failures++; } } while (0)

static void print_error(const char* what, int rc) {
    char msg[1024];
    size_t n;
    wr_last_error(msg, sizeof msg, &n);
    fprintf(stderr, "  %s -> %d (code %d): %s\n", what, rc, wr_last_error_code(), msg);
}

#define OK(call) do { int rc_ = (call); if (rc_ != WR_OK) { print_error(#call, rc_); failures++; } } while (0)

static size_t image_bytes(const wr_image* m) {
    return (size_t)m->stride * (m->height - 1) + (size_t)m->width * (m->pixel_format == WR_PIXEL_RGBA8 ? 4 : 3);
}

/* Decode with a size query first, then into a right-sized buffer. Any error
 * counts as a failure; *out always ends up with data NULL or malloc'd. */
static int decode_two_step(const char* what, int (*fn)(wr_image*, void*), void* ctx, wr_image* out) {
    wr_image q = {sizeof q};
    out->data = NULL;
    int rc = fn(&q, ctx);
    if (rc != WR_OK) { print_error(what, rc); failures++; return rc; }
    size_t need = image_bytes(&q);
    wr_image img = {sizeof img};
    img.data = malloc(need);
    img.capacity = need;
    rc = fn(&img, ctx);
    if (rc != WR_OK) { print_error(what, rc); failures++; }
    else {
        printf("  %-22s %dx%d stride %d fmt %d cm %d\n", what, img.width, img.height, img.stride, img.pixel_format, img.color_managed);
        /* The size query must describe exactly the image the decode returns. */
        CHECK(img.width == q.width && img.height == q.height && img.stride == q.stride &&
              img.pixel_format == q.pixel_format,
              "%s: size query %dx%d stride %d fmt %d != decode %dx%d stride %d fmt %d", what,
              q.width, q.height, q.stride, q.pixel_format, img.width, img.height, img.stride, img.pixel_format);
    }
    *out = img;
    return rc;
}

/* wr_dicom_list_series into a malloc'd string (size query first), or NULL. */
static char* list_series(const char* path, int* rc_out) {
    size_t n = 0;
    int rc = wr_dicom_list_series(path, NULL, 0, &n);
    *rc_out = rc;
    if (rc != WR_OK) return NULL;
    char* json = malloc(n + 1);
    rc = wr_dicom_list_series(path, json, n + 1, &n);
    *rc_out = rc;
    if (rc != WR_OK) { free(json); return NULL; }
    return json;
}

/* List a DICOM folder, then open every series by UID and check that the
 * slide's metadata names that series. */
static void dicom_folder(const char* dir) {
    int rc;
    char* json = list_series(dir, &rc);
    if (!json) { print_error("wr_dicom_list_series(folder)", rc); failures++; return; }
    printf("dicom series json %zu bytes: %s\n", strlen(json), json);
    CHECK(strncmp(json, "{\"api_version\":[1,2],\"series\":[", 31) == 0, "series json prefix");
    int found = 0;
    const char* key = "\"series_uid\":\"";
    for (const char* p = strstr(json, key); p; p = strstr(p, key)) {
        p += strlen(key);
        const char* end = strchr(p, '"');
        if (!end) break;
        char uid[128];
        size_t len = (size_t)(end - p);
        if (len >= sizeof uid) { CHECK(0, "series uid too long"); break; }
        memcpy(uid, p, len);
        uid[len] = 0;
        found++;

        wr_open_opts oo = {sizeof oo};
        oo.dicom_series_uid = uid;
        wr_slide s = 0;
        OK(wr_open(dir, &oo, &s));
        if (!s) continue;
        size_t mlen;
        OK(wr_metadata_json(s, NULL, 0, &mlen));
        char* md = malloc(mlen + 1);
        OK(wr_metadata_json(s, md, mlen + 1, &mlen));
        CHECK(strstr(md, uid) != NULL, "series %s: metadata does not name it", uid);
        CHECK(strstr(md, "\"dicom.series_count\"") != NULL, "no dicom.series_count property");
        printf("  opened series %s\n", uid);
        free(md);
        OK(wr_close(s));
    }
    CHECK(found > 0, "no series listed in %s", dir);

    wr_open_opts bad = {sizeof bad};
    bad.dicom_series_uid = "1.2.3.4.5.6.7.8.9";
    wr_slide s = 0;
    rc = wr_open(dir, &bad, &s);
    CHECK(rc == WR_ERR_RANGE, "open unknown series uid: rc %d", rc);
    free(json);
}

typedef struct { wr_slide s; int32_t level; wr_decode_opts* o; } ctx_t;

static int do_tile(wr_image* img, void* c) { ctx_t* x = c; return wr_tile_decoded(x->s, 0, x->level, 0, 0, x->o, img); }
static int do_stitched(wr_image* img, void* c) { ctx_t* x = c; return wr_tile_stitched(x->s, 0, x->level, 0, 0, x->o, img); }
static int do_region(wr_image* img, void* c) { ctx_t* x = c; return wr_read_region(x->s, 0, x->level, 100, 100, 300, 200, x->o, img); }
static int do_scaled(wr_image* img, void* c) { ctx_t* x = c; return wr_read_region_scaled(x->s, 0, 0, 0, 4000, 4000, 250, 250, x->o, img); }
static int do_thumb(wr_image* img, void* c) { ctx_t* x = c; return wr_thumbnail(x->s, 256, 256, x->o, img); }
static int do_macro(wr_image* img, void* c) { ctx_t* x = c; return wr_macro(x->s, 400, 0, x->o, img); }

int main(int argc, char** argv) {
    if (argc < 2) { fprintf(stderr, "usage: smoke <slide>\n"); return 2; }

    int32_t maj, min;
    OK(wr_api_version(&maj, &min));
    CHECK(maj == WR_API_VERSION_MAJOR && min == WR_API_VERSION_MINOR, "api version %d.%d", maj, min);
    char ver[64]; size_t vlen;
    OK(wr_library_version(ver, sizeof ver, &vlen));
    int32_t jpeg, cm;
    OK(wr_codec_available(WR_COMPRESSION_JPEG, &jpeg));
    OK(wr_color_management_available(&cm));
    printf("libwsireader api %d.%d, wsireader %s, jpeg=%d lcms2=%d\n", maj, min, ver, jpeg, cm);

    /* A release build decodes everything but Iris; Unknown is never available. */
    for (int32_t c = WR_COMPRESSION_UNKNOWN; c <= WR_COMPRESSION_BMP; c++) {
        int32_t avail = -1;
        OK(wr_codec_available(c, &avail));
        int want = c != WR_COMPRESSION_UNKNOWN && c != WR_COMPRESSION_IRIS;
        CHECK(avail == want, "wr_codec_available(%d) = %d, want %d", c, avail, want);
    }
    int32_t avail_bad;
    CHECK(wr_codec_available(WR_COMPRESSION_BMP + 1, &avail_bad) == WR_ERR_ARG, "unknown compression code accepted");

    /* errors */
    wr_slide bad = 0;
    int rc = wr_open("does-not-exist.svs", NULL, &bad);
    CHECK(rc == WR_ERR_IO && wr_last_error_code() == WR_ERR_IO, "open missing file: rc %d", rc);
    size_t elen;
    OK(wr_last_error(NULL, 0, &elen));
    CHECK(elen > 0, "empty error message");
    CHECK(wr_close(12345) == WR_ERR_HANDLE, "close of bogus handle");
    wr_slide_info tiny = {4};
    CHECK(wr_slide_info_get(1, &tiny) == WR_ERR_ARG, "short struct_size accepted");

    /* open */
    wr_slide s = 0;
    wr_open_opts oo = {sizeof oo};
    OK(wr_open(argv[1], &oo, &s));
    if (!s) return 1;

    wr_slide_info si = {sizeof si};
    OK(wr_slide_info_get(s, &si));
    printf("format %d, %d pyramid(s), %d associated, mag %.1f, mpp %.4f/%.4f, icc %llu bytes\n",
           si.format, si.pyramid_count, si.associated_count, si.magnification, si.mpp_x, si.mpp_y,
           (unsigned long long)si.icc_size);
    CHECK(si.format != WR_FORMAT_UNKNOWN, "unknown format");

    /* A caller newer than the library has larger structs. Output: the
     * library fills what it knows, zeroes the rest and keeps struct_size.
     * Input: the extra tail is ignored, garbage or not. The older-caller
     * direction is checked with wr_associated_info (grown in 1.2) and the
     * API 1.0 wr_open_opts check below. */
    {
        struct { wr_slide_info si; unsigned char extra[24]; } big;
        memset(&big, 0xAB, sizeof big);
        big.si.struct_size = sizeof big;
        OK(wr_slide_info_get(s, &big.si));
        CHECK(big.si.struct_size == sizeof big, "struct_size not kept");
        CHECK(big.si.format == si.format && big.si.pyramid_count == si.pyramid_count &&
              big.si.icc_size == si.icc_size, "larger wr_slide_info: fields differ");
        int zero = 1;
        for (size_t i = 0; i < sizeof big.extra; i++) zero &= big.extra[i] == 0;
        CHECK(zero, "larger wr_slide_info: tail not zeroed");

        struct { wr_open_opts oo; unsigned char extra[24]; } bigoo;
        memset(&bigoo, 0, sizeof bigoo);
        memset(bigoo.extra, 0xAB, sizeof bigoo.extra);
        bigoo.oo.struct_size = sizeof bigoo;
        wr_slide s2 = 0;
        OK(wr_open(argv[1], &bigoo.oo, &s2));
        if (s2) OK(wr_close(s2));

        wr_open_opts short_oo = {8}; /* below any version's size */
        wr_slide s3 = 0;
        CHECK(wr_open(argv[1], &short_oo, &s3) == WR_ERR_ARG, "wr_open_opts below its 1.0 size accepted");

        /* An API 1.0 caller: its struct ends where dicom_series_uid (API
         * 1.2) begins. The library must not read past its struct_size, so
         * the bogus UID set here is ignored and the open succeeds. */
        CHECK(sizeof(void*) != 8 || offsetof(wr_open_opts, dicom_series_uid) == 40,
              "dicom_series_uid at offset %d, want 40 (the API 1.0 size)",
              (int)offsetof(wr_open_opts, dicom_series_uid));
        wr_open_opts old_oo;
        memset(&old_oo, 0, sizeof old_oo);
        old_oo.struct_size = (uint32_t)offsetof(wr_open_opts, dicom_series_uid);
        old_oo.dicom_series_uid = "9.9.9.9";
        wr_slide s4 = 0;
        OK(wr_open(argv[1], &old_oo, &s4));
        if (s4) OK(wr_close(s4));
    }

    /* DICOM series (API 1.2). */
    {
        size_t n;
        CHECK(wr_dicom_list_series(NULL, NULL, 0, &n) == WR_ERR_ARG, "list series: NULL path accepted");
        CHECK(wr_dicom_list_series(argv[1], NULL, 0, NULL) == WR_ERR_ARG, "list series: NULL out_len accepted");
        rc = wr_dicom_list_series("does-not-exist.dcm", NULL, 0, &n);
        CHECK(rc == WR_ERR_IO, "list series of a missing path: rc %d", rc);
        int lrc;
        char* json = list_series(argv[1], &lrc);
        if (si.format == WR_FORMAT_DICOM) {
            CHECK(json != NULL, "list series of a DICOM slide: rc %d", lrc);
            if (json) printf("dicom series json: %s\n", json);
        } else {
            CHECK(lrc == WR_ERR_FORMAT, "list series of a non-DICOM slide: rc %d", lrc);
            wr_open_opts uo = {sizeof uo};
            uo.dicom_series_uid = "1.2";
            wr_slide su = 0;
            rc = wr_open(argv[1], &uo, &su);
            CHECK(rc == WR_ERR_FORMAT, "open a non-DICOM slide with a series uid: rc %d", rc);
            uo.dicom_series_uid = ""; /* "" = default */
            OK(wr_open(argv[1], &uo, &su));
            if (su) OK(wr_close(su));
        }
        free(json);
        if (argc > 2) dicom_folder(argv[2]);
    }

    wr_pyramid_info pi = {sizeof pi};
    OK(wr_pyramid_info_get(s, 0, &pi));
    CHECK(wr_pyramid_info_get(s, si.pyramid_count, &pi) == WR_ERR_RANGE, "pyramid OOR");
    int32_t stitched_level = -1;
    for (int32_t l = 0; l < pi.level_count; l++) {
        wr_level_info li = {sizeof li};
        OK(wr_level_info_get(s, 0, l, &li));
        printf("  L%d %dx%d tile %dx%d grid %dx%d sgrid %dx%d overlap %d comp %d ds %.2f max %llu\n", l,
               li.width, li.height, li.tile_w, li.tile_h, li.grid_w, li.grid_h,
               li.stitched_grid_w, li.stitched_grid_h, li.overlap_mode, li.compression, li.downsample,
               (unsigned long long)li.tile_max_bytes);
        if (li.overlap_mode != WR_OVERLAP_NONE && stitched_level < 0) stitched_level = l;
    }
    wr_level_info oor = {sizeof oor};
    CHECK(wr_level_info_get(s, 0, pi.level_count, &oor) == WR_ERR_RANGE, "level OOR");

    /* JSON + ICC */
    size_t jlen;
    OK(wr_metadata_json(s, NULL, 0, &jlen));
    char small[8];
    CHECK(wr_metadata_json(s, small, sizeof small, &jlen) == WR_ERR_BUFFER, "small json buffer");
    char* json = malloc(jlen + 1);
    OK(wr_metadata_json(s, json, jlen + 1, &jlen));
    CHECK(strlen(json) == jlen && json[0] == '{', "json not NUL-terminated object");
    printf("metadata json %zu bytes: %.120s...\n", jlen, json);
    free(json);
    size_t ilen;
    OK(wr_icc_profile(s, NULL, 0, &ilen));
    CHECK(ilen == si.icc_size, "icc size mismatch");
    rc = wr_tiff_tags_json(s, 0, 0, NULL, 0, &jlen);
    CHECK(rc == WR_OK || rc == WR_ERR_UNSUPPORTED, "tiff tags rc %d", rc);
    if (rc == WR_OK) printf("tiff tags json %zu bytes\n", jlen);

    /* raw tile */
    wr_level_info l0 = {sizeof l0};
    OK(wr_level_info_get(s, 0, 0, &l0));
    size_t rlen;
    OK(wr_tile_raw(s, 0, 0, 0, 0, NULL, 0, &rlen));
    uint8_t* raw = malloc(rlen);
    OK(wr_tile_raw(s, 0, 0, 0, 0, raw, rlen, &rlen));
    printf("raw tile (0,0) %zu bytes, first %02x %02x\n", rlen, raw[0], raw[1]);
    CHECK(l0.tile_max_bytes == 0 || rlen <= l0.tile_max_bytes, "raw tile exceeds tile_max_bytes");
    free(raw);
    CHECK(wr_tile_raw(s, 0, 0, l0.grid_w, 0, NULL, 0, &rlen) == WR_ERR_RANGE, "tile OOR");

    /* tile location (API 1.4): the stored bytes, spliced with the prefix,
     * are the raw tile. */
    {
        wr_tile_location loc = {sizeof loc};
        int lrc = wr_tile_location_get(s, 0, 0, 0, 0, &loc);
        CHECK(lrc == WR_OK || lrc == WR_ERR_NOT_STORED || lrc == WR_ERR_SPARSE, "tile location rc %d", lrc);
        CHECK(wr_tile_location_get(s, 0, 0, l0.grid_w, 0, &loc) == WR_ERR_RANGE, "tile location OOR");
        int32_t nsrc = 0;
        OK(wr_source_count(s, &nsrc));
        CHECK(nsrc >= 1, "no sources");
        CHECK(wr_source_path(s, nsrc, NULL, 0, &rlen) == WR_ERR_RANGE, "source OOR");
        lrc = wr_tile_location_get(s, 0, 0, 0, 0, &loc);
        if (lrc == WR_OK) {
            CHECK(loc.source >= 0 && loc.source < nsrc, "source %d of %d", loc.source, nsrc);
            size_t plen, slen;
            OK(wr_tile_prefix(s, 0, 0, NULL, 0, &plen));
            OK(wr_source_path(s, loc.source, NULL, 0, &slen));
            char* rel = malloc(slen + 1);
            OK(wr_source_path(s, loc.source, rel, slen + 1, &slen));
            /* Sources are relative to the opened path: its folder for a
             * file, the path itself for a folder (DICOM). */
            size_t plen0 = strlen(argv[1]);
            char* full = malloc(plen0 + slen + 2);
            snprintf(full, plen0 + slen + 2, "%s/%s", argv[1], rel);
            FILE* f = fopen(full, "rb");
            if (!f) {
                const char* cut = strrchr(argv[1], '/');
                const char* cut2 = strrchr(argv[1], '\\');
                if (cut2 > cut) cut = cut2;
                size_t dirlen = cut ? (size_t)(cut - argv[1] + 1) : 0;
                memcpy(full, argv[1], dirlen);
                memcpy(full + dirlen, rel, slen + 1);
                f = fopen(full, "rb");
            }
            CHECK(f != NULL, "open source %s", full);
            uint8_t* body = malloc((size_t)loc.length);
#ifdef _WIN32
            int seek_rc = _fseeki64(f, loc.offset, SEEK_SET);
#else
            int seek_rc = fseeko(f, (off_t)loc.offset, SEEK_SET);
#endif
            CHECK(seek_rc == 0 && fread(body, 1, (size_t)loc.length, f) == (size_t)loc.length, "read source");
            fclose(f);
            OK(wr_tile_raw(s, 0, 0, 0, 0, NULL, 0, &rlen));
            uint8_t* want = malloc(rlen);
            OK(wr_tile_raw(s, 0, 0, 0, 0, want, rlen, &rlen));
            CHECK((size_t)loc.length + plen == rlen, "located %lld + prefix %zu != raw %zu", (long long)loc.length, plen, rlen);
            if (plen == 0) CHECK(memcmp(body, want, rlen) == 0, "located bytes differ from raw tile");
            printf("tile location: %s @ %lld, %lld bytes, prefix %zu\n", rel, (long long)loc.offset, (long long)loc.length, plen);
            free(want); free(body); free(full); free(rel);
        } else {
            printf("tile location rc %d\n", lrc);
        }
    }

    /* sRGB: no profile passes through; a profile needs lcms2 and must be
     * one lcms2 can use (the Iris cervix sample's can't be linked). */
    int srgb_rc = wr_srgb_check(s);
    CHECK(srgb_rc == WR_OK || srgb_rc == WR_ERR_UNSUPPORTED, "srgb check rc %d", srgb_rc);
    if (si.icc_size == 0) CHECK(srgb_rc == WR_OK, "no profile must pass wr_srgb_check");
    if (si.icc_size != 0 && !cm) CHECK(srgb_rc == WR_ERR_UNSUPPORTED, "profile without lcms2 must fail");
    printf("srgb check %d\n", srgb_rc);
    if (srgb_rc != WR_OK) {
        wr_decode_opts bad = {sizeof bad, WR_PIXEL_RGBA8, WR_DECODE_SRGB};
        wr_image q = {sizeof q};
        CHECK(wr_tile_decoded(s, 0, 0, 0, 0, &bad, &q) == WR_ERR_UNSUPPORTED, "srgb decode must fail like wr_srgb_check");
    }

    /* pixels */
    wr_decode_opts rgba = {sizeof rgba, WR_PIXEL_RGBA8, srgb_rc == WR_OK ? WR_DECODE_SRGB : 0};
    wr_decode_opts rgb = {sizeof rgb, WR_PIXEL_RGB8, 0};
    wr_image img;
    ctx_t c = {s, 0, &rgba};
    if (decode_two_step("tile rgba+srgb", do_tile, &c, &img) == WR_OK) {
        CHECK(img.width == l0.tile_w && img.height == l0.tile_h, "tile size");
        CHECK(img.data[3] == 0xFF, "alpha not opaque");
        CHECK(img.color_managed == (srgb_rc == WR_OK && si.icc_size != 0), "color_managed %d", img.color_managed);
    }
    free(img.data);

    /* caller stride + exact-capacity BUFFER check */
    {
        wr_image p = {sizeof p};
        p.stride = 300 * 3 + 16;
        size_t need = (size_t)p.stride * 199 + 300 * 3;
        p.data = malloc(need);
        p.capacity = need - 1;
        CHECK(wr_read_region(s, 0, 0, 100, 100, 300, 200, &rgb, &p) == WR_ERR_BUFFER, "short capacity");
        p.capacity = need;
        OK(wr_read_region(s, 0, 0, 100, 100, 300, 200, &rgb, &p));
        CHECK(p.stride == 300 * 3 + 16 && p.width == 300 && p.height == 200, "strided region");
        free(p.data);
    }
    c.o = &rgb;
    decode_two_step("region rgb", do_region, &c, &img); free(img.data);
    decode_two_step("region scaled", do_scaled, &c, &img); free(img.data);
    if (decode_two_step("thumbnail", do_thumb, &c, &img) == WR_OK) {
        /* opts->scale is ignored by wr_thumbnail: same pixels at scale 2. */
        wr_decode_opts rgb2 = rgb;
        wr_image img2;
        rgb2.scale = 2;
        c.o = &rgb2;
        if (decode_two_step("thumbnail scale 2", do_thumb, &c, &img2) == WR_OK) {
            CHECK(img2.width == img.width && img2.height == img.height &&
                  memcmp(img2.data, img.data, image_bytes(&img)) == 0,
                  "thumbnail differs with opts->scale 2");
        }
        free(img2.data);
        c.o = &rgb;
    }
    free(img.data);
    if (si.mpp_x > 0 || si.mpp_y > 0 || si.magnification > 0) {
        decode_two_step("macro", do_macro, &c, &img); free(img.data);
        if (si.icc_size > 0 && wr_srgb_check(s) == WR_OK) {
            /* sRGB macro: the tissue converts, the white background stays 255.
             * (Profiles that map white to white can't tell this apart from
             * converting the whole canvas; the Go stub-profile test can.) */
            wr_decode_opts srgb = rgb;
            srgb.flags |= WR_DECODE_SRGB;
            c.o = &srgb;
            if (decode_two_step("macro srgb", do_macro, &c, &img) == WR_OK) {
                CHECK(img.color_managed == 1, "macro srgb: color_managed = %d", img.color_managed);
                CHECK(img.data[0] == 255 && img.data[1] == 255 && img.data[2] == 255,
                      "macro srgb: background corner %d,%d,%d, want 255", img.data[0], img.data[1], img.data[2]);
            }
            free(img.data);
            c.o = &rgb;
        }
    } else {
        /* No physical scale: the size query must fail like the render. */
        wr_image q = {sizeof q};
        CHECK(wr_macro(s, 400, 0, &rgb, &q) != WR_OK, "macro size query without MPP succeeded");
    }
    if (stitched_level >= 0) {
        c.level = stitched_level;
        decode_two_step("stitched tile", do_stitched, &c, &img); free(img.data);
    }

    /* associated */
    for (int32_t i = 0; i < si.associated_count; i++) {
        wr_associated_info ai = {sizeof ai};
        OK(wr_associated_info_get(s, i, &ai));
        wr_image q = {sizeof q};
        OK(wr_associated_decode(s, i, &rgb, &q));
        size_t need = (size_t)q.stride * (q.height - 1) + (size_t)q.width * 3;
        wr_image a = {sizeof a};
        a.data = malloc(need); a.capacity = need;
        rc = wr_associated_decode(s, i, &rgb, &a);
        if (rc != WR_OK) print_error("wr_associated_decode", rc);
        printf("  associated[%d] %-10s %dx%d comp %d -> %dx%d, color_source %d icc %llu\n", i, ai.type, ai.width,
               ai.height, ai.compression, a.width, a.height, ai.color_source, (unsigned long long)ai.icc_size);
        free(a.data);

        /* API 1.2 color: an image's own profile, or the slide's for an image
         * built from the pyramid (WR_COLOR_SOURCE_SLIDE, e.g. an Aperio SVS
         * thumbnail), whose icc_size is the slide's. */
        CHECK(ai.color_source == WR_COLOR_SOURCE_NONE || ai.color_source == WR_COLOR_SOURCE_OWN ||
                  ai.color_source == WR_COLOR_SOURCE_SLIDE,
              "associated[%d] color_source %d", i, ai.color_source);
        CHECK(ai.color_source == WR_COLOR_SOURCE_NONE   ? ai.icc_size == 0
              : ai.color_source == WR_COLOR_SOURCE_OWN ? ai.icc_size != 0
                                                       : ai.icc_size == ilen,
              "associated[%d] icc_size %llu vs color_source %d (slide icc %zu)", i, (unsigned long long)ai.icc_size,
              ai.color_source, ilen);
        size_t icc_n = 12345;
        OK(wr_associated_icc_profile(s, i, NULL, 0, &icc_n));
        CHECK(icc_n == ai.icc_size, "wr_associated_icc_profile size %zu != icc_size %llu", icc_n, (unsigned long long)ai.icc_size);
        if (icc_n > 0) {
            unsigned char* icc = malloc(icc_n);
            CHECK(wr_associated_icc_profile(s, i, icc, icc_n - 1, &icc_n) == WR_ERR_BUFFER, "short icc buffer");
            OK(wr_associated_icc_profile(s, i, icc, icc_n, &icc_n));
            free(icc);
        }
        int arc = wr_associated_srgb_check(s, i);
        if (ai.icc_size == 0) CHECK(arc == WR_OK, "unprofiled associated[%d] must pass its srgb check (%d)", i, arc);
        else CHECK(arc == (cm ? WR_OK : WR_ERR_UNSUPPORTED), "associated[%d] srgb check %d with lcms2=%d", i, arc, cm);
        wr_decode_opts srgb = {sizeof srgb, WR_PIXEL_RGB8, WR_DECODE_SRGB};
        wr_image sq = {sizeof sq};
        rc = wr_associated_decode(s, i, &srgb, &sq);
        CHECK(rc == arc, "associated[%d] srgb size query %d, srgb check %d", i, rc, arc);
        if (arc == WR_OK) {
            wr_image sa = {sizeof sa};
            need = (size_t)sq.stride * (sq.height - 1) + (size_t)sq.width * 3;
            sa.data = malloc(need); sa.capacity = need;
            OK(wr_associated_decode(s, i, &srgb, &sa));
            CHECK(sa.color_managed == (ai.icc_size != 0),
                  "associated[%d] color_managed %d, color_source %d", i, sa.color_managed, ai.color_source);
            printf("  associated[%d] srgb: color_managed %d\n", i, sa.color_managed);
            free(sa.data);
        }

        /* An API 1.0/1.1 caller's wr_associated_info: the library fills the
         * 1.0 fields and writes nothing past its struct_size. */
        struct { wr_associated_info ai; unsigned char canary[32]; } old;
        memset(&old, 0xCD, sizeof old);
        old.ai.struct_size = (uint32_t)offsetof(wr_associated_info, color_source); /* 48, the 1.0 size */
        CHECK(old.ai.struct_size == 48, "API 1.0 wr_associated_info size %u", old.ai.struct_size);
        OK(wr_associated_info_get(s, i, &old.ai));
        CHECK(old.ai.struct_size == 48, "old struct_size not kept");
        CHECK(strcmp(old.ai.type, ai.type) == 0 && old.ai.width == ai.width && old.ai.height == ai.height &&
              old.ai.compression == ai.compression, "API 1.0 wr_associated_info: fields differ");
        int untouched = 1;
        for (size_t k = 48; k < sizeof old; k++) untouched &= ((const unsigned char*)&old)[k] == 0xCD;
        CHECK(untouched, "API 1.0 wr_associated_info: bytes written past struct_size");
    }
    {
        size_t n;
        CHECK(wr_associated_icc_profile(s, si.associated_count, NULL, 0, &n) == WR_ERR_RANGE, "associated icc OOR");
        CHECK(wr_associated_srgb_check(s, si.associated_count) == WR_ERR_RANGE, "associated srgb check OOR");
        CHECK(wr_associated_icc_profile(s, 0, NULL, 0, NULL) == WR_ERR_ARG, "associated icc NULL out_len");
    }

    OK(wr_close(s));
    CHECK(wr_close(s) == WR_ERR_HANDLE, "double close");
    wr_slide_info after = {sizeof after};
    CHECK(wr_slide_info_get(s, &after) == WR_ERR_HANDLE, "use after close");

    if (failures) { fprintf(stderr, "%d failure(s)\n", failures); return 1; }
    printf("OK\n");
    return 0;
}
