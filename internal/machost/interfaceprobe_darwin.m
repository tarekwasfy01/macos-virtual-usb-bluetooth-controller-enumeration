// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#import <Foundation/Foundation.h>
#import <IOKit/IOKitLib.h>
#import <IOUSBHost/IOUSBHost.h>
#import <dispatch/dispatch.h>
#include <string.h>

static int emitProbeResult(NSDictionary *result, char **outputJSON) {
    if (!outputJSON) return 1;
    *outputJSON = NULL;
    NSError *jsonError = nil;
    NSData *data = [NSJSONSerialization dataWithJSONObject:result options:0 error:&jsonError];
    if (!data) return 2;
    NSString *json = [[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding];
    if (!json) return 2;
    *outputJSON = strdup(json.UTF8String);
#if !__has_feature(objc_arc)
    [json release];
#endif
    return *outputJSON ? 0 : 2;
}

static BOOL isAppleUSBUserHCIService(io_service_t service) {
    io_registry_entry_t current = service;
    for (NSUInteger depth = 0; depth < 16; depth++) {
        char className[128] = {0};
        if (IOObjectGetClass(current, className) == KERN_SUCCESS &&
            strstr(className, "AppleUSBUserHCI") != NULL) {
            if (current != service) IOObjectRelease(current);
            return YES;
        }
        io_registry_entry_t parent = IO_OBJECT_NULL;
        if (IORegistryEntryGetParentEntry(current, kIOServicePlane, &parent) != KERN_SUCCESS) break;
        if (current != service) IOObjectRelease(current);
        current = parent;
    }
    if (current != service) IOObjectRelease(current);
    return NO;
}

static io_service_t copyVirtualUserHCIService(CFMutableDictionaryRef matching) {
    if (!matching) return IO_OBJECT_NULL;
    io_iterator_t iterator = IO_OBJECT_NULL;
    if (IOServiceGetMatchingServices(kIOMainPortDefault, matching, &iterator) != KERN_SUCCESS) {
        return IO_OBJECT_NULL;
    }
    io_service_t selected = IO_OBJECT_NULL;
    io_service_t candidate = IO_OBJECT_NULL;
    while ((candidate = IOIteratorNext(iterator)) != IO_OBJECT_NULL) {
        if (isAppleUSBUserHCIService(candidate)) {
            selected = candidate;
            break;
        }
        IOObjectRelease(candidate);
    }
    if (candidate != IO_OBJECT_NULL && selected == IO_OBJECT_NULL) IOObjectRelease(candidate);
    IOObjectRelease(iterator);
    return selected;
}

static NSData *readBulkPacket(IOUSBHostPipe *pipe, NSError **error) {
    NSMutableData *data = [NSMutableData dataWithLength:256];
    NSUInteger transferred = 0;
    if (![pipe sendIORequestWithData:data bytesTransferred:&transferred completionTimeout:2 error:error] ||
        transferred > data.length) return nil;
    [data setLength:transferred];
    return data;
}

static double measureSCOPitch(NSArray<NSData *> *hciSCOPackets) {
    NSMutableData *pcm = [NSMutableData data];
    for (NSData *packet in hciSCOPackets) {
        const uint8_t *bytes = packet.bytes;
        if (packet.length != 64 || bytes[0] != 0x03 || bytes[3] != 60) return 0;
        for (NSUInteger offset = 4; offset + 1 < packet.length; offset += 2) {
            int16_t sample = (int16_t)((uint16_t)bytes[offset] | ((uint16_t)bytes[offset + 1] << 8));
            [pcm appendBytes:&sample length:sizeof(sample)];
        }
    }
    const int16_t *samples = pcm.bytes;
    NSUInteger count = pcm.length / sizeof(int16_t);
    NSUInteger start = count / 6; // Ignore the first 50 ms.
    NSUInteger crossings = 0;
    for (NSUInteger i = start + 1; i < count; i++) {
        if (samples[i - 1] <= 0 && samples[i] > 0) crossings++;
    }
    double seconds = (double)(count - start) / 8000.0;
    return seconds > 0 ? (double)crossings / seconds : 0;
}

int vcom_probe_usb_host_interface(unsigned short vendorID, unsigned short productID,
                                  unsigned char configuration, unsigned char interfaceNumber,
                                  unsigned char alternateSetting,
                                  char **resultJSON) {
    @autoreleasepool {
        NSDictionary *base = @{
            @"api": @"IOUSBHostInterface.copyPipeWithAddress",
            @"vendorID": @(vendorID), @"productID": @(productID),
            @"configuration": @(configuration), @"interfaceNumber": @(interfaceNumber),
            @"requestedAlternateSetting": @(alternateSetting)
        };
        CFMutableDictionaryRef matching = [IOUSBHostInterface createMatchingDictionaryWithVendorID:@(vendorID)
            productID:@(productID) bcdDevice:nil interfaceNumber:@(interfaceNumber)
            configurationValue:@(configuration) interfaceClass:nil interfaceSubclass:nil
            interfaceProtocol:nil speed:nil productIDArray:nil];
        io_service_t service = copyVirtualUserHCIService(matching);
        if (service == IO_OBJECT_NULL) {
            NSMutableDictionary *result = [base mutableCopy];
            result[@"error"] = @"No matching configured IOUSBHostInterface is registered";
            int rc = emitProbeResult(result, resultJSON);
#if !__has_feature(objc_arc)
            [result release];
#endif
            return rc ? rc : 3;
        }

        NSError *error = nil;
        IOUSBHostInterface *interface = [[IOUSBHostInterface alloc] initWithIOService:service
            options:0 queue:nil error:&error interestHandler:nil];
        IOObjectRelease(service);
        if (!interface) {
            NSMutableDictionary *result = [base mutableCopy];
            result[@"error"] = error.localizedDescription ?: @"Could not open IOUSBHostInterface";
            result[@"domain"] = error.domain ?: @"";
            result[@"code"] = @(error.code);
            int rc = emitProbeResult(result, resultJSON);
#if !__has_feature(objc_arc)
            [result release];
#endif
            return rc ? rc : 4;
        }

        if (alternateSetting != 0 && ![interface selectAlternateSetting:alternateSetting error:&error]) {
            NSMutableDictionary *result = [base mutableCopy];
            result[@"error"] = error.localizedDescription ?: @"selectAlternateSetting failed";
            result[@"domain"] = error.domain ?: @"";
            result[@"code"] = @(error.code);
            int rc = emitProbeResult(result, resultJSON);
            [interface destroy];
#if !__has_feature(objc_arc)
            [interface release];
            [result release];
#endif
            return rc ? rc : 5;
        }

        NSMutableDictionary *result = [base mutableCopy];
        const IOUSBInterfaceDescriptor *descriptor = interface.interfaceDescriptor;
        if (descriptor) {
            result[@"interfaceClass"] = @(descriptor->bInterfaceClass);
            result[@"interfaceSubclass"] = @(descriptor->bInterfaceSubClass);
            result[@"interfaceProtocol"] = @(descriptor->bInterfaceProtocol);
            result[@"descriptorEndpointCount"] = @(descriptor->bNumEndpoints);
            result[@"alternateSetting"] = @(descriptor->bAlternateSetting);
        }

        NSMutableArray *endpoints = [NSMutableArray array];
        const uint8_t hciAddresses[] = {0x81, 0x82, 0x02};
        const uint8_t scoAddresses[] = {0x83, 0x03};
        const uint8_t bulkSerializedAddresses[] = {0x82, 0x02};
        const BOOL bulkSerializedProbe = interfaceNumber == 0 && alternateSetting == 1;
        const BOOL scoProbe = interfaceNumber == 1 && alternateSetting != 0;
        const uint8_t *addresses = bulkSerializedProbe ? bulkSerializedAddresses : (scoProbe ? scoAddresses : hciAddresses);
        NSUInteger addressCount = bulkSerializedProbe ? sizeof(bulkSerializedAddresses) : (scoProbe ? sizeof(scoAddresses) : sizeof(hciAddresses));
        IOUSBHostPipe *eventPipe = nil;
        IOUSBHostPipe *aclOutPipe = nil;
        IOUSBHostPipe *bulkInPipe = nil;
        IOUSBHostPipe *bulkOutPipe = nil;
        IOUSBHostPipe *isoOutPipe = nil;
        for (NSUInteger i = 0; i < addressCount; i++) {
            NSError *pipeError = nil;
            IOUSBHostPipe *pipe = [interface copyPipeWithAddress:addresses[i] error:&pipeError];
            NSMutableDictionary *entry = [@{@"address": @(addresses[i]), @"pipeObjectReturned": @(pipe != nil)} mutableCopy];
            if (pipe) {
                const IOUSBHostIOSourceDescriptors *d = pipe.descriptors;
                entry[@"descriptorAvailable"] = @(d != NULL);
                if (d) {
                    entry[@"endpointType"] = @(d->descriptor.bmAttributes & 0x03);
                    entry[@"maxPacketSize"] = @(d->descriptor.wMaxPacketSize);
                }
                if (bulkSerializedProbe && addresses[i] == 0x82) bulkInPipe = pipe;
                else if (bulkSerializedProbe && addresses[i] == 0x02) bulkOutPipe = pipe;
                else if (addresses[i] == 0x81) eventPipe = pipe;
                else if (addresses[i] == 0x02) aclOutPipe = pipe;
                else if (addresses[i] == 0x03 && scoProbe) isoOutPipe = pipe;
                else {
#if !__has_feature(objc_arc)
                    [pipe release];
#endif
                }
            } else {
                entry[@"error"] = pipeError.localizedDescription ?: @"copyPipeWithAddress returned nil";
                entry[@"domain"] = pipeError.domain ?: @"";
                entry[@"code"] = @(pipeError.code);
            }
            [endpoints addObject:entry];
#if !__has_feature(objc_arc)
            [entry release];
#endif
        }
        result[@"endpoints"] = endpoints;

        // Bluetooth Bulk Serialization carries commands, events, ACL, and SCO
        // as packet-type-prefixed messages over bulk endpoints. This proves
        // SCO can traverse USB/IP without constructing an isochronous pipe.
        if (bulkSerializedProbe) {
            if (bulkOutPipe && bulkInPipe) {
                const uint8_t resetBytes[] = {0x01, 0x03, 0x0C, 0x00};
                NSMutableData *resetPacket = [NSMutableData dataWithBytes:resetBytes length:sizeof(resetBytes)];
                NSUInteger resetBytesSent = 0;
                NSError *resetError = nil;
                BOOL resetSent = [bulkOutPipe sendIORequestWithData:resetPacket bytesTransferred:&resetBytesSent
                    completionTimeout:2 error:&resetError];
                result[@"bulkSerializedHCIResetAccepted"] = @(resetSent);
                result[@"bulkSerializedHCIResetBytes"] = @(resetBytesSent);
                if (!resetSent) {
                    result[@"bulkSerializedHCIResetError"] = resetError.localizedDescription ?: @"Bulk-serialized HCI Reset failed";
                    result[@"bulkSerializedHCIResetErrorDomain"] = resetError.domain ?: @"";
                    result[@"bulkSerializedHCIResetErrorCode"] = @(resetError.code);
                } else {
                    NSError *eventError = nil;
                    NSData *eventData = readBulkPacket(bulkInPipe, &eventError);
                    const uint8_t *eventBytes = eventData.bytes;
                    BOOL eventReceived = eventData.length == 7 && eventBytes[0] == 0x04 &&
                        eventBytes[1] == 0x0e && eventBytes[2] == 0x04 && eventBytes[6] == 0;
                    result[@"bulkSerializedHCIEventReceived"] = @(eventReceived);
                    result[@"bulkSerializedHCIEventBytes"] = @(eventData.length);
                    if (eventReceived) {
                        NSMutableString *hex = [NSMutableString string];
                        for (NSUInteger i = 0; i < eventData.length; i++) [hex appendFormat:@"%02X%@", eventBytes[i], i + 1 == eventData.length ? @"" : @" "];
                        result[@"bulkSerializedHCIEventHex"] = hex;
                    } else {
                        result[@"bulkSerializedHCIEventError"] = eventError.localizedDescription ?: @"No event received on bulk IN";
                        result[@"bulkSerializedHCIEventErrorDomain"] = eventError.domain ?: @"";
                        result[@"bulkSerializedHCIEventErrorCode"] = @(eventError.code);
                    }
                }

                // Establish a virtual ACL link and request CVSD/EV3 with
                // 16-bit PCM on HCI, then read generated SCO audio from bulk IN.
                // The chosen
                // address is the default test headset in the Go emulator.
                const uint8_t addressLE[] = {0x21, 0x00, 0xCA, 0x00, 0x00, 0x02};
                uint8_t createConnection[17] = {0x01, 0x05, 0x04, 13};
                memcpy(createConnection + 4, addressLE, sizeof(addressLE));
                NSUInteger scoBytesSent = 0;
                NSError *scoError = nil;
                NSMutableData *createPacket = [NSMutableData dataWithBytes:createConnection length:sizeof(createConnection)];
                NSUInteger createBytesSent = 0;
                BOOL createSent = [bulkOutPipe sendIORequestWithData:createPacket bytesTransferred:&createBytesSent
                    completionTimeout:2 error:&scoError];
                result[@"bulkSerializedACLCreateCommandAccepted"] = @(createSent);
                result[@"bulkSerializedACLCreateCommandBytes"] = @(createBytesSent);
                NSData *createStatus = createSent ? readBulkPacket(bulkInPipe, &scoError) : nil;
                const uint8_t *createStatusBytes = createStatus.bytes;
                BOOL createStatusReceived = createStatus.length == 7 && createStatusBytes[0] == 0x04 &&
                    createStatusBytes[1] == 0x0f && createStatusBytes[2] == 0x04 &&
                    createStatusBytes[3] == 0 && createStatusBytes[4] == 1 &&
                    createStatusBytes[5] == 0x05 && createStatusBytes[6] == 0x04;
                result[@"bulkSerializedACLCommandStatusReceived"] = @(createStatusReceived);
                NSData *connectionComplete = createStatusReceived ? readBulkPacket(bulkInPipe, &scoError) : nil;
                // Consume the following Link Supervision Timeout Changed event.
                if (connectionComplete) (void)readBulkPacket(bulkInPipe, &scoError);
                BOOL aclCreated = connectionComplete.length == 14 &&
                    ((const uint8_t *)connectionComplete.bytes)[0] == 0x04 &&
                    ((const uint8_t *)connectionComplete.bytes)[1] == 0x03 &&
                    ((const uint8_t *)connectionComplete.bytes)[3] == 0;
                result[@"bulkSerializedACLConnectionComplete"] = @(aclCreated);
                if (!aclCreated) {
                    result[@"bulkSerializedACLError"] = scoError.localizedDescription ?:
                        (createStatusReceived ? @"ACL Connection Complete event was invalid or missing" : @"HCI Create Connection Command Status was invalid or missing");
                    result[@"bulkSerializedACLErrorDomain"] = scoError.domain ?: @"";
                    result[@"bulkSerializedACLErrorCode"] = @(scoError.code);
                }

                uint8_t setupSCO[] = {0x01, 0x28, 0x04, 17,
                    0x0b, 0x00, 0x40, 0x1f, 0, 0, 0x40, 0x1f, 0, 0,
                    12, 0, 0x60, 0, 2, 0x08, 0x00};
                NSMutableData *setupPacket = [NSMutableData dataWithBytes:setupSCO length:sizeof(setupSCO)];
                BOOL setupSent = aclCreated && [bulkOutPipe sendIORequestWithData:setupPacket bytesTransferred:&scoBytesSent
                    completionTimeout:2 error:&scoError];
                result[@"bulkSerializedSCOSetupCommandAccepted"] = @(setupSent);
                result[@"bulkSerializedSCOSetupCommandBytes"] = @(scoBytesSent);
                NSData *setupStatus = setupSent ? readBulkPacket(bulkInPipe, &scoError) : nil;
                const uint8_t *setupStatusBytes = setupStatus.bytes;
                BOOL setupStatusReceived = setupStatus.length == 7 && setupStatusBytes[0] == 0x04 &&
                    setupStatusBytes[1] == 0x0f && setupStatusBytes[2] == 0x04 &&
                    setupStatusBytes[3] == 0 && setupStatusBytes[4] == 1 &&
                    setupStatusBytes[5] == 0x28 && setupStatusBytes[6] == 0x04;
                result[@"bulkSerializedSCOCommandStatusReceived"] = @(setupStatusReceived);
                NSData *syncComplete = setupStatusReceived ? readBulkPacket(bulkInPipe, &scoError) : nil;
                BOOL syncConnected = syncComplete.length == 20 &&
                    ((const uint8_t *)syncComplete.bytes)[0] == 0x04 &&
                    ((const uint8_t *)syncComplete.bytes)[1] == 0x2c &&
                    ((const uint8_t *)syncComplete.bytes)[3] == 0;
                result[@"bulkSerializedSCOConnectionComplete"] = @(syncConnected);

                NSMutableArray<NSData *> *audioPackets = [NSMutableArray arrayWithCapacity:80];
                NSUInteger audioBytesReceived = 0;
                BOOL containsAudioPayload = NO;
                for (NSUInteger i = 0; syncConnected && i < 80; i++) {
                    NSData *scoInput = readBulkPacket(bulkInPipe, &scoError);
                    const uint8_t *scoInputBytes = scoInput.bytes;
                    BOOL validPacket = scoInput.length == 64 && scoInputBytes[0] == 0x03 &&
                        scoInputBytes[1] == 0x41 && scoInputBytes[2] == 0 && scoInputBytes[3] == 60;
                    if (!validPacket) break;
                    [audioPackets addObject:scoInput];
                    audioBytesReceived += scoInput.length;
                    for (NSUInteger j = 4; j < scoInput.length; j++) {
                        if (scoInputBytes[j] != 0) containsAudioPayload = YES;
                    }
                }
                BOOL scoReceived = audioPackets.count == 80;
                double decodedPitch = measureSCOPitch(audioPackets);
                result[@"bulkSerializedSCOStreamReceived"] = @(scoReceived);
                result[@"bulkSerializedSCOStreamPackets"] = @(audioPackets.count);
                result[@"bulkSerializedSCOStreamBytes"] = @(audioBytesReceived);
                result[@"bulkSerializedSCOStreamPayloadNonzero"] = @(containsAudioPayload);
                result[@"bulkSerializedSCOStreamDecodedFrequencyHz"] = @(decodedPitch);
                result[@"bulkSerializedSCOStreamToneDetected"] = @(decodedPitch >= 350 && decodedPitch <= 530);
                if (!scoReceived) {
                    result[@"bulkSerializedSCOStreamError"] = scoError.localizedDescription ?: @"Could not receive 80 consecutive 16-bit PCM SCO packets";
                    result[@"bulkSerializedSCOStreamErrorDomain"] = scoError.domain ?: @"";
                    result[@"bulkSerializedSCOStreamErrorCode"] = @(scoError.code);
                }

                // Send a full EV3-sized packet in the reverse direction.
                uint8_t scoBytes[64] = {0x03, 0x41, 0x00, 60};
                for (NSUInteger i = 4; i + 1 < sizeof(scoBytes); i += 2) { scoBytes[i] = 0x00; scoBytes[i + 1] = 0x30; }
                NSMutableData *scoPacket = [NSMutableData dataWithBytes:scoBytes length:sizeof(scoBytes)];
                BOOL scoWriteCompleted = [bulkOutPipe sendIORequestWithData:scoPacket bytesTransferred:&scoBytesSent
                    completionTimeout:2 error:&scoError];
                BOOL scoSent = scoWriteCompleted && scoBytesSent == sizeof(scoBytes);
                result[@"bulkSerializedSCOPacketAccepted"] = @(scoSent);
                result[@"bulkSerializedSCOPacketBytes"] = @(scoBytesSent);
                if (!scoSent) {
                    result[@"bulkSerializedSCOPacketError"] = scoError.localizedDescription ?: @"Bulk-serialized SCO packet failed";
                    result[@"bulkSerializedSCOPacketErrorDomain"] = scoError.domain ?: @"";
                    result[@"bulkSerializedSCOPacketErrorCode"] = @(scoError.code);
                }
            } else {
                result[@"bulkSerializedError"] = @"Bulk IN/OUT pipe objects were not both created";
            }
            if (bulkInPipe) {
#if !__has_feature(objc_arc)
                [bulkInPipe release];
#endif
            }
            if (bulkOutPipe) {
#if !__has_feature(objc_arc)
                [bulkOutPipe release];
#endif
            }
            int rc = emitProbeResult(result, resultJSON);
            [interface destroy];
#if !__has_feature(objc_arc)
            [interface release];
            [result release];
#endif
            return rc;
        }

        // A harmless HCI Reset proves EP0 command delivery plus interrupt-IN
        // completion. Go's allowlist restricts this to synthetic test radios.
        if (interfaceNumber != 0 || alternateSetting != 0) {
            if (isoOutPipe) {
                static const NSUInteger scoPacketSizes[] = {0, 9, 17, 25, 33, 49};
                NSUInteger audioPacketSize = alternateSetting < sizeof(scoPacketSizes) / sizeof(scoPacketSizes[0])
                    ? scoPacketSizes[alternateSetting] : 0;
                if (audioPacketSize == 0) audioPacketSize = 9;
                NSMutableData *audioPacket = [NSMutableData dataWithLength:audioPacketSize];
                IOUSBHostIsochronousTransaction transaction __attribute__((aligned(16))) = {0};
                transaction.status = kIOReturnInvalid;
                transaction.requestCount = (uint32_t)audioPacket.length;
                IOUSBHostTime frameTime = 0;
                uint64_t currentFrame = [interface frameNumberWithTime:&frameTime];
                // High-speed USB uses eight 125us microframes per USB frame.
                // Start on a frame boundary while keeping enough scheduling lead.
                uint64_t firstFrame = ((currentFrame + 15) / 8) * 8;
                dispatch_semaphore_t completion = dispatch_semaphore_create(0);
                __block IOReturn transferStatus = kIOReturnNotReady;
                __block uint32_t transferredBytes = 0;
                NSError *isoError = nil;
                BOOL queued = [isoOutPipe enqueueIORequestWithData:audioPacket
                    transactionList:&transaction transactionListCount:1 firstFrameNumber:firstFrame
                    options:IOUSBHostIsochronousTransferOptionsNone error:&isoError
                    completionHandler:^(IOReturn status, IOUSBHostIsochronousTransaction transactions[]) {
                        transferStatus = status;
                        transferredBytes = transactions[0].completeCount;
                        dispatch_semaphore_signal(completion);
                    }];
                result[@"scoIsoRequestQueued"] = @(queued);
                result[@"scoIsoRequestPayloadBytes"] = @(audioPacketSize);
                result[@"scoIsoRequestCurrentFrame"] = @(currentFrame);
                result[@"scoIsoRequestFirstFrame"] = @(firstFrame);
                result[@"scoIsoRequestFrameRemainder8"] = @(firstFrame % 8);
                if (!queued) {
                    result[@"scoIsoRequestError"] = isoError.localizedDescription ?: @"Isochronous enqueue was rejected";
                    result[@"scoIsoRequestErrorDomain"] = isoError.domain ?: @"";
                    result[@"scoIsoRequestErrorCode"] = @(isoError.code);
                } else if (dispatch_semaphore_wait(completion, dispatch_time(DISPATCH_TIME_NOW, 2 * NSEC_PER_SEC)) == 0) {
                    result[@"scoIsoRequestCompleted"] = @YES;
                    result[@"scoIsoRequestStatus"] = @(transferStatus);
                    result[@"scoIsoRequestBytes"] = @(transferredBytes);
                } else {
                    NSError *abortError = nil;
                    [isoOutPipe abortWithError:&abortError];
                    result[@"scoIsoRequestCompleted"] = @NO;
                    result[@"scoIsoRequestError"] = abortError.localizedDescription ?: @"Timed out after 2 seconds waiting for the isochronous packet";
                    result[@"scoIsoRequestErrorDomain"] = abortError.domain ?: @"";
                    result[@"scoIsoRequestErrorCode"] = @(abortError.code);
                }
#if !__has_feature(objc_arc)
                dispatch_release(completion);
#endif
            } else {
                result[@"scoIsoRequestError"] = @"Isochronous OUT pipe object was not created";
            }
            if (isoOutPipe) {
#if !__has_feature(objc_arc)
                [isoOutPipe release];
#endif
            }
            int rc = emitProbeResult(result, resultJSON);
            [interface destroy];
#if !__has_feature(objc_arc)
            [interface release];
            [result release];
#endif
            return rc;
        }

        IOUSBDeviceRequest resetRequest = {0};
        resetRequest.bmRequestType = 0x20;
        resetRequest.bRequest = 0x00;
        resetRequest.wValue = 0;
        resetRequest.wIndex = interfaceNumber;
        resetRequest.wLength = 3;
        NSMutableData *resetCommand = [NSMutableData dataWithBytes:(uint8_t[]){0x03, 0x0C, 0x00} length:3];
        NSUInteger commandBytes = 0;
        NSError *requestError = nil;
        BOOL commandSent = [interface sendDeviceRequest:resetRequest data:resetCommand
            bytesTransferred:&commandBytes completionTimeout:2 error:&requestError];
        result[@"hciResetControlAccepted"] = @(commandSent);
        result[@"hciResetControlBytes"] = @(commandBytes);
        if (!commandSent) {
            result[@"hciResetControlError"] = requestError.localizedDescription ?: @"HCI Reset control request failed";
            result[@"hciResetControlErrorDomain"] = requestError.domain ?: @"";
            result[@"hciResetControlErrorCode"] = @(requestError.code);
        } else if (eventPipe) {
            NSMutableData *eventData = [NSMutableData dataWithLength:64];
            NSUInteger eventBytes = 0;
            NSError *eventError = nil;
            BOOL eventReceived = [eventPipe sendIORequestWithData:eventData bytesTransferred:&eventBytes
                completionTimeout:0 error:&eventError];
            result[@"hciCommandCompleteReceived"] = @(eventReceived);
            result[@"hciCommandCompleteBytes"] = @(eventBytes);
            if (eventReceived && eventBytes <= eventData.length) {
                [eventData setLength:eventBytes];
                const uint8_t *bytes = eventData.bytes;
                NSMutableString *hex = [NSMutableString string];
                for (NSUInteger i = 0; i < eventBytes; i++) [hex appendFormat:@"%02X%@", bytes[i], i + 1 == eventBytes ? @"" : @" "];
                result[@"hciCommandCompleteHex"] = hex;
            } else {
                result[@"hciCommandCompleteError"] = eventError.localizedDescription ?: @"No HCI Command Complete event received";
                result[@"hciCommandCompleteErrorDomain"] = eventError.domain ?: @"";
                result[@"hciCommandCompleteErrorCode"] = @(eventError.code);
            }
        } else {
            result[@"hciCommandCompleteError"] = @"Interrupt-IN endpoint 0x81 pipe was not created";
        }
        if (aclOutPipe) {
            // Header-only ACL payload for an unused handle. The emulator logs
            // and accepts it without changing any pairing/session state.
            const uint8_t aclBytes[] = {0x01, 0x20, 0x00, 0x00};
            NSMutableData *aclPacket = [NSMutableData dataWithBytes:aclBytes length:sizeof(aclBytes)];
            NSUInteger aclBytesSent = 0;
            NSError *aclError = nil;
            BOOL aclSent = [aclOutPipe sendIORequestWithData:aclPacket bytesTransferred:&aclBytesSent
                completionTimeout:2 error:&aclError];
            result[@"hciAclBulkAccepted"] = @(aclSent);
            result[@"hciAclBulkBytes"] = @(aclBytesSent);
            if (!aclSent) {
                result[@"hciAclBulkError"] = aclError.localizedDescription ?: @"ACL bulk OUT transfer failed";
                result[@"hciAclBulkErrorDomain"] = aclError.domain ?: @"";
                result[@"hciAclBulkErrorCode"] = @(aclError.code);
            }
        } else {
            result[@"hciAclBulkError"] = @"Bulk-OUT endpoint 0x02 pipe was not created";
        }
        if (eventPipe) {
#if !__has_feature(objc_arc)
            [eventPipe release];
#endif
        }
        if (aclOutPipe) {
#if !__has_feature(objc_arc)
            [aclOutPipe release];
#endif
        }
        int rc = emitProbeResult(result, resultJSON);
        [interface destroy];
#if !__has_feature(objc_arc)
        [interface release];
        [result release];
#endif
        return rc;
    }
}

// Select only the Bulk Serialization alternate on a known synthetic USB HCI
// interface. Do not send HCI commands here: the active class driver owns that
// traffic. This diagnostic exists to report whether IOUSBHost lets a separate
// client open and switch the virtual interface.
int vcom_select_usb_host_bulk_alternate(unsigned short vendorID, unsigned short productID,
                                        unsigned char configuration,
                                        char **resultJSON) {
    @autoreleasepool {
        NSDictionary *base = @{
            @"api": @"IOUSBHostInterface.selectAlternateSetting",
            @"vendorID": @(vendorID), @"productID": @(productID),
            @"configuration": @(configuration), @"interfaceNumber": @0,
            @"requestedAlternateSetting": @1
        };
        CFMutableDictionaryRef matching = [IOUSBHostInterface createMatchingDictionaryWithVendorID:@(vendorID)
            productID:@(productID) bcdDevice:nil interfaceNumber:@0
            configurationValue:@(configuration) interfaceClass:nil interfaceSubclass:nil
            interfaceProtocol:nil speed:nil productIDArray:nil];
        io_service_t service = copyVirtualUserHCIService(matching);
        if (service == IO_OBJECT_NULL) {
            NSMutableDictionary *result = [base mutableCopy];
            result[@"error"] = @"No matching configured virtual AppleUSBUserHCI interface is registered";
            int rc = emitProbeResult(result, resultJSON);
#if !__has_feature(objc_arc)
            [result release];
#endif
            return rc ? rc : 3;
        }

        NSError *error = nil;
        IOUSBHostInterface *interface = [[IOUSBHostInterface alloc] initWithIOService:service
            options:0 queue:nil error:&error interestHandler:nil];
        IOObjectRelease(service);
        if (!interface) {
            NSMutableDictionary *result = [base mutableCopy];
            result[@"error"] = error.localizedDescription ?: @"Could not open IOUSBHostInterface";
            result[@"domain"] = error.domain ?: @"";
            result[@"code"] = @(error.code);
            int rc = emitProbeResult(result, resultJSON);
#if !__has_feature(objc_arc)
            [result release];
#endif
            return rc ? rc : 4;
        }

        NSMutableDictionary *result = [base mutableCopy];
        const IOUSBInterfaceDescriptor *before = interface.interfaceDescriptor;
        if (before) result[@"alternateSettingBefore"] = @(before->bAlternateSetting);
        BOOL selected = [interface selectAlternateSetting:1 error:&error];
        result[@"selected"] = @(selected);
        if (!selected) {
            result[@"error"] = error.localizedDescription ?: @"selectAlternateSetting(1) failed";
            result[@"domain"] = error.domain ?: @"";
            result[@"code"] = @(error.code);
        } else {
            const IOUSBInterfaceDescriptor *after = interface.interfaceDescriptor;
            if (after) result[@"alternateSettingAfter"] = @(after->bAlternateSetting);
            result[@"warning"] = @"Selecting an alternate setting closes pipes on this interface and may interrupt the active Bluetooth host session.";
        }
        int rc = emitProbeResult(result, resultJSON);
        [interface destroy];
#if !__has_feature(objc_arc)
        [interface release];
        [result release];
#endif
        return selected ? rc : (rc ? rc : 5);
    }
}
