//go:build darwin && cgo

// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
package machost

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"
)

var ErrNativeQueueEmpty = errors.New("native endpoint queue empty")

// NativeQueueBatch contains value copies only. Capture must copy OUT buffers
// while the native endpoint still owns them; no kernel pointers escape into a
// goroutine. Token must increase for every captured transaction, including ring
// address reuse, and identify the exact ownership epoch to Commit.
type NativeQueueBatch struct {
	Token    uint64
	Messages []NativeMessage
	Outbound map[uint64][]byte
}

// NativeEndpointQueue methods run only through the supplied serial dispatcher.
// Commit must recheck endpoint state and ownership before writing any IN buffer
// or submitting completions. It returns false when the snapshot is stale.
// Release ends access to a captured stage without completing the native message;
// use it when EndpointPause cancels network work but the HCI stage remains current.
// Invalidate must stop native access, cancel pending work, and invalidate tokens.
// The macOS adapter snapshots and commits a single current transfer message;
// it does not yet walk arbitrary Link rings.
type NativeEndpointQueue interface {
	Capture() (NativeQueueBatch, error)
	Commit(token uint64, completions []NativeCompletion, input map[uint64][]byte, transferError error) bool
	Release(token uint64) bool
	Invalidate()
}

type stagedNativeMemory struct{ outbound, input map[uint64][]byte }

func (m *stagedNativeMemory) Read(address uint64, length uint32) ([]byte, error) {
	data, ok := m.outbound[address]
	if !ok || len(data) != int(length) {
		return nil, fmt.Errorf("missing captured OUT buffer")
	}
	return append([]byte(nil), data...), nil
}
func (m *stagedNativeMemory) Write(address uint64, data []byte) error {
	if _, exists := m.input[address]; exists {
		return fmt.Errorf("overlapping native IN buffer key")
	}
	m.input[address] = append([]byte(nil), data...)
	return nil
}

func (w *NativeEndpointWorker) queueInvalidatedOnError() bool {
	type invalidated interface{ IsInvalidated() bool }
	q, ok := w.queue.(invalidated)
	return ok && q.IsInvalidated()
}

// NativeEndpointWorker performs at most one network transaction per endpoint.
// Doorbell/Close may be called from any goroutine. dispatch must enqueue work
// on the controller's serial queue and remain alive until Done closes. No
// network operation or wait runs on that queue. The worker does not open ports.
type NativeEndpointWorker struct {
	endpoint         uint8
	bridge           NativeTransferBridge
	queue            NativeEndpointQueue
	dispatch         func(func())
	done             chan struct{}
	closed, busy     bool // Mutable worker state belongs to dispatch.
	paused           bool
	closeAfterFlight bool
	pauseWaiters     []chan struct{}
	lastToken        uint64
	cancel           context.CancelFunc
	profile          bool
	profileStarted   time.Time
	profileTransfers uint64
	profileBytes     uint64
}

func NewNativeEndpointWorker(endpoint uint8, bridge NativeTransferBridge, queue NativeEndpointQueue, dispatch func(func())) (*NativeEndpointWorker, error) {
	if endpoint&0x70 != 0 || endpoint == 0x80 || bridge == nil || queue == nil || dispatch == nil {
		return nil, fmt.Errorf("invalid native endpoint worker")
	}
	return &NativeEndpointWorker{endpoint: endpoint, bridge: bridge, queue: queue, dispatch: dispatch, done: make(chan struct{}), profile: os.Getenv("VCOM_USBIP_PERF") != ""}, nil
}
func (w *NativeEndpointWorker) Doorbell()             { w.dispatch(w.pump) }
func (w *NativeEndpointWorker) Done() <-chan struct{} { return w.done }
func (w *NativeEndpointWorker) Pause() <-chan struct{} {
	done := make(chan struct{})
	w.dispatch(func() {
		if w.closed {
			close(done)
			return
		}
		w.paused = true
		w.pauseWaiters = append(w.pauseWaiters, done)
		if w.cancel != nil {
			w.cancel()
		}
		if !w.busy {
			w.finishPause()
		}
	})
	return done
}
func (w *NativeEndpointWorker) Resume() {
	w.dispatch(func() {
		if !w.closed {
			w.paused = false
			w.pump()
		}
	})
}
func (w *NativeEndpointWorker) Close() { w.dispatch(w.stop) }
func (w *NativeEndpointWorker) finishPause() {
	for _, waiter := range w.pauseWaiters {
		close(waiter)
	}
	w.pauseWaiters = nil
	if w.closeAfterFlight && !w.closed {
		w.stop()
	}
}
func (w *NativeEndpointWorker) stop() {
	if w.closed {
		return
	}
	w.closed = true
	w.reportProfile(true)
	if w.cancel != nil {
		w.cancel()
	}
	w.queue.Invalidate()
	if !w.busy {
		close(w.done)
	}
}

