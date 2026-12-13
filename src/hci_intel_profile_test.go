package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestIntelReadVersionTLVIsLocalProfileOnly(t *testing.T) {
	var genericEvents [][]byte
	generic := NewHCIController("02:00:00:BA:00:11", "generic", t.TempDir(), false, nil,
		func(p []byte) { genericEvents = append(genericEvents, append([]byte(nil), p...)) }, nil, nil)
	generic.HandleCommand([]byte{0x05, 0xFC, 0x01, 0xFF})
	if len(genericEvents) != 1 || !bytes.Equal(genericEvents[0], []byte{0x0E, 0x04, 0x01, 0x05, 0xFC, 0x01}) {
		t.Fatalf("generic profile must reject Intel vendor command, got % X", genericEvents)
	}

	var intelEvents [][]byte
	intel := NewHCIController("02:00:00:BA:00:11", "Intel test", t.TempDir(), false, nil,
		func(p []byte) { intelEvents = append(intelEvents, append([]byte(nil), p...)) }, nil, nil)
	intel.SetIntelTestProfile(true)
	intel.HandleCommand([]byte{0x05, 0xFC, 0x01, 0xFF})
	if len(intelEvents) != 1 {
		t.Fatalf("got %d events, want one", len(intelEvents))
	}
	event := intelEvents[0]
	if len(event) < 6 || event[0] != 0x0E || int(event[1]) != len(event)-2 || event[5] != 0 {
		t.Fatalf("Intel Read Version response must be a successful Command Complete, got % X", event)
	}
	if binary.LittleEndian.Uint16(event[3:5]) != 0xFC05 {
		t.Fatalf("response opcode=%04X, want FC05", binary.LittleEndian.Uint16(event[3:5]))
	}
	wantCNVIBT := []byte{0x12, 0x04, 0x00, 0x37, 0x17, 0x00}
	if !bytes.Contains(event[6:], wantCNVIBT) {
		t.Fatalf("response missing synthetic CNVI_BT platform/variant TLV: % X", event[6:])
	}
}

func TestIntelStandardVersionReportsIntelManufacturerOnlyInLocalProfile(t *testing.T) {
	readVersion := func(intelProfile bool) []byte {
		var events [][]byte
		h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
			func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
		h.SetIntelTestProfile(intelProfile)
		h.HandleCommand([]byte{0x01, 0x10, 0x00})
		if len(events) != 1 {
			t.Fatalf("profile %v: got %d events", intelProfile, len(events))
		}
		return events[0]
	}
	if got := binary.LittleEndian.Uint16(readVersion(false)[10:12]); got != 0x000F {
		t.Fatalf("generic manufacturer=%04X, want Broadcom test default 000F", got)
	}
	if got := binary.LittleEndian.Uint16(readVersion(true)[10:12]); got != 0x0002 {
		t.Fatalf("Intel-test manufacturer=%04X, want Intel 0002", got)
	}
}

func TestIntelProfileUsesReportedBuiltInAdapterAddress(t *testing.T) {
	for _, tc := range []struct {
		name  string
		intel bool
		want  []byte
	}{
		{name: "Intel clone uses captured Read BD_ADDR", intel: true, want: []byte{0x0E, 0x0A, 0x01, 0x09, 0x10, 0x00, 0x63, 0xEC, 0xC2, 0xAA, 0xB3, 0xFC}},
		{name: "generic profile retains configured address", want: []byte{0x0E, 0x0A, 0x01, 0x09, 0x10, 0x00, 0x11, 0x00, 0xBA, 0x00, 0x00, 0x02}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var events [][]byte
			h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
				func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
			h.SetIntelTestProfile(tc.intel)
			h.HandleCommand([]byte{0x09, 0x10, 0x00})
			if len(events) != 1 || !bytes.Equal(events[0], tc.want) {
				t.Fatalf("Read BD_ADDR response=% X, want % X", events, tc.want)
			}
		})
	}
}

