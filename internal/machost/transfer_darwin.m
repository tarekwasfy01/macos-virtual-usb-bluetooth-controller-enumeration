// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#import <IOUSBHost/IOUSBHost.h>
#import <IOUSBHost/IOUSBHostControllerInterfaceHelpers.h>
#include "transfer.h"
#include <stddef.h>
#include <string.h>
_Static_assert(sizeof(vcom_transfer_message) == sizeof(IOUSBHostCIMessage), "message size differs");
_Static_assert(offsetof(vcom_transfer_message, data1) == offsetof(IOUSBHostCIMessage, data1), "message layout differs");

static uint32_t typeOf(const vcom_transfer_message *m) {
 return (m->control & IOUSBHostCIMessageControlType) >> IOUSBHostCIMessageControlTypePhase;
}
int vcom_decode_transfer(uint8_t endpoint, const vcom_transfer_message *messages,
 uint32_t count, vcom_decoded_transfer *result) {
 if (!messages || !result || !count || count > 256 || (endpoint & 0x70) || endpoint == 0x80) return 1;
 memset(result, 0, sizeof(*result));
 for (uint32_t i=0;i<count;i++) {
  uint32_t allowed=IOUSBHostCIMessageControlType|IOUSBHostCIMessageControlValid|IOUSBHostCIMessageControlNoResponse;
  if(typeOf(&messages[i])==IOUSBHostCIMessageTypeIsochronousTransfer)
   allowed|=IOUSBHostCIIsochronousTransferControlFrameNumber|IOUSBHostCIIsochronousTransferControlASAP;
  if (!(messages[i].control & IOUSBHostCIMessageControlValid) || (messages[i].control & ~allowed)) return 2;
 }
 result->control_transfer = endpoint == 0;
 uint32_t first=0,last=count;
 if (endpoint == 0) {
  if (count < 2 || typeOf(&messages[0]) != IOUSBHostCIMessageTypeSetupTransfer ||
      typeOf(&messages[count-1]) != IOUSBHostCIMessageTypeStatusTransfer || messages[0].data0 ||
      messages[count-1].data0 || messages[count-1].data1) return 3;
  for (uint32_t i=0;i<8;i++) result->setup[i]=(uint8_t)(messages[0].data1 >> (i*8));
  result->input = !!(result->setup[0] & 0x80);
  first=1;last=count-1;
 } else {
  // One transfer structure per queue snapshot. Queue boundaries and Link
  // messages must be handled by the future queue walker.
  if (count != 1) return 4;
  uint32_t kind=typeOf(&messages[0]);
  if (kind == IOUSBHostCIMessageTypeIsochronousTransfer) {
   uint32_t allowed=IOUSBHostCIMessageControlType|IOUSBHostCIMessageControlValid|
       IOUSBHostCIMessageControlNoResponse|IOUSBHostCIIsochronousTransferControlFrameNumber|
       IOUSBHostCIIsochronousTransferControlASAP;
   if(messages[0].control&~allowed)return 2;
   result->isochronous=1;
   result->start_frame=(messages[0].control&IOUSBHostCIIsochronousTransferControlFrameNumber)>>
       IOUSBHostCIIsochronousTransferControlFrameNumberPhase;
  } else if(messages[0].control&~(IOUSBHostCIMessageControlType|IOUSBHostCIMessageControlValid|IOUSBHostCIMessageControlNoResponse))return 2;
  result->input = !!(endpoint & 0x80);
 }
 uint64_t total=0;
 for (uint32_t i=first;i<last;i++) {
  uint32_t kind=typeOf(&messages[i]);
  if ((kind != IOUSBHostCIMessageTypeNormalTransfer && kind != IOUSBHostCIMessageTypeIsochronousTransfer) ||
      (result->isochronous != (kind == IOUSBHostCIMessageTypeIsochronousTransfer)) ||
      (messages[i].data0 & ~IOUSBHostCINormalTransferData0Length)) return 5;
  uint32_t length=messages[i].data0 & IOUSBHostCINormalTransferData0Length;
  if (length && (!messages[i].data1 || messages[i].data1 > UINT64_MAX-length)) return 6;
  total+=length;
  if (total > 16*1024*1024) return 7;
 }
 if (endpoint == 0 && total != (uint32_t)(result->setup[6] | (result->setup[7]<<8))) return 8;
 result->length=(uint32_t)total;
 return 0;
}
static vcom_transfer_message makeMessage(IOUSBHostCIMessageType type) {
 vcom_transfer_message message={0};
 message.control=IOUSBHostCIMessageControlValid | (type << IOUSBHostCIMessageControlTypePhase);
 return message;
}
vcom_transfer_message vcom_setup_message(const uint8_t setup[8]) {
 vcom_transfer_message message=makeMessage(IOUSBHostCIMessageTypeSetupTransfer);
 for (uint32_t i=0;i<8;i++) message.data1|=((uint64_t)setup[i])<<(i*8);
 return message;
}
vcom_transfer_message vcom_data_message(uint32_t length, uint64_t address) {
 vcom_transfer_message message=makeMessage(IOUSBHostCIMessageTypeNormalTransfer);
 message.data0=length;message.data1=address;
 return message;
}
vcom_transfer_message vcom_isochronous_message(uint32_t length, uint64_t address, uint8_t frame, int asap) {
 vcom_transfer_message message=makeMessage(IOUSBHostCIMessageTypeIsochronousTransfer);
 message.control |= ((uint32_t)frame << IOUSBHostCIIsochronousTransferControlFrameNumberPhase);
 if(asap)message.control |= IOUSBHostCIIsochronousTransferControlASAP;
 message.data0=length;message.data1=address;
 return message;
}
vcom_transfer_message vcom_status_message(void) { return makeMessage(IOUSBHostCIMessageTypeStatusTransfer); }

int vcom_queue_message_kind(vcom_transfer_message message) {
 if (!(message.control & IOUSBHostCIMessageControlValid)) return 5;
 uint32_t allowed=IOUSBHostCIMessageControlType|IOUSBHostCIMessageControlValid|IOUSBHostCIMessageControlNoResponse;
 if(typeOf(&message)==IOUSBHostCIMessageTypeIsochronousTransfer)
  allowed|=IOUSBHostCIIsochronousTransferControlFrameNumber|IOUSBHostCIIsochronousTransferControlASAP;
 if (message.control & ~allowed) return 0;
 switch (typeOf(&message)) {
 case IOUSBHostCIMessageTypeSetupTransfer: return 1;
 case IOUSBHostCIMessageTypeNormalTransfer: return 2;
 case IOUSBHostCIMessageTypeIsochronousTransfer: return 6;
 case IOUSBHostCIMessageTypeStatusTransfer: return 3;
 case IOUSBHostCIMessageTypeLink:
  return message.data0 == 0 && message.data1 != 0 ? 4 : 0;
 default: return 0;
 }
}
vcom_transfer_message vcom_link_message(uint64_t address) {
 vcom_transfer_message message = makeMessage(IOUSBHostCIMessageTypeLink);
 message.control |= IOUSBHostCIMessageControlNoResponse;
 message.data1 = address;
 return message;
}
