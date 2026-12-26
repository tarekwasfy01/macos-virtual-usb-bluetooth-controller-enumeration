package main

import (
	"bytes"
	"testing"
)

func TestClassicScanAndExtendedInquiryWritesRoundTrip(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)

	write := func(opLo, opHi byte, params []byte) {
		t.Helper()
		packet := append([]byte{opLo, opHi, byte(len(params))}, params...)
		h.HandleCommand(packet)
		if n := len(events); n == 0 || !bytes.Equal(events[n-1], []byte{0x0E, 0x04, 0x01, opLo, opHi, 0}) {
			t.Fatalf("write opcode %02X%02X did not return success: % X", opHi, opLo, events)
		}
	}
	read := func(opLo, opHi byte, want []byte) {
		t.Helper()
		h.HandleCommand([]byte{opLo, opHi, 0})
		n := len(events)
		if n == 0 || !bytes.Equal(events[n-1], want) {
			t.Fatalf("read opcode %02X%02X = % X, want % X", opHi, opLo, events[n-1], want)
		}
	}

	write(0x1C, 0x0C, []byte{0x00, 0x02, 0x12, 0x00})
	read(0x1B, 0x0C, []byte{0x0E, 0x08, 0x01, 0x1B, 0x0C, 0, 0x00, 0x02, 0x12, 0x00})
	write(0x1E, 0x0C, []byte{0x00, 0x04, 0x20, 0x00})
	read(0x1D, 0x0C, []byte{0x0E, 0x08, 0x01, 0x1D, 0x0C, 0, 0x00, 0x04, 0x20, 0x00})
	write(0x43, 0x0C, []byte{0})
	read(0x42, 0x0C, []byte{0x0E, 0x05, 0x01, 0x42, 0x0C, 0, 0})

	eir := make([]byte, 241)
	eir[0] = 1 // FEC required.
	for i := 1; i < len(eir); i++ {
		eir[i] = byte(i ^ 0xA5)
	}
	write(0x52, 0x0C, eir)
	h.HandleCommand([]byte{0x51, 0x0C, 0})
	wantEIR := append([]byte{0x0E, 0xF5, 0x01, 0x51, 0x0C, 0, eir[0]}, eir[1:]...)
	if got, want := events[len(events)-1], wantEIR; !bytes.Equal(got, want) {
		t.Fatalf("Read Extended Inquiry Response did not return the written state")
	}
}

func TestAppleAudioVendorCommandsCompleteSuccessfully(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	h.HandleCommand([]byte{0x57, 0xFC, 3, 0x0B, 0x00, 0x01})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x04, 0x01, 0x57, 0xFC, 0x00}) {
		t.Fatalf("FC57 completion = % X", got)
	}
	h.HandleCommand([]byte{0xE2, 0xFC, 8, 0x04, 0x00, 0x00, 0x00, 0x2D, 0x00, 0x00, 0x00})
	want := []byte{0x0E, 0x0D, 0x01, 0xE2, 0xFC, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	if got := events[len(events)-1]; !bytes.Equal(got, want) {
		t.Fatalf("FCE2 completion = % X, want % X", got, want)
	}
}

func TestInvalidClassicScanAndEIRWritesDoNotMutateState(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)

	h.HandleCommand([]byte{0x1C, 0x0C, 4, 0x13, 0, 0x12, 0}) // odd interval
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x04, 0x01, 0x1C, 0x0C, 0x12}) {
		t.Fatalf("invalid page scan interval was not rejected: % X", got)
	}
	h.HandleCommand([]byte{0x1B, 0x0C, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x08, 0x01, 0x1B, 0x0C, 0, 0, 0x08, 0x12, 0}) {
		t.Fatalf("invalid page scan write changed state: % X", got)
	}
	h.HandleCommand([]byte{0x43, 0x0C, 1, 2})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x04, 0x01, 0x43, 0x0C, 0x12}) {
		t.Fatalf("invalid inquiry scan type was not rejected: % X", got)
	}
	eir := make([]byte, 241)
	eir[0] = 2
	h.HandleCommand(append([]byte{0x52, 0x0C, byte(len(eir))}, eir...))
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x04, 0x01, 0x52, 0x0C, 0x12}) {
		t.Fatalf("invalid EIR FEC value was not rejected: % X", got)
	}
	h.HandleCommand([]byte{0x51, 0x0C, 0})
	got := events[len(events)-1]
	if got[6] != 0 || !bytes.Equal(got[7:], make([]byte, 240)) {
		t.Fatalf("invalid EIR write changed state")
	}
}

