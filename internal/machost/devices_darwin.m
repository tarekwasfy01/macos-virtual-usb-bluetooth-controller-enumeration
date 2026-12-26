// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#import "devices_darwin.h"
#import <IOUSBHost/IOUSBHostControllerInterfaceHelpers.h>
#import <mach/mach_vm.h>
#include <string.h>
#include <stdio.h>

static BOOL copyBytes(uint64_t address, void *output, size_t length) {
    mach_vm_size_t copied = 0;
    if (!address || address > UINT64_MAX - length) return NO;
    return mach_vm_read_overwrite(mach_task_self(), address, length,
        (mach_vm_address_t)output, &copied) == KERN_SUCCESS && copied == length;
}

// Device/endpoint commands carry virtual descriptor addresses. Read them via
// Mach so malformed/unmapped addresses fail instead of crashing the importer.
static NSData *endpointDescriptor(uint64_t address) {
    uint8_t header[4];
    if (!copyBytes(address, header, sizeof(header))) return nil;
    size_t length;
    if (header[1] == 5 && (header[0] == 7 || header[0] == 9)) length = header[0];
    else if (header[1] == 2 && header[0] == 9) length = header[2] | (header[3] << 8);
    else return nil;
    if (length < 7 || length > 4096) return nil;
    NSMutableData *data = [NSMutableData dataWithLength:length];
    if (!copyBytes(address, data.mutableBytes, length)) return nil;
    const uint8_t *bytes = data.bytes;
    NSData *found = nil;
    for (size_t offset = 0; offset < length;) {
        if (length - offset < 2 || bytes[offset] < 2 || bytes[offset] > length - offset) return nil;
        if (bytes[offset + 1] == 5) {
            uint8_t size = bytes[offset];
            if (found || (size != 7 && size != 9) ||
                (size == 9 && (bytes[offset + 3] & 3) != 1)) return nil;
            uint8_t standard[7];
            memcpy(standard, bytes + offset, sizeof(standard));
            standard[0] = sizeof(standard);
            found = [NSData dataWithBytes:standard length:sizeof(standard)];
        }
        offset += bytes[offset];
    }
    return found;
}

// A new USB device initially exposes endpoint zero using the packet size from
// the controller's default-speed profile (8 bytes at full speed). After the
// first device-descriptor read, the host may update EP0 to the size reported by
// the imported device. Accept only USB-spec EP0 descriptors here; the later
// EndpointUpdate path still checks against the imported descriptor exactly.
static BOOL validInitialEndpointZero(NSData *descriptor, uint32_t speed) {
    if (descriptor.length != 7) return NO;
    const uint8_t *d = descriptor.bytes;
    uint16_t packet = d[4] | ((uint16_t)d[5] << 8);
    if (d[0] != 7 || d[1] != 5 || d[2] != 0 || d[3] != 0 || d[6] != 0)
        return NO;
    if (speed == 1) return packet == 8;
    if (speed == 2) return packet == 8 || packet == 16 || packet == 32 || packet == 64;
    if (speed == 3) return packet == 64;
    return NO;
}

// DeviceUpdate carries a descriptor address from the kernel. Accept updates
// only when they describe the imported device we already advertised; silently
// succeeding on a different descriptor would make the state machine expose a
// profile that the USB/IP bridge cannot serve.
static BOOL profileDescriptor(uint64_t address, VCOMUSBDeviceProfile *profile) {
    uint8_t header[4] = {0};
    if (!profile || !copyBytes(address, header, sizeof(header))) return NO;
    size_t length = 0;
    if (header[1] == 1 && header[0] == 18) length = 18;
    else if (header[1] == 2 && header[0] == 9) {
        length = (size_t)header[2] | ((size_t)header[3] << 8);
        if (length < 9 || length > 65535) return NO;
    } else {
        return NO;
    }
    NSMutableData *candidate = [NSMutableData dataWithLength:length];
    if (!copyBytes(address, candidate.mutableBytes, length)) return NO;
    NSData *expected = header[1] == 1 ? profile.deviceDescriptor : profile.configurationDescriptor;
    return [expected isEqualToData:candidate];
}

