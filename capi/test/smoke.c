/* C smoke test for libwsireader (API 2.8): exercises every entry point
 * against one slide, walks its navigation (pyramids, channels, focal
 * planes, planes, levels) and prints a checksum of the pixels of a region, a
 * scaled read and a decoded tile, and of raw tile bytes.
 * Usage: smoke <slide-path> [dicom-folder]. Exit 0 on success.
 * With a DICOM folder, also lists its series and opens each one by UID.
 * The slide is brightfield. When $WSIREADER_TESTDIR holds
 * ome-tiff/LuCa-7color_crop.ome.tiff, the channel calls (display defaults,
 * composites, gray reads) also run on that fluorescence sample, and with
 * ome-tiff/XT375_crop.ome.tif the 16-bit channel reads.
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

static size_t pixel_bytes(const wr_pixels* m) {
    return (size_t)m->stride * (m->height - 1) + (size_t)m->width * m->samples * m->bits / 8;
}

/* FNV-1a 64. */
#define FNV_INIT 14695981039346656037ULL
static uint64_t fnv(uint64_t h, const uint8_t* p, size_t n) {
    for (size_t i = 0; i < n; i++) { h ^= p[i]; h *= 1099511628211ULL; }
    return h;
}

/* FNV-1a 64 over the pixel rows (not the stride padding). */
static uint64_t pixel_sum(const wr_pixels* m) {
    uint64_t h = FNV_INIT;
    size_t row = (size_t)m->width * m->samples * m->bits / 8;
    for (int32_t y = 0; y < m->height; y++) h = fnv(h, m->data + (size_t)y * m->stride, row);
    return h;
}

/* Decode with a size query first, then into a right-sized buffer. Any error
 * counts as a failure; *out always ends up with data NULL or malloc'd. */