func TestInvalidControllerModeWritesDoNotMutateState(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)

	cases := []struct {
		name string
		cmd  []byte
		want []byte
	}{
		{"scan enable reserved bits", []byte{0x1A, 0x0C, 1, 0x80}, []byte{0x0E, 0x04, 0x01, 0x1A, 0x0C, 0x12}},
		{"authentication enable", []byte{0x20, 0x0C, 1, 2}, []byte{0x0E, 0x04, 0x01, 0x20, 0x0C, 0x12}},
		{"inquiry mode", []byte{0x45, 0x0C, 1, 3}, []byte{0x0E, 0x04, 0x01, 0x45, 0x0C, 0x12}},
		{"page scan type", []byte{0x47, 0x0C, 1, 2}, []byte{0x0E, 0x04, 0x01, 0x47, 0x0C, 0x12}},
		{"AFH assessment mode", []byte{0x49, 0x0C, 1, 2}, []byte{0x0E, 0x04, 0x01, 0x49, 0x0C, 0x12}},
		{"simple pairing mode", []byte{0x56, 0x0C, 1, 2}, []byte{0x0E, 0x04, 0x01, 0x56, 0x0C, 0x12}},
		{"LE host support bits", []byte{0x6D, 0x0C, 2, 1, 2}, []byte{0x0E, 0x04, 0x01, 0x6D, 0x0C, 0x12}},
		{"secure connections support", []byte{0x7A, 0x0C, 1, 2}, []byte{0x0E, 0x04, 0x01, 0x7A, 0x0C, 0x12}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h.HandleCommand(tc.cmd)
			if got := events[len(events)-1]; !bytes.Equal(got, tc.want) {
				t.Fatalf("got % X, want invalid-parameter response % X", got, tc.want)
			}
		})
	}

	for _, cmd := range [][]byte{{0x19, 0x0C, 0}, {0x1F, 0x0C, 0}, {0x44, 0x0C, 0}, {0x46, 0x0C, 0}, {0x48, 0x0C, 0}, {0x55, 0x0C, 0}, {0x6C, 0x0C, 0}, {0x79, 0x0C, 0}} {
		h.HandleCommand(cmd)
		got := events[len(events)-1]
		if len(got) < 6 || got[5] != 0 {
			t.Fatalf("read after rejected mode write failed: % X", got)
		}
	}
	if h.scanEnable != 0 || h.authEnable != 1 || h.inquiryMode != 2 || h.pageScanType != 0 || h.afhMode != 1 || h.simplePairingMode != 1 || h.leHostSupport != 1 || h.simultaneousLE != 1 || h.secureConnections != 1 {
		t.Fatalf("invalid writes mutated controller state: scan=%d auth=%d inquiry=%d pageScan=%d afh=%d ssp=%d leHost=%d simultaneous=%d sc=%d", h.scanEnable, h.authEnable, h.inquiryMode, h.pageScanType, h.afhMode, h.simplePairingMode, h.leHostSupport, h.simultaneousLE, h.secureConnections)
	}
}

