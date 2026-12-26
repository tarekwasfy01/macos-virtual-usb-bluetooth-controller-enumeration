// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#import <Foundation/Foundation.h>
#import <IOKit/IOKitLib.h>
#import <IOUSBHost/IOUSBHost.h>
#include <string.h>

static int emitResult(NSDictionary *result, char **outputJSON) {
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
    BOOL matched = NO;
    for (NSUInteger depth = 0; depth < 16; depth++) {
        char className[128] = {0};
        if (IOObjectGetClass(current, className) == KERN_SUCCESS &&
            strstr(className, "AppleUSBUserHCI") != NULL) {
            matched = YES;
            if (current != service) IOObjectRelease(current);
            return matched;
        }
        io_registry_entry_t parent = IO_OBJECT_NULL;
        if (IORegistryEntryGetParentEntry(current, kIOServicePlane, &parent) != KERN_SUCCESS) break;
        if (current != service) IOObjectRelease(current);
        current = parent;
    }
    if (current != service) IOObjectRelease(current);
    return matched;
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

int vcom_configure_usb_host_device(unsigned short vendorID, unsigned short productID,
                                   unsigned char configuration, char **resultJSON) {
    @autoreleasepool {
        NSDictionary *base = @{
            @"vendorID": @(vendorID),
            @"productID": @(productID),
            @"requestedConfiguration": @(configuration),
            @"api": @"IOUSBHostDevice.configureWithValue"
        };
        CFMutableDictionaryRef matching = [IOUSBHostDevice createMatchingDictionaryWithVendorID:@(vendorID)
            productID:@(productID) bcdDevice:nil deviceClass:nil deviceSubclass:nil deviceProtocol:nil
            speed:nil productIDArray:nil];
        if (!matching) {
            NSMutableDictionary *result = [base mutableCopy];
            result[@"error"] = @"Could not create an IOUSBHostDevice matching dictionary";
            int rc = emitResult(result, resultJSON);
#if !__has_feature(objc_arc)
            [result release];
#endif
            return rc ? rc : 1;
        }
        io_service_t service = copyVirtualUserHCIService(matching);
        if (service == IO_OBJECT_NULL) {
            NSMutableDictionary *result = [base mutableCopy];
            result[@"error"] = @"No matching IOUSBHostDevice is currently registered; start the USB/IP attach first";
            int rc = emitResult(result, resultJSON);
#if !__has_feature(objc_arc)
            [result release];
#endif
            return rc ? rc : 3;
        }

        NSError *error = nil;
        IOUSBHostDevice *device = [[IOUSBHostDevice alloc] initWithIOService:service options:0 queue:nil
            error:&error interestHandler:nil];
        IOObjectRelease(service);
        if (!device) {
            NSMutableDictionary *result = [base mutableCopy];
            result[@"error"] = error.localizedDescription ?: @"Could not open IOUSBHostDevice";
            result[@"domain"] = error.domain ?: @"";
            result[@"code"] = @(error.code);
            int rc = emitResult(result, resultJSON);
#if !__has_feature(objc_arc)
            [result release];
#endif
            return rc ? rc : 4;
        }

        BOOL configured = [device configureWithValue:configuration matchInterfaces:YES error:&error];
        const IOUSBConfigurationDescriptor *descriptor = device.configurationDescriptor;
        NSMutableDictionary *result = [base mutableCopy];
        result[@"configured"] = @(configured);
        result[@"activeConfigurationValue"] = descriptor ? @(descriptor->bConfigurationValue) : [NSNull null];
        if (!configured) {
            result[@"error"] = error.localizedDescription ?: @"configureWithValue returned false";
            result[@"domain"] = error.domain ?: @"";
            result[@"code"] = @(error.code);
        }
        int rc = emitResult(result, resultJSON);
        [device destroy];
#if !__has_feature(objc_arc)
        [device release];
        [result release];
#endif
        return rc ? rc : (configured ? 0 : 5);
    }
}
