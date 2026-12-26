// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#ifndef VCOM_MAC_HOST_H
#define VCOM_MAC_HOST_H
#include <stddef.h>
#include <stdint.h>
#include <dispatch/dispatch.h>
#ifdef __cplusplus
extern "C" {
#endif
// Returns 0 if controller creation succeeded, 2 if unavailable, -1 on an
// internal error. output is malloc-owned JSON; the caller must free it.
// No device is attached; the temporary controller is destroyed before return.
int vcom_host_probe(char **output);
// Persistent experimental virtual-host runtime. Profile byte arrays are copied
// before return. The returned opaque handle owns controller/profile/registry.
// Start may fail when Apple entitlement/provisioning disallows host creation.
int vcom_host_runtime_start(const uint8_t *device_descriptor, size_t device_length,
                            const uint8_t *configuration_descriptor, size_t configuration_length,
                            uint32_t usbip_speed, uint32_t port_count, uintptr_t go_handle,
                            void **runtime, char **error_json);
int vcom_host_runtime_add_device(void *runtime,
                            const uint8_t *device_descriptor, size_t device_length,
                            const uint8_t *configuration_descriptor, size_t configuration_length,
                            uint32_t usbip_speed, uint8_t root_port, uint8_t device_address,
                            uintptr_t go_handle, char **error_json);
int vcom_host_runtime_connect_port(void *runtime, uint8_t root_port);
int vcom_host_runtime_connect_ports(void *runtime, const uint8_t *root_ports, size_t count);
// Schedule a Go closure on the same serial queue used for Apple controller
// callbacks. The handle is an opaque runtime/cgo.Handle value.
int vcom_host_runtime_dispatch(void *runtime, uintptr_t go_handle);
void *vcom_host_runtime_registry(void *runtime);
void *vcom_host_runtime_registry_for_port(void *runtime, uint8_t root_port);
int vcom_host_runtime_respond_endpoint_command(void *runtime, uint8_t root_port, uint8_t endpoint,
    uint64_t generation, uint32_t control, uint32_t data0, uint64_t data1);
int vcom_host_runtime_respond_device_command(void *runtime,
    uint32_t control, uint32_t data0, uint64_t data1);
// Signal a physical-style detach on the synthetic root port and wait for
// host-side endpoint/device destroy commands before tearing down the session.
int vcom_host_runtime_disconnect(void *runtime);
int vcom_host_runtime_disconnect_port(void *runtime, uint8_t root_port);
// Stop is synchronous and must be called off the controller callback queue.
int vcom_host_runtime_stop(void *runtime);
void goVCOMEndpointReady(uintptr_t go_handle, uint8_t endpoint, uint64_t generation);
int goVCOMEndpointCommand(uintptr_t go_handle, uint8_t endpoint, uint64_t generation,
                          uint32_t control, uint32_t data0, uint64_t data1);
int goVCOMDeviceCommand(uintptr_t go_handle, uint32_t control, uint32_t data0, uint64_t data1);
void goVCOMNativeEvent(uintptr_t go_handle, uint32_t event, uint32_t detail);
void goVCOMRunDispatch(uintptr_t go_handle);
#ifdef __cplusplus
}
#endif
#endif