func (w *NativeEndpointWorker) reportProfile(final bool) {
	if !w.profile || w.profileTransfers == 0 {
		return
	}
	if final && w.profileTransfers < 256 {
		return
	}
	elapsed := time.Since(w.profileStarted)
	if elapsed <= 0 {
		elapsed = time.Nanosecond
	}
	bytesPerSecond := uint64(float64(w.profileBytes) / elapsed.Seconds())
	fmt.Fprintf(os.Stderr, "VCOM PERF endpoint=0x%02x transfers=%d bytes=%d elapsed_ms=%d bytes_per_second=%d final=%t\n",
		w.endpoint, w.profileTransfers, w.profileBytes, elapsed.Milliseconds(), bytesPerSecond, final)
	w.profileStarted = time.Now()
	w.profileTransfers = 0
	w.profileBytes = 0
}

func (w *NativeEndpointWorker) recordProfile(completions []NativeCompletion) {
	if !w.profile {
		return
	}
	if w.profileTransfers == 0 {
		w.profileStarted = time.Now()
	}
	w.profileTransfers++
	for _, completion := range completions {
		w.profileBytes += uint64(completion.Actual)
	}
	if w.profileTransfers >= 1024 {
		w.reportProfile(false)
	}
}
func (w *NativeEndpointWorker) pump() {
	if w.closed || w.paused || w.busy {
		return
	}
	batch, err := w.queue.Capture()
	if errors.Is(err, ErrNativeQueueEmpty) {
		return
	}
	if err != nil {
		log.Printf("USB host capture failed endpoint=0x%02x: %v", w.endpoint, err)
		w.stop()
		return
	}
	if batch.Token == 0 || batch.Token <= w.lastToken {
		log.Printf("USB host invalid ownership token endpoint=0x%02x token=%d previous=%d", w.endpoint, batch.Token, w.lastToken)
		w.stop()
		return
	}
	w.lastToken = batch.Token
	// Capture's caller can reuse its objects after returning. Isolate both the
	// transaction metadata and OUT bytes before leaving the owning queue.
	messages := append([]NativeMessage(nil), batch.Messages...)
	transaction, decodeError := DecodeNativeTransaction(w.endpoint, messages)
	if decodeError != nil {
		log.Printf("USB host decode failed endpoint=0x%02x: %v", w.endpoint, decodeError)
		w.queue.Commit(batch.Token, nil, nil, decodeError)
		return
	}
	memory := &stagedNativeMemory{outbound: make(map[uint64][]byte), input: make(map[uint64][]byte)}
	if !transaction.Input {
		first, last := 0, len(messages)
		if transaction.ControlTransfer {
			first = 1
			last--
		}
		for _, message := range messages[first:last] {
			if message.Data0 == 0 {
				continue
			}
			data, ok := batch.Outbound[message.Data1]
			if !ok || len(data) != int(message.Data0) {
				w.queue.Commit(batch.Token, nil, nil, fmt.Errorf("missing captured OUT buffer"))
				return
			}
			memory.outbound[message.Data1] = append([]byte(nil), data...)
		}
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if persistent, ok := w.bridge.(interface{ IsPendingIN(uint8) bool }); ok &&
		transaction.Input && persistent.IsPendingIN(w.endpoint) {
		// USB/IP interrupt and bulk IN URBs are data waits, not polling RPCs
		// with an arbitrary 10-second expiry. Pause/Close cancels them explicitly.
		ctx, cancel = context.WithCancel(context.Background())
	} else {
		ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	}
	w.cancel = cancel
	w.busy = true
	go func() {
		completions, err := ForwardNativeTransaction(ctx, w.bridge, w.endpoint, messages, memory)
		cancel()
		w.dispatch(func() {
			w.busy = false
			w.cancel = nil
			if w.closed {
				close(w.done)
				return
			} // No late native writes or completions after invalidation.
			if errors.Is(err, context.Canceled) && w.paused {
				if !w.queue.Release(batch.Token) {
					w.stop()
				}
				w.finishPause()
				return
			}
			if !w.queue.Commit(batch.Token, completions, memory.input, err) {
				log.Printf("USB host completion rejected endpoint=0x%02x iso=%t length=%d error=%v", w.endpoint, transaction.Isochronous, transaction.Length, err)
				if w.paused {
					w.finishPause()
				}
				return
			}
			if err == nil {
				w.recordProfile(completions)
			}
			if err != nil {
				log.Printf("USB host transfer failed endpoint=0x%02x iso=%t length=%d: %v", w.endpoint, transaction.Isochronous, transaction.Length, err)
				if w.paused && errors.Is(err, context.Canceled) {
					w.finishPause()
					return
				}
				// USB errors such as STALL halt the endpoint; transport/cancel errors
				// invalidate the adapter. Do not spin or retry until explicit resume.
				w.paused = true
				if w.queueInvalidatedOnError() {
					w.stop()
				}
				if w.paused {
					w.finishPause()
				}
				return
			}
			if w.paused {
				w.finishPause()
				return
			}
			// The completion callback already runs on the controller dispatcher.
			// Start the next request directly instead of adding another cgo/queue
			// round-trip for every short bulk/interrupt transfer. pump returns as soon
			// as the USB/IP request is launched, leaving the dispatcher responsive.
			w.pump()
		})
	}()
}
