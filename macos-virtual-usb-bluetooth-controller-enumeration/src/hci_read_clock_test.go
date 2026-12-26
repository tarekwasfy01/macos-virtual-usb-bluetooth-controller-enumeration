package main

import (
	"encoding/binary"
	"testing"
	"time"
)

func issueReadClock(h *HCIController, events *[][]byte, handle uint16, whichClock byte) []byte {
	packet := []byte{0x07, 0x14, 0x03, byte(handle), byte(handle >> 8), whichClock}
	h.HandleCommand(packet)
	if len(*events) == 0 {
		return nil
	}
	return append([]byte(nil), (*events)[len(*events)-1]...)
}

func TestReadClockReturnsMonotonicControllerClock(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "clock test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)

	first := issueReadClock(h, &events, 0xFFFF, 0) // Which_Clock=0 must ignore Connection_Handle.
	if len(first) != 14 || first[0] != 0x0E || first[1] != 12 || first[2] != 1 ||
		binary.LittleEndian.Uint16(first[3:5]) != 0x1407 || first[5] != 0 {
		t.Fatalf("Read Clock(local) completion = % X, want successful Command Complete", first)
	}
	if binary.LittleEndian.Uint16(first[6:8]) != 0 {
		t.Fatalf("local-clock reserved handle=%04X, want 0000", binary.LittleEndian.Uint16(first[6:8]))
	}
	firstClock := binary.LittleEndian.Uint32(first[8:12]) & 0x0FFFFFFF
	if first[12] != 0 || first[13] != 0 {
		t.Fatalf("local clock accuracy=% X, want unknown/unspecified 0000", first[12:14])
	}

	time.Sleep(2 * time.Millisecond)
	second := issueReadClock(h, &events, 0, 0)
	secondClock := binary.LittleEndian.Uint32(second[8:12]) & 0x0FFFFFFF
	delta := (secondClock - firstClock) & 0x0FFFFFFF
	if delta == 0 || delta > 100 {
		t.Fatalf("local clock did not advance plausibly: first=%07X second=%07X delta=%d ticks", firstClock, secondClock, delta)
	}
	if len(events) != 2 {
		t.Fatalf("Read Clock emitted %d events, want 2", len(events))
	}
}

func TestReadClockConnectionClockRequiresLiveConnection(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "clock test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)

	missing := issueReadClock(h, &events, 0x000B, 1)
	if len(missing) != 14 || missing[0] != 0x0E || missing[5] != 0x02 {
		t.Fatalf("Read Clock(connection) without link = % X, want Unknown Connection status 02", missing)
	}

	h.mu.Lock()
	h.connections[0x000B] = &BTConnection{Handle: 0x000B}
	h.mu.Unlock()
	present := issueReadClock(h, &events, 0x000B, 1)
	if len(present) != 14 || present[5] != 0 || binary.LittleEndian.Uint16(present[6:8]) != 0x000B {
		t.Fatalf("Read Clock(connection) with live link = % X, want success for handle 000B", present)
	}
}

func TestReadClockRejectsReservedHandleBitsAndInvalidClockSelector(t *testing.T) {
	for _, tc := range []struct {
		name   string
		handle uint16
		which  byte
	}{
		{name: "reserved handle bits", handle: 0x1001, which: 1},
		{name: "invalid which clock", handle: 0, which: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var events [][]byte
			h := NewHCIController("02:00:00:BA:00:11", "clock test", t.TempDir(), false, nil,
				func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
			h.HandleCommand([]byte{0x07, 0x14, 0x03, byte(tc.handle), byte(tc.handle >> 8), tc.which})
			if len(events) != 1 || len(events[0]) != 14 || events[0][0] != 0x0E || events[0][5] != 0x12 {
				t.Fatalf("invalid Read Clock request response = % X, want Invalid HCI Command Parameters (12)", events)
			}
		})
	}
}
