#import <Foundation/Foundation.h>
#import <IOKit/IOKitLib.h>
#import <IOUSBHost/IOUSBHost.h>
#include <signal.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static volatile sig_atomic_t stopped;
static BOOL dumpDescriptors;
static BOOL probeIntelVersion;

static void dumpBytes(const char *label, const uint8_t *bytes, size_t length) {
    if (!bytes || length == 0) {
        printf("%s unavailable\n", label);
        return;
    }
    printf("%s length=%zu hex=", label, length);
    for (size_t i = 0; i < length; ++i) printf("%s%02X", i ? " " : "", bytes[i]);
    putchar('\n');
}

static uint16_t readLE16(const uint8_t *bytes) {
    return (uint16_t)bytes[0] | ((uint16_t)bytes[1] << 8);
}

static void dumpConfiguration(const IOUSBConfigurationDescriptor *descriptor) {
    if (!descriptor) {
        puts("configuration descriptor unavailable");
        return;
    }
    const uint8_t *bytes = (const uint8_t *)descriptor;
    if (bytes[0] < 9 || bytes[1] != 2) {
        puts("configuration descriptor has an invalid header");
        return;
    }
    size_t totalLength = readLE16(bytes + 2);
    if (totalLength < bytes[0] || totalLength > 4096) {
        printf("configuration descriptor invalid totalLength=%zu\n", totalLength);
        return;
    }
    dumpBytes("configuration", bytes, totalLength);
    int interfaceNumber = -1;
    int alternateSetting = -1;
    for (size_t offset = 0; offset < totalLength;) {
        uint8_t length = bytes[offset];
        uint8_t type = bytes[offset + 1];
        if (length < 2 || offset + length > totalLength) {
            printf("descriptor parse stopped at offset=%zu length=%u\n", offset, length);
            break;
        }
        if (type == 4 && length >= 9) {
            interfaceNumber = bytes[offset + 2];
            alternateSetting = bytes[offset + 3];
            printf("interface number=%d alt=%d endpoints=%u class=%02X/%02X/%02X\n",
                   interfaceNumber, alternateSetting, bytes[offset + 4],
                   bytes[offset + 5], bytes[offset + 6], bytes[offset + 7]);
        } else if (type == 5 && length >= 7) {
            uint16_t packet = readLE16(bytes + offset + 4);
            printf("endpoint interface=%d alt=%d address=0x%02X transferType=%u maxPacket=%u interval=%u attributes=0x%02X\n",
                   interfaceNumber, alternateSetting, bytes[offset + 2],
                   bytes[offset + 3] & 0x03, packet & 0x07FF,
                   bytes[offset + 6], bytes[offset + 3]);
        } else {
            printf("descriptor type=0x%02X interface=%d alt=%d length=%u\n",
                   type, interfaceNumber, alternateSetting, length);
        }
        offset += length;
    }
}

static void dumpBOS(const IOUSBBOSDescriptor *descriptor) {
    if (!descriptor) {
        puts("bos descriptor unavailable");
        return;
    }
    const uint8_t *bytes = (const uint8_t *)descriptor;
    if (bytes[0] < 5 || bytes[1] != 0x0F) {
        puts("bos descriptor has an invalid header");
        return;
    }
    size_t totalLength = readLE16(bytes + 2);
    if (totalLength < bytes[0] || totalLength > 4096) {
        printf("bos descriptor invalid totalLength=%zu\n", totalLength);
        return;
    }
    dumpBytes("bos", bytes, totalLength);
}

