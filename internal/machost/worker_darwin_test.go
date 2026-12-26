//go:build darwin && cgo

package machost

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
	"bluetoothaudiocables/internal/usbipclient"
)

type workerCall struct {
	ctx   context.Context
	out   []byte
	reply chan usbipclient.TransferCompletion
}
type workerBridge struct{ calls chan workerCall }

func (b *workerBridge) ControlDetailed(ctx context.Context, _ [8]byte, out []byte) (usbipclient.TransferCompletion, error) {
	return b.TransferDetailed(ctx, 0, out, 0)
}
func (b *workerBridge) TransferDetailed(ctx context.Context, _ uint8, out []byte, _ uint32) (usbipclient.TransferCompletion, error) {
	call := workerCall{ctx: ctx, out: append([]byte(nil), out...), reply: make(chan usbipclient.TransferCompletion, 1)}
	b.calls <- call
	// Deliberately ignore cancellation: this models a late transport completion.
	return <-call.reply, nil
}

type workerEvent struct {
	kind        string
	token       uint64
	input       map[uint64][]byte
	completions []NativeCompletion
	err         error
}
type workerQueue struct {
	batches []NativeQueueBatch
	events  chan workerEvent
	stale   bool
}

func (q *workerQueue) Capture() (NativeQueueBatch, error) {
	if len(q.batches) == 0 {
		return NativeQueueBatch{}, ErrNativeQueueEmpty
	}
	batch := q.batches[0]
	q.batches = q.batches[1:]
	return batch, nil
}
func (q *workerQueue) Commit(token uint64, c []NativeCompletion, input map[uint64][]byte, err error) bool {
	q.events <- workerEvent{kind: "commit", token: token, input: input, completions: c, err: err}
	return !q.stale
}
func (q *workerQueue) Release(token uint64) bool {
	q.events <- workerEvent{kind: "release", token: token}
	return !q.stale
}
func (q *workerQueue) Invalidate() { q.events <- workerEvent{kind: "invalidate"} }

type pauseWorkerBridge struct {
	calls chan struct{}
	count atomic.Int32
}

type pendingINWorkerBridge struct{ calls chan context.Context }

func (b *pendingINWorkerBridge) ControlDetailed(context.Context, [8]byte, []byte) (usbipclient.TransferCompletion, error) {
	return usbipclient.TransferCompletion{}, nil
}
func (b *pendingINWorkerBridge) TransferDetailed(ctx context.Context, _ uint8, _ []byte, _ uint32) (usbipclient.TransferCompletion, error) {
	b.calls <- ctx
	<-ctx.Done()
	return usbipclient.TransferCompletion{}, ctx.Err()
}
func (*pendingINWorkerBridge) IsPendingIN(uint8) bool { return true }

