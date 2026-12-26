// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#ifndef VCOM_HOST_COMMANDS_H
#define VCOM_HOST_COMMANDS_H
#import <IOUSBHost/IOUSBHost.h>
#include <mach/mach_time.h>

@class VCOMHostDeviceRegistry;

// Disconnected, single-root-port backend only. Call on the controller's serial
// queue. Device/endpoint commands are rejected; this does not attach devices.
BOOL vcom_host_command(IOUSBHostControllerInterface *host,
                       const IOUSBHostCIMessage *command,
                       uint64_t epoch, uint64_t now,
                       mach_timebase_info_data_t timebase, NSError **error);
// Optional device registry for a future connected controller. Caller must keep
// the registry and host alive and serialize all calls on the host queue.
BOOL vcom_host_command_with_devices(IOUSBHostControllerInterface *host,
                       const IOUSBHostCIMessage *command,
                       uint64_t epoch, uint64_t now,
                       mach_timebase_info_data_t timebase,
                       VCOMHostDeviceRegistry *devices, NSError **error);
// Multi-device router. Registries are keyed by root port and local USB device
// address; all access remains serialized on the controller queue.
BOOL vcom_host_command_with_registries(IOUSBHostControllerInterface *host,
                       const IOUSBHostCIMessage *command,
                       uint64_t epoch, uint64_t now,
                       mach_timebase_info_data_t timebase,
                       NSUInteger portCount,
                       NSDictionary<NSNumber *, VCOMHostDeviceRegistry *> *byPort,
                       NSDictionary<NSNumber *, VCOMHostDeviceRegistry *> *byAddress,
                       NSError **error);
// Frame timestamp is in mach_absolute_time ticks at the start of a 1ms frame.
BOOL vcom_host_frame(uint64_t epoch, uint64_t now,
                     mach_timebase_info_data_t timebase,
                     uint64_t *frame, uint64_t *timestamp);
#endif
