package main

import (
	"encoding/binary"
	"testing"
)

func newLEATTTestController(t *testing.T) (*HCIController, uint16, chan []byte) {
	t.Helper()
	accessory := NewAccessory("12:34:56:78:9a:bc", "Test LE Audio", 0)
	aclOut := make(chan []byte, 8)
	h := NewHCIController("02:00:00:BA:00:11", "ATT Test", t.TempDir(), false, nil,
		func([]byte) {}, func(p []byte) { aclOut <- append([]byte(nil), p...) }, nil)
	handle := uint16(0x0201)
	h.leConnections[handle] = &leACLConnection{
		handle: handle, accessory: accessory, interval: 0x0018, latency: 0,
		supervision: 0x01F4, channelMap: [5]byte{0xFF, 0xFF, 0xFF, 0xFF, 0x1F},
		attMTU: attDefaultMTU, deviceName: []byte(accessory.Name), attPrepareWrites: make([]attPrepareWrite, 0),
	}
	return h, handle, aclOut
}

func sendLEATTTestRequest(h *HCIController, handle uint16, pdu []byte) {
	l2cap := make([]byte, 4+len(pdu))
	binary.LittleEndian.PutUint16(l2cap[:2], uint16(len(pdu)))
	binary.LittleEndian.PutUint16(l2cap[2:4], l2capCIDATT)
	copy(l2cap[4:], pdu)
	acl := make([]byte, 4+len(l2cap))
	binary.LittleEndian.PutUint16(acl[:2], handle|0x2000) // first non-flushable ACL fragment
	binary.LittleEndian.PutUint16(acl[2:4], uint16(len(l2cap)))
	copy(acl[4:], l2cap)
	h.HandleACL(acl)
}

func receiveLEATTTestResponse(t *testing.T, aclOut <-chan []byte) []byte {
	t.Helper()
	packet := <-aclOut
	if len(packet) < 8 {
		t.Fatalf("outgoing LE ACL packet too short: % X", packet)
	}
	if got := binary.LittleEndian.Uint16(packet[6:8]); got != l2capCIDATT {
		t.Fatalf("outgoing L2CAP CID=0x%04X, want ATT CID", got)
	}
	n := int(binary.LittleEndian.Uint16(packet[4:6]))
	if n > len(packet)-8 {
		t.Fatalf("outgoing L2CAP length=%d exceeds packet: % X", n, packet)
	}
	return append([]byte(nil), packet[8:8+n]...)
}

func TestLEACLATTExchangeMTUServiceDiscoveryAndRead(t *testing.T) {
	h, handle, aclOut := newLEATTTestController(t)
	sendLEATTTestRequest(h, handle, []byte{0x02, 0x00, 0x02}) // client MTU 512
	if got, want := receiveLEATTTestResponse(t, aclOut), []byte{0x03, 0x05, 0x02}; string(got) != string(want) {
		t.Fatalf("Exchange MTU response=% X, want % X", got, want)
	}
	if h.leConnections[handle].attMTU != 512 {
		t.Fatalf("negotiated ATT MTU=%d, want 512", h.leConnections[handle].attMTU)
	}

	groupRequest := []byte{0x10, 0x01, 0x00, 0xFF, 0xFF, 0x00, 0x28} // Read By Group Type, primary services
	sendLEATTTestRequest(h, handle, groupRequest)
	group := receiveLEATTTestResponse(t, aclOut)
	wantGroup := []byte{0x11, 0x06, 0x01, 0x00, 0x05, 0x00, 0x00, 0x18}
	if string(group) != string(wantGroup) {
		t.Fatalf("Read By Group Type response=% X, want % X", group, wantGroup)
	}

	sendLEATTTestRequest(h, handle, []byte{0x0A, 0x03, 0x00}) // Read Device Name value
	name := receiveLEATTTestResponse(t, aclOut)
	wantName := append([]byte{0x0B}, []byte("Test LE Audio")...)
	if string(name) != string(wantName) {
		t.Fatalf("Read Device Name response=% X, want % X", name, wantName)
	}
}

func TestLEACLATTFindInformationAndErrors(t *testing.T) {
	h, handle, aclOut := newLEATTTestController(t)
	sendLEATTTestRequest(h, handle, []byte{0x04, 0x01, 0x00, 0x05, 0x00})
	found := receiveLEATTTestResponse(t, aclOut)
	if len(found) != 2+5*4 || found[0] != 0x05 || found[1] != 1 {
		t.Fatalf("Find Information response=% X", found)
	}
	if got := binary.LittleEndian.Uint16(found[2:4]); got != 1 {
		t.Fatalf("first discovered attribute handle=%d, want 1", got)
	}
	if !containsLESequence(found, []byte{0x03, 0x00, 0x00, 0x2A}) {
		t.Fatalf("Find Information omitted Device Name UUID: % X", found)
	}

	sendLEATTTestRequest(h, handle, []byte{0x0A, 0xFF, 0xFF})
	errPDU := receiveLEATTTestResponse(t, aclOut)
	wantError := []byte{0x01, 0x0A, 0xFF, 0xFF, 0x01} // Invalid Handle.
	if string(errPDU) != string(wantError) {
		t.Fatalf("invalid-handle ATT error=% X, want % X", errPDU, wantError)
	}

	sendLEATTTestRequest(h, handle, []byte{0x12, 0x05, 0x00, 'x'})
	writeError := receiveLEATTTestResponse(t, aclOut)
	if len(writeError) != 5 || writeError[0] != 0x01 || writeError[1] != 0x12 || binary.LittleEndian.Uint16(writeError[2:4]) != 5 || writeError[4] != 0x03 {
		t.Fatalf("read-only Preferred Connection Parameters write response=% X, want Write Not Permitted", writeError)
	}
}

