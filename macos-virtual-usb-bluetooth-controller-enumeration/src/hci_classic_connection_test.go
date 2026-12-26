package main

import (
	"testing"
	"time"
)

func TestClassicDuplicateAndCancelledConnections(t *testing.T) {
	a := NewAccessory("02:00:00:CA:11:05", "Cable 2 Output", 1)
	events := make(chan []byte, 32)
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, []Accessory{a},
		func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)
	p := append(append([]byte(nil), a.AddressLE[:]...), make([]byte, 7)...)
	issueHCICmd(h, 0x0405, p)
	first := <-events
	if first[0] != 0x0F || first[2] != 0 {
		t.Fatalf("first create: % X", first)
	}
	issueHCICmd(h, 0x0405, p)
	duplicate := <-events
	if duplicate[0] != 0x0F || duplicate[2] != 0x0C {
		t.Fatalf("pending duplicate: % X", duplicate)
	}
	issueHCICmd(h, 0x0408, a.AddressLE[:])
	complete := <-events
	if complete[0] != 0x0E || complete[5] != 0 {
		t.Fatalf("cancel: % X", complete)
	}
	select {
	case e := <-events:
		if e[0] != 0x03 || e[2] != 0x02 {
			t.Fatalf("cancel event: % X", e)
		}
	case <-time.After(time.Second):
		t.Fatal("missing cancellation event")
	}
	time.Sleep(80 * time.Millisecond)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.connections) != 0 || len(h.pendingClassic) != 0 {
		t.Fatal("cancelled connection remained active")
	}
}
