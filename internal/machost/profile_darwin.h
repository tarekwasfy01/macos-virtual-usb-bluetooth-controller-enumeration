// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#import <Foundation/Foundation.h>
NS_ASSUME_NONNULL_BEGIN

// Immutable descriptor profile copied from an imported USB/IP device. This
// value contains no hardware handle and does not itself advertise a connection.
@interface VCOMUSBDeviceProfile : NSObject
- (nullable instancetype)initWithDeviceDescriptor:(NSData *)device
                        configurationDescriptor:(NSData *)configuration
                                             speed:(uint32_t)speed
                                            error:(NSError **)error;
@property(nonatomic, readonly) NSData *deviceDescriptor;
@property(nonatomic, readonly) NSData *configurationDescriptor;
@property(nonatomic, readonly) NSArray<NSData *> *endpointDescriptors;
@property(nonatomic, readonly) uint16_t vendorID;
@property(nonatomic, readonly) uint16_t productID;
@property(nonatomic, readonly) uint8_t configurationValue;
@property(nonatomic, readonly) uint32_t usbIPSpeed;
@property(nonatomic, readonly) uint32_t hostControllerSpeed;
@end
NS_ASSUME_NONNULL_END
