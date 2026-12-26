// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#ifndef VCOM_QUEUE_NATIVE_H
#define VCOM_QUEUE_NATIVE_H
#include "transfer.h"
#ifdef __cplusplus
extern "C" {
#endif

// The registry is caller-owned. Both functions must run on its controller's
// serial queue, with the registry/controller alive throughout the call. They
// neither create a controller nor retain the registry or native message pointer.
// Returns 0 on success, 1 if unavailable or rejected. Capture returns a value
// copy and the current native message address; it does not transfer ownership.
int vcom_native_queue_capture(void *registry, uint8_t endpoint, uint64_t generation,
                             vcom_transfer_message *output, uint64_t *address);

enum {
 VCOM_COMPLETION_SUCCESS = 0, VCOM_COMPLETION_TRANSACTION,
 VCOM_COMPLETION_STALL, VCOM_COMPLETION_TIMEOUT, VCOM_COMPLETION_OFFLINE,
 VCOM_COMPLETION_PROTOCOL, VCOM_COMPLETION_OVERRUN, VCOM_COMPLETION_RESOURCES,
 VCOM_COMPLETION_ARGUMENT, VCOM_COMPLETION_ENDPOINT_STOPPED
};
uint32_t vcom_native_completion_status(int kind);
// Revalidates
// generation, active state, current pointer and every copied message field
// before calling the registry's native completion guard. Setup, Normal and
// Status stages are accepted; Link traversal is owned by Apple's state machine.
int vcom_native_queue_complete(void *registry, uint8_t endpoint, uint64_t generation,
                              uint64_t address, vcom_transfer_message expected,
                              uint32_t actual, int kind);
#ifdef __cplusplus
}
#endif
#endif