func TestLEACLATTDeviceNameWriteAndReadMultipleVariable(t *testing.T) {
	h, handle, aclOut := newLEATTTestController(t)
	sendLEATTTestRequest(h, handle, []byte{0x02, 0x00, 0x02}) // Raise MTU to 512.
	_ = receiveLEATTTestResponse(t, aclOut)

	sendLEATTTestRequest(h, handle, []byte{0x12, 0x03, 0x00, 'R', 'e', 'n', 'a', 'm', 'e', 'd'})
	if got := receiveLEATTTestResponse(t, aclOut); len(got) != 1 || got[0] != 0x13 {
		t.Fatalf("Device Name Write Request response=% X, want Write Response", got)
	}
	sendLEATTTestRequest(h, handle, []byte{0x0A, 0x03, 0x00})
	if got, want := receiveLEATTTestResponse(t, aclOut), append([]byte{0x0B}, []byte("Renamed")...); string(got) != string(want) {
		t.Fatalf("Device Name after Write Request=% X, want % X", got, want)
	}

	sendLEATTTestRequest(h, handle, []byte{0x52, 0x03, 0x00, 'C', 'm', 'd'})
	select {
	case response := <-aclOut:
		t.Fatalf("ATT Write Command unexpectedly generated a response: % X", response)
	default:
	}
	sendLEATTTestRequest(h, handle, []byte{0x0A, 0x03, 0x00})
	if got, want := receiveLEATTTestResponse(t, aclOut), append([]byte{0x0B}, []byte("Cmd")...); string(got) != string(want) {
		t.Fatalf("Device Name after Write Command=% X, want % X", got, want)
	}

	sendLEATTTestRequest(h, handle, []byte{0x20, 0x03, 0x00, 0x05, 0x00})
	multiple := receiveLEATTTestResponse(t, aclOut)
	if len(multiple) != 1+2+3+2+8 || multiple[0] != 0x21 || binary.LittleEndian.Uint16(multiple[1:3]) != 3 || string(multiple[3:6]) != "Cmd" || binary.LittleEndian.Uint16(multiple[6:8]) != 8 {
		t.Fatalf("Read Multiple Variable response=% X", multiple)
	}
}

func TestLEACLATTLongDeviceNamePrepareExecuteAndReadBlob(t *testing.T) {
	h, handle, aclOut := newLEATTTestController(t)
	longName := []byte("A deliberately long virtual device name for ATT writes")
	for offset := 0; offset < len(longName); {
		end := offset + attDefaultMTU - 5
		if end > len(longName) {
			end = len(longName)
		}
		request := []byte{0x16, 0x03, 0x00, byte(offset), byte(offset >> 8)}
		request = append(request, longName[offset:end]...)
		sendLEATTTestRequest(h, handle, request)
		got := receiveLEATTTestResponse(t, aclOut)
		want := append([]byte{0x17}, request[1:]...)
		if string(got) != string(want) {
			t.Fatalf("Prepare Write echo=% X, want % X", got, want)
		}
		offset = end
	}
	sendLEATTTestRequest(h, handle, []byte{0x18, 0x01}) // Commit queued fragments.
	if got := receiveLEATTTestResponse(t, aclOut); len(got) != 1 || got[0] != 0x19 {
		t.Fatalf("Execute Write response=% X, want success", got)
	}

	readBlob := func(offset uint16) []byte {
		request := []byte{0x0C, 0x03, 0x00, byte(offset), byte(offset >> 8)}
		sendLEATTTestRequest(h, handle, request)
		response := receiveLEATTTestResponse(t, aclOut)
		if len(response) == 0 || response[0] != 0x0D {
			t.Fatalf("Read Blob response at offset %d=% X", offset, response)
		}
		return response[1:]
	}
	got := append([]byte(nil), readBlob(0)...)
	for len(got) < len(longName) {
		got = append(got, readBlob(uint16(len(got)))...)
	}
	if string(got) != string(longName) {
		t.Fatalf("long Device Name after prepare/execute=%q, want %q", got, longName)
	}
}

func TestLEACLATTReassemblesFragmentedHCIACLRequest(t *testing.T) {
	h, handle, aclOut := newLEATTTestController(t)
	l2cap := []byte{0x03, 0x00, 0x04, 0x00, 0x0A, 0x03, 0x00} // Read Device Name.
	first := make([]byte, 4+5)
	binary.LittleEndian.PutUint16(first[:2], handle|0x2000)
	binary.LittleEndian.PutUint16(first[2:4], 5)
	copy(first[4:], l2cap[:5]) // L2CAP header and the first ATT opcode.
	h.HandleACL(first)
	select {
	case response := <-aclOut:
		t.Fatalf("ATT response arrived before remaining HCI ACL fragment: % X", response)
	default:
	}
	continuation := make([]byte, 4+len(l2cap)-5)
	binary.LittleEndian.PutUint16(continuation[:2], handle|0x1000)
	binary.LittleEndian.PutUint16(continuation[2:4], uint16(len(continuation)-4))
	copy(continuation[4:], l2cap[5:])
	h.HandleACL(continuation)
	response := receiveLEATTTestResponse(t, aclOut)
	if got, want := string(response), string(append([]byte{0x0B}, []byte("Test LE Audio")...)); got != want {
		t.Fatalf("fragmented ATT response=% X, want % X", []byte(got), []byte(want))
	}
}

func containsLESequence(haystack, needle []byte) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
