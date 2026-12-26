// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#include "memory.h"
#import <mach/mach.h>
#import <mach/mach_vm.h>

static int validRange(uint64_t address, uint32_t length, const void *buffer) {
    return length <= 16U * 1024U * 1024U &&
        (!length || (address && buffer && address <= UINT64_MAX - length));
}
int vcom_memory_read(uint64_t address, void *output, uint32_t length) {
    if (!validRange(address, length, output)) return KERN_INVALID_ARGUMENT;
    if (!length) return KERN_SUCCESS;
    mach_vm_size_t copied = 0;
    kern_return_t status = mach_vm_read_overwrite(mach_task_self(),
        (mach_vm_address_t)address, (mach_vm_size_t)length,
        (mach_vm_address_t)output, &copied);
    if (status == KERN_SUCCESS && copied != length) return KERN_FAILURE;
    return status;
}
int vcom_memory_write(uint64_t address, const void *input, uint32_t length) {
    if (!validRange(address, length, input)) return KERN_INVALID_ARGUMENT;
    if (!length) return KERN_SUCCESS;
    return mach_vm_write(mach_task_self(), (mach_vm_address_t)address,
        (vm_offset_t)input, (mach_msg_type_number_t)length);
}