func TestHCIResetRestoresScanActivityAndEIRDefaults(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	h.HandleCommand([]byte{0x1C, 0x0C, 4, 0x00, 0x04, 0x20, 0x00})
	h.HandleCommand([]byte{0x1E, 0x0C, 4, 0x00, 0x08, 0x30, 0x00})
	h.HandleCommand([]byte{0x43, 0x0C, 1, 0})
	eir := make([]byte, 241)
	eir[0] = 1
	eir[1] = 0xAA
	h.HandleCommand(append([]byte{0x52, 0x0C, byte(len(eir))}, eir...))
	h.HandleCommand([]byte{0x03, 0x0C, 0}) // HCI Reset

	h.HandleCommand([]byte{0x1B, 0x0C, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x08, 0x01, 0x1B, 0x0C, 0, 0, 0x08, 0x12, 0}) {
		t.Fatalf("page scan defaults were not restored: % X", got)
	}
	h.HandleCommand([]byte{0x1D, 0x0C, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x08, 0x01, 0x1D, 0x0C, 0, 0, 0x10, 0x12, 0}) {
		t.Fatalf("inquiry scan defaults were not restored: % X", got)
	}
	h.HandleCommand([]byte{0x42, 0x0C, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x05, 0x01, 0x42, 0x0C, 0, 0}) {
		t.Fatalf("inquiry scan type default was not restored: % X", got)
	}
	h.HandleCommand([]byte{0x51, 0x0C, 0})
	got := events[len(events)-1]
	if len(got) != 247 || got[5] != 0 || got[6] != 0 || !bytes.Equal(got[7:], make([]byte, 240)) {
		t.Fatalf("EIR defaults were not restored: packet length=%d header=% X", len(got), got[:min(len(got), 8)])
	}
	h.HandleCommand([]byte{0x39, 0x0C, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x08, 0x01, 0x39, 0x0C, 0, 1, 0x33, 0x8B, 0x9E}) {
		t.Fatalf("default IAC list was not restored: % X", got)
	}
}

func TestCurrentIACLAPReadWriteAndValidation(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)

	h.HandleCommand([]byte{0x3A, 0x0C, 4, 1, 0x01, 0x8B, 0x9E}) // LIAC
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x04, 0x01, 0x3A, 0x0C, 0}) {
		t.Fatalf("valid Write Current IAC LAP failed: % X", got)
	}
	h.HandleCommand([]byte{0x39, 0x0C, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x08, 0x01, 0x39, 0x0C, 0, 1, 0x01, 0x8B, 0x9E}) {
		t.Fatalf("Read Current IAC LAP did not return written value: % X", got)
	}

	for _, command := range [][]byte{
		{0x3A, 0x0C, 1, 0},                         // zero IACs
		{0x3A, 0x0C, 1, 0x41},                      // count beyond HCI maximum
		{0x3A, 0x0C, 4, 1, 0x00, 0x00, 0x00},       // invalid LAP
		{0x3A, 0x0C, 4, 1, 0x33, 0x8B, 0x9E, 0x00}, // mismatched count
	} {
		h.HandleCommand(command)
		if got := events[len(events)-1]; len(got) != 6 || got[0] != 0x0E || got[5] != 0x12 {
			t.Fatalf("invalid IAC list was not rejected: % X", got)
		}
	}
	h.HandleCommand([]byte{0x39, 0x0C, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x08, 0x01, 0x39, 0x0C, 0, 1, 0x01, 0x8B, 0x9E}) {
		t.Fatalf("rejected IAC write changed current list: % X", got)
	}
	// The spec requires truncating to the controller's supported capacity,
	// rather than rejecting a syntactically valid larger list.
	h.HandleCommand([]byte{0x3A, 0x0C, 7, 2, 0x01, 0x8B, 0x9E, 0x02, 0x8B, 0x9E})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x04, 0x01, 0x3A, 0x0C, 0}) {
		t.Fatalf("valid over-capacity IAC list should succeed with truncation: % X", got)
	}
	h.HandleCommand([]byte{0x39, 0x0C, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x08, 0x01, 0x39, 0x0C, 0, 1, 0x01, 0x8B, 0x9E}) {
		t.Fatalf("over-capacity IAC list was not truncated to supported count: % X", got)
	}
}

