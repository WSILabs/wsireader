//go:build cgo && !nocgo && !nojxl

// guard.cpp: libjxl calls with its C++ exceptions caught (#161).
//
// libjxl allocates some structures with std::vector, outside its memory
// manager. When such an allocation fails, operator new throws
// std::bad_alloc, and libjxl doesn't catch it. Through cgo the exception
// would reach no handler and end the process. Here it is caught before it
// leaves C++.

#include <new>

#include "guard.h"

JxlDecoderStatus wsi_jxl_process_input(JxlDecoder *dec, int *threw) {
    try {
        return JxlDecoderProcessInput(dec);
    } catch (const std::bad_alloc &) {
        *threw = WSI_JXL_THREW_BAD_ALLOC;
    } catch (...) {
        *threw = WSI_JXL_THREW_OTHER;
    }
    return JXL_DEC_ERROR;
}
