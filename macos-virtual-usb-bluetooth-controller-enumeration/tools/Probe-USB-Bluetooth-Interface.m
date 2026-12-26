#include <CoreFoundation/CoreFoundation.h>
#include <IOKit/IOCFPlugIn.h>
#include <IOKit/IOKitLib.h>
#include <IOKit/usb/IOUSBLib.h>
#include <mach/mach_error.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static long targetVendor = -1;
static long targetProduct = -1;
static int exactOpenCheck = 0;
static int scoAlternateMatrix = 0;
static int bulkSerializationProbe = 0;
static int bulkHCICommandMatrix = 0;

static long numberProperty(io_service_t service, CFStringRef key, long fallback) {
    CFTypeRef value = IORegistryEntryCreateCFProperty(service, key, kCFAllocatorDefault, 0);
    long result = fallback;
    if (value && CFGetTypeID(value) == CFNumberGetTypeID()) {
        CFNumberGetValue((CFNumberRef)value, kCFNumberLongType, &result);
    }
    if (value) CFRelease(value);
    return result;
}

static int isBluetoothClass(io_service_t service) {
    return numberProperty(service, CFSTR("bInterfaceClass"), -1) == 0xE0 &&
           numberProperty(service, CFSTR("bInterfaceSubClass"), -1) == 0x01 &&
           numberProperty(service, CFSTR("bInterfaceProtocol"), -1) == 0x01;
}