static BOOL probeIntelVersionTLV(IOUSBHostDevice *device) {
    NSError *error = nil;
    CFMutableDictionaryRef matching = [IOUSBHostInterface
        createMatchingDictionaryWithVendorID:@0x8087 productID:@0x0032
        bcdDevice:nil interfaceNumber:@0 configurationValue:@1
        interfaceClass:@0xE0 interfaceSubclass:@0x01 interfaceProtocol:@0x01
        speed:nil productIDArray:nil];
    if (!matching) {
        fputs("Could not create interface-0 matching dictionary.\n", stderr);
        return NO;
    }
    io_iterator_t iterator = IO_OBJECT_NULL;
    kern_return_t result = IOServiceGetMatchingServices(kIOMainPortDefault, matching, &iterator);
    if (result != KERN_SUCCESS) {
        fprintf(stderr, "Interface lookup failed: 0x%x\n", result);
        return NO;
    }

    io_service_t interfaceService = IO_OBJECT_NULL;
    io_service_t candidate = IO_OBJECT_NULL;
    NSUInteger matches = 0;
    while ((candidate = IOIteratorNext(iterator)) != IO_OBJECT_NULL) {
        CFTypeRef location = IORegistryEntryCreateCFProperty(
            candidate, CFSTR("locationID"), kCFAllocatorDefault, 0);
        BOOL isTarget = location && CFGetTypeID(location) == CFNumberGetTypeID();
        if (isTarget) {
            uint32_t value = 0;
            isTarget = CFNumberGetValue((CFNumberRef)location, kCFNumberSInt32Type, &value)
                && value == 0x14C00000;
        }
        if (location) CFRelease(location);
        if (isTarget) {
            ++matches;
            if (matches == 1) interfaceService = candidate;
            else IOObjectRelease(candidate);
        } else {
            IOObjectRelease(candidate);
        }
    }
    IOObjectRelease(iterator);
    if (matches != 1 || interfaceService == IO_OBJECT_NULL) {
        if (interfaceService != IO_OBJECT_NULL) IOObjectRelease(interfaceService);
        fprintf(stderr, "Expected one interface 0 at physical location 0x14C00000; found %lu.\n",
                (unsigned long)matches);
        return NO;
    }

    dispatch_queue_t queue = dispatch_queue_create("com.vcom.bluetooth.fc05-probe",
                                                    DISPATCH_QUEUE_SERIAL);
    IOUSBHostInterface *interface = [[IOUSBHostInterface alloc]
        initWithIOService:interfaceService options:IOUSBHostObjectInitOptionsNone
        queue:queue error:&error interestHandler:nil];
    IOObjectRelease(interfaceService);
    if (!interface) {
        fprintf(stderr, "Interface open failed: %s\n", error.description.UTF8String ?: "unknown error");
        return NO;
    }

    IOUSBHostPipe *eventPipe = [interface copyPipeWithAddress:0x81 error:&error];
    if (!eventPipe) {
        fprintf(stderr, "Interrupt-IN pipe 0x81 unavailable: %s\n",
                error.description.UTF8String ?: "unknown error");
        [interface destroy];
        return NO;
    }

    NSMutableData *event = [NSMutableData dataWithLength:64];
    dispatch_semaphore_t completed = dispatch_semaphore_create(0);
    __block IOReturn completionStatus = kIOReturnNotReady;
    __block NSUInteger eventLength = 0;
    BOOL enqueued = [eventPipe enqueueIORequestWithData:event completionTimeout:0 error:&error
        completionHandler:^(IOReturn status, NSUInteger bytesTransferred) {
            completionStatus = status;
            eventLength = bytesTransferred;
            dispatch_semaphore_signal(completed);
        }];
    if (!enqueued) {
        fprintf(stderr, "Could not queue event read: %s\n", error.description.UTF8String ?: "unknown error");
        eventPipe = nil;
        [interface destroy];
        return NO;
    }

    uint8_t commandBytes[] = {0x05, 0xFC, 0x01, 0xFF};
    NSMutableData *command = [NSMutableData dataWithBytes:commandBytes length:sizeof(commandBytes)];
    IOUSBDeviceRequest request = {0};
    request.bmRequestType = 0x20; // HCI command class request, host-to-device
    request.bRequest = 0x00;
    request.wValue = 0;
    request.wIndex = 0;
    request.wLength = (UInt16)command.length;
    NSUInteger commandLength = 0;
    BOOL sent = [device sendDeviceRequest:request data:command bytesTransferred:&commandLength
        completionTimeout:2.0 error:&error];
    if (!sent) {
        fprintf(stderr, "Intel FC05 read request failed: %s\n", error.description.UTF8String ?: "unknown error");
        [eventPipe abortWithOption:IOUSBHostAbortOptionSynchronous error:nil];
        eventPipe = nil;
        [interface destroy];
        return NO;
    }
    printf("FC05 request transmitted bytes=%lu packet=05 FC 01 FF\n", (unsigned long)commandLength);

    long waitResult = dispatch_semaphore_wait(completed,
        dispatch_time(DISPATCH_TIME_NOW, 5 * NSEC_PER_SEC));
    if (waitResult != 0) {
        fputs("Timed out waiting for the FC05 Command Complete event on 0x81.\n", stderr);
        [eventPipe abortWithOption:IOUSBHostAbortOptionSynchronous error:nil];
        eventPipe = nil;
        [interface destroy];
        return NO;
    }
    if (completionStatus != kIOReturnSuccess) {
        fprintf(stderr, "FC05 event read returned IOReturn 0x%x.\n", completionStatus);
        eventPipe = nil;
        [interface destroy];
        return NO;
    }
    dumpBytes("FC05 command-complete event", event.bytes, MIN(eventLength, event.length));
    const uint8_t *eventBytes = (const uint8_t *)event.bytes;
    BOOL valid = eventLength >= 6 && eventBytes[0] == 0x0E
        && eventBytes[3] == 0x05 && eventBytes[4] == 0xFC;
    printf("FC05 response validation=%s status=0x%02X tlv_length=%lu\n",
           valid ? "matching-command-complete" : "unexpected-event",
           valid ? eventBytes[5] : 0,
           (unsigned long)(valid ? eventLength - 6 : 0));
    eventPipe = nil;
    [interface destroy];
    return valid;
}