func TestIntelSetEventMaskIsAcceptedOnlyByLocalIntelProfile(t *testing.T) {
	command := []byte{0x52, 0xFC, 0x08, 0x87, 0x0C, 0, 0, 0, 0, 0, 0}
	want := []byte{0x0E, 0x04, 0x01, 0x52, 0xFC, 0}
	for _, tc := range []struct {
		name     string
		intel    bool
		command  []byte
		want     []byte
		wantMask [8]byte
	}{
		{name: "Intel profile accepts and stores mask", intel: true, command: command, want: want, wantMask: [8]byte{0x87, 0x0C}},
		{name: "generic profile rejects vendor command", command: command, want: []byte{0x0E, 0x04, 0x01, 0x52, 0xFC, 0x01}},
		{name: "bad parameter length", intel: true, command: []byte{0x52, 0xFC, 0x07, 0x87, 0x0C, 0, 0, 0, 0, 0}, want: []byte{0x0E, 0x04, 0x01, 0x52, 0xFC, 0x12}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var events [][]byte
			h := NewHCIController("02:00:00:BA:00:11", "Intel test", t.TempDir(), false, nil,
				func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
			h.SetIntelTestProfile(tc.intel)
			h.HandleCommand(tc.command)
			if len(events) != 1 || !bytes.Equal(events[0], tc.want) {
				t.Fatalf("events=% X, want one event % X", events, tc.want)
			}
			if h.intelEventMask != tc.wantMask {
				t.Fatalf("stored Intel event mask=% X, want % X", h.intelEventMask, tc.wantMask)
			}
		})
	}
}

func TestIntelObservedStartupCommandsCompleteInOrder(t *testing.T) {
	commands := [][]byte{
		{0x05, 0xFC, 0x01, 0xFF},                         // Intel Read Version TLV
		{0x52, 0xFC, 0x08, 0x87, 0x0C, 0, 0, 0, 0, 0, 0}, // Intel Set Event Mask
		{0x03, 0x0C, 0x00},                               // Standard HCI Reset, if requested next
	}
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "Intel test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	h.SetIntelTestProfile(true)
	for _, command := range commands {
		h.HandleCommand(command)
	}
	if len(events) != len(commands) {
		t.Fatalf("got %d events for %d startup commands", len(events), len(commands))
	}
	for i, event := range events {
		if len(event) < 6 || event[0] != 0x0E || event[5] != 0 {
			t.Fatalf("response %d is not a successful Command Complete: % X", i, event)
		}
		wantOpcode := binary.LittleEndian.Uint16(commands[i][:2])
		if got := binary.LittleEndian.Uint16(event[3:5]); got != wantOpcode {
			t.Fatalf("response %d opcode=%04X, want %04X", i, got, wantOpcode)
		}
	}
}

func TestIntelProfileUsesOnlyCaptureVerifiedHCIValues(t *testing.T) {
	wantCommands, err := hex.DecodeString("BFFFFB03CCFF0FFFBFFFFC1FF20FE8FE3FF78FFF1C00040061F7FFFF7FB80000FEFFFFFFFFE3800700E81FF8FFFF030000000000000000000000000000000000")
	if err != nil || len(wantCommands) != 64 {
		t.Fatalf("bad captured Intel command mask fixture: len=%d err=%v", len(wantCommands), err)
	}
	if !bytes.Equal(intelObservedCommandBitmap[:], wantCommands) {
		t.Fatalf("Intel supported-command data differs from captured bluetoothd mask: % X", intelObservedCommandBitmap)
	}
	h := NewHCIController("02:00:00:BA:00:11", "Intel test", t.TempDir(), false, nil,
		func([]byte) {}, nil, nil)
	h.SetIntelTestProfile(true)

	read := func(command []byte) []byte {
		var got []byte
		h.emitEvent = func(packet []byte) { got = append([]byte(nil), packet...) }
		h.HandleCommand(command)
		return got
	}
	for _, tc := range []struct {
		name    string
		command []byte
		want    []byte
	}{
		{
			name:    "Read Local Supported Commands",
			command: []byte{0x02, 0x10, 0x00},
			want: append([]byte{0x0E, 0x44, 0x01, 0x02, 0x10, 0x00},
				intelObservedCommandBitmap[:]...),
		},
		{
			name:    "Read Local Extended Features page 2",
			command: []byte{0x04, 0x10, 0x01, 0x02},
			want:    []byte{0x0E, 0x0E, 0x01, 0x04, 0x10, 0x00, 0x02, 0x02, 0x20, 0x0B, 0, 0, 0, 0, 0, 0},
		},
		{
			name:    "LE Read Local Supported Features",
			command: []byte{0x03, 0x20, 0x00},
			want:    []byte{0x0E, 0x0C, 0x01, 0x03, 0x20, 0x00, 0xFF, 0x59, 0x01, 0x38, 0xAE, 0, 0, 0},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := read(tc.command); !bytes.Equal(got, tc.want) {
				t.Fatalf("response=% X, want capture-verified response % X", got, tc.want)
			}
		})
	}
}

