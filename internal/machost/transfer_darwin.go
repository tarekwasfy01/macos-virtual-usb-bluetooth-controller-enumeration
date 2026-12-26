//go:build darwin && cgo

// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
package machost

/*
#include "transfer.h"
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"bluetoothaudiocables/internal/usbipclient"
)

// NativeMessage is a value copy of an Apple IOUSBHostCIMessage. Queue pointers
// must only be read while the corresponding endpoint state permits access.
type NativeMessage struct {
	Control, Data0 uint32
	Data1          uint64
}
type NativeTransaction struct {
	Endpoint               uint8
	Setup                  [8]byte
	ControlTransfer, Input bool
	Isochronous            bool
	StartFrame             uint32
	Length                 uint32
	messages               []NativeMessage
}

// NativeMemory must copy, not retain, data. A live implementation must enforce
// buffer ownership until native completion. Tests use isolated memory maps.
type NativeMemory interface {
	Read(address uint64, length uint32) ([]byte, error)
	Write(address uint64, data []byte) error
}

// NativeCompletion describes per-message actual lengths. The queue worker must
// submit completions only where Requested is true and still verify endpoint
// state/current message. This function does not advance native queues.
type NativeCompletion struct {
	Actual    uint32
	Requested bool
}

func fromC(m C.vcom_transfer_message) NativeMessage {
	return NativeMessage{uint32(m.control), uint32(m.data0), uint64(m.data1)}
}
func NativeSetup(setup [8]byte) NativeMessage {
	var data [8]C.uint8_t
	for i, v := range setup {
		data[i] = C.uint8_t(v)
	}
	return fromC(C.vcom_setup_message(&data[0]))
}
func NativeData(length uint32, address uint64) NativeMessage {
	return fromC(C.vcom_data_message(C.uint32_t(length), C.uint64_t(address)))
}
func NativeIsochronous(length uint32, address uint64, frame uint8, asap bool) NativeMessage {
	asapFlag := C.int(0)
	if asap {
		asapFlag = 1
	}
	return fromC(C.vcom_isochronous_message(C.uint32_t(length), C.uint64_t(address), C.uint8_t(frame), asapFlag))
}
func NativeStatus() NativeMessage { return fromC(C.vcom_status_message()) }

func DecodeNativeTransaction(endpoint uint8, messages []NativeMessage) (NativeTransaction, error) {
	var result NativeTransaction
	if len(messages) == 0 || len(messages) > 256 {
		return result, fmt.Errorf("invalid native transaction message count")
	}
	values := make([]C.vcom_transfer_message, len(messages))
	for i, m := range messages {
		values[i] = C.vcom_transfer_message{control: C.uint32_t(m.Control), data0: C.uint32_t(m.Data0), data1: C.uint64_t(m.Data1)}
	}
	var decoded C.vcom_decoded_transfer
	if status := C.vcom_decode_transfer(C.uint8_t(endpoint), &values[0], C.uint32_t(len(values)), &decoded); status != 0 {
		return result, fmt.Errorf("invalid native transaction (%d)", int(status))
	}
	result = NativeTransaction{Endpoint: endpoint, ControlTransfer: decoded.control_transfer != 0, Input: decoded.input != 0,
		Isochronous: decoded.isochronous != 0, StartFrame: uint32(decoded.start_frame), Length: uint32(decoded.length), messages: append([]NativeMessage(nil), messages...)}
	for i := range result.Setup {
		result.Setup[i] = byte(decoded.setup[i])
	}
	return result, nil
}

// NativeTransferBridge is implemented by usbipclient.DeviceBridge and allows
// deterministic scheduling tests without network timing dependencies.
type NativeTransferBridge interface {
	ControlDetailed(context.Context, [8]byte, []byte) (usbipclient.TransferCompletion, error)
	TransferDetailed(context.Context, uint8, []byte, uint32) (usbipclient.TransferCompletion, error)
}

type NativeIsochronousTransferBridge interface {
	TransferIsochronousDetailed(context.Context, uint8, []byte, uint32, uint32) (usbipclient.TransferCompletion, error)
}

// ForwardNativeTransaction translates a copied native transaction to the Go
// USB/IP bridge. Run off the controller queue; marshal completion back to that
// queue and recheck endpoint ownership before accessing live native buffers.
func ForwardNativeTransaction(ctx context.Context, bridge NativeTransferBridge, endpoint uint8, messages []NativeMessage, memory NativeMemory) ([]NativeCompletion, error) {
	transaction, err := DecodeNativeTransaction(endpoint, messages)
	if err != nil {
		return nil, err
	}
	if bridge == nil || memory == nil {
		return nil, fmt.Errorf("missing bridge or native memory adapter")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	first, last := 0, len(transaction.messages)
	if transaction.ControlTransfer {
		first = 1
		last--
	}
	var outbound []byte
	if !transaction.Input {
		outbound = make([]byte, 0, transaction.Length)
		for _, m := range transaction.messages[first:last] {
			if m.Data0 == 0 {
				continue
			}
			data, err := memory.Read(m.Data1, m.Data0)
			if err != nil {
				return nil, err
			}
			if len(data) != int(m.Data0) {
				return nil, fmt.Errorf("short native buffer read")
			}
			outbound = append(outbound, data...)
		}
	}
	var completion usbipclient.TransferCompletion
	if transaction.ControlTransfer {
		completion, err = bridge.ControlDetailed(ctx, transaction.Setup, outbound)
	} else if transaction.Isochronous {
		isoBridge, ok := bridge.(NativeIsochronousTransferBridge)
		if !ok {
			return nil, fmt.Errorf("bridge does not support native isochronous transfers")
		}
		completion, err = isoBridge.TransferIsochronousDetailed(ctx, endpoint, outbound, transaction.Length, transaction.StartFrame)
	} else {
		completion, err = bridge.TransferDetailed(ctx, endpoint, outbound, transaction.Length)
	}
	transferError := err
	if err != nil {
		var usbError *usbipclient.USBTransferError
		if !errors.As(err, &usbError) {
			return nil, err
		}
		// Valid RET_SUBMIT error replies can contain partial bytes. Transport,
		// framing and cancellation errors do not establish a trustworthy count.
	}
	if transaction.Isochronous {
		// The current IOUSBHostControllerInterface adapter publishes one service
		// opportunity per CI message, so USB/IP must return exactly one ISO packet.
		// Validate its descriptor before copying compact USB/IP payload bytes into
		// the native transfer buffer.
		if len(completion.IsoPackets) != 1 {
			return nil, fmt.Errorf("isochronous USB/IP reply has %d packet descriptors; expected one", len(completion.IsoPackets))
		}
		packet := completion.IsoPackets[0]
		if packet.Offset != 0 || packet.Length != transaction.Length ||
			packet.ActualLength != completion.ActualLength || packet.ActualLength > transaction.Length {
			return nil, fmt.Errorf("invalid isochronous USB/IP packet layout: offset=%d length=%d actual=%d transfer_actual=%d expected_length=%d",
				packet.Offset, packet.Length, packet.ActualLength, completion.ActualLength, transaction.Length)
		}
		if packet.Status != 0 && transferError == nil {
			transferError = &usbipclient.USBTransferError{Status: packet.Status}
		}
	}
	received := completion.Data
	if completion.ActualLength > transaction.Length || transaction.Input && len(received) != int(completion.ActualLength) {
		return nil, fmt.Errorf("USB/IP result exceeds native buffer capacity")
	}
	completions := make([]NativeCompletion, len(transaction.messages))
	offset := 0
	remaining := completion.ActualLength
	for i, m := range transaction.messages {
		// Bit 14 is IOUSBHostCIMessageControlNoResponse, verified by SDK-side tests.
		completions[i].Requested = m.Control&(1<<14) == 0
		if i < first || i >= last {
			continue
		}
		actual := min(m.Data0, remaining)
		remaining -= actual
		if transaction.Input {
			if actual > 0 {
				if err := memory.Write(m.Data1, received[offset:offset+int(actual)]); err != nil {
					return nil, err
				}
				offset += int(actual)
			}
		}
		completions[i].Actual = actual
	}
	return completions, transferError
}

func nativeMessageKind(m NativeMessage) int {
	return int(C.vcom_queue_message_kind(C.vcom_transfer_message{control: C.uint32_t(m.Control), data0: C.uint32_t(m.Data0), data1: C.uint64_t(m.Data1)}))
}
func nativeLink(address uint64) NativeMessage { return fromC(C.vcom_link_message(C.uint64_t(address))) }