static void stopCapture(int signalNumber) {
    (void)signalNumber;
    stopped = 1;
}

int main(int argc, const char *argv[]) {
    @autoreleasepool {
        BOOL capture = NO;
        BOOL unconfigureDuringCapture = NO;
        dumpDescriptors = NO;
        probeIntelVersion = NO;
        int seconds = 10;
        for (int i = 1; i < argc; ++i) {
            if (strcmp(argv[i], "--capture") == 0) {
                capture = YES;
            } else if (strcmp(argv[i], "--unconfigure-during-capture") == 0) {
                capture = YES;
                unconfigureDuringCapture = YES;
            } else if (strcmp(argv[i], "--dump-descriptors") == 0) {
                dumpDescriptors = YES;
            } else if (strcmp(argv[i], "--probe-intel-version") == 0) {
                capture = YES;
                probeIntelVersion = YES;
            } else if (strcmp(argv[i], "--seconds") == 0 && i + 1 < argc) {
                char *end = NULL;
                long parsed = strtol(argv[++i], &end, 10);
                if (!end || *end != '\0' || parsed < 1 || parsed > 120) {
                    fputs("--seconds must be between 1 and 120.\n", stderr);
                    return 2;
                }
                seconds = (int)parsed;
            } else {
                fprintf(stderr, "Usage: %s [--capture] [--unconfigure-during-capture] [--dump-descriptors] [--probe-intel-version] [--seconds 1..120]\n", argv[0]);
                return 2;
            }
        }
        if (argc > 1 && !capture) {
            fprintf(stderr, "Usage: %s [--capture] [--unconfigure-during-capture] [--dump-descriptors] [--probe-intel-version] [--seconds 1..120]\n", argv[0]);
            return 2;
        }
        if (unconfigureDuringCapture && probeIntelVersion) {
            fputs("--unconfigure-during-capture and --probe-intel-version are separate tests; choose one.\n", stderr);
            return 2;
        }
        NSDictionary *criteria = @{
            @"IOProviderClass": @"IOUSBHostDevice",
            @"idVendor": @0x8087,
            @"idProduct": @0x0032,
            @"locationID": @0x14c00000,
        };
        io_iterator_t iterator = IO_OBJECT_NULL;
        kern_return_t result = IOServiceGetMatchingServices(
            kIOMainPortDefault, CFBridgingRetain(criteria), &iterator);
        if (result != KERN_SUCCESS) {
            fprintf(stderr, "USB registry lookup failed: 0x%x\n", result);
            return 1;
        }
        io_service_t device = IOIteratorNext(iterator);
        io_service_t duplicate = IOIteratorNext(iterator);
        IOObjectRelease(iterator);
        if (!device || duplicate) {
            if (device) IOObjectRelease(device);
            if (duplicate) IOObjectRelease(duplicate);
            fputs("Expected exactly one Intel 8087:0032 at 0x14c00000.\n", stderr);
            return 1;
        }
        puts("Matched Intel 8087:0032 at 0x14c00000.");
        if (!capture || geteuid() != 0) {
            IOObjectRelease(device);
            if (capture) fputs("Capture requires sudo for this diagnostic.\n", stderr);
            return capture ? 1 : 0;
        }

        signal(SIGINT, stopCapture);
        signal(SIGTERM, stopCapture);
        signal(SIGHUP, stopCapture);
        NSError *error = nil;
        IOUSBHostDevice *host = [[IOUSBHostDevice alloc]
            initWithIOService:device options:IOUSBHostObjectInitOptionsDeviceCapture
            queue:dispatch_queue_create("com.vcom.bluetooth.capture", DISPATCH_QUEUE_SERIAL)
            error:&error interestHandler:nil];
        IOObjectRelease(device);
        if (!host) {
            fprintf(stderr, "Device capture failed: %s\n", error.description.UTF8String ?: "unknown error");
            return 1;
        }
        if (dumpDescriptors) {
            dumpBytes("device", (const uint8_t *)host.deviceDescriptor,
                      host.deviceDescriptor ? 18 : 0);
            NSError *descriptorError = nil;
            const IOUSBConfigurationDescriptor *configuration =
                [host configurationDescriptorWithIndex:0 error:&descriptorError];
            if (!configuration && descriptorError)
                fprintf(stderr, "configuration descriptor read failed: %s\n",
                        descriptorError.description.UTF8String ?: "unknown error");
            dumpConfiguration(configuration);
            const IOUSBBOSDescriptor *bos = host.capabilityDescriptors;
            dumpBOS(bos);
            fflush(stdout);
        }
        BOOL restoreConfiguration = NO;
        if (unconfigureDuringCapture) {
            NSError *configurationError = nil;
            if (![host configureWithValue:0 matchInterfaces:NO error:&configurationError]) {
                fprintf(stderr, "Temporary SET_CONFIGURATION(0) failed: %s\n",
                        configurationError.description.UTF8String ?: "unknown error");
                [host destroy];
                return 1;
            }
            restoreConfiguration = YES;
            puts("Internal USB controller temporarily unconfigured (SET_CONFIGURATION=0). It remains enumerated on the bus.");
            fflush(stdout);
        }
        if (probeIntelVersion) {
            puts("Read-only Intel FC05/FF probe: this sends one HCI command and captures its event; Bluetooth will be briefly interrupted.");
            fflush(stdout);
            BOOL probeOK = probeIntelVersionTLV(host);
            fflush(stdout);
            [host destroy];
            return probeOK ? 0 : 1;
        }
        printf("Capture opened. Releasing in %d seconds or on Ctrl-C.\n", seconds);
        fflush(stdout);
        for (int i = 0; i < seconds && !stopped; ++i) sleep(1);
        BOOL restored = YES;
        if (restoreConfiguration) {
            NSError *configurationError = nil;
            restored = [host configureWithValue:1 matchInterfaces:NO error:&configurationError];
            if (restored) {
                puts("Internal USB controller configuration restored to 1 before releasing capture.");
            } else {
                fprintf(stderr, "WARNING: restoring Intel USB configuration 1 failed: %s\n",
                        configurationError.description.UTF8String ?: "unknown error");
            }
            fflush(stdout);
        }
        [host destroy];
        puts("Capture released. Check that bluetoothd reopens the Intel device.");
        return restored ? 0 : 1;
    }
}
