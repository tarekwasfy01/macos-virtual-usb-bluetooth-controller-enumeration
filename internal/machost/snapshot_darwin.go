//go:build darwin && cgo

// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
package machost

import (
	"encoding/binary"
	"errors"
	"fmt"
)

var errNativeOwnershipLost = errors.New("native queue ownership lost")

type nativeQueueSnapshot struct {
	Head      uint64
	Addresses []uint64 // Actual transfer structure addresses; Link entries are excluded.
	Messages  []NativeMessage
}

// snapshotNativeQueue reads value copies only, on the owning controller queue.
// It follows bounded Link entries without advancing Apple's state machine or
// submitting completions. A later adapter must validate ownership again before
// applying IN data and determine how NoResponse stages advance on the live API.
func snapshotNativeQueue(endpoint uint8, head uint64, read func(uint64, uint32) ([]byte, error), owns func() bool) (nativeQueueSnapshot, error) {
	result := nativeQueueSnapshot{Head: head}
	if read == nil || owns == nil || head == 0 {
		return result, fmt.Errorf("missing native queue reader/owner/head")
	}
	address := head
	visited := map[uint64]bool{}
	for step := 0; step < 512; step++ {
		if !owns() {
			return nativeQueueSnapshot{}, errNativeOwnershipLost
		}
		if address == 0 || address > ^uint64(0)-16 || visited[address] {
			return nativeQueueSnapshot{}, fmt.Errorf("invalid or cyclic native queue link")
		}
		visited[address] = true
		bytes, err := read(address, 16)
		if err != nil {
			return nativeQueueSnapshot{}, err
		}
		if len(bytes) != 16 {
			return nativeQueueSnapshot{}, fmt.Errorf("short native message read")
		}
		message := NativeMessage{Control: binary.LittleEndian.Uint32(bytes), Data0: binary.LittleEndian.Uint32(bytes[4:]), Data1: binary.LittleEndian.Uint64(bytes[8:])}
		kind := nativeMessageKind(message)
		switch kind {
		case 5:
			return nativeQueueSnapshot{}, ErrNativeQueueEmpty // Includes partially published control transactions.
		case 4:
			address = message.Data1
			continue
		case 0:
			return nativeQueueSnapshot{}, fmt.Errorf("unsupported native queue message")
		}
		if len(result.Messages) >= 256 {
			return nativeQueueSnapshot{}, fmt.Errorf("native transaction message limit")
		}
		if endpoint == 0 {
			if len(result.Messages) == 0 && kind != 1 || len(result.Messages) > 0 && kind == 1 {
				return nativeQueueSnapshot{}, fmt.Errorf("invalid native control sequence")
			}
		} else if kind != 2 {
			return nativeQueueSnapshot{}, fmt.Errorf("expected bulk/interrupt normal transfer")
		}
		result.Addresses = append(result.Addresses, address)
		result.Messages = append(result.Messages, message)
		if endpoint != 0 || kind == 3 {
			if _, err := DecodeNativeTransaction(endpoint, result.Messages); err != nil {
				return nativeQueueSnapshot{}, err
			}
			if !owns() {
				return nativeQueueSnapshot{}, errNativeOwnershipLost
			}
			return result, nil
		}
		address += 16
	}
	return nativeQueueSnapshot{}, fmt.Errorf("native queue link traversal limit")
}
