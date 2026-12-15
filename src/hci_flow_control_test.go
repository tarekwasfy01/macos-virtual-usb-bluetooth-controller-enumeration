package main

import "testing"

func TestCompletedPacketsDeliveredWithEmptyEventMask(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "Test radio", "", false, nil,
		func(p []byte) { events = append(events, p) }, nil, nil)
	h.eventMask = [8]byte{}
	h.completedPackets(0x000b, 1)
	if len(events) != 1 || string(events[0]) != string([]byte{0x13, 0x05, 0x01, 0x0b, 0x00, 0x01, 0x00}) {
		t.Fatalf("missing ACL flow-control credit event: % X", events)
	}
}
