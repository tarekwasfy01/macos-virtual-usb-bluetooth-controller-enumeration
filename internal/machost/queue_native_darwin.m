// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#import "devices_darwin.h"
#import <IOUSBHost/IOUSBHostControllerInterfaceHelpers.h>
#include "queue_native.h"
#include <stdlib.h>
#include <stdio.h>

int vcom_native_queue_capture(void *registry, uint8_t endpoint, uint64_t generation,
                             vcom_transfer_message *output, uint64_t *address) {
    if (!registry || !output || !address) return 1;
    *output = (vcom_transfer_message){0};
    *address = 0;
    VCOMHostDeviceRegistry *devices = (__bridge VCOMHostDeviceRegistry *)registry;
    IOUSBHostCIMessage message = {0};
    uint64_t nativeAddress = 0;
    if (![devices captureEndpoint:endpoint generation:generation message:&message
                          address:&nativeAddress error:NULL]) return 1;
    BOOL traceCI = getenv("VCOM_USBIP_TRACE_CI") != NULL;
    BOOL traceAudio = getenv("VCOM_USBIP_TRACE_AUDIO") != NULL;
    BOOL setInterface = IOUSBHostCIMessageTypeFromMessage(&message) == IOUSBHostCIMessageTypeSetupTransfer &&
        (message.data1 & 0xffff) == 0x0b01;
    if (traceCI || (traceAudio && ((endpoint & 0x0f) == 3 || setInterface)))
        NSLog(@"VCOM CI transfer endpoint=0x%02x generation=%llu address=%016llx control=%08x data0=%08x data1=%016llx",
              endpoint, (unsigned long long)generation, (unsigned long long)nativeAddress,
              message.control, message.data0, (unsigned long long)message.data1);
    if (getenv("VCOM_USBIP_TRACE_AUDIO") != NULL &&
        IOUSBHostCIMessageTypeFromMessage(&message) == IOUSBHostCIMessageTypeIsochronousTransfer) {
        uint32_t frame = (message.control & IOUSBHostCIIsochronousTransferControlFrameNumber) >>
            IOUSBHostCIIsochronousTransferControlFrameNumberPhase;
        BOOL asap = (message.control & IOUSBHostCIIsochronousTransferControlASAP) != 0;
        NSLog(@"VCOM ISO request endpoint=0x%02x generation=%llu frame=%u asap=%d bytes=%u buffer=0x%llx",
              endpoint, (unsigned long long)generation, frame, asap,
              message.data0 & IOUSBHostCINormalTransferData0Length,
              (unsigned long long)message.data1);
        fprintf(stderr, "VCOM ISO request endpoint=0x%02x generation=%llu frame=%u asap=%d bytes=%u\n",
                endpoint, (unsigned long long)generation, frame, asap,
                message.data0 & IOUSBHostCINormalTransferData0Length);
    }
    output->control = message.control;
    output->data0 = message.data0;
    output->data1 = message.data1;
    *address = nativeAddress;
    return 0;
}