func TestConnectionAndPageTimeoutStateValidationAndReset(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)

	cases := []struct {
		write []byte
		read  []byte
		want  []byte
	}{
		{[]byte{0x16, 0x0C, 2, 0x34, 0x12}, []byte{0x15, 0x0C, 0}, []byte{0x0E, 0x06, 0x01, 0x15, 0x0C, 0, 0x34, 0x12}},
		{[]byte{0x18, 0x0C, 2, 0x21, 0x43}, []byte{0x17, 0x0C, 0}, []byte{0x0E, 0x06, 0x01, 0x17, 0x0C, 0, 0x21, 0x43}},
	}
	for _, tc := range cases {
		h.HandleCommand(tc.write)
		if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x04, 0x01, tc.write[0], tc.write[1], 0}) {
			t.Fatalf("timeout write failed: % X", got)
		}
		h.HandleCommand(tc.read)
		if got := events[len(events)-1]; !bytes.Equal(got, tc.want) {
			t.Fatalf("timeout read = % X, want % X", got, tc.want)
		}
	}

	for _, tc := range []struct {
		command []byte
		status  byte
	}{
		{[]byte{0x16, 0x0C, 2, 0x9F, 0x00}, 0x11}, // legal value, below supported range
		{[]byte{0x16, 0x0C, 2, 0x41, 0xB5}, 0x12}, // above connection-accept range
		{[]byte{0x18, 0x0C, 2, 0x15, 0x00}, 0x11}, // legal value, below supported range
		{[]byte{0x18, 0x0C, 2, 0x00, 0x00}, 0x12}, // zero is outside legal range
		{[]byte{0x16, 0x0C, 1, 0xA0}, 0x12},       // malformed parameter length
	} {
		h.HandleCommand(tc.command)
		if got := events[len(events)-1]; len(got) != 6 || got[0] != 0x0E || got[5] != tc.status {
			t.Fatalf("invalid timeout command not rejected: % X", got)
		}
	}

	h.HandleCommand([]byte{0x15, 0x0C, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x06, 0x01, 0x15, 0x0C, 0, 0x34, 0x12}) {
		t.Fatalf("rejected connection-accept timeout write changed state: % X", got)
	}
	h.HandleCommand([]byte{0x17, 0x0C, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x06, 0x01, 0x17, 0x0C, 0, 0x21, 0x43}) {
		t.Fatalf("rejected page-timeout write changed state: % X", got)
	}

	h.HandleCommand([]byte{0x03, 0x0C, 0})
	h.HandleCommand([]byte{0x15, 0x0C, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x06, 0x01, 0x15, 0x0C, 0, 0xA0, 0x1F}) {
		t.Fatalf("connection-accept timeout default not restored: % X", got)
	}
	h.HandleCommand([]byte{0x17, 0x0C, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x06, 0x01, 0x17, 0x0C, 0, 0x00, 0x20}) {
		t.Fatalf("page timeout default not restored: % X", got)
	}
}

func TestHostFlowControlBufferAndCompletedPacketCommands(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)

	h.HandleCommand([]byte{0x31, 0x0C, 1, 3})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x04, 0x01, 0x31, 0x0C, 0}) || h.controllerToHostFlowControl != 3 {
		t.Fatalf("flow control setting not accepted/stored: event=% X value=%d", got, h.controllerToHostFlowControl)
	}
	h.HandleCommand([]byte{0x31, 0x0C, 1, 4})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x04, 0x01, 0x31, 0x0C, 0x12}) {
		t.Fatalf("reserved flow control mode not rejected: % X", got)
	}
	h.connections[0x000B] = &BTConnection{Handle: 0x000B}
	h.HandleCommand([]byte{0x31, 0x0C, 1, 1})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x04, 0x01, 0x31, 0x0C, 0x0C}) {
		t.Fatalf("flow control change with active connection not disallowed: % X", got)
	}
	delete(h.connections, 0x000B)

	h.HandleCommand([]byte{0x33, 0x0C, 7, 0x00, 0x02, 0x40, 0x08, 0x00, 0x00, 0x00})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x04, 0x01, 0x33, 0x0C, 0}) {
		t.Fatalf("Host Buffer Size failed: % X", got)
	}
	wantBuffer := HCIHostBufferSize{ACLDataPacketLength: 0x0200, SynchronousDataPacketLength: 0x40, TotalNumACLDataPackets: 8}
	if h.hostBufferSize != wantBuffer {
		t.Fatalf("Host Buffer Size state=%+v, want %+v", h.hostBufferSize, wantBuffer)
	}
	for _, params := range [][]byte{
		{0, 0, 0x40, 8, 0, 0, 0},       // ACL packet size cannot be zero
		{0x00, 0x02, 0, 8, 0, 0, 0},    // synchronous packet size cannot be zero
		{0x00, 0x02, 0x40, 0, 0, 0, 0}, // ACL packet count cannot be zero
	} {
		cmd := append([]byte{0x33, 0x0C, 7}, params...)
		h.HandleCommand(cmd)
		if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x04, 0x01, 0x33, 0x0C, 0x12}) {
			t.Fatalf("invalid Host Buffer Size parameters not rejected: % X", got)
		}
		if h.hostBufferSize != wantBuffer {
			t.Fatalf("rejected Host Buffer Size changed state: %+v", h.hostBufferSize)
		}
	}

	before := len(events)
	h.HandleCommand([]byte{0x35, 0x0C, 1, 0}) // zero handles is valid and response-free
	h.HandleCommand([]byte{0x35, 0x0C, 5, 1, 0x0B, 0x00, 1, 0x00})
	if len(events) != before {
		t.Fatalf("valid Host Number Of Completed Packets emitted an event: % X", events[before:])
	}
	h.HandleCommand([]byte{0x35, 0x0C, 5, 1, 0x00, 0x0F, 1, 0x00})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x04, 0x01, 0x35, 0x0C, 0x12}) {
		t.Fatalf("out-of-range completed-packet handle not rejected: % X", got)
	}
	h.HandleCommand([]byte{0x03, 0x0C, 0})
	if h.controllerToHostFlowControl != 0 || h.hostBufferSize != (HCIHostBufferSize{}) {
		t.Fatalf("HCI Reset did not clear host flow-control state: mode=%d buffers=%+v", h.controllerToHostFlowControl, h.hostBufferSize)
	}
}

