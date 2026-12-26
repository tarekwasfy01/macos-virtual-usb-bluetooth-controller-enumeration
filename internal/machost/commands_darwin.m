// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#import "commands_darwin.h"
#import "devices_darwin.h"
#import <IOUSBHost/IOUSBHostControllerInterfaceHelpers.h>
#include <stdlib.h>

BOOL vcom_host_frame(uint64_t epoch, uint64_t now,
                     mach_timebase_info_data_t timebase,
                     uint64_t *frame, uint64_t *timestamp) {
    if (!frame || !timestamp || !timebase.numer || !timebase.denom || now < epoch) return NO;
    // Wide arithmetic avoids overflow after long uptimes or on non-1:1 clocks.
    __uint128_t nanoseconds = (__uint128_t)(now - epoch) * timebase.numer / timebase.denom;
    __uint128_t frames = nanoseconds / 1000000;
    if (frames > UINT64_MAX) return NO;
    *frame = (uint64_t)frames;
    *timestamp = epoch + (uint64_t)(frames * 1000000 * timebase.denom / timebase.numer);
    return YES;
}

static BOOL rejectCommand(IOUSBHostControllerInterface *host,
                          const IOUSBHostCIMessage *command,
                          IOUSBHostCIMessageStatus status,
                          VCOMHostDeviceRegistry *devices, NSError **error) {
    [devices reportRejectedCommand:command status:status];
    IOUSBHostCIMessage response = *command;
    response.control &= ~IOUSBHostCIMessageControlStatus;
    response.control |= IOUSBHostCIMessageControlValid | IOUSBHostCIMessageControlNoResponse |
        (status << IOUSBHostCIMessageControlStatusPhase);
    return [host enqueueInterrupt:&response error:error];
}

static BOOL respondPortCommand(IOUSBHostCIPortStateMachine *port,
                               const IOUSBHostCIMessage *command,
                               IOUSBHostCIMessageStatus status,
                               VCOMHostDeviceRegistry *devices, NSError **error) {
    if (status != IOUSBHostCIMessageStatusSuccess)
        [devices reportRejectedCommand:command status:status];
    BOOL responded = [port respondToCommand:command status:status error:error];
    if (getenv("VCOM_USBIP_TRACE_CI")) NSLog(@"VCOM port response type=%u port=%lu status=%u responded=%d connected=%d powered=%d state=%lu link=%lu portStatus=%08x error=%@",
        (unsigned)IOUSBHostCIMessageTypeFromMessage(command), (unsigned long)port.portNumber,
        (unsigned)status, responded, port.connected, port.powered,
        (unsigned long)port.portState, (unsigned long)port.linkState,
        (unsigned)port.portStatus, error ? *error : nil);
    return responded;
}

BOOL vcom_host_command(IOUSBHostControllerInterface *host,
                       const IOUSBHostCIMessage *command,
                       uint64_t epoch, uint64_t now,
                       mach_timebase_info_data_t timebase, NSError **error) {
    return vcom_host_command_with_devices(host, command, epoch, now, timebase, nil, error);
}

BOOL vcom_host_command_with_devices(IOUSBHostControllerInterface *host,
                       const IOUSBHostCIMessage *command,
                       uint64_t epoch, uint64_t now,
                       mach_timebase_info_data_t timebase,
                       VCOMHostDeviceRegistry *devices, NSError **error) {
    NSDictionary *byPort = devices ? @{@1: devices} : @{};
    NSDictionary *byAddress = devices ? @{@1: devices} : @{};
    return vcom_host_command_with_registries(host, command, epoch, now, timebase,
                                              1, byPort, byAddress, error);
}