func (b *pauseWorkerBridge) ControlDetailed(ctx context.Context, _ [8]byte, _ []byte) (usbipclient.TransferCompletion, error) {
	return b.TransferDetailed(ctx, 0, nil, 0)
}
func (b *pauseWorkerBridge) TransferDetailed(ctx context.Context, _ uint8, _ []byte, _ uint32) (usbipclient.TransferCompletion, error) {
	if b.count.Add(1) == 1 {
		b.calls <- struct{}{}
		<-ctx.Done()
		return usbipclient.TransferCompletion{}, ctx.Err()
	}
	b.calls <- struct{}{}
	return usbipclient.TransferCompletion{}, nil
}
func serialWorkerDispatch(t *testing.T) func(func()) {
	t.Helper()
	tasks := make(chan func(), 128)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case task := <-tasks:
				task()
			case <-stop:
				return
			}
		}
	}()
	t.Cleanup(func() { close(stop); <-done })
	return func(f func()) { tasks <- f }
}
func nextWorkerCall(t *testing.T, b *workerBridge) workerCall {
	t.Helper()
	select {
	case call := <-b.calls:
		return call
	case <-time.After(2 * time.Second):
		t.Fatal("network call did not start")
		return workerCall{}
	}
}
func nextWorkerEvent(t *testing.T, q *workerQueue) workerEvent {
	t.Helper()
	select {
	case event := <-q.events:
		return event
	case <-time.After(2 * time.Second):
		t.Fatal("queue event did not arrive")
		return workerEvent{}
	}
}
func waitWorkerDone(t *testing.T, w *NativeEndpointWorker) {
	t.Helper()
	select {
	case <-w.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not stop")
	}
}
func TestNativeWorkerSerializesDoorbellsAndStagesInput(t *testing.T) {
	dispatch := serialWorkerDispatch(t)
	bridge := &workerBridge{make(chan workerCall, 4)}
	queue := &workerQueue{events: make(chan workerEvent, 8), batches: []NativeQueueBatch{
		{Token: 1, Messages: []NativeMessage{NativeData(4, 100)}},
		{Token: 2, Messages: []NativeMessage{NativeData(4, 200)}},
	}}
	worker, err := NewNativeEndpointWorker(0x81, bridge, queue, dispatch)
	if err != nil {
		t.Fatal(err)
	}
	worker.Doorbell()
	first := nextWorkerCall(t, bridge)
	for i := 0; i < 20; i++ {
		worker.Doorbell()
	}
	// A controller-queue barrier completes while the network call is blocked.
	barrier := make(chan struct{})
	dispatch(func() { close(barrier) })
	select {
	case <-barrier:
	case <-time.After(time.Second):
		t.Fatal("network blocked controller queue")
	}
	select {
	case <-bridge.calls:
		t.Fatal("overlapping requests for one endpoint")
	default:
	}
	first.reply <- usbipclient.TransferCompletion{Data: []byte{1, 2}, ActualLength: 2}
	event := nextWorkerEvent(t, queue)
	if event.kind != "commit" || event.token != 1 || len(event.input[100]) != 2 || event.completions[0].Actual != 2 || event.err != nil {
		t.Fatalf("wrong completion: %+v", event)
	}
	second := nextWorkerCall(t, bridge)
	second.reply <- usbipclient.TransferCompletion{Data: []byte{3}, ActualLength: 1}
	event = nextWorkerEvent(t, queue)
	if event.token != 2 || len(event.input[200]) != 1 {
		t.Fatalf("wrong second completion: %+v", event)
	}
	worker.Close()
	if event = nextWorkerEvent(t, queue); event.kind != "invalidate" {
		t.Fatal(event.kind)
	}
	waitWorkerDone(t, worker)
}

func TestNativeWorkerKeepsPendingBulkINOpenUntilPause(t *testing.T) {
	dispatch := serialWorkerDispatch(t)
	bridge := &pendingINWorkerBridge{calls: make(chan context.Context, 1)}
	queue := &workerQueue{events: make(chan workerEvent, 4), batches: []NativeQueueBatch{
		{Token: 1, Messages: []NativeMessage{NativeData(32, 100)}},
	}}
	worker, err := NewNativeEndpointWorker(0x82, bridge, queue, dispatch)
	if err != nil {
		t.Fatal(err)
	}
	worker.Doorbell()
	var transferCtx context.Context
	select {
	case transferCtx = <-bridge.calls:
	case <-time.After(time.Second):
		t.Fatal("bulk-IN transfer did not start")
	}
	if _, ok := transferCtx.Deadline(); ok {
		t.Fatal("pending bulk-IN transfer received an arbitrary worker deadline")
	}
	paused := worker.Pause()
	select {
	case <-paused:
	case <-time.After(time.Second):
		t.Fatal("explicit endpoint pause did not cancel pending bulk-IN transfer")
	}
	if event := nextWorkerEvent(t, queue); event.kind != "release" || event.token != 1 {
		t.Fatalf("pending bulk-IN transfer did not release its queue lease on pause: %+v", event)
	}
	worker.Close()
	waitWorkerDone(t, worker)
}

func TestNativeWorkerReleasesTransferAcrossPauseAndCoalescesWaiters(t *testing.T) {
	dispatch := serialWorkerDispatch(t)
	bridge := &pauseWorkerBridge{calls: make(chan struct{}, 2)}
	queue := &workerQueue{events: make(chan workerEvent, 8), batches: []NativeQueueBatch{
		{Token: 1, Messages: []NativeMessage{NativeData(4, 100)}},
		{Token: 2, Messages: []NativeMessage{NativeData(4, 100)}},
	}}
	worker, err := NewNativeEndpointWorker(0x81, bridge, queue, dispatch)
	if err != nil {
		t.Fatal(err)
	}
	worker.Doorbell()
	select {
	case <-bridge.calls:
	case <-time.After(time.Second):
		t.Fatal("transfer did not start")
	}
	firstPause := worker.Pause()
	secondPause := worker.Pause()
	if event := nextWorkerEvent(t, queue); event.kind != "release" || event.token != 1 {
		t.Fatalf("unexpected queue event: %+v", event)
	}
	for i, waiter := range []<-chan struct{}{firstPause, secondPause} {
		select {
		case <-waiter:
		case <-time.After(time.Second):
			t.Fatalf("pause waiter %d was not released after quiesce", i+1)
		}
	}
	worker.Resume()
	select {
	case <-bridge.calls:
	case <-time.After(time.Second):
		t.Fatal("retained transfer did not resume")
	}
	if event := nextWorkerEvent(t, queue); event.kind != "commit" || event.token != 2 || event.err != nil {
		t.Fatalf("resumed transfer did not complete once: %+v", event)
	}
	worker.Close()
	if event := nextWorkerEvent(t, queue); event.kind != "invalidate" {
		t.Fatal(event.kind)
	}
	waitWorkerDone(t, worker)
}