func TestLinkSupervisionTimeoutIsPerConnection(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	read := []byte{0x36, 0x0C, 2, 0x0B, 0x00}
	write := []byte{0x37, 0x0C, 4, 0x0B, 0x00, 0x34, 0x12}
	h.HandleCommand(read)
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x08, 0x01, 0x36, 0x0C, 0x02, 0x0B, 0x00, 0, 0}) {
		t.Fatalf("read for unknown connection did not return Unknown Connection Identifier: % X", got)
	}
	h.connections[0x000B] = &BTConnection{Handle: 0x000B, LinkSupervisionTimeout: 0x7D00}
	h.HandleCommand(read)
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x08, 0x01, 0x36, 0x0C, 0, 0x0B, 0, 0x00, 0x7D}) {
		t.Fatalf("read did not return per-link default timeout: % X", got)
	}
	h.HandleCommand(write)
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x06, 0x01, 0x37, 0x0C, 0, 0x0B, 0}) {
		t.Fatalf("write link supervision timeout failed: % X", got)
	}
	h.HandleCommand(read)
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x08, 0x01, 0x36, 0x0C, 0, 0x0B, 0, 0x34, 0x12}) {
		t.Fatalf("read did not return updated timeout: % X", got)
	}

	for _, tc := range []struct {
		command []byte
		status  byte
	}{
		{[]byte{0x37, 0x0C, 4, 0x0B, 0, 0x00, 0x01}, 0x11},    // unsupported short timeout
		{[]byte{0x37, 0x0C, 4, 0x00, 0x0F, 0x00, 0x7D}, 0x12}, // reserved handle
		{[]byte{0x37, 0x0C, 4, 0x0C, 0, 0x00, 0x7D}, 0x02},    // no such connection
	} {
		h.HandleCommand(tc.command)
		if got := events[len(events)-1]; len(got) != 8 || got[0] != 0x0E || got[5] != tc.status {
			t.Fatalf("invalid link-timeout write returned wrong status: % X", got)
		}
	}
	if got := h.connections[0x000B].LinkSupervisionTimeout; got != 0x1234 {
		t.Fatalf("rejected link-timeout write mutated state: %04X", got)
	}
}