BOOL vcom_host_command_with_registries(IOUSBHostControllerInterface *host,
                       const IOUSBHostCIMessage *command,
                       uint64_t epoch, uint64_t now,
                       mach_timebase_info_data_t timebase,
                       NSUInteger portCount,
                       NSDictionary<NSNumber *, VCOMHostDeviceRegistry *> *byPort,
                       NSDictionary<NSNumber *, VCOMHostDeviceRegistry *> *byAddress,
                       NSError **error) {
    if (!host || !command) return NO;
    if (portCount == 0 || portCount > 15) {
        if (error) *error = [NSError errorWithDomain:@"VCOMHostCommand" code:2
            userInfo:@{NSLocalizedDescriptionKey: @"Controller root-port count must be between 1 and 15"}];
        return NO;
    }
    IOUSBHostCIMessageType type = IOUSBHostCIMessageTypeFromMessage(command);
    if (!(command->control & IOUSBHostCIMessageControlValid) ||
        (command->control & IOUSBHostCIMessageControlNoResponse) ||
        type < IOUSBHostCIMessageTypeCommandMin || type > IOUSBHostCIMessageTypeCommandMax) {
        if (error) *error = [NSError errorWithDomain:@"VCOMHostCommand" code:1
            userInfo:@{NSLocalizedDescriptionKey: @"Invalid host controller command framing"}];
        return NO;
    }
    VCOMHostDeviceRegistry *devices = nil;
    if (type == IOUSBHostCIMessageTypeDeviceCreate) {
        NSUInteger rootPort = (command->data0 & IOUSBHostCIDeviceCreateCommandData0RootPort) >>
            IOUSBHostCIDeviceCreateCommandData0RootPortPhase;
        devices = byPort[@(rootPort)];
        if (!devices) return rejectCommand(host, command, IOUSBHostCIMessageStatusOffline, nil, error);
        return [devices handleCommand:command error:error];
    }
    if (type >= IOUSBHostCIMessageTypeDeviceDestroy && type <= IOUSBHostCIMessageTypeEndpointSetNextTransfer) {
        NSUInteger address = (command->data0 & IOUSBHostCICommandMessageData0DeviceAddress) >>
            IOUSBHostCICommandMessageData0DeviceAddressPhase;
        devices = byAddress[@(address)];
        if (!devices) return rejectCommand(host, command, IOUSBHostCIMessageStatusOffline, nil, error);
        return [devices handleCommand:command error:error];
    }
    if (type >= IOUSBHostCIMessageTypePortPowerOn && type <= IOUSBHostCIMessageTypePortStatus) {
        NSUInteger rootPort = (command->data0 & IOUSBHostCICommandMessageData0RootPort) >>
            IOUSBHostCICommandMessageData0RootPortPhase;
        devices = byPort[@(rootPort)];
    }
    if (type >= IOUSBHostCIMessageTypeControllerPowerOn &&
        type <= IOUSBHostCIMessageTypeControllerFrameNumber) {
        IOUSBHostCIControllerStateMachine *machine = host.controllerStateMachine;
        if (!machine || ![machine inspectCommand:command error:error])
            return rejectCommand(host, command, IOUSBHostCIMessageStatusNotPermitted, devices, error);
        if (type == IOUSBHostCIMessageTypeControllerPowerOff) {
            for (NSUInteger number = 1; number <= portCount; number++) {
                IOUSBHostCIPortStateMachine *port = [host getPortStateMachineForPort:number error:error];
                VCOMHostDeviceRegistry *portDevices = byPort[@(number)];
                if (!port || (portDevices && portDevices.deviceCount != 0))
                    return [machine respondToCommand:command status:IOUSBHostCIMessageStatusNotPermitted error:error];
                // ControllerPowerOff is the final shutdown handshake. A
                // disconnected, empty UserHCI port may still be powered, so
                // explicitly transition it to Off before acknowledging the
                // controller command.
                port.connected = NO;
                port.powered = NO;
                if (port.portState != IOUSBHostCIPortStateOff)
                    return [machine respondToCommand:command status:IOUSBHostCIMessageStatusNotPermitted error:error];
            }
        }
        if (type == IOUSBHostCIMessageTypeControllerFrameNumber) {
            uint64_t frame, timestamp;
            if (!vcom_host_frame(epoch, now, timebase, &frame, &timestamp))
                return [machine respondToCommand:command status:IOUSBHostCIMessageStatusError error:error];
            if (getenv("VCOM_USBIP_TRACE_AUDIO"))
                NSLog(@"VCOM USB frame request frame=%llu timestamp=%llu",
                      (unsigned long long)frame, (unsigned long long)timestamp);
            return [machine respondToCommand:command status:IOUSBHostCIMessageStatusSuccess
                frame:frame timestamp:timestamp error:error];
        }
        // Device and endpoint commands are routed above to their per-device
        // registries; controller-level transitions stay centralized here.
        return [machine respondToCommand:command status:IOUSBHostCIMessageStatusSuccess error:error];
    }
    if (type >= IOUSBHostCIMessageTypePortPowerOn && type <= IOUSBHostCIMessageTypePortStatus) {
        NSUInteger rootPort = (command->data0 & IOUSBHostCICommandMessageData0RootPort) >>
            IOUSBHostCICommandMessageData0RootPortPhase;
        IOUSBHostCIPortStateMachine *port = [host getPortStateMachineForPort:rootPort error:error];
        if (!port) return rejectCommand(host, command, IOUSBHostCIMessageStatusBadArgument, devices, error);
        if (![port inspectCommand:command error:error])
            return rejectCommand(host, command, IOUSBHostCIMessageStatusNotPermitted, devices, error);
        switch (type) {
            case IOUSBHostCIMessageTypePortPowerOn:
                port.powered = YES;
                if (devices && devices.profile) port.connected = YES;
                break;
            case IOUSBHostCIMessageTypePortPowerOff:
                if (devices.deviceCount != 0)
                    return respondPortCommand(port, command, IOUSBHostCIMessageStatusNotPermitted, devices, error);
                port.connected = NO;
                port.powered = NO;
                break;
            case IOUSBHostCIMessageTypePortReset:
                if (!devices.profile || !port.connected ||
                    ![port updateLinkState:IOUSBHostCILinkStateU0
                                     speed:(IOUSBHostCIDeviceSpeed)devices.profile.hostControllerSpeed
                    inhibitLinkStateChange:NO error:error])
                    return respondPortCommand(port, command, IOUSBHostCIMessageStatusOffline, devices, error);
                break;
            case IOUSBHostCIMessageTypePortResume:
                if (!devices.profile || !port.connected)
                    return respondPortCommand(port, command, IOUSBHostCIMessageStatusOffline, devices, error);
                if (devices.deviceCount && !devices.devicePaused)
                    return respondPortCommand(port, command, IOUSBHostCIMessageStatusNotPermitted, devices, error);
                if (![port updateLinkState:IOUSBHostCILinkStateU0
                                     speed:(IOUSBHostCIDeviceSpeed)devices.profile.hostControllerSpeed
                    inhibitLinkStateChange:NO error:error])
                    return respondPortCommand(port, command, IOUSBHostCIMessageStatusOffline, devices, error);
                break;
            case IOUSBHostCIMessageTypePortSuspend:
                if (!devices.profile || !port.connected)
                    return respondPortCommand(port, command, IOUSBHostCIMessageStatusOffline, devices, error);
                if (devices.deviceCount && !devices.devicePaused)
                    return respondPortCommand(port, command, IOUSBHostCIMessageStatusNotPermitted, devices, error);
                if (![port updateLinkState:IOUSBHostCILinkStateU3
                                     speed:(IOUSBHostCIDeviceSpeed)devices.profile.hostControllerSpeed
                    inhibitLinkStateChange:NO error:error])
                    return respondPortCommand(port, command, IOUSBHostCIMessageStatusError, devices, error);
                break;
            case IOUSBHostCIMessageTypePortDisable:
                if (devices.deviceCount && !devices.devicePaused)
                    return respondPortCommand(port, command, IOUSBHostCIMessageStatusNotPermitted, devices, error);
                if (![port updateLinkState:IOUSBHostCILinkStateDisabled
                                     speed:(IOUSBHostCIDeviceSpeed)(devices.profile ? devices.profile.hostControllerSpeed : IOUSBHostCIDeviceSpeedNone)
                    inhibitLinkStateChange:NO error:error])
                    return respondPortCommand(port, command, IOUSBHostCIMessageStatusError, devices, error);
                break;
            case IOUSBHostCIMessageTypePortStatus:
                // The SDK requires a status poll to refresh the link fields
                // returned by portStatus. A synthetic connected profile has a
                // known speed; preserve the current link state (for example
                // U3 after suspend) while refreshing its reported speed.
                if (devices.profile && port.connected &&
                    ![port updateLinkState:port.linkState
                                     speed:(IOUSBHostCIDeviceSpeed)devices.profile.hostControllerSpeed
                    inhibitLinkStateChange:NO error:error])
                    return respondPortCommand(port, command, IOUSBHostCIMessageStatusError, devices, error);
                break;
            default:
                return respondPortCommand(port, command, IOUSBHostCIMessageStatusOffline, devices, error);
        }
        return respondPortCommand(port, command, IOUSBHostCIMessageStatusSuccess, devices, error);
    }
    // Unknown commands fail explicitly after all controller, port, device and
    // endpoint message classes have been considered.
    return rejectCommand(host, command, IOUSBHostCIMessageStatusOffline, devices, error);
}