static int decode_two_step(const char* what, int (*fn)(wr_pixels*, void*), void* ctx, wr_pixels* out) {
    wr_pixels q = {sizeof q};
    out->data = NULL;
    int rc = fn(&q, ctx);
    if (rc != WR_OK) { print_error(what, rc); failures++; return rc; }
    size_t need = pixel_bytes(&q);
    wr_pixels px = {sizeof px};
    px.data = malloc(need);
    px.capacity = need;
    rc = fn(&px, ctx);
    if (rc != WR_OK) { print_error(what, rc); failures++; }
    else {
        printf("  %-22s %dx%d stride %d %dx%d-bit cm %d sum %016llx\n", what, px.width, px.height, px.stride,
               px.samples, px.bits, px.color_managed, (unsigned long long)pixel_sum(&px));
        /* The size query must describe exactly the image the decode returns. */
        CHECK(px.width == q.width && px.height == q.height && px.stride == q.stride &&
              px.samples == q.samples && px.bits == q.bits,
              "%s: size query %dx%d stride %d %dx%d != decode %dx%d stride %d %dx%d", what,
              q.width, q.height, q.stride, q.samples, q.bits, px.width, px.height, px.stride, px.samples, px.bits);
    }
    *out = px;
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
    char prefix[64];
    snprintf(prefix, sizeof prefix, "{\"api_version\":[%d,%d],\"series\":[", WR_API_VERSION_MAJOR, WR_API_VERSION_MINOR);
    CHECK(strncmp(json, prefix, strlen(prefix)) == 0, "series json prefix");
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

/* Walk pyramid p's channels, focal planes, planes and levels. Returns its
 * nominal plane (channel 0). */
static wr_plane walk_pyramid(wr_slide s, int32_t p) {
    wr_pyramid_info pi = {sizeof pi};
    OK(wr_pyramid_info_get(s, p, &pi));
    printf("pyramid %d: %dx%d, %d level(s), %d channel(s), %d focal plane(s), nominal %d\n", p, pi.width,
           pi.height, pi.level_count, pi.channel_count, pi.focal_plane_count, pi.nominal_focal_plane);
    CHECK(pi.level_count >= 1 && pi.channel_count >= 1 && pi.focal_plane_count >= 1, "pyramid %d counts", p);
    CHECK(pi.nominal_focal_plane >= 0 && pi.nominal_focal_plane < pi.focal_plane_count, "pyramid %d nominal plane", p);

    for (int32_t c = 0; c < pi.channel_count; c++) {
        wr_channel_info ci;
        memset(&ci, 0xCD, sizeof ci);
        ci.struct_size = sizeof ci;
        OK(wr_channel_info_get(s, p, c, &ci));
        CHECK(memchr(ci.name, 0, sizeof ci.name) != NULL, "channel %d name not NUL-terminated", c);
        printf("  channel %d \"%s\": %d sample(s) x %d bits, color %s%d,%d,%d, component %d\n", c, ci.name,
               ci.samples, ci.bits_stored, ci.has_color ? "" : "(none) ", ci.color_rgb[0], ci.color_rgb[1],
               ci.color_rgb[2], ci.component);
        if (!ci.has_color) CHECK(ci.color_rgb[0] == 0 && ci.color_rgb[1] == 0 && ci.color_rgb[2] == 0, "no color, not 0");
    }
    wr_channel_info cbad = {sizeof cbad};
    CHECK(wr_channel_info_get(s, p, pi.channel_count, &cbad) == WR_ERR_RANGE, "channel OOR");
    CHECK(wr_channel_info_get(s, p, -1, &cbad) == WR_ERR_RANGE, "channel -1");
    for (int32_t z = 0; z < pi.focal_plane_count; z++) {
        wr_focal_plane_info fi = {sizeof fi};
        OK(wr_focal_plane_info_get(s, p, z, &fi));
        printf("  focal plane %d: %+.2f um\n", z, fi.offset_microns);
    }
    wr_focal_plane_info fbad = {sizeof fbad};
    CHECK(wr_focal_plane_info_get(s, p, pi.focal_plane_count, &fbad) == WR_ERR_RANGE, "focal plane OOR");
    CHECK(pi.region_count >= 1 && pi.reserved0 == 0 && pi.reserved1 == 0, "pyramid %d region count %d", p,
          pi.region_count);
    for (int32_t r = 0; r < pi.region_count; r++) {
        wr_region_info ri = {sizeof ri};
        OK(wr_region_info_get(s, p, r, &ri));
        printf("  region %d: %dx%d at (%d,%d)\n", r, ri.width, ri.height, ri.x, ri.y);
        CHECK(ri.width > 0 && ri.height > 0 && ri.x >= 0 && ri.y >= 0 && ri.x <= pi.width - ri.width &&
                  ri.y <= pi.height - ri.height,
              "region %d outside level 0", r);
    }
    wr_region_info rbad = {sizeof rbad};
    CHECK(wr_region_info_get(s, p, pi.region_count, &rbad) == WR_ERR_RANGE, "region OOR");
    CHECK(wr_region_info_get(s, p, -1, &rbad) == WR_ERR_RANGE, "region -1");

    wr_plane pl = 0, again = 0;
    OK(wr_plane_get(s, p, 0, pi.nominal_focal_plane, &pl));
    OK(wr_plane_get(s, p, 0, pi.nominal_focal_plane, &again));
    CHECK(pl != 0 && pl == again, "plane handle %llu, again %llu", (unsigned long long)pl, (unsigned long long)again);
    CHECK(pl != s, "plane handle equals the slide handle");
    wr_plane nope = 0;
    CHECK(wr_plane_get(s, p, pi.channel_count, pi.nominal_focal_plane, &nope) == WR_ERR_RANGE, "plane c OOR");
    CHECK(wr_plane_get(s, p, 0, pi.focal_plane_count, &nope) == WR_ERR_RANGE, "plane z OOR");
    CHECK(wr_plane_get(s, p, 0, pi.nominal_focal_plane, NULL) == WR_ERR_ARG, "plane NULL out");

    wr_plane_info pli = {sizeof pli};
    OK(wr_plane_info_get(pl, &pli));
    printf("  plane (c %d, z %d) of pyramid %d: %d x %d-bit, %d level(s)\n", pli.c, pli.z, pli.pyramid,
           pli.samples, pli.bits, pli.level_count);
    CHECK(pli.pyramid == p && pli.c == 0 && pli.z == pi.nominal_focal_plane && pli.level_count == pi.level_count,
          "plane info");
    CHECK(pli.samples == 3 && pli.bits == 8, "brightfield plane is %d x %d-bit", pli.samples, pli.bits);

    for (int32_t l = 0; l < pli.level_count; l++) {
        wr_level lv = 0, lv2 = 0;
        OK(wr_level_get(pl, l, &lv));
        OK(wr_level_get(pl, l, &lv2));
        CHECK(lv != 0 && lv == lv2 && lv != pl, "level %d handle %llu, again %llu", l, (unsigned long long)lv,
              (unsigned long long)lv2);
        wr_level_info li = {sizeof li};
        OK(wr_level_info_get(lv, &li));
        printf("  L%d %dx%d tile %dx%d grid %dx%d sgrid %dx%d overlap %d comp %d ds %.2f max %llu\n", l,
               li.width, li.height, li.tile_w, li.tile_h, li.grid_w, li.grid_h, li.stitched_grid_w,
               li.stitched_grid_h, li.overlap_mode, li.compression, li.downsample,
               (unsigned long long)li.tile_max_bytes);
        if (l == 0) CHECK(li.width == pi.width && li.height == pi.height, "level 0 size != pyramid size");
    }
    wr_level lbad = 0;
    CHECK(wr_level_get(pl, pli.level_count, &lbad) == WR_ERR_RANGE, "level OOR");
    return pl;
}

typedef struct { wr_level lv; wr_plane pl; wr_slide s; wr_decode_opts* o; } ctx_t;

static int do_tile(wr_pixels* px, void* c) { ctx_t* x = c; return wr_tile_decoded(x->lv, 0, 0, x->o, px); }
static int do_stitched(wr_pixels* px, void* c) { ctx_t* x = c; return wr_tile_stitched(x->lv, 0, 0, x->o, px); }
static int do_region(wr_pixels* px, void* c) { ctx_t* x = c; return wr_read_region(x->lv, 100, 100, 300, 200, x->o, px); }
static int do_scaled(wr_pixels* px, void* c) { ctx_t* x = c; return wr_read_region_scaled(x->pl, 0, 0, 4000, 4000, 250, 250, x->o, px); }
static int do_thumb(wr_pixels* px, void* c) { ctx_t* x = c; return wr_thumbnail(x->s, 256, 256, x->o, px); }
static int do_macro(wr_pixels* px, void* c) { ctx_t* x = c; return wr_macro(x->s, 400, 0, x->o, px); }

/* wr_render_composite of the whole level-0 area into 200 x 150. */
typedef struct { wr_slide s; int32_t z, w, h; const wr_channel_display* d; int32_t n, mode; } comp_t;
static int do_composite(wr_pixels* px, void* c) {
    comp_t* x = c;
    return wr_render_composite(x->s, 0, x->z, 0, 0, x->w, x->h, 200, 150, x->d, x->n, x->mode, px);
}

/* API 2.1 on a brightfield slide: its RGB plane has no display window and
 * isn't a channel to composite; a composite of no channels is black. */
static void composite_brightfield(wr_slide s, const wr_pyramid_info* pi) {
    int32_t count = -7;
    int rc = wr_display_defaults(s, 0, pi->nominal_focal_plane, NULL, 0, &count);
    CHECK(rc == WR_ERR_UNSUPPORTED && count == -7, "brightfield display defaults: rc %d, count %d", rc, count);
    CHECK(wr_display_defaults(s, 0, 0, NULL, 0, NULL) == WR_ERR_ARG, "display defaults NULL count");

    comp_t c = {s, pi->nominal_focal_plane, pi->width, pi->height, NULL, 0, WR_COMBINE_ADD};
    wr_pixels img;
    if (decode_two_step("composite (none)", do_composite, &c, &img) == WR_OK) {
        CHECK(img.samples == 3 && img.bits == 8 && img.width == 200 && img.height == 150 && !img.color_managed,
              "composite %dx%d %dx%d-bit cm %d", img.width, img.height, img.samples, img.bits, img.color_managed);
        int black = 1;
        for (size_t i = 0; i < pixel_bytes(&img); i++) black &= img.data[i] == 0;
        CHECK(black, "composite of no channels is not black");
    }
    free(img.data);

    wr_channel_display cd;
    memset(&cd, 0, sizeof cd);
    cd.struct_size = sizeof cd;
    cd.channel = 0;
    cd.color_rgb[0] = 255;
    cd.visible = 1;
    cd.end = 255;
    wr_pixels q = {sizeof q};
    rc = wr_render_composite(s, 0, pi->nominal_focal_plane, 0, 0, 100, 100, 10, 10, &cd, 1, WR_COMBINE_ADD, &q);
    CHECK(rc == WR_ERR_UNSUPPORTED, "composite of an RGB channel: rc %d", rc);
    rc = wr_render_composite(s, 0, pi->nominal_focal_plane, 0, 0, 100, 100, 10, 10, &cd, 1, WR_COMBINE_MAX + 1, &q);
    CHECK(rc == WR_ERR_ARG, "unknown combine mode: rc %d", rc);
    rc = wr_render_composite(s, 0, pi->focal_plane_count, 0, 0, 100, 100, 10, 10, NULL, 0, WR_COMBINE_ADD, &q);
    CHECK(rc == WR_ERR_RANGE, "composite z out of range: rc %d", rc);
    cd.channel = pi->channel_count;
    cd.visible = 0;
    rc = wr_render_composite(s, 0, pi->nominal_focal_plane, 0, 0, 100, 100, 10, 10, &cd, 1, WR_COMBINE_ADD, &q);
    CHECK(rc == WR_ERR_RANGE, "composite channel out of range: rc %d", rc);
    cd.channel = 0;
    cd.struct_size = 8;
    rc = wr_render_composite(s, 0, pi->nominal_focal_plane, 0, 0, 100, 100, 10, 10, &cd, 1, WR_COMBINE_ADD, &q);
    CHECK(rc == WR_ERR_ARG, "wr_channel_display below its 2.1 size: rc %d", rc);
}

/* API 2.1 on a fluorescence slide, the LuCa-7color crop from the test
 * fixtures (5 gray channels): display defaults, composites, the composite
 * thumbnail and gray reads. Skipped without $WSIREADER_TESTDIR or the
 * file. */
static void channel_slide(void) {
    const char* dir = getenv("WSIREADER_TESTDIR");
    if (!dir || !*dir) { printf("channels: skipped (WSIREADER_TESTDIR not set)\n"); return; }
    char path[4096];
    snprintf(path, sizeof path, "%s/ome-tiff/LuCa-7color_crop.ome.tiff", dir);
    FILE* f = fopen(path, "rb");
    if (!f) { printf("channels: skipped (%s missing)\n", path); return; }
    fclose(f);

    wr_slide s = 0;
    OK(wr_open(path, NULL, &s));
    if (!s) return;
    wr_pyramid_info pi = {sizeof pi};
    OK(wr_pyramid_info_get(s, 0, &pi));
    printf("channels: %s, %d channel(s)\n", path, pi.channel_count);
    CHECK(pi.channel_count > 1, "fluorescence sample has %d channel(s)", pi.channel_count);

    /* Display defaults: a size query, too small, then one per channel. */
    int32_t n = -1;
    OK(wr_display_defaults(s, 0, pi.nominal_focal_plane, NULL, 0, &n));
    CHECK(n == pi.channel_count, "display defaults count %d, %d channels", n, pi.channel_count);
    if (n <= 0) { OK(wr_close(s)); return; }
    wr_channel_display* cd = calloc((size_t)n, sizeof *cd);
    for (int32_t i = 0; i < n; i++) cd[i].struct_size = sizeof *cd;
    int32_t got = -1;
    int rc = wr_display_defaults(s, 0, pi.nominal_focal_plane, cd, n - 1, &got);
    CHECK(rc == WR_ERR_BUFFER && got == n, "display defaults, cap %d: rc %d, count %d", n - 1, rc, got);
    OK(wr_display_defaults(s, 0, pi.nominal_focal_plane, cd, n, &got));
    for (int32_t i = 0; i < n; i++) {
        printf("  display %d: channel %d color %d,%d,%d window %.0f..%.0f range %.0f..%.0f visible %d\n", i,
               cd[i].channel, cd[i].color_rgb[0], cd[i].color_rgb[1], cd[i].color_rgb[2], cd[i].start, cd[i].end,
               cd[i].min, cd[i].max, cd[i].visible);
        CHECK(cd[i].struct_size == sizeof *cd && cd[i].channel == i && cd[i].visible == 1 && cd[i].end > cd[i].start &&
                  cd[i].min == 0 && cd[i].max == 255,
              "display defaults entry %d", i);
    }
    CHECK(wr_display_defaults(s, 0, pi.focal_plane_count, NULL, 0, &got) == WR_ERR_RANGE, "display defaults z OOR");

    /* Composites, both modes. */
    comp_t c = {s, pi.nominal_focal_plane, pi.width, pi.height, cd, n, WR_COMBINE_ADD};
    wr_pixels img;
    if (decode_two_step("composite add", do_composite, &c, &img) == WR_OK)
        CHECK(img.samples == 3 && img.bits == 8 && !img.color_managed, "composite add format");
    free(img.data);
    c.mode = WR_COMBINE_MAX;
    decode_two_step("composite max", do_composite, &c, &img);
    free(img.data);
    cd[1].visible = 0;
    cd[0].end = cd[0].start + 1;
    c.mode = WR_COMBINE_ADD;
    decode_two_step("composite custom", do_composite, &c, &img);
    free(img.data);
    cd[1].struct_size = 8;
    wr_pixels q = {sizeof q};
    CHECK(wr_render_composite(s, 0, c.z, 0, 0, c.w, c.h, 200, 150, cd, n, WR_COMBINE_ADD, &q) == WR_ERR_ARG,
          "composite with a mixed struct_size");
    free(cd);

    /* The thumbnail is the composite, RGB; gray isn't offered. */
    wr_decode_opts gray = {sizeof gray, 1, 8};
    ctx_t t = {0, 0, s, NULL};
    if (decode_two_step("composite thumbnail", do_thumb, &t, &img) == WR_OK)
        CHECK(img.samples == 3 && img.bits == 8, "composite thumbnail %dx%d-bit", img.samples, img.bits);
    free(img.data);
    CHECK(wr_thumbnail(s, 64, 64, &gray, &q) == WR_ERR_UNSUPPORTED, "gray composite thumbnail");

    /* A channel plane reads as gray natively, and as RGB replicated. */
    wr_plane pl = 0;
    wr_level lv = 0;
    OK(wr_plane_get(s, 0, 1, pi.nominal_focal_plane, &pl));
    OK(wr_level_get(pl, 0, &lv));
    wr_plane_info pli = {sizeof pli};
    OK(wr_plane_info_get(pl, &pli));
    CHECK(pli.samples == 1 && pli.bits == 8, "channel plane is %d x %d-bit", pli.samples, pli.bits);
    t.lv = lv;
    t.pl = pl;
    t.o = NULL;
    wr_pixels g, rgbimg;
    int grc = decode_two_step("gray region", do_region, &t, &g);
    if (grc == WR_OK) CHECK(g.samples == 1 && g.bits == 8 && g.stride == 300, "gray region %dx%d-bit stride %d", g.samples, g.bits, g.stride);
    wr_decode_opts rgb = {sizeof rgb, 3, 8, WR_DECODE_SRGB}; /* a no-op on gray */
    t.o = &rgb;
    if (decode_two_step("gray region as rgb", do_region, &t, &rgbimg) == WR_OK && grc == WR_OK) {
        CHECK(!rgbimg.color_managed, "srgb applied to a gray plane");
        int same = 1;
        for (int32_t i = 0; i < g.width * g.height; i++)
            same &= rgbimg.data[3 * i] == g.data[i] && rgbimg.data[3 * i + 1] == g.data[i] && rgbimg.data[3 * i + 2] == g.data[i];
        CHECK(same, "rgb read of a gray plane doesn't replicate it");
    }
    free(g.data);
    free(rgbimg.data);
    t.o = NULL;
    decode_two_step("gray scaled", do_scaled, &t, &img);
    free(img.data);
    OK(wr_close(s));
}

/* 16-bit channels (#42 step 2) on the XT375 crop (22 channels): a channel
 * plane is 1 x 16, little-endian, also readable as RGB 3 x 16; 8-bit
 * requests are refused; the macro is 3 x 16. Skipped without
 * $WSIREADER_TESTDIR or the file. */
static void gray16_slide(void) {
    const char* dir = getenv("WSIREADER_TESTDIR");
    if (!dir || !*dir) { printf("gray16: skipped (WSIREADER_TESTDIR not set)\n"); return; }
    char path[4096];
    snprintf(path, sizeof path, "%s/ome-tiff/XT375_crop.ome.tif", dir);
    FILE* f = fopen(path, "rb");
    if (!f) { printf("gray16: skipped (%s missing)\n", path); return; }
    fclose(f);

    wr_slide s = 0;
    OK(wr_open(path, NULL, &s));
    if (!s) return;
    printf("gray16: %s\n", path);
    wr_channel_info ci = {sizeof ci};
    OK(wr_channel_info_get(s, 0, 3, &ci));
    CHECK(ci.samples == 1 && ci.bits_stored == 16, "16-bit channel: %d sample(s) x %d bits", ci.samples, ci.bits_stored);
    wr_plane pl = 0;
    wr_level lv = 0;
    OK(wr_plane_get(s, 0, 3, 0, &pl));
    OK(wr_level_get(pl, 0, &lv));
    wr_plane_info pli = {sizeof pli};
    OK(wr_plane_info_get(pl, &pli));
    CHECK(pli.samples == 1 && pli.bits == 16, "16-bit plane is %d x %d-bit", pli.samples, pli.bits);

    ctx_t t = {lv, pl, s, NULL};
    wr_pixels g, rgbimg, img;
    int grc = decode_two_step("gray16 region", do_region, &t, &g);
    if (grc == WR_OK) {
        CHECK(g.samples == 1 && g.bits == 16 && g.stride == 600, "gray16 region %dx%d-bit stride %d", g.samples, g.bits, g.stride);
        unsigned maxv = 0;
        for (int32_t i = 0; i < g.width * g.height; i++) {
            unsigned v = g.data[2 * i] | (unsigned)g.data[2 * i + 1] << 8; /* little-endian */
            if (v > maxv) maxv = v;
        }
        printf("  gray16 region max %u\n", maxv);
        CHECK(maxv > 255, "gray16 region max %u: no high bytes", maxv);
    }
    wr_decode_opts rgb16 = {sizeof rgb16, 3, 16};
    t.o = &rgb16;
    if (decode_two_step("gray16 region as rgb16", do_region, &t, &rgbimg) == WR_OK && grc == WR_OK) {
        CHECK(rgbimg.samples == 3 && rgbimg.bits == 16 && rgbimg.stride == 1800, "rgb16 region %dx%d-bit stride %d",
              rgbimg.samples, rgbimg.bits, rgbimg.stride);
        int same = 1;
        for (int32_t i = 0; i < g.width * g.height; i++)
            for (int k = 0; k < 3; k++)
                same &= rgbimg.data[6 * i + 2 * k] == g.data[2 * i] && rgbimg.data[6 * i + 2 * k + 1] == g.data[2 * i + 1];
        CHECK(same, "rgb16 read of a gray16 plane doesn't replicate it");
    }
    free(g.data);
    free(rgbimg.data);

    /* 16 bits never narrow to 8, and there is no 4 x 16: size queries too. */
    wr_decode_opts refused[] = {{sizeof(wr_decode_opts), 1, 8}, {sizeof(wr_decode_opts), 3, 8},
                                {sizeof(wr_decode_opts), 4, 16}};
    for (size_t i = 0; i < sizeof refused / sizeof refused[0]; i++) {
        wr_pixels q = {sizeof q};
        int rc = wr_read_region(lv, 0, 0, 16, 16, &refused[i], &q);
        CHECK(rc == WR_ERR_UNSUPPORTED, "%d x %d read of a 16-bit plane: rc %d", refused[i].samples, refused[i].bits, rc);
    }

    t.o = NULL;
    if (decode_two_step("gray16 tile", do_tile, &t, &img) == WR_OK)
        CHECK(img.samples == 1 && img.bits == 16, "gray16 tile %dx%d-bit", img.samples, img.bits);
    free(img.data);
    if (decode_two_step("gray16 scaled", do_scaled, &t, &img) == WR_OK)
        CHECK(img.samples == 1 && img.bits == 16, "gray16 scaled %dx%d-bit", img.samples, img.bits);
    free(img.data);
    if (decode_two_step("gray16 macro", do_macro, &t, &img) == WR_OK)
        CHECK(img.samples == 3 && img.bits == 16, "gray16 macro %dx%d-bit", img.samples, img.bits);
    free(img.data);
    OK(wr_close(s));
}

/* Size query, then call, of a two-input API 2.8 byte function; NULL on
 * failure (counted). */
typedef int (*bytes2_fn)(const uint8_t*, size_t, const uint8_t*, size_t, uint8_t*, size_t, size_t*);
static uint8_t* bytes2(const char* what, bytes2_fn fn, const uint8_t* a, size_t alen,
                       const uint8_t* b, size_t blen, size_t* out_len) {
    int rc = fn(a, alen, b, blen, NULL, 0, out_len);
    if (rc != WR_OK) { print_error(what, rc); failures++; return NULL; }
    uint8_t* out = malloc(*out_len ? *out_len : 1);
    rc = fn(a, alen, b, blen, out, *out_len, out_len);
    if (rc != WR_OK) { print_error(what, rc); failures++; free(out); return NULL; }
    return out;
}

/* The API 2.8 JPEG byte functions on one stored tile: splice and unsplice
 * with the level's prefix, and the referenced-tables round trip. */
static void jpeg_bytes(const uint8_t* prefix, size_t plen, const uint8_t* body, size_t blen,
                       const uint8_t* tile, size_t tlen) {
    size_t n, rn, jn, rn2, bn;
    uint8_t* spliced = bytes2("wr_jpeg_splice", wr_jpeg_splice, prefix, plen, body, blen, &n);
    CHECK(spliced && n == tlen && memcmp(spliced, tile, tlen) == 0, "splice of the located bytes isn't the raw tile");
    uint8_t* back = bytes2("wr_jpeg_unsplice", wr_jpeg_unsplice, prefix, plen, tile, tlen, &n);
    CHECK(back && n == blen && memcmp(back, body, blen) == 0, "unsplice of the raw tile isn't the located bytes");
    uint8_t* ref = bytes2("wr_jpeg_referenced_tables", wr_jpeg_referenced_tables, prefix, plen, body, blen, &rn);
    uint8_t* jpg = ref ? bytes2("wr_jpeg_splice", wr_jpeg_splice, ref, rn, body, blen, &jn) : NULL;
    uint8_t* ref2 = jpg ? bytes2("wr_jpeg_referenced_tables", wr_jpeg_referenced_tables, prefix, plen, jpg, jn, &rn2) : NULL;
    CHECK(ref2 && rn2 == rn && memcmp(ref2, ref, rn) == 0, "referenced tables of the spliced JPEG differ");
    uint8_t* body2 = ref2 ? bytes2("wr_jpeg_unsplice", wr_jpeg_unsplice, ref2, rn2, jpg, jn, &bn) : NULL;
    CHECK(body2 && bn == blen && memcmp(body2, body, blen) == 0, "referenced round trip isn't the located bytes");
    printf("jpeg tables: prefix %zu bytes, %zu referenced\n", plen, rn);
    free(spliced); free(back); free(ref); free(jpg); free(ref2); free(body2);
}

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
    {
        /* A file no format claims is WR_ERR_FORMAT, not WR_ERR (#109). */
        const char *junk = "wsireader-smoke-not-a-slide.txt";
        FILE *f = fopen(junk, "wb");
        CHECK(f != NULL, "create %s", junk);
        if (f) {
            fputs("not a whole-slide image\n", f);
            fclose(f);
            rc = wr_open(junk, NULL, &bad);
            CHECK(rc == WR_ERR_FORMAT && wr_last_error_code() == WR_ERR_FORMAT, "open a text file: rc %d", rc);
            remove(junk);
        }
    }
    CHECK(wr_close(12345) == WR_ERR_HANDLE, "close of bogus handle");
    {
        wr_plane_info bpi = {sizeof bpi};
        wr_level_info bli = {sizeof bli};
        CHECK(wr_plane_info_get(12345, &bpi) == WR_ERR_HANDLE, "bogus plane handle");
        CHECK(wr_level_info_get(12345, &bli) == WR_ERR_HANDLE, "bogus level handle");
    }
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
     * Input: the extra tail is ignored, garbage or not. API 2.0 reset the
     * minimum sizes: a struct smaller than its 2.0 layout (an API 1.x
     * caller's, say) is refused. */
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
        CHECK(wr_open(argv[1], &short_oo, &s3) == WR_ERR_ARG, "wr_open_opts below its 2.0 size accepted");

        /* An API 1.0 caller's wr_open_opts ended where dicom_series_uid
         * begins: below the 2.0 size, so refused. */
        wr_open_opts old_oo;
        memset(&old_oo, 0, sizeof old_oo);
        old_oo.struct_size = (uint32_t)offsetof(wr_open_opts, dicom_series_uid);
        wr_slide s4 = 0;
        CHECK(wr_open(argv[1], &old_oo, &s4) == WR_ERR_ARG, "API 1.0 wr_open_opts accepted");

        wr_pixels short_px = {(uint32_t)offsetof(wr_pixels, color_managed)};
        wr_level dummy = 0;
        CHECK(wr_tile_decoded(dummy, 0, 0, NULL, &short_px) == WR_ERR_ARG, "wr_pixels below its 2.0 size accepted");
    }

    /* The DICOM frame-index cache (since API 2.10). */
    {
        int64_t limit = -1, was = -1;
        OK(wr_dicom_index_cache_memory_get(&was));
        CHECK(was >= 0, "index cache limit %lld", (long long)was);
        OK(wr_dicom_index_cache_memory_set(1 << 20));
        OK(wr_dicom_index_cache_memory_get(&limit));
        CHECK(limit == 1 << 20, "index cache limit %lld after setting 1 MiB", (long long)limit);
        OK(wr_dicom_index_cache_memory_set(-1));
        OK(wr_dicom_index_cache_memory_get(&limit));
        CHECK(limit == was, "index cache limit %lld after restoring %lld", (long long)limit, (long long)was);
        OK(wr_dicom_index_cache_clear());
        CHECK(wr_dicom_index_cache_memory_get(NULL) == WR_ERR_ARG, "wr_dicom_index_cache_memory_get(NULL)");

        /* The disk cache: off by default (unless the environment names a
         * folder), and never turned on here, so no folder is written. */
        size_t n = 99;
        OK(wr_dicom_index_cache_dir_set(NULL));
        OK(wr_dicom_index_cache_dir_get(NULL, 0, &n));
        CHECK(n == 0, "index cache folder of %zu bytes after turning it off", n);
        rc = wr_dicom_index_cache_default_dir(NULL, 0, &n);
        if (rc == WR_OK) {
            char* dflt = (char*)malloc(n + 1);
            OK(wr_dicom_index_cache_default_dir(dflt, n + 1, &n));
            CHECK(strstr(dflt, "dicom-index") != NULL, "default index cache folder %s", dflt);
            printf("default index cache folder: %s\n", dflt);
            free(dflt);
        }
        int64_t disk = -1;
        OK(wr_dicom_index_cache_disk_set(1 << 20));
        OK(wr_dicom_index_cache_disk_get(&disk));
        CHECK(disk == 1 << 20, "disk index cache limit %lld after setting 1 MiB", (long long)disk);
        OK(wr_dicom_index_cache_disk_set(-1));
        CHECK(wr_dicom_index_cache_disk_get(NULL) == WR_ERR_ARG, "wr_dicom_index_cache_disk_get(NULL)");
    }

    /* DICOM series. */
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

    /* navigation */
    wr_plane pl0 = 0;
    for (int32_t p = 0; p < si.pyramid_count; p++) {
        wr_plane pl = walk_pyramid(s, p);
        if (p == 0) pl0 = pl;
    }
    {
        wr_pyramid_info pbad = {sizeof pbad};
        CHECK(wr_pyramid_info_get(s, si.pyramid_count, &pbad) == WR_ERR_RANGE, "pyramid OOR");
        wr_plane nope = 0;
        CHECK(wr_plane_get(s, si.pyramid_count, 0, 0, &nope) == WR_ERR_RANGE, "plane of pyramid OOR");
        wr_plane def = 0;
        OK(wr_default_plane(s, &def));
        CHECK(def == pl0, "default plane %llu != pyramid 0's nominal plane %llu", (unsigned long long)def,
              (unsigned long long)pl0);
        CHECK(wr_default_plane(s, NULL) == WR_ERR_ARG, "default plane NULL out");
        /* A handle of one kind is not accepted as another. */
        wr_plane_info pli = {sizeof pli};
        wr_level_info li = {sizeof li};
        wr_slide_info sinfo = {sizeof sinfo};
        CHECK(wr_plane_info_get(s, &pli) == WR_ERR_HANDLE, "slide handle accepted as a plane");
        CHECK(wr_level_info_get(def, &li) == WR_ERR_HANDLE, "plane handle accepted as a level");
        CHECK(wr_slide_info_get(def, &sinfo) == WR_ERR_HANDLE, "plane handle accepted as a slide");
    }
    wr_plane plane = pl0;
    wr_level lv0 = 0;
    OK(wr_level_get(plane, 0, &lv0));
    wr_level_info l0 = {sizeof l0};
    OK(wr_level_info_get(lv0, &l0));
    int32_t nlevels = 0;
    {
        wr_plane_info pli = {sizeof pli};
        OK(wr_plane_info_get(plane, &pli));
        nlevels = pli.level_count;
    }
    wr_level stitched_lv = 0;
    for (int32_t l = 0; l < nlevels && !stitched_lv; l++) {
        wr_level lv = 0;
        wr_level_info li = {sizeof li};
        OK(wr_level_get(plane, l, &lv));
        OK(wr_level_info_get(lv, &li));
        if (li.overlap_mode != WR_OVERLAP_NONE) stitched_lv = lv;
    }

    /* JSON + ICC */
    size_t jlen;
    OK(wr_metadata_json(s, NULL, 0, &jlen));
    char small[8];
    CHECK(wr_metadata_json(s, small, sizeof small, &jlen) == WR_ERR_BUFFER, "small json buffer");
    char* json = malloc(jlen + 1);
    OK(wr_metadata_json(s, json, jlen + 1, &jlen));
    CHECK(strlen(json) == jlen && json[0] == '{', "json not NUL-terminated object");
    {
        char prefix[64];
        snprintf(prefix, sizeof prefix, "{\"api_version\":[%d,%d],", WR_API_VERSION_MAJOR, WR_API_VERSION_MINOR);
        CHECK(strncmp(json, prefix, strlen(prefix)) == 0, "metadata json prefix");
        CHECK(strstr(json, "\"channels\":[{") && strstr(json, "\"focal_planes\":[{") &&
              strstr(json, "\"nominal_focal_plane\":"), "metadata json lacks the 2.0 pyramid keys");
        CHECK(!strstr(json, "\"focal_plane\":"), "metadata json still has a level focal_plane");
    }
    printf("metadata json %zu bytes: %.120s...\n", jlen, json);
    free(json);
    size_t ilen;
    OK(wr_icc_profile(s, NULL, 0, &ilen));
    CHECK(ilen == si.icc_size, "icc size mismatch");
    rc = wr_tiff_tags_json(lv0, NULL, 0, &jlen);
    CHECK(rc == WR_OK || rc == WR_ERR_UNSUPPORTED, "tiff tags rc %d", rc);
    if (rc == WR_OK) printf("tiff tags json %zu bytes\n", jlen);

    /* Since API 2.11: whether level 0 is indexed, before any tile read. */
    int32_t ist = -1;
    OK(wr_level_index_state(lv0, &ist));
    CHECK(ist == WR_INDEX_NOT_NEEDED || ist == WR_INDEX_BUILT || ist == WR_INDEX_NEEDED,
          "level 0 index state %d before any read", (int)ist);
    printf("level 0 index state before any read: %d\n", (int)ist);
    CHECK(wr_level_index_state(lv0, NULL) == WR_ERR_ARG, "wr_level_index_state(NULL)");

    /* raw tile */
    size_t rlen;
    OK(wr_tile_raw(lv0, 0, 0, NULL, 0, &rlen));
    uint8_t* raw = malloc(rlen);
    OK(wr_tile_raw(lv0, 0, 0, raw, rlen, &rlen));
    printf("raw tile (0,0) %zu bytes, first %02x %02x, sum %016llx\n", rlen, raw[0], raw[1],
           (unsigned long long)fnv(FNV_INIT, raw, rlen));
    CHECK(l0.tile_max_bytes == 0 || rlen <= l0.tile_max_bytes, "raw tile exceeds tile_max_bytes");
    {
        /* Since API 2.9: the bound wr_level_info_get may report as 0. */
        uint64_t tmax = 0;
        OK(wr_level_tile_max_bytes(lv0, &tmax));
        CHECK(tmax == 0 || rlen <= tmax, "raw tile exceeds wr_level_tile_max_bytes");
        CHECK(l0.tile_max_bytes == 0 || l0.tile_max_bytes == tmax, "tile_max_bytes %llu, wr_level_tile_max_bytes %llu",
              (unsigned long long)l0.tile_max_bytes, (unsigned long long)tmax);
        CHECK(wr_level_tile_max_bytes(lv0, NULL) == WR_ERR_ARG, "wr_level_tile_max_bytes(NULL)");
        OK(wr_level_index_state(lv0, &ist));
        CHECK(ist == WR_INDEX_NOT_NEEDED || ist == WR_INDEX_BUILT, "level 0 index state %d after reading", (int)ist);
        /* Since API 2.11: an indexed level returns at once; a flag already
         * set is WR_ERR_CANCELLED. */
        volatile int32_t stop = 0;
        OK(wr_level_index(lv0, &stop));
        OK(wr_level_index(lv0, NULL));
        stop = 1;
        rc = wr_level_index(lv0, &stop);
        CHECK(rc == WR_ERR_CANCELLED, "wr_level_index with the flag set: rc %d", rc);
    }
    free(raw);
    CHECK(wr_tile_raw(lv0, l0.grid_w, 0, NULL, 0, &rlen) == WR_ERR_RANGE, "tile OOR");

    /* tile location: the stored bytes, spliced with the prefix, are the raw
     * tile. */
    {
        wr_tile_location loc = {sizeof loc};
        int lrc = wr_tile_location_get(lv0, 0, 0, &loc);
        CHECK(lrc == WR_OK || lrc == WR_ERR_NOT_STORED || lrc == WR_ERR_SPARSE, "tile location rc %d", lrc);
        CHECK(wr_tile_location_get(lv0, l0.grid_w, 0, &loc) == WR_ERR_RANGE, "tile location OOR");
        int32_t nsrc = 0;
        OK(wr_source_count(s, &nsrc));
        CHECK(nsrc >= 1, "no sources");
        CHECK(wr_source_path(s, nsrc, NULL, 0, &rlen) == WR_ERR_RANGE, "source OOR");
        lrc = wr_tile_location_get(lv0, 0, 0, &loc);
        if (lrc == WR_OK) {
            CHECK(loc.source >= 0 && loc.source < nsrc, "source %d of %d", loc.source, nsrc);
            size_t plen, slen;
            OK(wr_tile_prefix(lv0, NULL, 0, &plen));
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
            if (f) {
#ifdef _WIN32
                int seek_rc = _fseeki64(f, loc.offset, SEEK_SET);
#else
                int seek_rc = fseeko(f, (off_t)loc.offset, SEEK_SET);
#endif
                CHECK(seek_rc == 0 && fread(body, 1, (size_t)loc.length, f) == (size_t)loc.length, "read source");
                fclose(f);
            }
            OK(wr_tile_raw(lv0, 0, 0, NULL, 0, &rlen));
            uint8_t* want = malloc(rlen);
            OK(wr_tile_raw(lv0, 0, 0, want, rlen, &rlen));
            CHECK((size_t)loc.length + plen == rlen, "located %lld + prefix %zu != raw %zu", (long long)loc.length, plen, rlen);
            if (plen == 0) CHECK(memcmp(body, want, rlen) == 0, "located bytes differ from raw tile");
            if (plen > 0) {
                uint8_t* prefix = malloc(plen);
                OK(wr_tile_prefix(lv0, prefix, plen, &plen));
                jpeg_bytes(prefix, plen, body, (size_t)loc.length, want, rlen);
                free(prefix);
            }
            printf("tile location: %s @ %lld, %lld bytes, prefix %zu\n", rel, (long long)loc.offset, (long long)loc.length, plen);
            free(want); free(body); free(full); free(rel);
        } else {
            printf("tile location rc %d\n", lrc);
        }
    }

    /* JPEG XL reconstruction refuses what has no JPEG reconstruction data. */
    {
        const uint8_t junk[] = "not JPEG XL";
        size_t n = 99;
        int jrc = wr_jpegxl_reconstruct(junk, sizeof junk, 240, 240, NULL, 0, &n);
        CHECK(jrc == WR_ERR_UNSUPPORTED && n == 0, "reconstruct without jbrd: rc %d, %zu bytes", jrc, n);
        CHECK(wr_jpegxl_reconstruct(NULL, 4, 240, 240, NULL, 0, &n) == WR_ERR_ARG, "reconstruct NULL input");
        int32_t has = 7;
        OK(wr_jpegxl_has_reconstruction(junk, sizeof junk, &has));
        CHECK(has == 0, "junk has reconstruction data: %d", has);
        CHECK(wr_jpegxl_reconstruct(junk, sizeof junk, 0, 240, NULL, 0, &n) == WR_ERR_ARG, "reconstruct of width 0");
        jrc = wr_jpegxl_add_digest(junk, sizeof junk, junk, sizeof junk, NULL, 0, &n);
        CHECK(jrc == WR_ERR_UNSUPPORTED && n == 0, "digest without jbrd: rc %d, %zu bytes", jrc, n);
    }

    /* sRGB: no profile passes through; a profile needs lcms2 and must be
     * one lcms2 can use (the Iris cervix sample's can't be linked). */
    int srgb_rc = wr_srgb_check(s);
    CHECK(srgb_rc == WR_OK || srgb_rc == WR_ERR_UNSUPPORTED, "srgb check rc %d", srgb_rc);
    if (si.icc_size == 0) CHECK(srgb_rc == WR_OK, "no profile must pass wr_srgb_check");
    if (si.icc_size != 0 && !cm) CHECK(srgb_rc == WR_ERR_UNSUPPORTED, "profile without lcms2 must fail");
    printf("srgb check %d\n", srgb_rc);
    if (srgb_rc != WR_OK) {
        wr_decode_opts bad_o = {sizeof bad_o, 4, 8, WR_DECODE_SRGB};
        wr_pixels q = {sizeof q};
        CHECK(wr_tile_decoded(lv0, 0, 0, &bad_o, &q) == WR_ERR_UNSUPPORTED, "srgb decode must fail like wr_srgb_check");
    }

    /* pixel formats: both 0 = native (RGB, 3 x 8); one without the other is
     * an argument error; one the plane can't produce is unsupported, also
     * for a size query. */
    {
        wr_decode_opts native = {sizeof native};
        wr_pixels q = {sizeof q};
        OK(wr_read_region(lv0, 0, 0, 16, 16, &native, &q));
        CHECK(q.samples == 3 && q.bits == 8 && q.stride == 48, "native region %dx%d-bit stride %d", q.samples, q.bits, q.stride);
        OK(wr_read_region(lv0, 0, 0, 16, 16, NULL, &q));
        CHECK(q.samples == 3 && q.bits == 8, "NULL opts region %dx%d-bit", q.samples, q.bits);
        wr_decode_opts half = {sizeof half, 3, 0};
        CHECK(wr_read_region(lv0, 0, 0, 16, 16, &half, &q) == WR_ERR_ARG, "samples without bits accepted");
        half.samples = 0; half.bits = 8;
        CHECK(wr_read_region(lv0, 0, 0, 16, 16, &half, &q) == WR_ERR_ARG, "bits without samples accepted");
        wr_decode_opts gray = {sizeof gray, 1, 8};
        CHECK(wr_read_region(lv0, 0, 0, 16, 16, &gray, &q) == WR_ERR_UNSUPPORTED, "gray8 region size query");
        CHECK(wr_read_region_scaled(plane, 0, 0, 100, 100, 10, 10, &gray, &q) == WR_ERR_UNSUPPORTED, "gray8 scaled");
        CHECK(wr_tile_decoded(lv0, 0, 0, &gray, &q) == WR_ERR_UNSUPPORTED, "gray8 tile");
        CHECK(wr_thumbnail(s, 64, 64, &gray, &q) == WR_ERR_UNSUPPORTED, "gray8 thumbnail");
        wr_decode_opts rgb16 = {sizeof rgb16, 3, 16};
        CHECK(wr_read_region(lv0, 0, 0, 16, 16, &rgb16, &q) == WR_ERR_UNSUPPORTED, "rgb16 region");
        uint8_t buf[16 * 16 * 4];
        wr_pixels full = {sizeof full, buf, sizeof buf};
        wr_decode_opts rgba = {sizeof rgba, 4, 8};
        OK(wr_read_region(lv0, 0, 0, 16, 16, &rgba, &full));
        CHECK(full.samples == 4 && full.bits == 8 && full.stride == 64, "rgba region %dx%d-bit", full.samples, full.bits);
        CHECK(buf[3] == 0xFF, "alpha not opaque");
    }

    /* display settings and composites (API 2.1) */
    {
        wr_pyramid_info pi = {sizeof pi};
        OK(wr_pyramid_info_get(s, 0, &pi));
        composite_brightfield(s, &pi);
    }

    /* pixels */
    wr_decode_opts rgba = {sizeof rgba, 4, 8, srgb_rc == WR_OK ? WR_DECODE_SRGB : 0};
    wr_decode_opts rgb = {sizeof rgb, 3, 8, 0};
    wr_pixels img;
    ctx_t c = {lv0, plane, s, &rgba};
    if (decode_two_step("tile rgba+srgb", do_tile, &c, &img) == WR_OK) {
        CHECK(img.width == l0.tile_w && img.height == l0.tile_h, "tile size");
        CHECK(img.samples == 4 && img.bits == 8, "tile format %dx%d-bit", img.samples, img.bits);
        CHECK(img.data[3] == 0xFF, "alpha not opaque");
        CHECK(img.color_managed == (srgb_rc == WR_OK && si.icc_size != 0), "color_managed %d", img.color_managed);
    }
    free(img.data);

    /* caller stride + exact-capacity BUFFER check */
    {
        wr_pixels p = {sizeof p};
        p.stride = 300 * 3 + 16;
        size_t need = (size_t)p.stride * 199 + 300 * 3;
        p.data = malloc(need);
        p.capacity = need - 1;
        CHECK(wr_read_region(lv0, 100, 100, 300, 200, &rgb, &p) == WR_ERR_BUFFER, "short capacity");
        p.capacity = need;
        OK(wr_read_region(lv0, 100, 100, 300, 200, &rgb, &p));
        CHECK(p.stride == 300 * 3 + 16 && p.width == 300 && p.height == 200, "strided region");
        free(p.data);
    }
    c.o = &rgb;
    decode_two_step("tile rgb", do_tile, &c, &img); free(img.data);
    decode_two_step("region rgb", do_region, &c, &img); free(img.data);
    decode_two_step("region scaled", do_scaled, &c, &img); free(img.data);
    if (decode_two_step("thumbnail", do_thumb, &c, &img) == WR_OK) {
        /* opts->scale is ignored by wr_thumbnail: same pixels at scale 2. */
        wr_decode_opts rgb2 = rgb;
        wr_pixels img2;
        rgb2.scale = 2;
        c.o = &rgb2;
        if (decode_two_step("thumbnail scale 2", do_thumb, &c, &img2) == WR_OK) {
            CHECK(img2.width == img.width && img2.height == img.height &&
                  memcmp(img2.data, img.data, pixel_bytes(&img)) == 0,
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
        wr_pixels q = {sizeof q};
        CHECK(wr_macro(s, 400, 0, &rgb, &q) != WR_OK, "macro size query without MPP succeeded");
    }
    if (stitched_lv) {
        c.lv = stitched_lv;
        decode_two_step("stitched tile", do_stitched, &c, &img); free(img.data);
        c.lv = lv0;
    }

    /* associated */
    for (int32_t i = 0; i < si.associated_count; i++) {
        wr_associated_info ai = {sizeof ai};
        OK(wr_associated_info_get(s, i, &ai));
        wr_pixels q = {sizeof q};
        OK(wr_associated_decode(s, i, &rgb, &q));
        size_t need = pixel_bytes(&q);
        wr_pixels a = {sizeof a};
        a.data = malloc(need); a.capacity = need;
        rc = wr_associated_decode(s, i, &rgb, &a);
        if (rc != WR_OK) print_error("wr_associated_decode", rc);
        printf("  associated[%d] %-10s %dx%d comp %d -> %dx%d, color_source %d icc %llu\n", i, ai.type, ai.width,
               ai.height, ai.compression, a.width, a.height, ai.color_source, (unsigned long long)ai.icc_size);
        free(a.data);
        wr_decode_opts gray = {sizeof gray, 1, 8};
        CHECK(wr_associated_decode(s, i, &gray, &q) == WR_ERR_UNSUPPORTED, "gray8 associated[%d]", i);

        /* An image's own profile, or the slide's for an image built from the
         * pyramid (WR_COLOR_SOURCE_SLIDE, e.g. an Aperio SVS thumbnail),
         * whose icc_size is the slide's. */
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
        wr_decode_opts srgb = {sizeof srgb, 3, 8, WR_DECODE_SRGB};
        wr_pixels sq = {sizeof sq};
        rc = wr_associated_decode(s, i, &srgb, &sq);
        CHECK(rc == arc, "associated[%d] srgb size query %d, srgb check %d", i, rc, arc);
        if (arc == WR_OK) {
            wr_pixels sa = {sizeof sa};
            need = pixel_bytes(&sq);
            sa.data = malloc(need); sa.capacity = need;
            OK(wr_associated_decode(s, i, &srgb, &sa));
            CHECK(sa.color_managed == (ai.icc_size != 0),
                  "associated[%d] color_managed %d, color_source %d", i, sa.color_managed, ai.color_source);
            printf("  associated[%d] srgb: color_managed %d\n", i, sa.color_managed);
            free(sa.data);
        }

        /* An API 1.0 caller's wr_associated_info (48 bytes, before
         * color_source) is below the 2.0 size: refused, nothing written. */
        struct { wr_associated_info ai; unsigned char canary[32]; } old;
        memset(&old, 0xCD, sizeof old);
        old.ai.struct_size = (uint32_t)offsetof(wr_associated_info, color_source);
        CHECK(wr_associated_info_get(s, i, &old.ai) == WR_ERR_ARG, "API 1.0 wr_associated_info accepted");
        int untouched = 1;
        for (size_t k = sizeof old.ai.struct_size; k < sizeof old; k++) untouched &= ((const unsigned char*)&old)[k] == 0xCD;
        CHECK(untouched, "refused wr_associated_info: bytes written");
    }
    {
        size_t n;
        CHECK(wr_associated_icc_profile(s, si.associated_count, NULL, 0, &n) == WR_ERR_RANGE, "associated icc OOR");
        CHECK(wr_associated_srgb_check(s, si.associated_count) == WR_ERR_RANGE, "associated srgb check OOR");
        CHECK(wr_associated_icc_profile(s, 0, NULL, 0, NULL) == WR_ERR_ARG, "associated icc NULL out_len");
    }

    /* close: the slide's plane and level handles go with it */
    OK(wr_close(s));
    CHECK(wr_close(s) == WR_ERR_HANDLE, "double close");
    {
        wr_slide_info after = {sizeof after};
        wr_plane_info pafter = {sizeof pafter};
        wr_level_info lafter = {sizeof lafter};
        wr_level lv = 0;
        wr_pixels q = {sizeof q};
        CHECK(wr_slide_info_get(s, &after) == WR_ERR_HANDLE, "slide use after close");
        CHECK(wr_plane_info_get(plane, &pafter) == WR_ERR_HANDLE, "plane use after close");
        CHECK(wr_level_get(plane, 0, &lv) == WR_ERR_HANDLE, "level get after close");
        CHECK(wr_level_info_get(lv0, &lafter) == WR_ERR_HANDLE, "level use after close");
        CHECK(wr_read_region(lv0, 0, 0, 16, 16, NULL, &q) == WR_ERR_HANDLE, "level read after close");
        CHECK(wr_read_region_scaled(plane, 0, 0, 16, 16, 4, 4, NULL, &q) == WR_ERR_HANDLE, "plane read after close");
        /* Handles are not reused: a new slide's handles are new values. */
        wr_slide s5 = 0;
        OK(wr_open(argv[1], NULL, &s5));
        wr_plane p5 = 0;
        OK(wr_default_plane(s5, &p5));
        CHECK(s5 > lv0 && p5 > lv0, "handles reused after close (%llu, %llu <= %llu)", (unsigned long long)s5,
              (unsigned long long)p5, (unsigned long long)lv0);
        CHECK(wr_plane_info_get(plane, &pafter) == WR_ERR_HANDLE, "old plane handle valid on a new slide");
        OK(wr_close(s5));
    }

    channel_slide();
    gray16_slide();

    if (failures) { fprintf(stderr, "%d failure(s)\n", failures); return 1; }
    printf("OK\n");
    return 0;
}