func TestAutomaticFlushTimeoutIsPerConnection(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	read := []byte{0x27, 0x0C, 2, 0x0B, 0x00}
	write := []byte{0x28, 0x0C, 4, 0x0B, 0x00, 0x00, 0x02}
	h.connections[0x000B] = &BTConnection{Handle: 0x000B}
	h.HandleCommand(read)
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x08, 0x01, 0x27, 0x0C, 0, 0x0B, 0, 0, 0}) {
		t.Fatalf("read did not return default no-flush timeout: % X", got)
	}
	h.HandleCommand(write)
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x06, 0x01, 0x28, 0x0C, 0, 0x0B, 0}) {
		t.Fatalf("write automatic flush timeout failed: % X", got)
	}
	h.HandleCommand(read)
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x08, 0x01, 0x27, 0x0C, 0, 0x0B, 0, 0, 2}) {
		t.Fatalf("read did not return updated flush timeout: % X", got)
	}
	for _, tc := range []struct {
		command []byte
		status  byte
	}{
		{[]byte{0x28, 0x0C, 4, 0x0B, 0, 1, 0}, 0x11},    // below mandatory range
		{[]byte{0x28, 0x0C, 4, 0x0B, 0, 0, 8}, 0x12},    // above legal range
		{[]byte{0x28, 0x0C, 4, 0x0C, 0, 0, 2}, 0x02},    // unknown connection
		{[]byte{0x28, 0x0C, 4, 0x00, 0x0F, 0, 2}, 0x12}, // reserved handle
	} {
		h.HandleCommand(tc.command)
		if got := events[len(events)-1]; len(got) != 8 || got[0] != 0x0E || got[5] != tc.status {
			t.Fatalf("invalid auto-flush write returned wrong status: % X", got)
		}
	}
	if got := h.connections[0x000B].AutoFlushTimeout; got != 0x0200 {
		t.Fatalf("rejected auto-flush write mutated state: %04X", got)
	}
}

func TestClassicConnectionStatusCommandsValidateAndReturnState(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	unknown := []struct {
		command []byte
		status  byte
	}{
		{[]byte{0x01, 0x14, 2, 0x0B, 0}, 0x02},    // failed-contact counter
		{[]byte{0x02, 0x14, 2, 0x0B, 0}, 0x02},    // reset failed-contact counter
		{[]byte{0x03, 0x14, 2, 0x0B, 0}, 0x02},    // link quality
		{[]byte{0x05, 0x14, 2, 0x0B, 0}, 0x02},    // RSSI
		{[]byte{0x06, 0x14, 2, 0x0B, 0}, 0x02},    // AFH map
		{[]byte{0x07, 0x14, 3, 0x0B, 0, 1}, 0x02}, // connection clock
	}
	for _, tc := range unknown {
		h.HandleCommand(tc.command)
		if got := events[len(events)-1]; got[5] != tc.status {
			t.Fatalf("unknown connection status for opcode %02X%02X = %02X, want %02X: % X", tc.command[1], tc.command[0], got[5], tc.status, got)
		}
	}

	h.connections[0x000B] = &BTConnection{Handle: 0x000B, FailedContactCounter: 3, RSSI: -40, LinkQuality: 0xFF}
	h.HandleCommand([]byte{0x01, 0x14, 2, 0x0B, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x08, 0x01, 0x01, 0x14, 0, 0x0B, 0, 3, 0}) {
		t.Fatalf("failed-contact counter read mismatch: % X", got)
	}
	h.HandleCommand([]byte{0x02, 0x14, 2, 0x0B, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x06, 0x01, 0x02, 0x14, 0, 0x0B, 0}) || h.connections[0x000B].FailedContactCounter != 0 {
		t.Fatalf("failed-contact reset mismatch: event=% X counter=%d", got, h.connections[0x000B].FailedContactCounter)
	}
	h.HandleCommand([]byte{0x03, 0x14, 2, 0x0B, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x07, 0x01, 0x03, 0x14, 0, 0x0B, 0, 0xFF}) {
		t.Fatalf("link-quality read mismatch: % X", got)
	}
	h.HandleCommand([]byte{0x05, 0x14, 2, 0x0B, 0})
	if got := events[len(events)-1]; !bytes.Equal(got, []byte{0x0E, 0x07, 0x01, 0x05, 0x14, 0, 0x0B, 0, 0xD8}) {
		t.Fatalf("RSSI read mismatch: % X", got)
	}
	h.HandleCommand([]byte{0x06, 0x14, 2, 0x0B, 0})
	got := events[len(events)-1]
	want := append([]byte{0x0E, 0x11, 0x01, 0x06, 0x14, 0, 0x0B, 0, 1}, h.afChannelMap[:]...)
	if !bytes.Equal(got, want) {
		t.Fatalf("AFH map read mismatch: got % X want % X", got, want)
	}
	h.HandleCommand([]byte{0x07, 0x14, 3, 0x00, 0x00, 0}) // local clock ignores handle
	got = events[len(events)-1]
	if len(got) != 14 || got[0] != 0x0E || got[1] != 0x0C || got[5] != 0 || got[6] != 0 || got[7] != 0 {
		t.Fatalf("local clock response malformed: % X", got)
	}
	h.HandleCommand([]byte{0x07, 0x14, 3, 0x0B, 0, 2})
	if got := events[len(events)-1]; got[5] != 0x12 {
		t.Fatalf("invalid clock selector was not rejected: % X", got)
	}
	h.HandleCommand([]byte{0x05, 0x14, 2, 0x00, 0xF0})
	if got := events[len(events)-1]; got[5] != 0x12 {
		t.Fatalf("reserved connection-handle bits were not rejected: % X", got)
	}
}

