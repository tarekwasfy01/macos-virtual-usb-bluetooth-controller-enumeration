package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestSCONativeServiceOpportunitiesPreserveHCIPacket(t *testing.T) {
	d := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", t.TempDir(), false, nil)
	packet := make([]byte, 63)
	binary.LittleEndian.PutUint16(packet, 0x0041)
	packet[2] = 60
	for i := 3; i < len(packet); i++ {
		packet[i] = byte(i)
	}
	d.enqueueHCI(0x03, packet)
	var received []byte
	req := &submitRequest{TransferBufferLength: 17, NumberOfPackets: 1}
	for len(received) < len(packet) {
		data, desc := d.makeSCOFragment(req)
		n := int(binary.BigEndian.Uint32(desc[8:12]))
		if n == 0 || n > len(data) {
			t.Fatalf("invalid fragment length %d", n)
		}
		received = append(received, data[:n]...)
	}
	if !bytes.Equal(received, packet) {
		t.Fatalf("input packet corrupted: %x", received)
	}
	for _, fragment := range [][]byte{packet[:2], packet[2:17], packet[17:34], packet[34:]} {
		d.receiveSCOFragment(fragment)
	}
	d.hci.mu.Lock()
	defer d.hci.mu.Unlock()
	if d.hci.scoPacketCount != 1 || !bytes.Equal(d.hci.lastSCOPacket, packet) {
		t.Fatalf("output packet count=%d data=%x", d.hci.scoPacketCount, d.hci.lastSCOPacket)
	}
}

func TestSCOWireResetDiscardsPartialPackets(t *testing.T) {
	d := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", t.TempDir(), false, nil)
	d.receiveSCOFragment([]byte{0x41, 0, 60, 1})
	d.scoInputRemainder = []byte{1, 2}
	d.resetSCOWire()
	if len(d.scoInputRemainder) != 0 || len(d.scoOutputBuffer) != 0 {
		t.Fatal("partial SCO data survived reset")
	}
}

func TestSCOWireDiagnosticToneUsesCompleteHCIPacket(t *testing.T) {
	d := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", t.TempDir(), false, nil)
	d.hci.SetSCOInputTestTone(true)
	req := &submitRequest{TransferBufferLength: 17, NumberOfPackets: 1}
	var packet []byte
	for len(packet) < 63 {
		data, desc := d.makeSCOFragment(req)
		n := int(binary.BigEndian.Uint32(desc[8:12]))
		if n == 0 || n > len(data) {
			t.Fatalf("invalid tone fragment length %d", n)
		}
		packet = append(packet, data[:n]...)
	}
	if !validHCIPacket(0x03, packet) || len(packet) != 63 {
		t.Fatalf("invalid complete HCI SCO packet: %x", packet)
	}
}
