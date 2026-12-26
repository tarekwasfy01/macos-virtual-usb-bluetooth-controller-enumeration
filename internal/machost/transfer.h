// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#ifndef VCOM_TRANSFER_H
#define VCOM_TRANSFER_H
#include <stdint.h>
// Layout mirrors Apple's IOUSBHostCIMessage; verified by the implementation.
typedef struct { uint32_t control, data0; uint64_t data1; } vcom_transfer_message;
typedef struct {
 uint8_t setup[8];
 uint32_t length;
 uint32_t start_frame;
 uint8_t control_transfer, input, isochronous;
} vcom_decoded_transfer;
// Bounded transaction decoder only. Does not dereference virtual buffer
// addresses, advance Apple queues, or submit completion interrupts.
int vcom_decode_transfer(uint8_t endpoint, const vcom_transfer_message *messages,
 uint32_t count, vcom_decoded_transfer *result);
vcom_transfer_message vcom_setup_message(const uint8_t setup[8]);
vcom_transfer_message vcom_data_message(uint32_t length, uint64_t address);
vcom_transfer_message vcom_isochronous_message(uint32_t length, uint64_t address, uint8_t frame, int asap);
vcom_transfer_message vcom_status_message(void);
// Queue classification: 0 invalid, 1 setup, 2 normal, 3 status, 4 link,
// 5 not ready, 6 isochronous. Classification never dereferences a buffer address.
int vcom_queue_message_kind(vcom_transfer_message message);
vcom_transfer_message vcom_link_message(uint64_t address);
#endif
