//go:build darwin && cgo

// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
package machost

/*
#include "queue_native.h"
*/
import "C"
import (
	"bluetoothaudiocables/internal/usbipclient"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"unsafe"
)

type nativeNormalSource interface {
	capture() (NativeMessage, uint64, error)
	complete(NativeMessage, uint64, uint32, nativeCompletionKind) bool
}

// nativeStageQueue snapshots one currently published EP0 phase. Apple advances
// this state machine one Setup/Normal/Status completion at a time; unlike the
// bulk adapter, it keeps the control direction selected by the preceding Setup.
type nativeStageQueue struct {
	source          nativeNormalSource
	endpoint        uint8
	input           bool
	closed          bool
	sequence, token uint64
	message         NativeMessage
	address         uint64
}

func (q *nativeStageQueue) setDirection(input bool) { q.input = input }
func (q *nativeStageQueue) owns() bool {
	if q.closed || q.token == 0 {
		return false
	}
	message, address, err := q.source.capture()
	return err == nil && address == q.address && message == q.message
}
func (q *nativeStageQueue) Capture() (NativeQueueBatch, error) {
	if q.closed || q.token != 0 {
		return NativeQueueBatch{}, ErrNativeQueueEmpty
	}
	message, address, err := q.source.capture()
	if err != nil {
		return NativeQueueBatch{}, err
	}
	kind := nativeMessageKind(message)
	if kind != 1 && kind != 2 && kind != 3 {
		return NativeQueueBatch{}, fmt.Errorf("unsupported native transfer stage")
	}
	if address == 0 {
		return NativeQueueBatch{}, fmt.Errorf("native queue has no current message address")
	}
	if q.sequence == ^uint64(0) {
		return NativeQueueBatch{}, fmt.Errorf("native ownership token exhausted")
	}
	q.sequence++
	q.token = q.sequence
	q.message = message
	q.address = address
	batch := NativeQueueBatch{Token: q.token, Messages: []NativeMessage{message}, Outbound: map[uint64][]byte{}}
	if kind == 2 && !q.input && message.Data0 != 0 {
		data, readErr := nativeReadBytes(message.Data1, message.Data0)
		if readErr != nil {
			q.Invalidate()
			return NativeQueueBatch{}, readErr
		}
		batch.Outbound[message.Data1] = data
	}
	return batch, nil
}
func (q *nativeStageQueue) Commit(token uint64, completions []NativeCompletion, input map[uint64][]byte, transferError error) (ok bool) {
	if q.closed || token == 0 || token != q.token {
		return false
	}
	defer func() {
		if !ok {
			q.Invalidate()
		}
	}()
	if !q.owns() || len(completions) != 1 || !completions[0].Requested {
		return false
	}
	actual := completions[0].Actual
	kind := nativeMessageKind(q.message)
	if kind == 1 || kind == 3 {
		if actual != 0 || len(input) != 0 {
			return false
		}
	} else {
		if actual > q.message.Data0 {
			return false
		}
		if q.input {
			if actual == 0 {
				if len(input) != 0 {
					return false
				}
			} else if len(input) != 1 || len(input[q.message.Data1]) != int(actual) {
				return false
			} else if writeErr := nativeWriteBytes(q.message.Data1, input[q.message.Data1]); writeErr != nil {
				return false
			}
		} else if len(input) != 0 {
			return false
		}
	}
	ok = q.source.complete(q.message, q.address, actual, classifyNativeCompletion(transferError))
	q.token = 0
	if !ok || (transferError != nil && !errors.Is(transferError, context.Canceled)) {
		q.closed = true
	}
	return ok
}
func (q *nativeStageQueue) IsInvalidated() bool { return q.closed }
func (q *nativeStageQueue) Invalidate()         { q.closed = true; q.token = 0 }

// Release relinquishes a captured EP0 stage without completing it. EndpointPause
// can cancel the USB/IP operation while the HCI message remains current; after
// resume the same stage is captured again and must receive only one completion.
func (q *nativeStageQueue) Release(token uint64) bool {
	if q.closed || token == 0 || token != q.token {
		return false
	}
	q.token = 0
	return true
}

