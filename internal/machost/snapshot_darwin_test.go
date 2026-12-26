//go:build darwin && cgo

package machost

import (
	"encoding/binary"
	"errors"
	"fmt"
	"testing"
)

func messageMemory(messages map[uint64]NativeMessage) func(uint64, uint32) ([]byte, error) {
	return func(address uint64, length uint32) ([]byte, error) {
		message, ok := messages[address]
		if !ok || length != 16 {
			return nil, fmt.Errorf("unmapped message")
		}
		data := make([]byte, 16)
		binary.LittleEndian.PutUint32(data, message.Control)
		binary.LittleEndian.PutUint32(data[4:], message.Data0)
		binary.LittleEndian.PutUint64(data[8:], message.Data1)
		return data, nil
	}
}
func TestNativeQueueSnapshotFollowsLinks(t *testing.T) {
	memory := map[uint64]NativeMessage{16: nativeLink(128), 128: NativeSetup([8]byte{0x80, 6, 0, 1, 0, 0, 18, 0}), 144: nativeLink(256), 256: NativeData(18, 1000), 272: NativeStatus()}
	snapshot, err := snapshotNativeQueue(0, 16, messageMemory(memory), func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Messages) != 3 || snapshot.Addresses[0] != 128 || snapshot.Addresses[1] != 256 || snapshot.Addresses[2] != 272 {
		t.Fatalf("wrong queue snapshot: %+v", snapshot)
	}
	if memory[16].Data1 != 128 {
		t.Fatal("snapshot modified live queue")
	}
}
func TestNativeQueueSnapshotWaitsForCompleteControl(t *testing.T) {
	memory := map[uint64]NativeMessage{16: NativeSetup([8]byte{0, 9, 1}), 32: {}}
	if _, err := snapshotNativeQueue(0, 16, messageMemory(memory), func() bool { return true }); !errors.Is(err, ErrNativeQueueEmpty) {
		t.Fatalf("partial control consumed: %v", err)
	}
	memory[32] = NativeStatus()
	if _, err := snapshotNativeQueue(0, 16, messageMemory(memory), func() bool { return true }); err != nil {
		t.Fatal(err)
	}
}
func TestNativeQueueSnapshotRejectsCyclesAndLostOwnership(t *testing.T) {
	memory := map[uint64]NativeMessage{16: nativeLink(32), 32: nativeLink(16)}
	if _, err := snapshotNativeQueue(0x81, 16, messageMemory(memory), func() bool { return true }); err == nil {
		t.Fatal("link cycle accepted")
	}
	memory = map[uint64]NativeMessage{16: NativeData(8, 1000)}
	checks := 0
	if _, err := snapshotNativeQueue(0x81, 16, messageMemory(memory), func() bool { checks++; return checks == 1 }); !errors.Is(err, errNativeOwnershipLost) {
		t.Fatalf("ownership loss ignored: %v", err)
	}
	if _, err := snapshotNativeQueue(0x81, 16, messageMemory(nil), func() bool { return true }); err == nil {
		t.Fatal("unmapped message accepted")
	}
	if _, err := snapshotNativeQueue(0x81, ^uint64(0)-8, messageMemory(memory), func() bool { return true }); err == nil {
		t.Fatal("address overflow accepted")
	}
}
