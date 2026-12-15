package main

import (
	"sync"
	"testing"
	"time"
)

func TestRepeatedConfirmationEmitsOnePairingCompletion(t *testing.T) {
	a := NewAccessoryTyped("02:00:00:CA:11:03", "Cable 1 Output", 2, DeviceAudioHandsFree)
	var mu sync.Mutex
	counts := map[byte]int{}
	done := make(chan struct{}, 2)
	h := NewHCIController("02:00:00:BA:00:11", "Test", "", false, []Accessory{a}, func(p []byte) {
		if len(p) < 1 {
			return
		}
		mu.Lock()
		counts[p[0]]++
		mu.Unlock()
		if p[0] == 0x06 {
			done <- struct{}{}
		}
	}, nil, nil)
	for i := range h.eventMask {
		h.eventMask[i] = 0xff
	}
	h.connections[0x0b] = &BTConnection{Handle: 0x0b, Accessory: a}
	h.handleByAddress[a.Address] = 0x0b
	cmd := append([]byte{0x2c, 0x04, 0x06}, a.AddressLE[:]...)
	h.HandleCommand(cmd)
	h.HandleCommand(cmd)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("pairing did not finish")
	}
	time.Sleep(60 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	for _, event := range []byte{0x36, 0x18, 0x06} {
		if counts[event] != 1 {
			t.Fatalf("event %02x emitted %d times", event, counts[event])
		}
	}
}
