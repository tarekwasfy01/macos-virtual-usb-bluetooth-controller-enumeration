//go:build darwin && cgo

package machost

import (
	"bytes"
	"fmt"
	"testing"
)

type normalTestSource struct {
	kind    nativeCompletionKind
	message NativeMessage
	address uint64
	ready   bool
	actual  uint32
	failed  bool
	count   int
}

func (s *normalTestSource) capture() (NativeMessage, uint64, error) {
	if !s.ready {
		return NativeMessage{}, 0, ErrNativeQueueEmpty
	}
	return s.message, s.address, nil
}
func (s *normalTestSource) complete(expected NativeMessage, address uint64, actual uint32, kind nativeCompletionKind) bool {
	if !s.ready || expected != s.message || address != s.address {
		return false
	}
	s.actual = actual
	s.failed = kind != nativeSuccess
	s.kind = kind
	s.count++
	s.ready = false
	return true
}
func TestNativeNormalQueueCopiesRealMemory(t *testing.T) {
	buffer, address := mappedNativeBuffer(t)
	copy(buffer, []byte{1, 2, 3, 4})
	source := &normalTestSource{message: NativeData(4, address), address: 100, ready: true}
	queue := &nativeNormalQueue{source: source, endpoint: 1}
	batch, err := queue.Capture()
	if err != nil {
		t.Fatal(err)
	}
	buffer[0] = 9
	if !bytes.Equal(batch.Outbound[address], []byte{1, 2, 3, 4}) {
		t.Fatal("OUT snapshot aliases native buffer")
	}
	if !queue.Commit(batch.Token, []NativeCompletion{{Actual: 2, Requested: true}}, nil, nil) || source.actual != 2 {
		t.Fatal("short OUT count lost")
	}
	// An invalid/empty current message is the idle marker. Once the kernel
	// republishes the same ring address and bytes, it is a new transfer epoch.
	source.ready = false
	if _, err := queue.Capture(); err != ErrNativeQueueEmpty {
		t.Fatalf("idle queue was not recognized: %v", err)
	}
	source.ready = true
	if second, err := queue.Capture(); err != nil || second.Token <= batch.Token {
		t.Fatal("reused ring entry was not accepted as a new transfer")
	}
	input := &normalTestSource{message: NativeData(4, address), address: 200, ready: true}
	queue = &nativeNormalQueue{source: input, endpoint: 0x81}
	batch, err = queue.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if !queue.Commit(batch.Token, []NativeCompletion{{Actual: 2, Requested: true}}, map[uint64][]byte{address: {7, 8}}, nil) {
		t.Fatal("IN commit rejected")
	}
	if !bytes.Equal(buffer[:4], []byte{7, 8, 3, 4}) {
		t.Fatalf("short IN overwrote trailing bytes: %v", buffer[:4])
	}
}

func TestNativeNormalQueueReleasesPauseWithoutCompletingCurrentMessage(t *testing.T) {
	buffer, address := mappedNativeBuffer(t)
	copy(buffer, []byte{3, 4, 5, 6})
	source := &normalTestSource{message: NativeData(4, address), address: 150, ready: true}
	queue := &nativeNormalQueue{source: source, endpoint: 1}
	first, err := queue.Capture()
	if err != nil {
		t.Fatal(err)
	}
	lease := queue.lease
	if !queue.Release(first.Token) {
		t.Fatal("pause release rejected")
	}
	if source.count != 0 || !source.ready {
		t.Fatal("pause release completed or consumed the native message")
	}
	if _, err := lease.Read(address, 4); err == nil {
		t.Fatal("native memory lease remained active during pause")
	}
	second, err := queue.Capture()
	if err != nil || second.Token <= first.Token {
		t.Fatalf("pending message was not recaptured with a new token: batch=%+v err=%v", second, err)
	}
	if !bytes.Equal(second.Outbound[address], []byte{3, 4, 5, 6}) {
		t.Fatal("recaptured OUT buffer changed")
	}
	if !queue.Commit(second.Token, []NativeCompletion{{Actual: 4, Requested: true}}, nil, nil) || source.count != 1 {
		t.Fatal("resumed message did not receive exactly one completion")
	}
}

func TestNativeIsochronousQueueCopiesAndCompletesFrame(t *testing.T) {
	buffer, address := mappedNativeBuffer(t)
	copy(buffer, []byte{4, 3, 2, 1})
	message := NativeIsochronous(4, address, 17, true)
	source := &normalTestSource{message: message, address: 400, ready: true}
	queue := &nativeNormalQueue{source: source, endpoint: 1}
	batch, err := queue.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(batch.Outbound[address], []byte{4, 3, 2, 1}) {
		t.Fatal("isochronous OUT snapshot mismatch")
	}
	if !queue.Commit(batch.Token, []NativeCompletion{{Actual: 3, Requested: true}}, nil, nil) || source.actual != 3 {
		t.Fatal("isochronous completion rejected")
	}
}
func TestNativeNormalQueueRejectsStaleSnapshot(t *testing.T) {
	buffer, address := mappedNativeBuffer(t)
	copy(buffer, []byte{1, 2})
	source := &normalTestSource{message: NativeData(2, address), address: 100, ready: true}
	queue := &nativeNormalQueue{source: source, endpoint: 0x81}
	batch, err := queue.Capture()
	if err != nil {
		t.Fatal(err)
	}
	source.address = 200
	if queue.Commit(batch.Token, []NativeCompletion{{Actual: 1, Requested: true}}, map[uint64][]byte{address: {9}}, nil) {
		t.Fatal("stale snapshot committed")
	}
	if buffer[0] != 1 || source.count != 0 {
		t.Fatal("stale result touched native memory")
	}
	queue.Invalidate()
}
func TestNativeNormalQueueErrorQuiescesLease(t *testing.T) {
	_, address := mappedNativeBuffer(t)
	source := &normalTestSource{message: NativeData(2, address), address: 100, ready: true}
	queue := &nativeNormalQueue{source: source, endpoint: 0x81}
	batch, err := queue.Capture()
	if err != nil {
		t.Fatal(err)
	}
	lease := queue.lease
	if !queue.Commit(batch.Token, nil, nil, fmt.Errorf("transport failed")) || !source.failed {
		t.Fatal("native error completion missing")
	}
	if err := lease.Write(address, []byte{1}); err == nil {
		t.Fatal("lease active after error completion")
	}
}
func TestNativeNormalQueueRejectsUnsupportedStages(t *testing.T) {
	for _, message := range []NativeMessage{NativeSetup([8]byte{}), nativeLink(100), func() NativeMessage { m := NativeData(0, 0); m.Control |= 1 << 14; return m }()} {
		queue := &nativeNormalQueue{source: &normalTestSource{message: message, address: 100, ready: true}, endpoint: 1}
		if _, err := queue.Capture(); err == nil {
			t.Fatal("unsupported native stage captured")
		}
	}
}

func TestNativeNormalQueueWaitsAtLinkWithoutInvalidating(t *testing.T) {
	_, address := mappedNativeBuffer(t)
	source := &normalTestSource{message: nativeLink(100), address: 200, ready: true}
	queue := &nativeNormalQueue{source: source, endpoint: 0x81}
	if _, err := queue.Capture(); err != ErrNativeQueueEmpty || queue.closed {
		t.Fatalf("link should leave the endpoint waiting: %v", err)
	}
	source.message = NativeData(4, address)
	batch, err := queue.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if !queue.Commit(batch.Token, []NativeCompletion{{Actual: 4, Requested: true}}, map[uint64][]byte{address: {1, 2, 3, 4}}, nil) {
		t.Fatal("transfer after link rejected")
	}
}
