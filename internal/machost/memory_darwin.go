//go:build darwin && cgo

// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
package machost

/*
#include "memory.h"
*/
import "C"

import (
	"fmt"
	"sync"
	"unsafe"
)

const maxNativeMemoryCopy = 16 * 1024 * 1024

// nativeReadBytes uses a checked Mach copy instead of dereferencing an address.
// It does not pin the mapping or establish native endpoint ownership. The caller
// must hold that ownership on the controller's serial queue before calling it.
func nativeReadBytes(address uint64, length uint32) ([]byte, error) {
	if length > maxNativeMemoryCopy || length != 0 && (address == 0 || address > ^uint64(0)-uint64(length)) {
		return nil, fmt.Errorf("invalid native memory read range")
	}
	data := make([]byte, int(length))
	var output unsafe.Pointer
	if len(data) > 0 {
		output = unsafe.Pointer(&data[0])
	}
	if status := C.vcom_memory_read(C.uint64_t(address), output, C.uint32_t(length)); status != 0 {
		return nil, fmt.Errorf("native memory read failed (Mach %d)", int(status))
	}
	return data, nil
}
func nativeWriteBytes(address uint64, data []byte) error {
	if len(data) > maxNativeMemoryCopy || len(data) != 0 && (address == 0 || address > ^uint64(0)-uint64(len(data))) {
		return fmt.Errorf("invalid native memory write range")
	}
	var input unsafe.Pointer
	if len(data) > 0 {
		input = unsafe.Pointer(&data[0])
	}
	if status := C.vcom_memory_write(C.uint64_t(address), input, C.uint32_t(len(data))); status != 0 {
		return fmt.Errorf("native memory write failed (Mach %d)", int(status))
	}
	return nil
}

type nativeBufferRange struct {
	address uint64
	length  uint32
}

// nativeMemoryLease grants direction-specific access only to data buffers in a
// validated transaction. All methods, including owns, belong on the owning
// controller queue; the mutex also prevents copying concurrently with explicit
// invalidation. The caller's owns predicate must validate endpoint state and the
// per-transaction ownership token. Mach copying is not a substitute for pinning
// or lifecycle protection. This is not a complete live NativeEndpointQueue.
type nativeMemoryLease struct {
	mu     sync.Mutex
	active bool
	input  bool
	ranges []nativeBufferRange
	owns   func() bool
}

func newNativeMemoryLease(endpoint uint8, messages []NativeMessage, owns func() bool) (*nativeMemoryLease, error) {
	if owns == nil {
		return nil, fmt.Errorf("native lease requires an ownership predicate")
	}
	transaction, err := DecodeNativeTransaction(endpoint, messages)
	if err != nil {
		return nil, err
	}
	if !owns() {
		return nil, fmt.Errorf("native transfer ownership is no longer valid")
	}
	lease := &nativeMemoryLease{active: true, input: transaction.Input, owns: owns}
	first, last := 0, len(transaction.messages)
	if transaction.ControlTransfer {
		first = 1
		last--
	}
	for _, message := range transaction.messages[first:last] {
		if message.Data0 == 0 {
			continue
		}
		region := nativeBufferRange{address: message.Data1, length: message.Data0}
		end := region.address + uint64(region.length) // DecodeNativeTransaction checked overflow.
		for _, existing := range lease.ranges {
			if region.address < existing.address+uint64(existing.length) && existing.address < end {
				return nil, fmt.Errorf("overlapping native transaction buffers")
			}
		}
		lease.ranges = append(lease.ranges, region)
	}
	return lease, nil
}
func (lease *nativeMemoryLease) permitted(address uint64, length uint32) bool {
	if !lease.active || !lease.owns() {
		return false
	}
	if length == 0 {
		return true
	}
	if length > maxNativeMemoryCopy || address == 0 || address > ^uint64(0)-uint64(length) {
		return false
	}
	for _, region := range lease.ranges {
		if address >= region.address && address+uint64(length) <= region.address+uint64(region.length) {
			return true
		}
	}
	return false
}
func (lease *nativeMemoryLease) Read(address uint64, length uint32) ([]byte, error) {
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if lease.input || !lease.permitted(address, length) {
		return nil, fmt.Errorf("native lease does not permit this read")
	}
	return nativeReadBytes(address, length)
}
func (lease *nativeMemoryLease) Write(address uint64, data []byte) error {
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if !lease.input || len(data) > maxNativeMemoryCopy || !lease.permitted(address, uint32(len(data))) {
		return fmt.Errorf("native lease does not permit this write")
	}
	return nativeWriteBytes(address, data)
}
func (lease *nativeMemoryLease) Invalidate() {
	lease.mu.Lock()
	defer lease.mu.Unlock()
	lease.active = false
	lease.ranges = nil
}
