// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#ifndef VCOM_NATIVE_MEMORY_H
#define VCOM_NATIVE_MEMORY_H
#include <stdint.h>
// Synchronous copies in this process only. No address or caller pointer is
// retained. Returns a Mach kern_return_t as int; zero means the full copy passed.
int vcom_memory_read(uint64_t address, void *output, uint32_t length);
int vcom_memory_write(uint64_t address, const void *input, uint32_t length);
#endif