func TestIntelProfileMatchesCapturedBluetoothdStartupReplies(t *testing.T) {
	h := NewHCIController("02:00:00:BA:00:11", "Intel test", t.TempDir(), false, nil,
		func([]byte) {}, nil, nil)
	h.SetIntelTestProfile(true)
	tests := []struct {
		name    string
		command []byte
		want    []byte
	}{
		{"Reset credits", []byte{0x03, 0x0C, 0x00}, []byte{0x0E, 0x04, 0x02, 0x03, 0x0C, 0x00}},
		{"Read Local Version Information", []byte{0x01, 0x10, 0x00}, []byte{0x0E, 0x0C, 0x01, 0x01, 0x10, 0x00, 0x0C, 0x97, 0x35, 0x0C, 0x02, 0x00, 0x97, 0x35}},
		{"Read Local Supported Features", []byte{0x03, 0x10, 0x00}, []byte{0x0E, 0x0C, 0x01, 0x03, 0x10, 0x00, 0xBF, 0xFE, 0x0F, 0xFE, 0xDB, 0xFF, 0x7B, 0x87}},
		{"Read Buffer Size", []byte{0x05, 0x10, 0x00}, []byte{0x0E, 0x0B, 0x01, 0x05, 0x10, 0x00, 0xFD, 0x03, 0x60, 0x04, 0x00, 0x06, 0x00}},
		{"LE Read Filter Accept List Size", []byte{0x0F, 0x20, 0x00}, []byte{0x0E, 0x05, 0x01, 0x0F, 0x20, 0x00, 0x40}},
		{"LE Read Supported States", []byte{0x1C, 0x20, 0x00}, []byte{0x0E, 0x0C, 0x01, 0x1C, 0x20, 0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x03, 0x00, 0x00}},
		{"LE Read Maximum Data Length", []byte{0x2F, 0x20, 0x00}, []byte{0x0E, 0x0C, 0x01, 0x2F, 0x20, 0x00, 0xFB, 0x00, 0x90, 0x0A, 0xFB, 0x00, 0x90, 0x0A}},
		{"LE Read Maximum Advertising Data Length", []byte{0x3A, 0x20, 0x00}, []byte{0x0E, 0x06, 0x01, 0x3A, 0x20, 0x00, 0xA0, 0x00}},
		{"LE Read Buffer Size V2", []byte{0x60, 0x20, 0x00}, []byte{0x0E, 0x0A, 0x01, 0x60, 0x20, 0x00, 0xFB, 0x00, 0x03, 0xF8, 0x00, 0x08}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []byte
			h.emitEvent = func(packet []byte) { got = append([]byte(nil), packet...) }
			h.HandleCommand(tt.command)
			if !bytes.Equal(got, tt.want) {
				t.Fatalf("reply=% X, want exact capture % X", got, tt.want)
			}
		})
	}
}

func TestIntelProfileImplementsCapturedAdvertisingAndPolicyCommands(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "Intel test", t.TempDir(), false, nil,
		func(packet []byte) { events = append(events, append([]byte(nil), packet...)) }, nil, nil)
	h.SetIntelTestProfile(true)
	commands := [][]byte{
		{0x0F, 0x08, 0x02, 0x05, 0x00}, // Write Default Link Policy Settings
		{0x2F, 0x0C, 0x01, 0x00},       // Write SCO Flow Control Enable
		{0x74, 0x20, 0x02, 0x20, 0x01}, // LE Set Host Feature
		{0x7D, 0x20, 0x0A, 0x01, 0x00, 0x23, 0x00, 0x06, 0x00, 0x00, 0x00, 0x80, 0x0C},
		{0x35, 0x20, 0x07, 0x00, 0x58, 0x94, 0xB4, 0xB2, 0xDD, 0x48},
		{0x36, 0x20, 0x19, 0x02, 0x10, 0x00, 0x22, 0x01, 0x00, 0x22, 0x01, 0x00, 0x07, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x7F, 0x01, 0x00, 0x02, 0x02, 0x00},
		{0x37, 0x20, 0x04, 0x02, 0x03, 0x01, 0x00},
		{0x39, 0x20, 0x06, 0x01, 0x01, 0x02, 0x00, 0x00, 0x00},
		{0x41, 0x20, 0x08, 0x01, 0x00, 0x01, 0x00, 0xE0, 0x01, 0x30, 0x00},
		{0x42, 0x20, 0x06, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00},
		{0x24, 0x20, 0x04, 0xFB, 0x00, 0x48, 0x08}, // LE Write Suggested Default Data Length
		{0x31, 0x20, 0x03, 0x00, 0x02, 0x02},       // LE Set Default PHY
	}
	for _, command := range commands {
		before := len(events)
		h.HandleCommand(command)
		if len(events) == before {
			t.Fatalf("recorded opcode 0x%04X produced no event", binary.LittleEndian.Uint16(command[:2]))
		}
	}
	if len(events) != len(commands) {
		t.Fatalf("got %d replies for %d recorded commands", len(events), len(commands))
	}
	for i, event := range events {
		if len(event) < 6 || event[0] != 0x0E || event[5] != 0 {
			t.Fatalf("command %d returned non-success response: % X", i, event)
		}
	}
	var statusEvent []byte
	h.emitEvent = func(packet []byte) { statusEvent = append([]byte(nil), packet...) }
	h.HandleCommand([]byte{0x3C, 0xFD, 0x08, 0xFF, 0x59, 0x01, 0x38, 0xE9, 0, 0, 0})
	wantStatus := []byte{0x0F, 0x04, 0x0C, 0x01, 0x3C, 0xFD}
	if !bytes.Equal(statusEvent, wantStatus) {
		t.Fatalf("Intel vendor-command result=% X, want captured Command Status % X", statusEvent, wantStatus)
	}
	readPolicy := []byte{0x0E, 0x06, 0x01, 0x0E, 0x08, 0x00, 0x05, 0x00}
	var got []byte
	h.emitEvent = func(packet []byte) { got = append([]byte(nil), packet...) }
	h.HandleCommand([]byte{0x0E, 0x08, 0x00})
	if !bytes.Equal(got, readPolicy) {
		t.Fatalf("Read Default Link Policy Settings=% X, want % X", got, readPolicy)
	}
}