func TestLinkPolicySettingsRoundTripForActiveACLConnection(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	h.connections[0x000B] = &BTConnection{Handle: 0x000B}

	// The observed host writes Sniff mode (bit 2) for connection 0x000B.
	h.HandleCommand([]byte{0x0D, 0x08, 0x04, 0x0B, 0x00, 0x04, 0x00})
	wantWrite := []byte{0x0E, 0x06, 0x01, 0x0D, 0x08, 0x00, 0x0B, 0x00}
	if got := events[len(events)-1]; !bytes.Equal(got, wantWrite) {
		t.Fatalf("Write Link Policy Settings response = % X, want % X", got, wantWrite)
	}
	if got := h.connections[0x000B].LinkPolicySettings; got != 0x0004 {
		t.Fatalf("stored link policy = 0x%04X, want Sniff bit 0x0004", got)
	}

	h.HandleCommand([]byte{0x0C, 0x08, 0x02, 0x0B, 0x00})
	wantRead := []byte{0x0E, 0x08, 0x01, 0x0C, 0x08, 0x00, 0x0B, 0x00, 0x04, 0x00}
	if got := events[len(events)-1]; !bytes.Equal(got, wantRead) {
		t.Fatalf("Read Link Policy Settings response = % X, want % X", got, wantRead)
	}
}

func TestLinkPolicySettingsRejectInvalidParametersAndUnknownHandle(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	h.connections[0x000B] = &BTConnection{Handle: 0x000B}

	// Reserved policy bit 3 is invalid (Invalid HCI Command Parameters).
	h.HandleCommand([]byte{0x0D, 0x08, 0x04, 0x0B, 0x00, 0x08, 0x00})
	wantInvalid := []byte{0x0E, 0x06, 0x01, 0x0D, 0x08, 0x12, 0x0B, 0x00}
	if got := events[len(events)-1]; !bytes.Equal(got, wantInvalid) {
		t.Fatalf("invalid link policy response = % X, want % X", got, wantInvalid)
	}
	if got := h.connections[0x000B].LinkPolicySettings; got != 0 {
		t.Fatalf("invalid write mutated link policy to 0x%04X", got)
	}

	// A syntactically valid handle with no live ACL connection is rejected.
	h.HandleCommand([]byte{0x0D, 0x08, 0x04, 0x0C, 0x00, 0x04, 0x00})
	wantUnknown := []byte{0x0E, 0x06, 0x01, 0x0D, 0x08, 0x02, 0x0C, 0x00}
	if got := events[len(events)-1]; !bytes.Equal(got, wantUnknown) {
		t.Fatalf("unknown-connection response = % X, want % X", got, wantUnknown)
	}
}

func TestUnimplementedHCICommandsDoNotReportSuccess(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	for _, tc := range []struct {
		name       string
		command    []byte
		eventCode  byte
		statusByte int
	}{
		{"local OOB is unsupported", []byte{0x57, 0x0C, 0}, 0x0E, 5},
		{"link policy is unsupported", []byte{0x01, 0x08, 0}, 0x0F, 2},
		{"LE command is unsupported", []byte{0x60, 0x20, 0}, 0x0E, 5}, // LE Read Buffer Size V2.
		{"codec capability query is unsupported", []byte{0x7B, 0x0C, 0}, 0x0E, 5},
		{"sync accept requires pending request", []byte{0x29, 0x04, 0}, 0x0F, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.HandleCommand(tc.command)
			got := events[len(events)-1]
			if got[0] != tc.eventCode || got[tc.statusByte] != 0x01 {
				t.Fatalf("unimplemented command reported success or wrong event: % X", got)
			}
		})
	}
}