int vcom_native_queue_complete(void *registry, uint8_t endpoint, uint64_t generation,
                              uint64_t address, vcom_transfer_message expected,
                              uint32_t actual, int kind) {
    uint32_t type = (expected.control & IOUSBHostCIMessageControlType) >> IOUSBHostCIMessageControlTypePhase;
    BOOL trace = endpoint == 0 && getenv("VCOM_USBIP_TRACE_CI") != NULL;
    if (trace) NSLog(@"VCOM EP0 completion begin registry=%p endpoint=%u generation=%llu message=%016llx type=%u control=%08x data0=%08x data1=%016llx actual=%u kind=%d",
        registry, endpoint, (unsigned long long)generation, (unsigned long long)address,
        type,expected.control,expected.data0,(unsigned long long)expected.data1,actual,kind);
    if (trace && type == IOUSBHostCIMessageTypeSetupTransfer) {
        uint64_t setup = expected.data1;
        NSLog(@"VCOM EP0 SETUP completion bmRequestType=0x%02llx bRequest=0x%02llx wValue=0x%04llx wIndex=0x%04llx wLength=%llu actual=%u kind=%d",
              setup & 0xff, (setup >> 8) & 0xff, (setup >> 16) & 0xffff,
              (setup >> 32) & 0xffff, (setup >> 48) & 0xffff, actual, kind);
    }
    if (kind < VCOM_COMPLETION_SUCCESS || kind > VCOM_COMPLETION_ENDPOINT_STOPPED || !registry || !address ||
        !(expected.control & IOUSBHostCIMessageControlValid) ||
        (expected.control & IOUSBHostCIMessageControlNoResponse) ||
        (type != IOUSBHostCIMessageTypeSetupTransfer &&
         type != IOUSBHostCIMessageTypeNormalTransfer &&
         type != IOUSBHostCIMessageTypeIsochronousTransfer &&
         type != IOUSBHostCIMessageTypeStatusTransfer)) {
        if (trace) NSLog(@"VCOM EP0 completion rejected: invalid args/message message=%016llx kind=%d control=%08x type=%u",
            (unsigned long long)address,kind,expected.control,type);
        return 1;
    }
    if (type == IOUSBHostCIMessageTypeNormalTransfer || type == IOUSBHostCIMessageTypeIsochronousTransfer) {
        if (type == IOUSBHostCIMessageTypeIsochronousTransfer &&
            (expected.control & ~(IOUSBHostCIMessageControlType|IOUSBHostCIMessageControlValid|
                                  IOUSBHostCIMessageControlNoResponse|IOUSBHostCIIsochronousTransferControlFrameNumber|
                                  IOUSBHostCIIsochronousTransferControlASAP))) {
            if (trace) NSLog(@"VCOM EP0 completion rejected: unexpected isoch control message=%016llx control=%08x",
                (unsigned long long)address,expected.control);
            return 1;
        }
        if ((expected.data0 & ~IOUSBHostCINormalTransferData0Length) ||
            actual > (expected.data0 & IOUSBHostCINormalTransferData0Length)) {
            if (trace) NSLog(@"VCOM EP0 completion rejected: invalid length message=%016llx data0=%08x actual=%u",
                (unsigned long long)address,expected.data0,actual);
            return 1;
        }
    } else if (expected.data0 || actual ||
               (type == IOUSBHostCIMessageTypeStatusTransfer && expected.data1)) {
        if (trace) NSLog(@"VCOM EP0 completion rejected: invalid control/status shape message=%016llx type=%u data0=%08x data1=%016llx actual=%u",
            (unsigned long long)address,type,expected.data0,(unsigned long long)expected.data1,actual);
        return 1;
    }
    VCOMHostDeviceRegistry *devices = (__bridge VCOMHostDeviceRegistry *)registry;
    const IOUSBHostCIMessage *message = (const IOUSBHostCIMessage *)(uintptr_t)address;
    IOUSBHostCIMessage expectedMessage = {0};
    expectedMessage.control = expected.control;
    expectedMessage.data0 = expected.data0;
    expectedMessage.data1 = expected.data1;
    IOUSBHostCIMessageStatus status = (IOUSBHostCIMessageStatus)vcom_native_completion_status(kind);
    BOOL completed = [devices completeEndpoint:endpoint generation:generation message:message
                                      expected:expectedMessage status:status length:actual error:NULL];
    if (endpoint != 0 && type == IOUSBHostCIMessageTypeIsochronousTransfer &&
        getenv("VCOM_USBIP_TRACE_AUDIO") != NULL) {
        NSLog(@"VCOM ISO completion endpoint=0x%02x generation=%llu actual=%u status=%u completed=%d",
              endpoint, (unsigned long long)generation, actual, (unsigned)status, completed);
        fprintf(stderr, "VCOM ISO completion endpoint=0x%02x generation=%llu actual=%u status=%u completed=%d\n",
                endpoint, (unsigned long long)generation, actual, (unsigned)status, completed);
    }
    if (trace) NSLog(@"VCOM EP0 completion end message=%016llx completed=%d status=%u",
        (unsigned long long)address, completed,(unsigned)status);
    return completed ? 0 : 1;
}

uint32_t vcom_native_completion_status(int kind) {
 switch (kind) {
 case VCOM_COMPLETION_SUCCESS: return IOUSBHostCIMessageStatusSuccess;
 case VCOM_COMPLETION_STALL: return IOUSBHostCIMessageStatusStallError;
 case VCOM_COMPLETION_TIMEOUT: return IOUSBHostCIMessageStatusTimeout;
 case VCOM_COMPLETION_OFFLINE: return IOUSBHostCIMessageStatusOffline;
 case VCOM_COMPLETION_PROTOCOL: return IOUSBHostCIMessageStatusProtocolError;
 case VCOM_COMPLETION_OVERRUN: return IOUSBHostCIMessageStatusOverrunError;
 case VCOM_COMPLETION_RESOURCES: return IOUSBHostCIMessageStatusNoResources;
 case VCOM_COMPLETION_ARGUMENT: return IOUSBHostCIMessageStatusBadArgument;
 case VCOM_COMPLETION_ENDPOINT_STOPPED: return IOUSBHostCIMessageStatusEndpointStopped;
 default: return IOUSBHostCIMessageStatusTransactionError;
 }
}