// objcNormalSource borrows the registry. Caller must keep it alive and perform
// every call on its controller queue until the worker's Done channel closes.
type objcNormalSource struct {
	registry   unsafe.Pointer
	endpoint   uint8
	generation uint64
}

func (s objcNormalSource) capture() (NativeMessage, uint64, error) {
	var message C.vcom_transfer_message
	var address C.uint64_t
	if C.vcom_native_queue_capture(s.registry, C.uint8_t(s.endpoint), C.uint64_t(s.generation), &message, &address) != 0 {
		return NativeMessage{}, 0, ErrNativeQueueEmpty
	}
	return fromC(message), uint64(address), nil
}
func (s objcNormalSource) complete(message NativeMessage, address uint64, actual uint32, kind nativeCompletionKind) bool {
	expected := C.vcom_transfer_message{control: C.uint32_t(message.Control), data0: C.uint32_t(message.Data0), data1: C.uint64_t(message.Data1)}
	return C.vcom_native_queue_complete(s.registry, C.uint8_t(s.endpoint), C.uint64_t(s.generation), C.uint64_t(address), expected, C.uint32_t(actual), C.int(kind)) == 0
}

// nativeNormalQueue is the concrete non-control transfer adapter. It snapshots
// one completion-bearing NormalTransfer or IsochronousTransfer at a time;
// chained Link messages and NoResponse transfers are rejected.
type nativeNormalQueue struct {
	source          nativeNormalSource
	endpoint        uint8
	closed          bool
	sequence, token uint64
	message         NativeMessage
	address         uint64
	lease           *nativeMemoryLease
}

func (q *nativeNormalQueue) owns() bool {
	if q.closed || q.token == 0 {
		return false
	}
	message, address, err := q.source.capture()
	return err == nil && address == q.address && message == q.message
}
func (q *nativeNormalQueue) Capture() (NativeQueueBatch, error) {
	if q.closed || q.token != 0 {
		return NativeQueueBatch{}, ErrNativeQueueEmpty
	}
	message, address, err := q.source.capture()
	if err != nil {
		return NativeQueueBatch{}, err
	}
	kind := nativeMessageKind(message)
	// Link entries terminate a published ring segment. They do not request
	// a transfer completion. The native state machine follows valid links
	// when it processes the next doorbell; keep this worker alive meanwhile.
	if kind == 4 {
		return NativeQueueBatch{}, ErrNativeQueueEmpty
	}
	if q.endpoint == 0 || (kind != 2 && kind != 6) || message.Control&(1<<14) != 0 {
		return NativeQueueBatch{}, fmt.Errorf("native adapter requires a completion-bearing endpoint transfer (kind=%d control=0x%08x data0=0x%08x)", kind, message.Control, message.Data0)
	}
	if address == 0 {
		return NativeQueueBatch{}, fmt.Errorf("native queue has no current message address")
	}
	if q.sequence == ^uint64(0) {
		return NativeQueueBatch{}, fmt.Errorf("native ownership token exhausted")
	}
	q.sequence++
	q.token = q.sequence
	q.message = message
	q.address = address
	lease, err := newNativeMemoryLease(q.endpoint, []NativeMessage{message}, q.owns)
	if err != nil {
		q.token = 0
		return NativeQueueBatch{}, err
	}
	q.lease = lease
	batch := NativeQueueBatch{Token: q.token, Messages: []NativeMessage{message}, Outbound: map[uint64][]byte{}}
	if q.endpoint&0x80 == 0 && message.Data0 != 0 {
		data, err := lease.Read(message.Data1, message.Data0)
		if err != nil {
			q.Invalidate()
			return NativeQueueBatch{}, err
		}
		batch.Outbound[message.Data1] = data
	}
	return batch, nil
}
func (q *nativeNormalQueue) Commit(token uint64, completions []NativeCompletion, input map[uint64][]byte, transferError error) (ok bool) {
	if q.closed || token == 0 || token != q.token {
		return false
	}
	defer func() {
		if !ok {
			q.Invalidate()
		}
	}()
	if q.lease == nil || !q.owns() {
		return false
	}
	actual := uint32(0)
	if transferError == nil || len(completions) != 0 {
		if transferError != nil && !errors.Is(transferError, context.Canceled) {
			var usbError *usbipclient.USBTransferError
			if !errors.As(transferError, &usbError) {
				return false
			}
		}
		if len(completions) != 1 || !completions[0].Requested || completions[0].Actual > q.message.Data0 {
			return false
		}
		actual = completions[0].Actual
		if q.endpoint&0x80 != 0 {
			if actual == 0 && len(input) != 0 || actual > 0 && (len(input) != 1 || len(input[q.message.Data1]) != int(actual)) {
				return false
			}
			if actual > 0 {
				if writeError := q.lease.Write(q.message.Data1, input[q.message.Data1]); writeError != nil {
					transferError = writeError
					actual = 0
				}
			}
		} else if len(input) != 0 {
			return false
		}
	} else if len(input) != 0 {
		return false
	}
	// Network processing already ended. Quiesce all lease access before a failed
	// native completion can transition the endpoint to Halted.
	q.lease.Invalidate()
	q.lease = nil
	ok = q.source.complete(q.message, q.address, actual, classifyNativeCompletion(transferError))
	q.token = 0
	if !ok {
		q.closed = true
	}
	if transferError != nil && !errors.Is(transferError, context.Canceled) {
		q.closed = true
	}
	return ok
}
func (q *nativeNormalQueue) IsInvalidated() bool { return q.closed }