func TestNativeWorkerDiscardsLateCompletionAfterClose(t *testing.T) {
	dispatch := serialWorkerDispatch(t)
	bridge := &workerBridge{make(chan workerCall, 1)}
	queue := &workerQueue{events: make(chan workerEvent, 8), batches: []NativeQueueBatch{{Token: 1, Messages: []NativeMessage{NativeData(4, 100)}}}}
	worker, _ := NewNativeEndpointWorker(0x82, bridge, queue, dispatch)
	worker.Doorbell()
	call := nextWorkerCall(t, bridge)
	worker.Close()
	if event := nextWorkerEvent(t, queue); event.kind != "invalidate" {
		t.Fatal(event.kind)
	}
	select {
	case <-call.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("transport not canceled")
	}
	call.reply <- usbipclient.TransferCompletion{Data: []byte{9}, ActualLength: 1}
	waitWorkerDone(t, worker)
	select {
	case event := <-queue.events:
		t.Fatalf("late native commit after invalidate: %+v", event)
	default:
	}
	worker.Close()
	worker.Doorbell() // Idempotent and no new work after stop.
	barrier := make(chan struct{})
	dispatch(func() { close(barrier) })
	<-barrier
	select {
	case <-bridge.calls:
		t.Fatal("closed worker started a transfer")
	default:
	}
}
func TestNativeWorkerRejectsReusedOwnershipToken(t *testing.T) {
	dispatch := serialWorkerDispatch(t)
	bridge := &workerBridge{make(chan workerCall, 2)}
	queue := &workerQueue{events: make(chan workerEvent, 8), batches: []NativeQueueBatch{
		{Token: 1, Messages: []NativeMessage{NativeData(0, 0)}},
		{Token: 1, Messages: []NativeMessage{NativeData(0, 0)}},
	}}
	worker, _ := NewNativeEndpointWorker(1, bridge, queue, dispatch)
	worker.Doorbell()
	call := nextWorkerCall(t, bridge)
	call.reply <- usbipclient.TransferCompletion{}
	if event := nextWorkerEvent(t, queue); event.kind != "commit" {
		t.Fatal(event.kind)
	}
	if event := nextWorkerEvent(t, queue); event.kind != "invalidate" {
		t.Fatal(event.kind)
	}
	waitWorkerDone(t, worker)
	select {
	case <-bridge.calls:
		t.Fatal("reused transaction executed twice")
	default:
	}
}
func TestNativeWorkerStaleCommitWaitsForNextDoorbell(t *testing.T) {
	dispatch := serialWorkerDispatch(t)
	bridge := &workerBridge{make(chan workerCall, 2)}
	queue := &workerQueue{stale: true, events: make(chan workerEvent, 8), batches: []NativeQueueBatch{{Token: 1, Messages: []NativeMessage{NativeData(0, 0)}}}}
	worker, _ := NewNativeEndpointWorker(1, bridge, queue, dispatch)
	worker.Doorbell()
	call := nextWorkerCall(t, bridge)
	call.reply <- usbipclient.TransferCompletion{}
	event := nextWorkerEvent(t, queue)
	if event.kind != "commit" || event.err != nil {
		t.Fatal(event)
	}
	worker.Close()
	nextWorkerEvent(t, queue)
	waitWorkerDone(t, worker)
}
func TestStagedNativeMemoryCopiesBuffers(t *testing.T) {
	data := []byte{1, 2}
	memory := &stagedNativeMemory{outbound: map[uint64][]byte{1: data}, input: map[uint64][]byte{}}
	read, err := memory.Read(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	read[0] = 9
	if data[0] != 1 {
		t.Fatal("read retained shared buffer")
	}
	if err = memory.Write(2, data); err != nil {
		t.Fatal(err)
	}
	data[0] = 8
	if memory.input[2][0] != 1 {
		t.Fatal("write retained shared buffer")
	}
	if err = memory.Write(2, []byte{1}); err == nil {
		t.Fatal("duplicate buffer write accepted")
	}
	if _, err = memory.Read(1, 3); err == nil {
		t.Fatal("uncaptured buffer length accepted")
	}
}