static void probeInterface(io_service_t service) {
    char name[256] = "";
    IORegistryEntryGetName(service, name);
    long number = numberProperty(service, CFSTR("bInterfaceNumber"), -1);
    long alternate = numberProperty(service, CFSTR("bAlternateSetting"), -1);
    long klass = numberProperty(service, CFSTR("bInterfaceClass"), -1);
    long subclass = numberProperty(service, CFSTR("bInterfaceSubClass"), -1);
    long protocol = numberProperty(service, CFSTR("bInterfaceProtocol"), -1);
    long vendor = numberProperty(service, CFSTR("idVendor"), -1);
    long product = numberProperty(service, CFSTR("idProduct"), -1);
    long descriptorEndpoints = numberProperty(service, CFSTR("bNumEndpoints"), -1);
    if (vendor < 0 || product < 0 || klass < 0) return;
    if ((targetVendor >= 0 && vendor != targetVendor) ||
        (targetProduct >= 0 && product != targetProduct)) return;

    fprintf(stdout, "INTERFACE registry=%s vidpid=%04lX:%04lX if=%ld alt=%ld class=%02lX/%02lX/%02lX descriptorEndpoints=%ld\n",
            name, vendor, product, number, alternate, klass, subclass, protocol, descriptorEndpoints);
    if (!isBluetoothClass(service)) return;

    IOCFPlugInInterface **plugin = NULL;
    SInt32 score = 0;
    IOReturn kr = IOCreatePlugInInterfaceForService(
        service, kIOUSBInterfaceUserClientTypeID, kIOCFPlugInInterfaceID, &plugin, &score);
    fprintf(stdout, "  plugin create status=0x%08x (%s) score=%d\n",
            kr, mach_error_string(kr), (int)score);
    if (kr != kIOReturnSuccess || !plugin) return;

    IOUSBInterfaceInterface500 **interface = NULL;
    HRESULT hr = (*plugin)->QueryInterface(
        plugin, CFUUIDGetUUIDBytes(kIOUSBInterfaceInterfaceID500), (LPVOID *)&interface);
    fprintf(stdout, "  IOUSBInterfaceInterface500 query status=0x%08x\n", (unsigned int)hr);
    if (hr != S_OK || !interface) {
        IODestroyPlugInInterface(plugin);
        return;
    }

    UInt8 actualNumber = 0xFF, actualAlt = 0xFF, endpointCount = 0xFF;
    UInt8 actualClass = 0xFF, actualSubclass = 0xFF, actualProtocol = 0xFF;
    IOReturn nkr = (*interface)->GetInterfaceNumber(interface, &actualNumber);
    IOReturn akr = (*interface)->GetAlternateSetting(interface, &actualAlt);
    IOReturn ckr = (*interface)->GetInterfaceClass(interface, &actualClass);
    IOReturn skr = (*interface)->GetInterfaceSubClass(interface, &actualSubclass);
    IOReturn pkr = (*interface)->GetInterfaceProtocol(interface, &actualProtocol);
    IOReturn ecr = (*interface)->GetNumEndpoints(interface, &endpointCount);
    fprintf(stdout, "  getters number=%u(0x%08x) alt=%u(0x%08x) class=%02x(0x%08x) subclass=%02x(0x%08x) protocol=%02x(0x%08x) endpoints=%u(0x%08x)\n",
            actualNumber, nkr, actualAlt, akr, actualClass, ckr, actualSubclass, skr,
            actualProtocol, pkr, endpointCount, ecr);

    if (bulkSerializationProbe && actualNumber == 0 && endpointCount == 3 &&
        nkr == kIOReturnSuccess && ecr == kIOReturnSuccess) {
        IOReturn openResult = (*interface)->USBInterfaceOpen(interface);
        fprintf(stdout, "  bulk-serialization open=0x%08x (%s)\n",
                openResult, mach_error_string(openResult));
        if (openResult == kIOReturnSuccess) {
            IOReturn selectResult = (*interface)->SetAlternateInterface(interface, 1);
            UInt8 selectedAlt = 0xFF, selectedEndpoints = 0xFF;
            IOReturn altResult = (*interface)->GetAlternateSetting(interface, &selectedAlt);
            IOReturn endpointCountResult = (*interface)->GetNumEndpoints(interface, &selectedEndpoints);
            int bulkIn = 0, bulkOut = 0;
            UInt8 inPipe = 0, outPipe = 0;
            fprintf(stdout, "  bulk-serialization select-alt1=0x%08x current=%u(0x%08x) endpoints=%u(0x%08x)\n",
                    selectResult, selectedAlt, altResult, selectedEndpoints, endpointCountResult);
            if (endpointCountResult == kIOReturnSuccess) {
                for (UInt8 pipe = 1; pipe <= selectedEndpoints; ++pipe) {
                    UInt8 direction = 0xFF, number = 0xFF, type = 0xFF, interval = 0xFF;
                    UInt16 packet = 0xFFFF;
                    IOReturn pipeResult = (*interface)->GetPipeProperties(
                        interface, pipe, &direction, &number, &type, &packet, &interval);
                    fprintf(stdout, "  bulk-serialization-pipe pipe=%u status=0x%08x (%s) direction=%u number=%u type=%u packet=%u interval=%u\n",
                            pipe, pipeResult, mach_error_string(pipeResult),
                            direction, number, type, packet, interval);
                    if (pipeResult != kIOReturnSuccess) continue;
                    if (type == kUSBBulk && direction == kUSBIn && number == 2) {
                        bulkIn = 1;
                        inPipe = pipe;
                    }
                    if (type == kUSBBulk && direction == kUSBOut && number == 2) {
                        bulkOut = 1;
                        outPipe = pipe;
                    }
                }
            }
            int pipeCheck = selectResult == kIOReturnSuccess && altResult == kIOReturnSuccess &&
                selectedAlt == 1 && endpointCountResult == kIOReturnSuccess &&
                selectedEndpoints == 2 && bulkIn && bulkOut;
            fprintf(stdout, "  bulk-serialization pipe-check=%s (bulk-in=%d bulk-out=%d)\n",
                    pipeCheck ? "PASS" : "FAIL", bulkIn, bulkOut);
            if (pipeCheck && bulkHCICommandMatrix) {
                static const struct {
                    const char *name;
                    UInt16 opcode;
                    UInt8 parameterLength;
                    UInt8 parameter;
                    UInt8 minimumEventLength;
                } commands[] = {
                    {"Reset", 0x0C03, 0, 0, 7},
                    {"ReadLocalVersion", 0x1001, 0, 0, 15},
                    {"ReadSupportedCommands", 0x1002, 0, 0, 71},
                    {"ReadLocalFeatures", 0x1003, 0, 0, 15},
                    {"ReadBufferSize", 0x1005, 0, 0, 14},
                    {"ReadBDADDR", 0x1009, 0, 0, 13},
                    {"ReadLocalName", 0x0C14, 0, 0, 255},
                    {"LEReadBufferSize", 0x2002, 0, 0, 10},
                    {"LEReadLocalFeatures", 0x2003, 0, 0, 15},
                    {"ReadExtendedFeaturesPage0", 0x1004, 1, 0, 17},
                };
                unsigned passed = 0;
                unsigned failed = 0;
                for (size_t i = 0; i < sizeof(commands) / sizeof(commands[0]); ++i) {
                    UInt8 command[5] = {0x01, (UInt8)(commands[i].opcode & 0xFF),
                        (UInt8)(commands[i].opcode >> 8), commands[i].parameterLength,
                        commands[i].parameter};
                    UInt32 commandLength = 4 + commands[i].parameterLength;
                    IOReturn writeResult = (*interface)->WritePipeTO(
                        interface, outPipe, command, commandLength, 5000, 5000);
                    UInt8 event[512] = {0};
                    UInt32 eventLength = sizeof(event);
                    IOReturn readResult = writeResult == kIOReturnSuccess
                        ? (*interface)->ReadPipeTO(interface, inPipe, event, &eventLength, 5000, 5000)
                        : writeResult;
                    int frameValid = readResult == kIOReturnSuccess && eventLength >= 7 &&
                        event[0] == 0x04 && event[1] == 0x0E &&
                        event[2] == eventLength - 3 &&
                        event[4] == (UInt8)(commands[i].opcode & 0xFF) &&
                        event[5] == (UInt8)(commands[i].opcode >> 8) &&
                        eventLength >= commands[i].minimumEventLength;
                    int statusValid = frameValid && event[6] == 0;
                    int payloadValid = statusValid;
                    if (payloadValid && commands[i].opcode == 0x1001)
                        payloadValid = event[7] >= 0x06 && (event[11] != 0 || event[12] != 0);
                    if (payloadValid && commands[i].opcode == 0x1005)
                        payloadValid = event[7] != 0 || event[8] != 0;
                    if (payloadValid && commands[i].opcode == 0x1009) {
                        int anyAddressByte = 0;
                        for (UInt32 j = 7; j < 13; ++j) anyAddressByte |= event[j];
                        payloadValid = anyAddressByte != 0;
                    }
                    fprintf(stdout, "  bulk-hci-matrix name=%s opcode=0x%04x write=0x%08x read=0x%08x length=%u result=%s event=",
                            commands[i].name, commands[i].opcode, writeResult, readResult,
                            eventLength, payloadValid ? "PASS" : "FAIL");
                    for (UInt32 j = 0; j < eventLength && j < sizeof(event); ++j)
                        fprintf(stdout, "%s%02X", j ? " " : "", event[j]);
                    fputc('\n', stdout);
                    if (payloadValid) ++passed;
                    else ++failed;
                }
                fprintf(stdout, "  bulk-hci-init-command-matrix=%s (%u/%u passed)\n",
                        failed == 0 ? "PASS" : "FAIL", passed,
                        passed + failed);
            } else if (pipeCheck) {
                UInt8 command[] = { 0x01, 0x03, 0x0C, 0x00 };
                IOReturn writeResult = (*interface)->WritePipeTO(
                    interface, outPipe, command, sizeof(command), 5000, 5000);
                fprintf(stdout, "  bulk-serialization HCI-Reset-write=0x%08x (%s)\n",
                        writeResult, mach_error_string(writeResult));
                if (writeResult == kIOReturnSuccess) {
                    UInt8 event[64] = {0};
                    UInt32 eventLength = sizeof(event);
                    IOReturn readResult = (*interface)->ReadPipeTO(
                        interface, inPipe, event, &eventLength, 5000, 5000);
                    fprintf(stdout, "  bulk-serialization event-read=0x%08x (%s) length=%u data=",
                            readResult, mach_error_string(readResult), eventLength);
                    for (UInt32 i = 0; i < eventLength && i < sizeof(event); ++i)
                        fprintf(stdout, "%s%02X", i ? " " : "", event[i]);
                    int validReset = readResult == kIOReturnSuccess && eventLength >= 7 &&
                        event[0] == 0x04 && event[1] == 0x0E && event[2] >= 4 &&
                        event[4] == 0x03 && event[5] == 0x0C && event[6] == 0x00;
                    fprintf(stdout, "\n  bulk-serialization HCI-Reset-roundtrip=%s\n",
                            validReset ? "PASS" : "FAIL");
                }
            }
            IOReturn restoreResult = (*interface)->SetAlternateInterface(interface, 0);
            fprintf(stdout, "  bulk-serialization restore-alt0=0x%08x (%s)\n",
                    restoreResult, mach_error_string(restoreResult));
            IOReturn closeResult = (*interface)->USBInterfaceClose(interface);
            fprintf(stdout, "  bulk-serialization close=0x%08x (%s)\n",
                    closeResult, mach_error_string(closeResult));
        }
    } else if (exactOpenCheck && actualNumber == 0 && endpointCount == 3 &&
        nkr == kIOReturnSuccess && ecr == kIOReturnSuccess) {
        IOReturn openResult = (*interface)->USBInterfaceOpen(interface);
        fprintf(stdout, "  exact-check open=0x%08x (%s)\n",
                openResult, mach_error_string(openResult));
        if (openResult == kIOReturnSuccess) {
            int interruptIn = 0, bulkIn = 0, bulkOut = 0;
            int propertiesValid = 1, packetSizesValid = 1;
            int endpointAddresses[256] = {0};
            int suggestedEvent = 0, suggestedBulkIn = 0, suggestedBulkOut = 0;
            for (UInt8 pipe = 1; pipe <= endpointCount; ++pipe) {
                UInt8 direction = 0xFF, number = 0xFF, type = 0xFF, interval = 0xFF;
                UInt16 packet = 0xFFFF;
                IOReturn pipeResult = (*interface)->GetPipeProperties(
                    interface, pipe, &direction, &number, &type, &packet, &interval);
                fprintf(stdout, "  exact-pipe pipe=%u status=0x%08x (%s) direction=%u number=%u type=%u packet=%u interval=%u\n",
                        pipe, pipeResult, mach_error_string(pipeResult),
                        direction, number, type, packet, interval);
                if (pipeResult != kIOReturnSuccess) {
                    propertiesValid = 0;
                    continue;
                }
                UInt8 address = (UInt8)(number | (direction == kUSBIn ? 0x80 : 0));
                if (number == 0 || number >= 16 || endpointAddresses[address])
                    propertiesValid = 0;
                else
                    endpointAddresses[address] = 1;
                if (packet == 0) packetSizesValid = 0;
                if (type == kUSBInterrupt && direction == kUSBIn) {
                    interruptIn = 1;
                    suggestedEvent |= number == 1;
                }
                if (type == kUSBBulk && direction == kUSBIn) {
                    bulkIn = 1;
                    suggestedBulkIn |= number == 2;
                }
                if (type == kUSBBulk && direction == kUSBOut) {
                    bulkOut = 1;
                    suggestedBulkOut |= number == 2;
                }
            }
            int exact = interruptIn && bulkIn && bulkOut && propertiesValid && packetSizesValid;
            fprintf(stdout, "  exact-check result=%s (interrupt-in=%d bulk-in=%d bulk-out=%d properties-valid=%d packet-sizes-valid=%d)\n",
                    exact ? "PASS" : "FAIL", interruptIn, bulkIn, bulkOut,
                    propertiesValid, packetSizesValid);
            fprintf(stdout, "  exact-check suggested-endpoint-addresses=%s (0x81=%d 0x82=%d 0x02=%d; informational, addresses may be dynamically assigned)\n",
                    suggestedEvent && suggestedBulkIn && suggestedBulkOut ? "MATCH" : "DIFFER",
                    suggestedEvent, suggestedBulkIn, suggestedBulkOut);
            IOReturn closeResult = (*interface)->USBInterfaceClose(interface);
            fprintf(stdout, "  exact-check close=0x%08x (%s)\n",
                    closeResult, mach_error_string(closeResult));
        }
    } else if (scoAlternateMatrix && actualNumber == 1 && endpointCount == 2 &&
               nkr == kIOReturnSuccess && ecr == kIOReturnSuccess) {
        // bluetoothd's matching path also opens the separate isochronous
        // interface. Probe that live IOUSBLib behavior, not just descriptors,
        // because a zero-bandwidth alt-0 descriptor can still fail at Open.
        IOReturn openResult = (*interface)->USBInterfaceOpen(interface);
        fprintf(stdout, "  exact-sco-check open=0x%08x (%s)\n",
                openResult, mach_error_string(openResult));
        if (openResult == kIOReturnSuccess) {
            static const UInt16 expectedPacketSizes[] = { 0, 9, 17, 25, 33, 49, 63 };
            int allAlternatesPass = 1;
            for (UInt8 alt = 0; alt < sizeof(expectedPacketSizes) / sizeof(expectedPacketSizes[0]); ++alt) {
                IOReturn selectResult = (*interface)->SetAlternateInterface(interface, alt);
                UInt8 selectedAlt = 0xFF, selectedEndpoints = 0xFF;
                IOReturn altResult = (*interface)->GetAlternateSetting(interface, &selectedAlt);
                IOReturn endpointCountResult = (*interface)->GetNumEndpoints(interface, &selectedEndpoints);
                int isocIn = 0, isocOut = 0, packetSizesMatch = 1;
                if (altResult == kIOReturnSuccess && endpointCountResult == kIOReturnSuccess &&
                    selectedEndpoints == 2) {
                    for (UInt8 pipe = 1; pipe <= selectedEndpoints; ++pipe) {
                        UInt8 direction = 0xFF, number = 0xFF, type = 0xFF, interval = 0xFF;
                        UInt16 packet = 0xFFFF;
                        IOReturn pipeResult = (*interface)->GetPipeProperties(
                            interface, pipe, &direction, &number, &type, &packet, &interval);
                        fprintf(stdout, "  exact-sco-alt=%u pipe=%u status=0x%08x (%s) direction=%u number=%u type=%u packet=%u interval=%u\n",
                                alt, pipe, pipeResult, mach_error_string(pipeResult),
                                direction, number, type, packet, interval);
                        if (pipeResult != kIOReturnSuccess) {
                            packetSizesMatch = 0;
                            continue;
                        }
                        isocIn |= type == kUSBIsoc && direction == kUSBIn;
                        isocOut |= type == kUSBIsoc && direction == kUSBOut;
                        packetSizesMatch &= type == kUSBIsoc && packet == expectedPacketSizes[alt];
                    }
                } else {
                    packetSizesMatch = 0;
                }
                int altPass = selectResult == kIOReturnSuccess && altResult == kIOReturnSuccess &&
                    selectedAlt == alt && endpointCountResult == kIOReturnSuccess &&
                    selectedEndpoints == 2 && isocIn && isocOut && packetSizesMatch;
                fprintf(stdout, "  exact-sco-alt=%u select=0x%08x current=%u(0x%08x) endpoints=%u(0x%08x) result=%s\n",
                        alt, selectResult, selectedAlt, altResult, selectedEndpoints,
                        endpointCountResult, altPass ? "PASS" : "FAIL");
                allAlternatesPass &= altPass;
            }
            fprintf(stdout, "  exact-sco-check result=%s (alternate-settings=0..6)\n",
                    allAlternatesPass ? "PASS" : "FAIL");
            IOReturn restoreResult = (*interface)->SetAlternateInterface(interface, 0);
            fprintf(stdout, "  exact-sco-check restore-alt0=0x%08x (%s)\n",
                    restoreResult, mach_error_string(restoreResult));
            IOReturn closeResult = (*interface)->USBInterfaceClose(interface);
            fprintf(stdout, "  exact-sco-check close=0x%08x (%s)\n",
                    closeResult, mach_error_string(closeResult));
        }
    } else if (exactOpenCheck && actualNumber == 0) {
        fprintf(stdout, "  exact-check skipped (interface 0 must expose exactly 3 endpoints)\n");
    }

    // GetEndpointProperties is descriptor-only and does not open or seize the
    // interface. Probe alternate settings 0..6 like the current Bluetooth USB
    // profile, recording only successful descriptor lookups.
    const UInt8 directions[] = { kUSBOut, kUSBIn };
    for (UInt8 alt = 0; alt <= 6; ++alt) {
        for (UInt8 ep = 1; ep <= 15; ++ep) {
            for (size_t d = 0; d < sizeof(directions) / sizeof(directions[0]); ++d) {
                UInt8 direction = directions[d];
                UInt8 transferType = 0xFF, interval = 0xFF;
                UInt16 maxPacket = 0xFFFF;
                IOReturn epr = (*interface)->GetEndpointProperties(
                    interface, alt, ep, direction, &transferType, &maxPacket, &interval);
                if (epr == kIOReturnSuccess) {
                    fprintf(stdout, "  endpoint alt=%u address=%02x transferType=%u maxPacket=%u interval=%u\n",
                            alt, ep | (direction == kUSBIn ? 0x80 : 0), transferType,
                            maxPacket, interval);
                }
            }
        }
    }

    (*interface)->Release(interface);
    IODestroyPlugInInterface(plugin);
}

