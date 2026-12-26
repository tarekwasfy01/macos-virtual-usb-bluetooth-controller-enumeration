//go:build darwin && cgo

package machost

import (
	"bytes"
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"bluetoothaudiocables/internal/usbipclient"
)

type stagedControlSource struct {
	mu        sync.Mutex
	message   NativeMessage
	address   uint64
	ready     bool
	completed chan uint32
	kinds     chan nativeCompletionKind
}

func (s *stagedControlSource) capture() (NativeMessage, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		return NativeMessage{}, 0, ErrNativeQueueEmpty
	}
	return s.message, s.address, nil
}
func (s *stagedControlSource) complete(message NativeMessage, address uint64, actual uint32, kind nativeCompletionKind) bool {
	s.mu.Lock()
	if !s.ready || s.message != message || s.address != address {
		s.mu.Unlock()
		return false
	}
	s.ready = false
	s.mu.Unlock()
	s.completed <- actual
	if s.kinds != nil {
		s.kinds <- kind
	}
	return true
}
func (s *stagedControlSource) publish(message NativeMessage, address uint64) {
	s.mu.Lock()
	s.message, s.address, s.ready = message, address, true
	s.mu.Unlock()
}

type advancingControlSource struct {
	stagedControlSource
	next []struct {
		message NativeMessage
		address uint64
	}
}

func (s *advancingControlSource) complete(message NativeMessage, address uint64, actual uint32, kind nativeCompletionKind) bool {
	s.mu.Lock()
	if !s.ready || s.message != message || s.address != address {
		s.mu.Unlock()
		return false
	}
	if len(s.next) != 0 {
		s.message, s.address, s.ready = s.next[0].message, s.next[0].address, true
		s.next = s.next[1:]
	} else {
		s.ready = false
	}
	s.mu.Unlock()
	s.completed <- actual
	if s.kinds != nil {
		s.kinds <- kind
	}
	return true
}

func (s *advancingControlSource) advance(message NativeMessage, address uint64) {
	s.mu.Lock()
	s.next = append(s.next, struct {
		message NativeMessage
		address uint64
	}{message, address})
	s.mu.Unlock()
}

type stringDescriptorBridge struct{}

func (stringDescriptorBridge) ControlDetailed(_ context.Context, setup [8]byte, _ []byte) (usbipclient.TransferCompletion, error) {
	if setup != [8]byte{0x80, 6, 0, 3, 0, 0, 255, 0} {
		return usbipclient.TransferCompletion{}, context.Canceled
	}
	return usbipclient.TransferCompletion{Data: []byte{4, 3, 9, 4}, ActualLength: 4}, nil
}
func (stringDescriptorBridge) TransferDetailed(context.Context, uint8, []byte, uint32) (usbipclient.TransferCompletion, error) {
	return usbipclient.TransferCompletion{}, context.Canceled
}

type observedControlBridge struct{ requests chan [8]byte }

func (b observedControlBridge) ControlDetailed(_ context.Context, setup [8]byte, _ []byte) (usbipclient.TransferCompletion, error) {
	b.requests <- setup
	return usbipclient.TransferCompletion{}, nil
}
func (observedControlBridge) TransferDetailed(context.Context, uint8, []byte, uint32) (usbipclient.TransferCompletion, error) {
	return usbipclient.TransferCompletion{}, context.Canceled
}

type partialControlBridge struct {
	result usbipclient.TransferCompletion
	err    error
}

func (b partialControlBridge) ControlDetailed(context.Context, [8]byte, []byte) (usbipclient.TransferCompletion, error) {
	return b.result, b.err
}
func (partialControlBridge) TransferDetailed(context.Context, uint8, []byte, uint32) (usbipclient.TransferCompletion, error) {
	return usbipclient.TransferCompletion{}, context.Canceled
}

type pauseRetryControlBridge struct {
	calls        atomic.Int32
	firstStarted chan struct{}
}

func (b *pauseRetryControlBridge) ControlDetailed(ctx context.Context, _ [8]byte, _ []byte) (usbipclient.TransferCompletion, error) {
	if b.calls.Add(1) == 1 {
		close(b.firstStarted)
		<-ctx.Done()
		return usbipclient.TransferCompletion{}, ctx.Err()
	}
	return usbipclient.TransferCompletion{}, nil
}
func (*pauseRetryControlBridge) TransferDetailed(context.Context, uint8, []byte, uint32) (usbipclient.TransferCompletion, error) {
	return usbipclient.TransferCompletion{}, context.Canceled
}

func newControlWorkerTestDispatcher() (func(func()), func()) {
	tasks := make(chan func(), 64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for task := range tasks {
			task()
		}
	}()
	var stopOnce sync.Once
	stop := func() { stopOnce.Do(func() { close(tasks); <-done }) }
	return func(task func()) { tasks <- task }, stop
}

