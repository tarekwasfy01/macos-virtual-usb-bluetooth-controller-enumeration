package main

import (
	"bytes"
	"testing"
)

func TestHCIEventMasksGateAsynchronousEvents(t *testing.T) {
	var got [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { got = append(got, append([]byte(nil), p...)) }, nil, nil)

	if h.eventMask != defaultHCIEventMask() || h.leEventMask != defaultLEEventMask() {
		t.Fatal("new controller did not start with the spec default event masks")
	}

	// Clearing the classic event mask suppresses asynchronous events, but the
	// Set Event Mask command's own Command Complete must still be delivered.
	h.HandleCommand([]byte{0x01, 0x0C, 0x08, 0, 0, 0, 0, 0, 0, 0, 0})
	if len(got) != 1 || !bytes.Equal(got[0], []byte{0x0E, 0x04, 0x01, 0x01, 0x0C, 0}) {
		t.Fatalf("Set Event Mask response was masked: % X", got)
	}
	h.emitControllerEvent(0x03, make([]byte, 11)...)
	if len(got) != 1 {
		t.Fatalf("masked Connection Complete escaped: % X", got)
	}

	// Enabling only Connection Complete must permit that event and keep another
	// asynchronous event disabled.
	mask := make([]byte, 8)
	mask[0] = 1 << (0x03 - 1)
	command := append([]byte{0x01, 0x0C, 0x08}, mask...)
	h.HandleCommand(command)
	h.emitControllerEvent(0x05, 0, 0x0B, 0, 0x13)
	h.emitControllerEvent(0x03, make([]byte, 11)...)
	if len(got) != 3 || got[2][0] != 0x03 {
		t.Fatalf("event mask did not filter asynchronous events as expected: % X", got)
	}
}

func TestHCIEventMasksGateLEMetaSubeventsAndPageTwo(t *testing.T) {
	var got [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { got = append(got, append([]byte(nil), p...)) }, nil, nil)

	// LE Meta (event code 0x3E) is itself controlled by the classic mask. Its
	// subevents then use the LE Event Mask.
	classic := make([]byte, 8)
	classic[(0x3E-1)/8] = 1 << ((0x3E - 1) % 8)
	h.HandleCommand(append([]byte{0x01, 0x0C, 0x08}, classic...))
	h.HandleCommand([]byte{0x01, 0x20, 0x08, 0, 0, 0, 0, 0, 0, 0, 0})
	h.emitControllerEvent(0x3E, 0x01, 0x00)
	if len(got) != 2 {
		t.Fatalf("disabled LE subevent escaped mask: % X", got)
	}
	le := make([]byte, 8)
	le[0] = 1 // LE Connection Complete subevent 0x01.
	h.HandleCommand(append([]byte{0x01, 0x20, 0x08}, le...))
	h.emitControllerEvent(0x3E, 0x01, 0x00)
	if len(got) != 4 || !bytes.Equal(got[3], []byte{0x3E, 0x02, 0x01, 0x00}) {
		t.Fatalf("enabled LE subevent was not emitted: % X", got)
	}

	// Page-2 bit 8 controls event 0x48 (Number Of Completed Data Blocks).
	h.emitControllerEvent(0x48, 0, 0, 0)
	if len(got) != 4 {
		t.Fatalf("disabled Page-2 event escaped: % X", got)
	}
	page2 := make([]byte, 8)
	page2[1] = 1 // bit 8
	h.HandleCommand(append([]byte{0x63, 0x0C, 0x08}, page2...))
	if !bytes.Equal(got[4], []byte{0x0E, 0x04, 0x01, 0x63, 0x0C, 0}) {
		t.Fatalf("Set Event Mask Page 2 response was wrong: % X", got[4])
	}
	h.emitControllerEvent(0x48, 0, 0, 0)
	if len(got) != 6 || got[5][0] != 0x48 {
		t.Fatalf("enabled Page-2 event was not emitted: % X", got)
	}
}

func TestHCIEventMaskDefaultsRestoreOnReset(t *testing.T) {
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func([]byte) {}, nil, nil)
	h.eventMask = [8]byte{}
	h.eventMaskPage2 = [8]byte{0xFF, 0xFF}
	h.leEventMask = [8]byte{}
	h.Reset()
	if h.eventMask != defaultHCIEventMask() || h.eventMaskPage2 != [8]byte{} || h.leEventMask != defaultLEEventMask() {
		t.Fatalf("HCI Reset restored wrong masks: classic=% X page2=% X LE=% X", h.eventMask, h.eventMaskPage2, h.leEventMask)
	}
}
