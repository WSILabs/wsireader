// guard.h: libjxl calls with its C++ exceptions caught (#161).

#ifndef WSI_JXL_GUARD_H
#define WSI_JXL_GUARD_H

#include <jxl/decode.h>

#ifdef __cplusplus
extern "C" {
#endif

// What wsi_jxl_process_input caught.
enum {
    WSI_JXL_THREW_NONE = 0,
    WSI_JXL_THREW_BAD_ALLOC = 1, // std::bad_alloc: an allocation failed
    WSI_JXL_THREW_OTHER = 2      // another exception
};

// wsi_jxl_process_input is JxlDecoderProcessInput. When libjxl throws, it
// returns JXL_DEC_ERROR and sets *threw to what it caught; otherwise *threw
// is left alone.
JxlDecoderStatus wsi_jxl_process_input(JxlDecoder *dec, int *threw);

#ifdef __cplusplus
}
#endif

#endif