func TestNativeControlWorkerReturnsShortLanguageDescriptor(t *testing.T) {
	buffer, bufferAddress := mappedNativeBuffer(t)
	source := &stagedControlSource{message: NativeSetup([8]byte{0x80, 6, 0, 3, 0, 0, 255, 0}), address: 100, ready: true, completed: make(chan uint32, 3)}
	queue := &nativeStageQueue{source: source, endpoint: 0}
	dispatch, stopDispatcher := newControlWorkerTestDispatcher()
	worker, err := NewNativeControlEndpointWorker(stringDescriptorBridge{}, queue, dispatch)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { worker.Close(); <-worker.Done(); stopDispatcher() }()
	worker.Doorbell()
	select {
	case actual := <-source.completed:
		if actual != 0 {
			t.Fatalf("SETUP actual=%d", actual)
		}
	case <-time.After(time.Second):
		t.Fatal("setup request did not complete")
	}
	source.publish(NativeData(255, bufferAddress), 101)
	worker.Doorbell()
	select {
	case actual := <-source.completed:
		if actual != 4 {
			t.Fatalf("string descriptor actual=%d, want 4", actual)
		}
	case <-time.After(time.Second):
		t.Fatal("descriptor data stage did not complete")
	}
	if string(buffer[:4]) != string([]byte{4, 3, 9, 4}) {
		t.Fatalf("wrong language descriptor bytes: %v", buffer[:4])
	}
	for _, value := range buffer[4:255] {
		if value != 0 {
			t.Fatal("short descriptor overwrote bytes after its actual length")
		}
	}
	source.publish(NativeStatus(), 102)
	worker.Doorbell()
	select {
	case actual := <-source.completed:
		if actual != 0 {
			t.Fatalf("status actual=%d", actual)
		}
	case <-time.After(time.Second):
		t.Fatal("status stage did not complete")
	}
}

func TestNativeControlWorkerPumpsControlStagesAfterEachCompletion(t *testing.T) {
	buffer, bufferAddress := mappedNativeBuffer(t)
	copy(buffer, []byte{0x03, 0x0c, 0x00})
	setup := [8]byte{0x21, 0x00, 0, 0, 0, 0, 3, 0}
	source := &advancingControlSource{stagedControlSource: stagedControlSource{
		message: NativeSetup(setup), address: 500, ready: true, completed: make(chan uint32, 3),
	}}
	requests := make(chan [8]byte, 1)
	dispatch, stopDispatcher := newControlWorkerTestDispatcher()
	worker, err := NewNativeControlEndpointWorker(observedControlBridge{requests: requests},
		&nativeStageQueue{source: source, endpoint: 0}, dispatch)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { worker.Close(); <-worker.Done(); stopDispatcher() }()

	// Each completion publishes the next native phase; no new doorbell is
	// required to pump the next currentTransferMessage.
	source.advance(NativeData(3, bufferAddress), 501)
	source.advance(NativeStatus(), 502)
	worker.Doorbell()
	select {
	case actual := <-source.completed:
		if actual != 0 {
			t.Fatalf("SETUP actual=%d, want 0", actual)
		}
	case <-time.After(time.Second):
		t.Fatal("SETUP stage did not complete")
	}
	select {
	case got := <-requests:
		if got != setup {
			t.Fatalf("USB/IP setup=%x, want %x", got, setup)
		}
	case <-time.After(time.Second):
		t.Fatal("data stage was not automatically pumped to USB/IP")
	}
	select {
	case actual := <-source.completed:
		if actual != 0 {
			t.Fatalf("OUT data-stage actual=%d, want 0", actual)
		}
	case <-time.After(time.Second):
		t.Fatal("DATA stage did not complete")
	}
	select {
	case actual := <-source.completed:
		if actual != 0 {
			t.Fatalf("STATUS actual=%d, want 0", actual)
		}
	case <-time.After(time.Second):
		t.Fatal("STATUS stage was not automatically pumped")
	}
}

