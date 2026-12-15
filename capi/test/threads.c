/* Concurrency test for libwsireader: N threads decode through one slide's
 * level and plane handles while the main thread closes the slide
 * mid-flight. Every call must return either WR_OK or WR_ERR_HANDLE (never
 * crash), errors must stay per-thread, and wr_close must not return while
 * calls are in flight, including calls through plane and level handles.
 * Some threads also ask for the level handle again while the close runs.
 * Usage: threads <slide-path>. POSIX threads (MinGW winpthreads on Windows). */
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "wsireader.h"

#define NTHREADS 8

static wr_slide slide;
static wr_plane plane;
static wr_level level0;
static wr_level_info l0;
static volatile int bad = 0;
static volatile long ok_calls = 0, handle_errs = 0;

static void* worker(void* arg) {
    int id = (int)(size_t)arg;
    wr_decode_opts o = {sizeof o, 4, 8, WR_DECODE_SRGB, 0, 0};
    size_t need = (size_t)l0.tile_w * l0.tile_h * 4;
    wr_pixels px = {sizeof px, malloc(need), need, 0, 0, 0, 0, 0, 0};
    for (int i = 0; i < 4000; i++) {
        int32_t x = (id * 7 + i) % l0.grid_w, y = (id * 3 + i / l0.grid_w) % l0.grid_h;
        int rc;
        switch (id % 4) {
        case 0: case 1: /* the shared level handle */
            rc = wr_tile_decoded(level0, x, y, &o, &px);
            break;
        case 2: /* the plane handle; the region starts inside the level (the
                 * stored grid can overhang it, as on BIF) */
            rc = wr_read_region_scaled(plane, ((int64_t)x * l0.tile_w) % l0.width, ((int64_t)y * l0.tile_h) % l0.height,
                                       l0.tile_w, l0.tile_h, l0.tile_w / 2, l0.tile_h / 2, &o, &px);
            break;
        default: { /* the level handle looked up per call: the same one every time */
            wr_level lv = 0;
            rc = wr_level_get(plane, 0, &lv);
            if (rc == WR_OK && lv != level0) {
                fprintf(stderr, "thread %d: level handle %llu, want %llu\n", id, (unsigned long long)lv,
                        (unsigned long long)level0);
                bad = 1;
            }
            if (rc == WR_OK) rc = wr_tile_decoded(lv, x, y, &o, &px);
            break;
        }
        }
        if (rc == WR_OK) { __sync_fetch_and_add(&ok_calls, 1); continue; }
        if (rc == WR_ERR_HANDLE) {
            /* thread-local error: this thread's last error must be HANDLE */
            if (wr_last_error_code() != WR_ERR_HANDLE) bad = 1;
            __sync_fetch_and_add(&handle_errs, 1);
            break;
        }
        char m[512]; size_t n; wr_last_error(m, sizeof m, &n);
        fprintf(stderr, "thread %d tile (%d,%d): rc %d %s\n", id, x, y, rc, m);
        bad = 1; break;
    }
    /* provoke a different error on this thread; must not leak to others */
    size_t n;
    wr_tile_raw(level0, -1, -1, NULL, 0, &n);
    free(px.data);
    return NULL;
}

int main(int argc, char** argv) {
    if (argc < 2) return 2;
    if (wr_open(argv[1], NULL, &slide) != WR_OK) return 1;
    if (wr_default_plane(slide, &plane) != WR_OK || wr_level_get(plane, 0, &level0) != WR_OK) return 1;
    l0.struct_size = sizeof l0;
    wr_level_info_get(level0, &l0);
    pthread_t th[NTHREADS];
    for (int i = 0; i < NTHREADS; i++) pthread_create(&th[i], NULL, worker, (void*)(size_t)i);
    /* let decodes run, then close underneath them */
    while (ok_calls < 200) {}
    int rc = wr_close(slide);
    if (rc != WR_OK) { fprintf(stderr, "close rc %d\n", rc); bad = 1; }
    for (int i = 0; i < NTHREADS; i++) pthread_join(th[i], NULL);
    /* After close, the plane and level handles are gone too. */
    wr_level_info li = {sizeof li};
    wr_level lv = 0;
    if (wr_level_info_get(level0, &li) != WR_ERR_HANDLE || wr_level_get(plane, 0, &lv) != WR_ERR_HANDLE) {
        fprintf(stderr, "plane/level handle still valid after close\n");
        bad = 1;
    }
    printf("ok calls %ld, handle errors after close %ld\n", ok_calls, handle_errs);
    if (bad) { fprintf(stderr, "FAIL\n"); return 1; }
    printf("OK\n");
    return 0;
}