// Release relinquishes a transfer after EndpointPause canceled its USB/IP
// request. The message remains current in Apple's state machine and can be
// captured again after resume, so it must not receive a second completion.
func (q *nativeNormalQueue) Release(token uint64) bool {
	if q.closed || token == 0 || token != q.token || q.lease == nil {
		return false
	}
	q.lease.Invalidate()
	q.lease = nil
	q.token = 0
	return true
}

func (q *nativeNormalQueue) Invalidate() {
	q.closed = true
	q.token = 0
	if q.lease != nil {
		q.lease.Invalidate()
		q.lease = nil
	}
	// This prevents further adapter access. Caller must also shut down/pause the
	// actual endpoint/controller; this method does not acknowledge native teardown.
}

// These values are C-ABI categories, not hardcoded Apple SDK status numbers.
type nativeCompletionKind int

const (
	nativeSuccess         nativeCompletionKind = C.VCOM_COMPLETION_SUCCESS
	nativeTransaction     nativeCompletionKind = C.VCOM_COMPLETION_TRANSACTION
	nativeStall           nativeCompletionKind = C.VCOM_COMPLETION_STALL
	nativeTimeout         nativeCompletionKind = C.VCOM_COMPLETION_TIMEOUT
	nativeOffline         nativeCompletionKind = C.VCOM_COMPLETION_OFFLINE
	nativeProtocol        nativeCompletionKind = C.VCOM_COMPLETION_PROTOCOL
	nativeOverrun         nativeCompletionKind = C.VCOM_COMPLETION_OVERRUN
	nativeResources       nativeCompletionKind = C.VCOM_COMPLETION_RESOURCES
	nativeArgument        nativeCompletionKind = C.VCOM_COMPLETION_ARGUMENT
	nativeEndpointStopped nativeCompletionKind = C.VCOM_COMPLETION_ENDPOINT_STOPPED
)

func classifyNativeCompletion(err error) nativeCompletionKind {
	if err == nil {
		return nativeSuccess
	}
	var usbError *usbipclient.USBTransferError
	if errors.As(err, &usbError) {
		switch usbipclient.ClassifyUSBStatus(usbError.Status) {
		case usbipclient.USBStatusStall:
			return nativeStall
		case usbipclient.USBStatusTimeout:
			return nativeTimeout
		case usbipclient.USBStatusOffline:
			return nativeOffline
		case usbipclient.USBStatusProtocol:
			return nativeProtocol
		case usbipclient.USBStatusOverrun:
			return nativeOverrun
		case usbipclient.USBStatusResources:
			return nativeResources
		case usbipclient.USBStatusArgument:
			return nativeArgument
		default:
			return nativeTransaction
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return nativeTimeout
	}
	if errors.Is(err, context.Canceled) {
		return nativeEndpointStopped
	}
	var transport net.Error
	if errors.As(err, &transport) && transport.Timeout() {
		return nativeTimeout
	}
	if errors.Is(err, usbipclient.ErrSessionClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return nativeOffline
	}
	return nativeTransaction
}