int main(int argc, char **argv) {
    for (int i = 1; i < argc; ++i) {
        if (strcmp(argv[i], "--exact-check") == 0) {
            exactOpenCheck = 1;
        } else if (strcmp(argv[i], "--sco-alt-matrix") == 0) {
            scoAlternateMatrix = 1;
        } else if (strcmp(argv[i], "--bulk-serialization-probe") == 0) {
            bulkSerializationProbe = 1;
        } else if (strcmp(argv[i], "--hci-init-command-matrix") == 0) {
            bulkSerializationProbe = 1;
            bulkHCICommandMatrix = 1;
        } else if (strcmp(argv[i], "--vendor") == 0 && i + 1 < argc) {
            targetVendor = strtol(argv[++i], NULL, 0);
        } else if (strcmp(argv[i], "--product") == 0 && i + 1 < argc) {
            targetProduct = strtol(argv[++i], NULL, 0);
        } else {
            fprintf(stderr, "usage: %s [--vendor VID --product PID] [--exact-check] [--sco-alt-matrix] [--bulk-serialization-probe|--hci-init-command-matrix]\n", argv[0]);
            return 2;
        }
    }
    if ((exactOpenCheck || scoAlternateMatrix || bulkSerializationProbe) &&
        (targetVendor < 0 || targetProduct < 0)) {
        fprintf(stderr, "opening probes require --vendor and --product to limit access to one test device\n");
        return 2;
    }
    io_iterator_t iterator = IO_OBJECT_NULL;
    kern_return_t kr = IOServiceGetMatchingServices(
        kIOMainPortDefault, IOServiceMatching("IOUSBHostInterface"), &iterator);
    if (kr != KERN_SUCCESS) {
        fprintf(stderr, "IOServiceGetMatchingServices failed: 0x%08x\n", kr);
        return 1;
    }
    io_service_t service;
    while ((service = IOIteratorNext(iterator)) != IO_OBJECT_NULL) {
        probeInterface(service);
        IOObjectRelease(service);
    }
    IOObjectRelease(iterator);
    return 0;
}