func TestIntelProfileControllerInformationQueryMatrix(t *testing.T) {
	// This exercises implemented controller-information reads in the local
	// Intel profile. Values not present in the saved startup trace are checked
	// for framing/status only and are not claimed as capture-derived.
	queries := []struct {
		name   string
		opcode uint16
		params []byte
	}{
		{"Read Local Supported Commands", 0x1002, nil},
		{"Read Local Supported Features", 0x1003, nil},
		{"Read Local Extended Features page 0", 0x1004, []byte{0}},
		{"Read Local Extended Features page 1", 0x1004, []byte{1}},
		{"Read Local Extended Features page 2", 0x1004, []byte{2}},
		{"Read Buffer Size", 0x1005, nil},
		{"Read BD_ADDR", 0x1009, nil},
		{"Read Data Block Size", 0x100A, nil},
		{"Read Local Name", 0x0C14, nil},
		{"Read Scan Enable", 0x0C19, nil},
		{"Read Page Scan Activity", 0x0C1B, nil},
		{"Read Inquiry Scan Activity", 0x0C1D, nil},
		{"Read Authentication Enable", 0x0C1F, nil},
		{"Read Encryption Mode", 0x0C21, nil},
		{"Read Class of Device", 0x0C23, nil},
		{"Read Voice Setting", 0x0C25, nil},
		{"Read Number of Broadcast Retransmissions", 0x0C29, nil},
		{"Read Number of Supported IAC", 0x0C38, nil},
		{"Read Inquiry Scan Type", 0x0C42, nil},
		{"Read Inquiry Mode", 0x0C44, nil},
		{"Read Page Scan Type", 0x0C46, nil},
		{"Read AFH Channel Assessment Mode", 0x0C48, nil},
		{"Read Extended Inquiry Response", 0x0C51, nil},
		{"Read Simple Pairing Mode", 0x0C55, nil},
		{"Read Inquiry Response Transmit Power Level", 0x0C58, nil},
		{"Read LE Host Support", 0x0C6C, nil},
		{"Read Secure Connections Host Support", 0x0C79, nil},
		{"LE Read Buffer Size", 0x2002, nil},
		{"LE Read Local Supported Features", 0x2003, nil},
	}
	for _, query := range queries {
		t.Run(query.name, func(t *testing.T) {
			var events [][]byte
			h := NewHCIController("02:00:00:BA:00:11", "Intel test", t.TempDir(), false, nil,
				func(packet []byte) { events = append(events, append([]byte(nil), packet...)) }, nil, nil)
			h.SetIntelTestProfile(true)
			command := []byte{byte(query.opcode), byte(query.opcode >> 8), byte(len(query.params))}
			command = append(command, query.params...)
			h.HandleCommand(command)
			if len(events) != 1 {
				t.Fatalf("got %d HCI events, want one", len(events))
			}
			event := events[0]
			if len(event) < 6 || event[0] != 0x0E || int(event[1]) != len(event)-2 || event[2] != 1 {
				t.Fatalf("malformed Command Complete: % X", event)
			}
			if got := binary.LittleEndian.Uint16(event[3:5]); got != query.opcode {
				t.Fatalf("response opcode=%04X, want %04X", got, query.opcode)
			}
			if event[5] != 0 {
				t.Fatalf("read query returned status 0x%02X: % X", event[5], event)
			}
		})
	}
}
