// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#import <IOUSBHost/IOUSBHost.h>
#import "profile_darwin.h"

typedef NS_ENUM(NSInteger, VCOMEndpointCommandDisposition) {
    VCOMEndpointCommandRejected = 0,
    VCOMEndpointCommandDeferred = 1,
    // The endpoint exists in the native state machine, but no Go worker ever
    // received a doorbell for it, so there is no USB/IP activity to drain.
    VCOMEndpointCommandNoWorker = 2,
};

// One direct-connected device, operated on the controller's serial queue.
// The caller owns the host and must outlive this registry. The persistent
// runtime advertises its profile on port power-on and installs queue callbacks.
// Descriptor entries are seven-byte endpoint descriptors,
// including endpoint zero, copied from a validated attachment plan.
@interface VCOMHostDeviceRegistry : NSObject
- (instancetype)initWithHost:(IOUSBHostControllerInterface *)host
                     profile:(VCOMUSBDeviceProfile *)profile;
// A controller may host one imported device per root port. Native device
// addresses are assigned by the controller and must be unique per runtime.
- (instancetype)initWithHost:(IOUSBHostControllerInterface *)host
                     profile:(VCOMUSBDeviceProfile *)profile
                    rootPort:(NSUInteger)rootPort
               deviceAddress:(NSUInteger)deviceAddress;
@property(nonatomic, readonly) VCOMUSBDeviceProfile *profile;
@property(nonatomic, readonly) NSUInteger rootPort;
@property(nonatomic, readonly) NSUInteger deviceAddress;
- (BOOL)setPortConnected:(BOOL)connected error:(NSError **)error;
- (BOOL)handleCommand:(const IOUSBHostCIMessage *)command error:(NSError **)error;
// Install/remove only while no endpoints exist. Handler runs on the controller
// queue and must only schedule work, never perform network I/O inline.
- (BOOL)setEndpointReadyHandler:(void (^)(NSUInteger endpoint, uint64_t generation))handler;
- (BOOL)setEndpointCommandHandler:(NSInteger (^)(IOUSBHostCIMessage command, NSUInteger endpoint, uint64_t generation))handler;
- (BOOL)setDeviceCommandHandler:(BOOL (^)(IOUSBHostCIMessage command))handler;
- (BOOL)setNativeEventHandler:(void (^)(NSUInteger event, NSUInteger endpoint))handler;
- (void)reportRejectedCommand:(const IOUSBHostCIMessage *)command status:(IOUSBHostCIMessageStatus)status;
- (BOOL)respondToDeviceCommand:(IOUSBHostCIMessage)command status:(IOUSBHostCIMessageStatus)status error:(NSError **)error;
- (BOOL)respondToEndpointCommand:(IOUSBHostCIMessage)command endpoint:(NSUInteger)endpoint
                       generation:(uint64_t)generation status:(IOUSBHostCIMessageStatus)status
                            error:(NSError **)error;
- (BOOL)handleDoorbell:(IOUSBHostCIDoorbell)doorbell error:(NSError **)error;
- (BOOL)captureEndpoint:(NSUInteger)endpoint generation:(uint64_t)generation
                message:(IOUSBHostCIMessage *)message address:(uint64_t *)address error:(NSError **)error;
- (uint64_t)generationForEndpoint:(NSUInteger)endpoint;
// Rejects stale generations, mismatched current pointers, inactive endpoints,
// NoResponse messages and oversized lengths before calling Apple's completion API.
- (BOOL)completeEndpoint:(NSUInteger)endpoint generation:(uint64_t)generation
                message:(const IOUSBHostCIMessage *)message expected:(IOUSBHostCIMessage)expected
                 status:(IOUSBHostCIMessageStatus)status
                 length:(NSUInteger)length error:(NSError **)error;
@property(nonatomic, readonly) NSUInteger deviceCount;
@property(nonatomic, readonly) NSUInteger endpointCount;
@property(nonatomic, readonly) BOOL devicePaused;
// Factory seams allow tests without instantiating Apple's kernel-backed objects.
- (IOUSBHostCIDeviceStateMachine *)makeDevice:(const IOUSBHostCIMessage *)command error:(NSError **)error;
- (IOUSBHostCIEndpointStateMachine *)makeEndpoint:(const IOUSBHostCIMessage *)command error:(NSError **)error;
@end