func TestNativeControlWorkerPreservesOnlyUSBPartialIN(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		wantActual uint32
		wantKind   nativeCompletionKind
		wantBytes  []byte
	}{
		{name: "USB stall", err: &usbipclient.USBTransferError{Status: -32}, wantActual: 2, wantKind: nativeStall, wantBytes: []byte{1, 2, 0xee, 0xee}},
		{name: "transport failure", err: io.ErrUnexpectedEOF, wantActual: 0, wantKind: nativeOffline, wantBytes: []byte{0xee, 0xee, 0xee, 0xee}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buffer, bufferAddress := mappedNativeBuffer(t)
			copy(buffer, []byte{0xee, 0xee, 0xee, 0xee})
			setup := [8]byte{0x80, 6, 0, 3, 0, 0, 4, 0}
			source := &stagedControlSource{
				message: NativeSetup(setup), address: 100, ready: true,
				completed: make(chan uint32, 2), kinds: make(chan nativeCompletionKind, 2),
			}
			queue := &nativeStageQueue{source: source, endpoint: 0}
			dispatch, stopDispatcher := newControlWorkerTestDispatcher()
			worker, err := NewNativeControlEndpointWorker(partialControlBridge{
				result: usbipclient.TransferCompletion{Data: []byte{1, 2}, ActualLength: 2}, err: tc.err,
			}, queue, dispatch)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { worker.Close(); <-worker.Done(); stopDispatcher() }()
			worker.Doorbell()
			select {
			case actual := <-source.completed:
				if actual != 0 {
					t.Fatalf("SETUP actual=%d", actual)
				}
			case <-time.After(time.Second):
				t.Fatal("SETUP stage did not complete")
			}
			if kind := <-source.kinds; kind != nativeSuccess {
				t.Fatalf("SETUP completion kind=%d, want %d", kind, nativeSuccess)
			}
			source.publish(NativeData(4, bufferAddress), 101)
			worker.Doorbell()
			select {
			case actual := <-source.completed:
				if actual != tc.wantActual {
					t.Fatalf("data stage actual=%d, want %d", actual, tc.wantActual)
				}
			case <-time.After(time.Second):
				t.Fatal("data stage did not complete")
			}
			if kind := <-source.kinds; kind != tc.wantKind {
				t.Fatalf("completion kind=%d, want %d", kind, tc.wantKind)
			}
			if !bytes.Equal(buffer[:4], tc.wantBytes) {
				t.Fatalf("data stage buffer=%v, want %v", buffer[:4], tc.wantBytes)
			}
		})
	}
}

func TestNativeControlWorkerRunsNoDataRequestDuringSetupStage(t *testing.T) {
	setup := [8]byte{0x00, 0x09, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00} // SET_CONFIGURATION(1)
	source := &stagedControlSource{message: NativeSetup(setup), address: 200, ready: true, completed: make(chan uint32, 2)}
	requests := make(chan [8]byte, 1)
	dispatch, stopDispatcher := newControlWorkerTestDispatcher()
	worker, err := NewNativeControlEndpointWorker(observedControlBridge{requests: requests}, &nativeStageQueue{source: source, endpoint: 0}, dispatch)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { worker.Close(); <-worker.Done(); stopDispatcher() }()

	worker.Doorbell()
	select {
	case got := <-requests:
		if got != setup {
			t.Fatalf("USB/IP request setup=%x, want %x", got, setup)
		}
	case <-time.After(time.Second):
		t.Fatal("no-data USB/IP request did not start during the setup stage")
	}
	select {
	case actual := <-source.completed:
		if actual != 0 {
			t.Fatalf("SETUP actual=%d, want 0", actual)
		}
	case <-time.After(time.Second):
		t.Fatal("setup stage did not complete after USB/IP request")
	}
	source.publish(NativeStatus(), 201)
	worker.Doorbell()
	select {
	case <-source.completed:
	case <-time.After(time.Second):
		t.Fatal("status stage did not complete")
	}
}

func TestNativeControlWorkerRetriesNoDataSetupAfterEndpointPause(t *testing.T) {
	setup := [8]byte{0x00, 0x09, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00}
	source := &stagedControlSource{message: NativeSetup(setup), address: 300, ready: true, completed: make(chan uint32, 3)}
	dispatch, stopDispatcher := newControlWorkerTestDispatcher()
	bridge := &pauseRetryControlBridge{firstStarted: make(chan struct{})}
	worker, err := NewNativeControlEndpointWorker(bridge, &nativeStageQueue{source: source, endpoint: 0}, dispatch)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { worker.Close(); <-worker.Done(); stopDispatcher() }()

	worker.Doorbell()
	select {
	case <-bridge.firstStarted:
	case <-time.After(time.Second):
		t.Fatal("no-data request did not reach the USB/IP bridge")
	}

	paused := worker.Pause()
	select {
	case <-source.completed:
		t.Fatal("paused setup was completed before resume")
	case <-time.After(time.Millisecond * 20):
	}
	select {
	case <-paused:
	case <-time.After(time.Second):
		t.Fatal("worker did not finish pausing after the canceled request")
	}
	if bridge.calls.Load() != 1 {
		t.Fatalf("bridge calls before resume=%d, want 1", bridge.calls.Load())
	}
	source.mu.Lock()
	stillCurrent := source.ready && source.message == NativeSetup(setup) && source.address == 300
	source.mu.Unlock()
	if !stillCurrent {
		t.Fatal("paused setup message was not retained as current")
	}

	worker.Resume()
	select {
	case <-source.completed:
	case <-time.After(time.Second):
		t.Fatal("retried setup stage did not complete")
	}
	source.publish(NativeStatus(), 301)
	worker.Doorbell()
	select {
	case <-source.completed:
	case <-time.After(time.Second):
		t.Fatal("retried status stage did not complete")
	}
	if bridge.calls.Load() != 2 {
		t.Fatalf("bridge calls after resume=%d, want 2", bridge.calls.Load())
	}
}