@implementation VCOMHostDeviceRegistry {
    __unsafe_unretained IOUSBHostControllerInterface *_host;
    VCOMUSBDeviceProfile *_profile;
    NSUInteger _rootPort;
    NSUInteger _deviceAddress;
    IOUSBHostCIDeviceStateMachine *_device;
    NSMutableDictionary<NSNumber *, IOUSBHostCIEndpointStateMachine *> *_endpoints;
    NSDictionary<NSNumber *, NSArray<NSData *> *> *_descriptors;
    NSMutableDictionary<NSNumber *, NSNumber *> *_generations;
    uint64_t _nextGeneration;
    void (^_endpointReady)(NSUInteger, uint64_t);
    NSInteger (^_endpointCommand)(IOUSBHostCIMessage, NSUInteger, uint64_t);
    BOOL (^_deviceCommand)(IOUSBHostCIMessage);
    void (^_nativeEvent)(NSUInteger, NSUInteger);
}
- (instancetype)initWithHost:(IOUSBHostControllerInterface *)host profile:(VCOMUSBDeviceProfile *)profile {
    return [self initWithHost:host profile:profile rootPort:1 deviceAddress:1];
}
- (instancetype)initWithHost:(IOUSBHostControllerInterface *)host profile:(VCOMUSBDeviceProfile *)profile
                    rootPort:(NSUInteger)rootPort deviceAddress:(NSUInteger)deviceAddress {
 NSArray<NSData *> *descriptors = profile.endpointDescriptors;
    if (!(self = [super init])) return nil;
    _host = host;
#if !__has_feature(objc_arc)
    _profile = [profile retain];
#else
    _profile = profile;
#endif
    NSMutableDictionary<NSNumber *, NSMutableArray<NSData *> *> *allowed = [NSMutableDictionary dictionary];
    BOOL valid = host != nil && rootPort > 0 && rootPort <= 15 && deviceAddress > 0 && deviceAddress <= 127;
    _rootPort = rootPort;
    _deviceAddress = deviceAddress;
    for (NSData *data in descriptors) {
        if (data.length != 7) { valid = NO; break; }
        const uint8_t *d = data.bytes;
        NSNumber *key = @(d[2]);
        uint16_t packet = d[4] | (d[5] << 8);
        if (d[0] != 7 || d[1] != 5 || (d[2] & 0x70)) { valid = NO; break; }
        if (d[2] == 0) {
            if (d[3] != 0 || (packet != 8 && packet != 16 && packet != 32 && packet != 64)) valid = NO;
        } else if (!(d[2] & 0xf)) { valid = NO; }
        else if ((d[3] & 3) == 2) {
            if (d[3] != 2 || !((profile.usbIPSpeed == 3 && packet == 512) ||
                ((profile.usbIPSpeed == 1 || profile.usbIPSpeed == 2) &&
                 (packet == 8 || packet == 16 || packet == 32 || packet == 64)))) valid = NO;
        } else if ((d[3] & 3) == 3) {
            if (d[3] != 3 || packet == 0 || packet > 1024 || d[6] == 0) valid = NO;
        } else if ((d[3] & 3) == 1) {
            uint16_t payload = packet & 0x7ff, mult = (packet >> 11) & 3;
            if ((d[3] & 0xc0) || profile.usbIPSpeed == 1 || payload == 0 || payload > 1024 ||
                d[6] == 0 || (profile.usbIPSpeed == 2 && (packet != payload || payload > 1023 || d[6] > 16)) ||
                (profile.usbIPSpeed == 3 && ((packet & 0xe000) || mult == 3 || d[6] > 16))) valid = NO;
        } else valid = NO;
        if (!valid) break;
        NSMutableArray *variants = allowed[key];
        if (!variants) { variants = [NSMutableArray array]; allowed[key] = variants; }
        NSData *copy = [NSData dataWithData:data];
        // Different alternate settings may legally reuse an identical endpoint
        // descriptor. Keep one allowlist entry while preserving their routing
        // through the original full configuration descriptor.
        if (![variants containsObject:copy]) [variants addObject:copy];
    }
    if (!valid || !profile || allowed[@0].count != 1) {
#if !__has_feature(objc_arc)
        [self release];
#endif
        return nil;
    }
    NSMutableDictionary *immutableAllowed = [NSMutableDictionary dictionary];
    for (NSNumber *key in allowed) immutableAllowed[key] = [allowed[key] copy];
    _descriptors = [immutableAllowed copy];
    _endpoints = [NSMutableDictionary new];
    _generations = [NSMutableDictionary new];
    return self;
}
#if !__has_feature(objc_arc)
- (void)dealloc { [_device release]; [_profile release]; [_endpoints release]; [_descriptors release]; [_generations release]; [_endpointReady release]; [_endpointCommand release]; [_deviceCommand release]; [_nativeEvent release]; [super dealloc]; }
#endif
- (BOOL)setEndpointReadyHandler:(void (^)(NSUInteger, uint64_t))handler {
    if (_endpoints.count) return NO;
    void (^replacement)(NSUInteger, uint64_t) = [handler copy];
#if !__has_feature(objc_arc)
    [_endpointReady release];
#endif
    _endpointReady = replacement;
    return YES;
}
- (BOOL)setEndpointCommandHandler:(NSInteger (^)(IOUSBHostCIMessage, NSUInteger, uint64_t))handler {
    if (_endpoints.count) return NO;
    NSInteger (^replacement)(IOUSBHostCIMessage, NSUInteger, uint64_t)=[handler copy];
#if !__has_feature(objc_arc)
    [_endpointCommand release];
#endif
    _endpointCommand=replacement;
    return YES;
}
- (BOOL)setDeviceCommandHandler:(BOOL (^)(IOUSBHostCIMessage))handler {
    if (_endpoints.count) return NO;
    BOOL (^replacement)(IOUSBHostCIMessage) = [handler copy];
#if !__has_feature(objc_arc)
    [_deviceCommand release];
#endif
    _deviceCommand = replacement;
    return YES;
}
- (BOOL)setNativeEventHandler:(void (^)(NSUInteger, NSUInteger))handler {
    if (_endpoints.count || _device) return NO;
    void (^replacement)(NSUInteger, NSUInteger) = [handler copy];
#if !__has_feature(objc_arc)
    [_nativeEvent release];
#endif
    _nativeEvent = replacement;
    return YES;
}
- (uint64_t)generationForEndpoint:(NSUInteger)endpoint { return [_generations[@(endpoint)] unsignedLongLongValue]; }
- (BOOL)handleDoorbell:(IOUSBHostCIDoorbell)doorbell error:(NSError **)error {
    NSUInteger address = (doorbell & IOUSBHostCIDoorbellDeviceAddress) >> IOUSBHostCIDoorbellDeviceAddressPhase;
    NSUInteger endpoint = (doorbell & IOUSBHostCIDoorbellEndpointAddress) >> IOUSBHostCIDoorbellEndpointAddressPhase;
    if (!_endpointReady || !_device || _device.deviceState != IOUSBHostCIDeviceStateActive ||
        address != _deviceAddress || (doorbell & IOUSBHostCIDoorbellStreamID)) return NO;
    IOUSBHostCIEndpointStateMachine *machine = _endpoints[@(endpoint)];
    uint64_t generation = [self generationForEndpoint:endpoint];
    BOOL traceSCO = (endpoint & 0x0f) == 3 && getenv("VCOM_USBIP_TRACE_AUDIO") != NULL;
    if (traceSCO && (!machine || !generation))
        NSLog(@"VCOM SCO doorbell without endpoint address=%lu endpoint=%lu generation=%llu",
              (unsigned long)address, (unsigned long)endpoint, (unsigned long long)generation);
    if (!machine || !generation) return NO;
    BOOL traceEP0 = endpoint == 0 && getenv("VCOM_USBIP_TRACE_CI") != NULL;
    if (traceEP0) NSLog(@"VCOM EP0 doorbell begin value=%08x state=%lu", doorbell,
                        (unsigned long)machine.endpointState);
    if (![machine processDoorbell:doorbell error:error]) {
        if (traceSCO) NSLog(@"VCOM SCO doorbell rejected endpoint=%lu state=%lu error=%@",
            (unsigned long)endpoint, (unsigned long)machine.endpointState, error ? *error : nil);
        if (traceEP0) NSLog(@"VCOM EP0 doorbell rejected value=%08x error=%@", doorbell,
                            error ? *error : nil);
        return NO;
    }
    if (traceEP0) {
        const IOUSBHostCIMessage *current = machine.currentTransferMessage;
        uint32_t control = current ? current->control : 0;
        NSLog(@"VCOM EP0 doorbell advanced state=%lu current=%p control=%08x valid=%d type=%u",
              (unsigned long)machine.endpointState, current, control,
              (control & IOUSBHostCIMessageControlValid) != 0,
              (unsigned)((control & IOUSBHostCIMessageControlType) >> IOUSBHostCIMessageControlTypePhase));
    }
    if (machine.endpointState == IOUSBHostCIEndpointStateActive) _endpointReady(endpoint, generation);
    return YES;
}
- (BOOL)captureEndpoint:(NSUInteger)endpoint generation:(uint64_t)generation
                message:(IOUSBHostCIMessage *)message address:(uint64_t *)address error:(NSError **)error {
    if (!message || !address) return NO;
    IOUSBHostCIEndpointStateMachine *machine = _endpoints[@(endpoint)];
    if (!_endpointReady || !generation || generation != [self generationForEndpoint:endpoint] ||
        !machine || !_device || _device.deviceState != IOUSBHostCIDeviceStateActive ||
        machine.endpointState != IOUSBHostCIEndpointStateActive) {
        if (endpoint == 0 && getenv("VCOM_USBIP_TRACE_CI") != NULL)
            NSLog(@"VCOM EP0 capture unavailable ready=%d generation=%llu expected=%llu machine=%d device=%d deviceState=%lu endpointState=%lu",
                  _endpointReady != nil, (unsigned long long)generation,
                  (unsigned long long)[self generationForEndpoint:endpoint], machine != nil, _device != nil,
                  (unsigned long)(_device ? _device.deviceState : 0),
                  (unsigned long)(machine ? machine.endpointState : 0));
        return NO;
    }
    const IOUSBHostCIMessage *current = machine.currentTransferMessage;
    if (!current || !copyBytes((uint64_t)(uintptr_t)current, message, sizeof(*message)) ||
        !(message->control & IOUSBHostCIMessageControlValid)) {
        if (endpoint == 0 && getenv("VCOM_USBIP_TRACE_CI") != NULL)
            NSLog(@"VCOM EP0 no valid current transfer pointer=%p control=%08x", current,
                  current ? current->control : 0);
        return NO;
    }
    *address = (uint64_t)(uintptr_t)current;
    return YES;
}
- (BOOL)completeEndpoint:(NSUInteger)endpoint generation:(uint64_t)generation
                message:(const IOUSBHostCIMessage *)message expected:(IOUSBHostCIMessage)expected
                 status:(IOUSBHostCIMessageStatus)status
                 length:(NSUInteger)length error:(NSError **)error {
    IOUSBHostCIEndpointStateMachine *machine = _endpoints[@(endpoint)];
    // Check ownership and pointer identity before reading any transfer memory.
    if (!_endpointReady || !generation || generation != [self generationForEndpoint:endpoint] ||
        !machine || !_device || _device.deviceState != IOUSBHostCIDeviceStateActive ||
        machine.endpointState != IOUSBHostCIEndpointStateActive || !message ||
        message != machine.currentTransferMessage) return NO;
    // The pointer/state check above proves this is the current native message;
    // compare against the detached snapshot here, in the same queue operation,
    // rather than recapturing/copying the message through a second native call.
    if (message->control != expected.control || message->data0 != expected.data0 ||
        message->data1 != expected.data1) return NO;
    if (!(message->control & IOUSBHostCIMessageControlValid) ||
        (message->control & IOUSBHostCIMessageControlNoResponse) ||
        status < IOUSBHostCIMessageStatusSuccess || status > IOUSBHostCIMessageStatusError) return NO;
    IOUSBHostCIMessageType type = IOUSBHostCIMessageTypeFromMessage(message);
    if (type == IOUSBHostCIMessageTypeNormalTransfer || type == IOUSBHostCIMessageTypeIsochronousTransfer) {
        if (type == IOUSBHostCIMessageTypeIsochronousTransfer &&
            (message->control & ~(IOUSBHostCIMessageControlType|IOUSBHostCIMessageControlValid|
                                  IOUSBHostCIMessageControlNoResponse|IOUSBHostCIIsochronousTransferControlFrameNumber|
                                  IOUSBHostCIIsochronousTransferControlASAP))) return NO;
        if (length > (message->data0 & IOUSBHostCINormalTransferData0Length)) return NO;
    } else if (type != IOUSBHostCIMessageTypeSetupTransfer && type != IOUSBHostCIMessageTypeStatusTransfer) return NO;
    else if (length) return NO;
    BOOL completed = [machine enqueueTransferCompletionForMessage:message status:status transferLength:length error:error];
    if (endpoint == 0 && getenv("VCOM_USBIP_TRACE_CI") != NULL) {
        const IOUSBHostCIMessage *next = machine.currentTransferMessage;
        uint32_t control = next ? next->control : 0;
        NSLog(@"VCOM EP0 completion advanced type=%u completed=%d state=%lu next=%p control=%08x valid=%d nextType=%u error=%@",
              (unsigned)type, completed, (unsigned long)machine.endpointState, next, control,
              (control & IOUSBHostCIMessageControlValid) != 0,
              (unsigned)((control & IOUSBHostCIMessageControlType) >> IOUSBHostCIMessageControlTypePhase),
              error ? *error : nil);
    }
    return completed;
}
- (VCOMUSBDeviceProfile *)profile { return _profile; }
- (NSUInteger)rootPort { return _rootPort; }
- (NSUInteger)deviceAddress { return _deviceAddress; }
- (BOOL)setPortConnected:(BOOL)connected error:(NSError **)error {
    IOUSBHostCIPortStateMachine *port = [_host getPortStateMachineForPort:_rootPort error:error];
    if (!port || !port.powered || _device) return NO;
    port.connected = connected;
    return port.connected == connected;
}
- (NSUInteger)deviceCount { return _device ? 1 : 0; }
- (NSUInteger)endpointCount { return _endpoints.count; }
- (BOOL)devicePaused { return _device && _device.deviceState == IOUSBHostCIDeviceStatePaused; }
- (IOUSBHostCIDeviceStateMachine *)makeDevice:(const IOUSBHostCIMessage *)command error:(NSError **)error {
    IOUSBHostCIDeviceStateMachine *machine = [[IOUSBHostCIDeviceStateMachine alloc] initWithInterface:_host command:command error:error];
#if !__has_feature(objc_arc)
    return [machine autorelease];
#else
    return machine;
#endif
}
- (IOUSBHostCIEndpointStateMachine *)makeEndpoint:(const IOUSBHostCIMessage *)command error:(NSError **)error {
    IOUSBHostCIEndpointStateMachine *machine = [[IOUSBHostCIEndpointStateMachine alloc] initWithInterface:_host command:command error:error];
#if !__has_feature(objc_arc)
    return [machine autorelease];
#else
    return machine;
#endif
}
- (BOOL)reject:(const IOUSBHostCIMessage *)command status:(IOUSBHostCIMessageStatus)status error:(NSError **)error {
    [self reportRejectedCommand:command status:status];
    IOUSBHostCIMessage reply = *command;
    reply.control = (reply.control & ~IOUSBHostCIMessageControlStatus) |
        IOUSBHostCIMessageControlNoResponse | (status << IOUSBHostCIMessageControlStatusPhase);
    return [_host enqueueInterrupt:&reply error:error];
}
- (void)reportRejectedCommand:(const IOUSBHostCIMessage *)command status:(IOUSBHostCIMessageStatus)status {
    if (!command || !_nativeEvent) return;
    uint32_t type = (command->control & IOUSBHostCIMessageControlType) >> IOUSBHostCIMessageControlTypePhase;
    _nativeEvent(5, (type << 8) | (uint32_t)status);
}
- (BOOL)hasActiveEndpoint {
    for (IOUSBHostCIEndpointStateMachine *endpoint in _endpoints.allValues)
        if (endpoint.endpointState == IOUSBHostCIEndpointStateActive) return YES;
    return NO;
}
- (BOOL)handleCommand:(const IOUSBHostCIMessage *)command error:(NSError **)error {
    if (!command || !(command->control & IOUSBHostCIMessageControlValid) ||
        command->control & IOUSBHostCIMessageControlNoResponse) return NO;
    IOUSBHostCIMessageType type = IOUSBHostCIMessageTypeFromMessage(command);
    if (type == IOUSBHostCIMessageTypeDeviceCreate) {
        // The initial backend supports one root-port device, no hubs or routes.
        NSUInteger rootPort = (command->data0 & IOUSBHostCIDeviceCreateCommandData0RootPort) >>
            IOUSBHostCIDeviceCreateCommandData0RootPortPhase;
        NSUInteger route = (command->data0 & IOUSBHostCIDeviceCreateCommandData0Route) >>
            IOUSBHostCIDeviceCreateCommandData0RoutePhase;
        if (rootPort != _rootPort || route != 0 || _device)
            return [self reject:command status:IOUSBHostCIMessageStatusNotPermitted error:error];
        IOUSBHostCIDeviceStateMachine *machine = [self makeDevice:command error:error];
        if (!machine) return [self reject:command status:IOUSBHostCIMessageStatusNoResources error:error];
        if (![machine respondToCommand:command status:IOUSBHostCIMessageStatusSuccess
                         deviceAddress:(uint8_t)_deviceAddress error:error]) return NO;
        _device = machine;
#if !__has_feature(objc_arc)
        [_device retain];
#endif
        if (_nativeEvent) _nativeEvent(1, 0);
        return YES;
    }
    NSUInteger address = command->data0 & IOUSBHostCICommandMessageData0DeviceAddress;
    if (!_device || address != _deviceAddress) return [self reject:command status:IOUSBHostCIMessageStatusOffline error:error];
    if (type >= IOUSBHostCIMessageTypeDeviceDestroy && type <= IOUSBHostCIMessageTypeDeviceUpdate) {
        if (![_device inspectCommand:command error:error])
            return [self reject:command status:IOUSBHostCIMessageStatusNotPermitted error:error];
        // Defer DeviceDestroy until asynchronously draining endpoint workers
        // have acknowledged every EndpointDestroy command. Responding while
        // _endpoints is still populated races the USB/IP cancellation path.
        if (type == IOUSBHostCIMessageTypeDeviceDestroy && _deviceCommand) {
            if (_deviceCommand(*command)) return YES;
            return [self reject:command status:IOUSBHostCIMessageStatusNotPermitted error:error];
        }
        IOUSBHostCIMessageStatus status = IOUSBHostCIMessageStatusSuccess;
        if (type == IOUSBHostCIMessageTypeDeviceDestroy && _endpoints.count)
            status = IOUSBHostCIMessageStatusNotPermitted;
        if (type == IOUSBHostCIMessageTypeDeviceUpdate && !profileDescriptor(command->data1, _profile))
            status = IOUSBHostCIMessageStatusBadArgument;
        if ((type == IOUSBHostCIMessageTypeDevicePause || type == IOUSBHostCIMessageTypeDeviceStart) &&
            status == IOUSBHostCIMessageStatusSuccess) {
            if (_deviceCommand) {
                if (_deviceCommand(*command)) return YES;
                status = IOUSBHostCIMessageStatusNotPermitted;
            } else if ([self hasActiveEndpoint]) {
                status = IOUSBHostCIMessageStatusNotPermitted;
            }
        }
        if (status != IOUSBHostCIMessageStatusSuccess && _nativeEvent)
            _nativeEvent(5, ((uint32_t)type << 8) | (uint32_t)status);
        if (![_device respondToCommand:command status:status error:error]) return NO;
        if (type == IOUSBHostCIMessageTypeDeviceDestroy && status == IOUSBHostCIMessageStatusSuccess) {
#if !__has_feature(objc_arc)
            [_device release];
#endif
            _device = nil;
            if (_nativeEvent) _nativeEvent(4, 0);
        }
        return YES;
    }
    if (type < IOUSBHostCIMessageTypeEndpointCreate || type > IOUSBHostCIMessageTypeEndpointSetNextTransfer)
        return [self reject:command status:IOUSBHostCIMessageStatusBadArgument error:error];
    NSUInteger ep = (command->data0 & IOUSBHostCICommandMessageData0EndpointAddress) >> IOUSBHostCICommandMessageData0EndpointAddressPhase;
    if (command->data0 & IOUSBHostCICommandMessageData0StreamID || !_descriptors[@(ep)])
        return [self reject:command status:IOUSBHostCIMessageStatusBadArgument error:error];
    IOUSBHostCIEndpointStateMachine *machine = _endpoints[@(ep)];
    if (type == IOUSBHostCIMessageTypeEndpointCreate) {
        BOOL traceSCO = (ep & 0x0f) == 3;
        if (traceSCO) {
            NSLog(@"VCOM SCO endpoint create requested address=0x%02lx", (unsigned long)ep);
            fprintf(stderr, "VCOM SCO endpoint create requested address=0x%02lx\n", (unsigned long)ep);
        }
        if (machine || _device.deviceState != IOUSBHostCIDeviceStateActive)
            return [self reject:command status:IOUSBHostCIMessageStatusNotPermitted error:error];
        NSData *observed = endpointDescriptor(command->data1);
        BOOL descriptorMatches = [_descriptors[@(ep)] containsObject:observed];
        if (ep == 0 && !descriptorMatches)
            descriptorMatches = validInitialEndpointZero(observed, _profile.usbIPSpeed);
        if (!descriptorMatches) {
            if (traceSCO) {
                NSLog(@"VCOM SCO endpoint create rejected address=0x%02lx descriptor=%@", (unsigned long)ep, observed);
                fprintf(stderr, "VCOM SCO endpoint create rejected address=0x%02lx\n", (unsigned long)ep);
            }
            return [self reject:command status:IOUSBHostCIMessageStatusBadArgument error:error];
        }
        if (_nextGeneration == UINT64_MAX)
            return [self reject:command status:IOUSBHostCIMessageStatusNoResources error:error];
        machine = [self makeEndpoint:command error:error];
        if (!machine) {
            if (traceSCO) {
                NSLog(@"VCOM SCO endpoint create failed address=0x%02lx error=%@", (unsigned long)ep, error ? *error : nil);
                fprintf(stderr, "VCOM SCO endpoint create failed address=0x%02lx error=%s\n", (unsigned long)ep,
                        error && *error ? (*error).localizedDescription.UTF8String : "unknown");
            }
            return [self reject:command status:IOUSBHostCIMessageStatusNoResources error:error];
        }
        if (![machine respondToCommand:command status:IOUSBHostCIMessageStatusSuccess error:error]) return NO;
        _endpoints[@(ep)] = machine;
        _generations[@(ep)] = @(++_nextGeneration);
        if (traceSCO) {
            NSLog(@"VCOM SCO endpoint created address=0x%02lx", (unsigned long)ep);
            fprintf(stderr, "VCOM SCO endpoint created address=0x%02lx\n", (unsigned long)ep);
        }
        if (_nativeEvent) _nativeEvent(2, ep);
        return YES;
    }
    if (!machine) return [self reject:command status:IOUSBHostCIMessageStatusOffline error:error];
    BOOL trace = getenv("VCOM_USBIP_TRACE_CI") != NULL ||
        ((ep & 0x0f) == 3 && getenv("VCOM_USBIP_TRACE_AUDIO") != NULL);
    if (trace) NSLog(@"VCOM endpoint command begin port=%lu address=%lu endpoint=%lu type=%u state=%lu",
        (unsigned long)_rootPort, (unsigned long)_deviceAddress, (unsigned long)ep,
        (unsigned)type, (unsigned long)machine.endpointState);
    if (![machine inspectCommand:command error:error]) {
        if (trace) NSLog(@"VCOM endpoint command inspect rejected type=%u error=%@", (unsigned)type, error ? *error : nil);
        return [self reject:command status:IOUSBHostCIMessageStatusNotPermitted error:error];
    }
    if (type == IOUSBHostCIMessageTypeEndpointPause || type == IOUSBHostCIMessageTypeEndpointDestroy) {
        NSInteger disposition = _endpointCommand ?
            _endpointCommand(*command,ep,[self generationForEndpoint:ep]) : VCOMEndpointCommandNoWorker;
        if (disposition == VCOMEndpointCommandDeferred) {
            if (trace) NSLog(@"VCOM endpoint command delegated type=%u endpoint=%lu", (unsigned)type, (unsigned long)ep);
            return YES;
        }
        if (disposition == VCOMEndpointCommandNoWorker &&
            (type == IOUSBHostCIMessageTypeEndpointPause || type == IOUSBHostCIMessageTypeEndpointDestroy)) {
            // An endpoint can be created without ever receiving a doorbell.
            // In that case there is no USB/IP worker to quiesce; complete the
            // native state transition directly instead of rejecting teardown.
            BOOL completed = [machine respondToCommand:command status:IOUSBHostCIMessageStatusSuccess error:error];
            if (trace) NSLog(@"VCOM endpoint no-worker response type=%u endpoint=%lu completed=%d state=%lu error=%@",
                (unsigned)type, (unsigned long)ep, completed,
                (unsigned long)machine.endpointState, error ? *error : nil);
            if (!completed) return NO;
            if (type == IOUSBHostCIMessageTypeEndpointDestroy) {
                [_endpoints removeObjectForKey:@(ep)];
                [_generations removeObjectForKey:@(ep)];
                if (_nativeEvent) _nativeEvent(3, ep);
            }
            if (trace) NSLog(@"VCOM endpoint command completed without worker type=%u endpoint=%lu state=%lu remainingEndpoints=%lu devicePresent=%d",
                (unsigned)type, (unsigned long)ep, (unsigned long)machine.endpointState,
                (unsigned long)_endpoints.count, _device != nil);
            return YES;
        }
        if (type == IOUSBHostCIMessageTypeEndpointDestroy && machine.endpointState != IOUSBHostCIEndpointStateActive) {
            BOOL completed = [machine respondToCommand:command status:IOUSBHostCIMessageStatusSuccess error:error];
            if (trace) NSLog(@"VCOM endpoint no-worker response type=%u endpoint=%lu completed=%d state=%lu error=%@",
                (unsigned)type, (unsigned long)ep, completed,
                (unsigned long)machine.endpointState, error ? *error : nil);
            if (!completed) return NO;
            [_endpoints removeObjectForKey:@(ep)];
            [_generations removeObjectForKey:@(ep)];
            if (_nativeEvent) _nativeEvent(3, ep);
            return YES;
        }
        if (_nativeEvent) _nativeEvent(5, ((uint32_t)type << 8) | IOUSBHostCIMessageStatusNotPermitted);
        return [machine respondToCommand:command status:IOUSBHostCIMessageStatusNotPermitted error:error];
    }
    IOUSBHostCIMessageStatus status = IOUSBHostCIMessageStatusOffline;
    // Active queues require cancellation/completion handling before destruction.
    if (type == IOUSBHostCIMessageTypeEndpointDestroy && machine.endpointState != IOUSBHostCIEndpointStateActive)
        status = IOUSBHostCIMessageStatusSuccess;
    if (type == IOUSBHostCIMessageTypeEndpointUpdate && machine.endpointState == IOUSBHostCIEndpointStatePaused &&
        [_descriptors[@(ep)] containsObject:endpointDescriptor(command->data1)]) status = IOUSBHostCIMessageStatusSuccess;
    if (type == IOUSBHostCIMessageTypeEndpointReset && machine.endpointState == IOUSBHostCIEndpointStateHalted &&
        (command->data1 & ~IOUSBHostCIEndpointResetCommandData1ClearState) == 0) status = IOUSBHostCIMessageStatusSuccess;
    if (type == IOUSBHostCIMessageTypeEndpointSetNextTransfer && machine.endpointState == IOUSBHostCIEndpointStatePaused &&
        command->data1 != 0) {
        IOUSBHostCIMessage first={0};
        if (copyBytes(command->data1,&first,sizeof(first)) && (first.control&IOUSBHostCIMessageControlValid))
            status=IOUSBHostCIMessageStatusSuccess;
    }
    if (status != IOUSBHostCIMessageStatusSuccess && _nativeEvent)
        _nativeEvent(5, ((uint32_t)type << 8) | (uint32_t)status);
    BOOL responded = [machine respondToCommand:command status:status error:error];
    if (trace) NSLog(@"VCOM endpoint command response type=%u endpoint=%lu status=%u responded=%d state=%lu error=%@",
        (unsigned)type, (unsigned long)ep, (unsigned)status, responded,
        (unsigned long)machine.endpointState, error ? *error : nil);
    if (!responded) return NO;
    if (type == IOUSBHostCIMessageTypeEndpointDestroy && status == IOUSBHostCIMessageStatusSuccess) {
        [_endpoints removeObjectForKey:@(ep)];
        [_generations removeObjectForKey:@(ep)];
        if (_nativeEvent) _nativeEvent(3, ep);
    }
    if ((type == IOUSBHostCIMessageTypeEndpointUpdate || type == IOUSBHostCIMessageTypeEndpointSetNextTransfer) &&
        status == IOUSBHostCIMessageStatusSuccess && machine.endpointState == IOUSBHostCIEndpointStateActive && _endpointReady)
        _endpointReady(ep,[self generationForEndpoint:ep]);
    return YES;
}
- (BOOL)respondToDeviceCommand:(IOUSBHostCIMessage)command status:(IOUSBHostCIMessageStatus)status error:(NSError **)error {
    IOUSBHostCIMessageType type = IOUSBHostCIMessageTypeFromMessage(&command);
    if (!_device || (type != IOUSBHostCIMessageTypeDevicePause && type != IOUSBHostCIMessageTypeDeviceStart &&
                     type != IOUSBHostCIMessageTypeDeviceDestroy) ||
        ![_device inspectCommand:&command error:error]) {
        if (_nativeEvent) _nativeEvent(5, ((uint32_t)type << 8) | IOUSBHostCIMessageStatusNotPermitted);
        return NO;
    }
    if (type == IOUSBHostCIMessageTypeDeviceDestroy && _endpoints.count) {
        if (_nativeEvent) _nativeEvent(5, ((uint32_t)type << 8) | IOUSBHostCIMessageStatusNotPermitted);
        return NO;
    }
    if (![_device respondToCommand:&command status:status error:error]) {
        if (_nativeEvent) _nativeEvent(5, ((uint32_t)type << 8) | IOUSBHostCIMessageStatusError);
        return NO;
    }
    if (status == IOUSBHostCIMessageStatusSuccess && type == IOUSBHostCIMessageTypeDeviceStart && _endpointReady) {
        for (NSNumber *key in _endpoints) {
            IOUSBHostCIEndpointStateMachine *endpoint = _endpoints[key];
            if (endpoint.endpointState == IOUSBHostCIEndpointStateActive)
                _endpointReady(key.unsignedIntegerValue, [self generationForEndpoint:key.unsignedIntegerValue]);
        }
    }
    if (status == IOUSBHostCIMessageStatusSuccess && type == IOUSBHostCIMessageTypeDeviceDestroy) {
#if !__has_feature(objc_arc)
        [_device release];
#endif
        _device = nil;
        if (_nativeEvent) _nativeEvent(4, 0);
    }
    return status == IOUSBHostCIMessageStatusSuccess;
}
- (BOOL)respondToEndpointCommand:(IOUSBHostCIMessage)command endpoint:(NSUInteger)endpoint
                       generation:(uint64_t)generation status:(IOUSBHostCIMessageStatus)status
                            error:(NSError **)error {
    IOUSBHostCIEndpointStateMachine *machine=_endpoints[@(endpoint)];
    if (!machine || !generation || generation != [self generationForEndpoint:endpoint] ||
        (IOUSBHostCIMessageTypeFromMessage(&command)!=IOUSBHostCIMessageTypeEndpointPause &&
         IOUSBHostCIMessageTypeFromMessage(&command)!=IOUSBHostCIMessageTypeEndpointDestroy)) {
        if (_nativeEvent) _nativeEvent(5, ((uint32_t)IOUSBHostCIMessageTypeFromMessage(&command) << 8) |
                                       IOUSBHostCIMessageStatusNotPermitted);
        return NO;
    }
    if (![machine inspectCommand:&command error:error]) {
        if (_nativeEvent) _nativeEvent(5, ((uint32_t)IOUSBHostCIMessageTypeFromMessage(&command) << 8) |
                                       IOUSBHostCIMessageStatusNotPermitted);
        [machine respondToCommand:&command status:IOUSBHostCIMessageStatusNotPermitted error:error];
        return NO;
    }
    BOOL responded = [machine respondToCommand:&command status:status error:error];
    if (getenv("VCOM_USBIP_TRACE_CI")) NSLog(@"VCOM endpoint async response type=%u endpoint=%lu status=%u responded=%d state=%lu remainingEndpoints=%lu devicePresent=%d error=%@",
        (unsigned)IOUSBHostCIMessageTypeFromMessage(&command), (unsigned long)endpoint,
        (unsigned)status, responded, (unsigned long)machine.endpointState,
        (unsigned long)_endpoints.count, _device != nil, error ? *error : nil);
    if (!responded) {
        if (_nativeEvent) _nativeEvent(5, ((uint32_t)IOUSBHostCIMessageTypeFromMessage(&command) << 8) |
                                       IOUSBHostCIMessageStatusError);
        return NO;
    }
    if (status==IOUSBHostCIMessageStatusSuccess && IOUSBHostCIMessageTypeFromMessage(&command)==IOUSBHostCIMessageTypeEndpointDestroy) {
        [_endpoints removeObjectForKey:@(endpoint)];
        [_generations removeObjectForKey:@(endpoint)];
        if (_nativeEvent) _nativeEvent(3, endpoint);
    }
    return status==IOUSBHostCIMessageStatusSuccess;
}
@end
