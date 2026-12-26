//go:build darwin && cgo

package machost

import (
	"bytes"
	"sync/atomic"
	"syscall"
	"testing"
	"unsafe"
)

func mappedNativeBuffer(t *testing.T) ([]byte, uint64) {
	t.Helper()
	data, err := syscall.Mmap(-1, 0, syscall.Getpagesize(), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Munmap(data); err != nil {
			t.Error(err)
		}
	})
	return data, uint64(uintptr(unsafe.Pointer(&data[0])))
}
func TestNativeMachMemoryCopies(t *testing.T) {
	data, address := mappedNativeBuffer(t)
	copy(data, []byte{1, 2, 3, 4})
	copied, err := nativeReadBytes(address, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(copied, []byte{1, 2, 3, 4}) {
		t.Fatal(copied)
	}
	copied[0] = 9
	if data[0] != 1 {
		t.Fatal("Mach read retained a source alias")
	}
	if err := nativeWriteBytes(address+1, []byte{8, 9}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data[:4], []byte{1, 8, 9, 4}) {
		t.Fatal(data[:4])
	}
	if _, err := nativeReadBytes(0, 0); err != nil {
		t.Fatal(err)
	}
	if err := nativeWriteBytes(0, nil); err != nil {
		t.Fatal(err)
	}
}
func TestNativeMachRejectsInvalidMappingsAndPermissions(t *testing.T) {
	for _, tc := range []struct {
		address uint64
		length  uint32
	}{{0, 1}, {1, 1}, {^uint64(0), 2}, {1, maxNativeMemoryCopy + 1}} {
		if _, err := nativeReadBytes(tc.address, tc.length); err == nil {
			t.Fatalf("read unexpectedly permitted: %+v", tc)
		}
	}
	if err := nativeWriteBytes(1, []byte{1}); err == nil {
		t.Fatal("write to unmapped address permitted")
	}
	if err := nativeWriteBytes(^uint64(0), []byte{1, 2}); err == nil {
		t.Fatal("overflow write permitted")
	}
	data, address := mappedNativeBuffer(t)
	data[0] = 42
	if err := syscall.Mprotect(data, syscall.PROT_READ); err != nil {
		t.Fatal(err)
	}
	if _, err := nativeReadBytes(address, 1); err != nil {
		t.Fatal(err)
	}
	if err := nativeWriteBytes(address, []byte{7}); err == nil {
		t.Fatal("write to read-only page permitted")
	}
	if data[0] != 42 {
		t.Fatal("read-only mapping changed")
	}
	if err := syscall.Mprotect(data, syscall.PROT_NONE); err != nil {
		t.Fatal(err)
	}
	if _, err := nativeReadBytes(address, 1); err == nil {
		t.Fatal("read from inaccessible page permitted")
	}
}
func TestNativeMachUnmappedLeaseFailsWithoutDereference(t *testing.T) {
	data, err := syscall.Mmap(-1, 0, syscall.Getpagesize(), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON)
	if err != nil {
		t.Fatal(err)
	}
	address := uint64(uintptr(unsafe.Pointer(&data[0])))
	lease, err := newNativeMemoryLease(1, []NativeMessage{NativeData(8, address)}, func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Munmap(data); err != nil {
		t.Fatal(err)
	}
	if _, err := lease.Read(address, 8); err == nil {
		t.Fatal("read from released mapping succeeded")
	}
}
func TestNativeMemoryLeaseDirectionBoundsAndOwnership(t *testing.T) {
	data, address := mappedNativeBuffer(t)
	copy(data, []byte{1, 2, 3, 4, 5, 6, 7, 8})
	var owned atomic.Bool
	owned.Store(true)
	output, err := newNativeMemoryLease(1, []NativeMessage{NativeData(8, address)}, owned.Load)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := output.Read(address+2, 3)
	if err != nil || !bytes.Equal(copied, []byte{3, 4, 5}) {
		t.Fatalf("bounded subrange: %v %v", copied, err)
	}
	if _, err = output.Read(address+7, 2); err == nil {
		t.Fatal("out-of-range read accepted")
	}
	if _, err = output.Read(address-1, 1); err == nil {
		t.Fatal("read before allowed buffer accepted")
	}
	if err = output.Write(address, []byte{9}); err == nil {
		t.Fatal("OUT buffer accepted an IN write")
	}
	owned.Store(false)
	if _, err = output.Read(address, 1); err == nil {
		t.Fatal("lost ownership still accepted read")
	}
	owned.Store(true)
	output.Invalidate()
	output.Invalidate()
	if _, err = output.Read(address, 1); err == nil {
		t.Fatal("invalidated lease became usable")
	}
	input, err := newNativeMemoryLease(0x81, []NativeMessage{NativeData(8, address)}, owned.Load)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = input.Read(address, 1); err == nil {
		t.Fatal("IN buffer accepted OUT read")
	}
	if err = input.Write(address+2, []byte{9, 10}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data[:8], []byte{1, 2, 9, 10, 5, 6, 7, 8}) {
		t.Fatal("short IN write damaged untouched bytes", data[:8])
	}
	if err = input.Write(address+7, []byte{1, 2}); err == nil {
		t.Fatal("IN write exceeded permitted range")
	}
	owned.Store(false)
	if err = input.Write(address, []byte{0}); err == nil || data[0] != 1 {
		t.Fatal("lost ownership allowed a buffer change")
	}
}
func TestNativeMemoryLeaseRejectsOverlapAndMissingOwnership(t *testing.T) {
	_, address := mappedNativeBuffer(t)
	messages := []NativeMessage{NativeSetup([8]byte{0, 1, 0, 0, 0, 0, 6, 0}), NativeData(3, address), NativeData(3, address+2), NativeStatus()}
	if _, err := newNativeMemoryLease(0, messages, func() bool { return true }); err == nil {
		t.Fatal("overlapping transaction buffers permitted")
	}
	if _, err := newNativeMemoryLease(1, []NativeMessage{NativeData(1, address)}, nil); err == nil {
		t.Fatal("lease without ownership predicate permitted")
	}
	if _, err := newNativeMemoryLease(1, []NativeMessage{NativeData(1, address)}, func() bool { return false }); err == nil {
		t.Fatal("lease started without ownership")
	}
}
