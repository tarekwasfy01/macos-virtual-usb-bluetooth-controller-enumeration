//go:build (darwin || linux) && cgo

package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestUSBIPACLToA2DPSBCToPCMOutput(t *testing.T) {
	t.Run("Legacy", func(t *testing.T) {
		checkUSBIPACLToA2DPSBCToPCMOutput(t, false)
	})
	t.Run("BulkSerialization", func(t *testing.T) {
		checkUSBIPACLToA2DPSBCToPCMOutput(t, true)
	})
}

func checkUSBIPACLToA2DPSBCToPCMOutput(t *testing.T, bulkSerialized bool) {
	t.Helper()
	frame := []byte{0x9c, 0xbd, 0x23, 0x10, 0xfe, 0xed, 0xcc, 0xbb, 0xba, 0x00, 0x00, 0x00, 0x0a, 0x7f, 0x7b, 0xdd, 0xb6, 0xb0, 0x0f, 0x7b, 0xb6, 0xd6, 0x0d, 0xef, 0x76, 0xda, 0xc3, 0x3a, 0x0e, 0xdb, 0x5a, 0x48, 0xb9, 0x9c, 0x6b, 0x4d, 0x15, 0xbc, 0x6a, 0x96, 0x97, 0x19, 0x69, 0x52, 0x8b, 0x6a, 0xe5, 0xc0, 0xa5, 0x9b, 0x55, 0xc8, 0x15, 0xb1, 0x4b, 0xd6, 0xa9, 0x65, 0x71, 0x96, 0x95, 0x28, 0xb6, 0xae, 0x5c, 0x0a, 0x59, 0xb5, 0x5c, 0x81, 0x5b, 0x14, 0xbd, 0x6a, 0x96, 0x57, 0x19, 0x69, 0x52, 0x8b, 0x6a, 0xe5, 0xc0}
	outputDir := t.TempDir()
	accessory := NewAccessory("02:00:00:CA:00:21", "Test headset", 1)
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:BA:00:11", outputDir, false, []Accessory{accessory})
	connection := &BTConnection{Handle: 0x000b, Accessory: accessory}
	connection.L2 = NewL2CAPPeer(connection, outputDir, false, func(uint16, []byte) {}, nil)
	// These manually assembled channels stand in for L2CAP channels whose
	// configuration handshake has completed. Production traffic only reaches
	// AVDTP after both directions are configured.
	signaling := &L2CAPChannel{PSM: psmAVDTP, HostCID: 0x0040, RemoteCID: 0x0040, AVDTPRole: "signaling", Ready: true}
	media := &L2CAPChannel{PSM: psmAVDTP, HostCID: 0x0042, RemoteCID: 0x0041, AVDTPRole: "media", Ready: true}
	connection.L2.channelsByRemote[signaling.RemoteCID] = signaling
	connection.L2.channelsByRemote[media.RemoteCID] = media

	serverConn, clientConn := net.Pipe()
	session := &usbSession{conn: serverConn, r: bufio.NewReader(serverConn), device: device}
	done := make(chan error, 1)
	go func() { done <- session.run() }()
	defer func() {
		_ = clientConn.Close()
		<-done
	}()
	var sequence uint32
	transfer := func(endpoint, direction uint32, setup [8]byte, payload []byte, length uint32) error {
		sequence++
		request := make([]byte, 48+len(payload))
		binary.BigEndian.PutUint32(request[0:4], usbipCmdSubmit)
		binary.BigEndian.PutUint32(request[4:8], sequence)
		binary.BigEndian.PutUint32(request[8:12], 0x00010001)
		binary.BigEndian.PutUint32(request[12:16], direction)
		binary.BigEndian.PutUint32(request[16:20], endpoint)
		binary.BigEndian.PutUint32(request[24:28], length)
		binary.BigEndian.PutUint32(request[32:36], 0xffffffff)
		copy(request[40:48], setup[:])
		copy(request[48:], payload)
		if err := writeAll(clientConn, request); err != nil {
			return err
		}
		reply := make([]byte, 48)
		if _, err := io.ReadFull(clientConn, reply); err != nil {
			return err
		}
		if binary.BigEndian.Uint32(reply[0:4]) != usbipRetSubmit || binary.BigEndian.Uint32(reply[4:8]) != sequence || int32(binary.BigEndian.Uint32(reply[20:24])) != 0 {
			return fmt.Errorf("USB/IP reply invalid: % X", reply[:24])
		}
		return nil
	}
	if err := transfer(0, usbipDirOut, [8]byte{0x00, 0x09, 0x01}, nil, 0); err != nil {
		t.Fatal(err)
	}
	if bulkSerialized {
		if err := transfer(0, usbipDirOut, [8]byte{0x01, 0x0b, 0x01}, nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	if device.isBulkSerialized() != bulkSerialized {
		t.Fatalf("Bulk Serialization active = %t, want %t", device.isBulkSerialized(), bulkSerialized)
	}
	// SET_CONFIGURATION resets the virtual controller, so install the test ACL
	// connection only after the USB setup control transfers have completed.
	device.hci.connections[connection.Handle] = connection
	sendACL := func(cid uint16, payload []byte) error {
		l2cap := make([]byte, 4+len(payload))
		binary.LittleEndian.PutUint16(l2cap[:2], uint16(len(payload)))
		binary.LittleEndian.PutUint16(l2cap[2:4], cid)
		copy(l2cap[4:], payload)
		acl := make([]byte, 4+len(l2cap))
		binary.LittleEndian.PutUint16(acl[:2], 0x200b) // handle 0x000b, first ACL fragment
		binary.LittleEndian.PutUint16(acl[2:4], uint16(len(l2cap)))
		copy(acl[4:], l2cap)
		if bulkSerialized {
			acl = append([]byte{0x02}, acl...) // HCI ACL indicator in Bulk Serialization.
		}
		return transfer(2, usbipDirOut, [8]byte{}, acl, uint32(len(acl)))
	}
	sendAVDTP := func(label, signal byte, body []byte) error {
		packet := []byte{label << 4, signal}
		packet = append(packet, body...)
		return sendACL(signaling.RemoteCID, packet)
	}
	if err := sendAVDTP(1, 0x03, []byte{0x04, 0x08, 0x01, 0x00, 0x07, 0x06, 0x00, 0x00, 0x21, 0x15, 0x02, 0x35}); err != nil {
		t.Fatal(err)
	}
	if err := sendAVDTP(2, 0x06, []byte{0x04, 0x08}); err != nil {
		t.Fatal(err)
	}
	if err := sendAVDTP(3, 0x07, []byte{0x04, 0x08}); err != nil {
		t.Fatal(err)
	}
	rtp := append([]byte{0x80, 96, 0, 1, 0, 0, 0, 2, 1, 2, 3, 4, 1}, frame...)
	if err := sendACL(media.RemoteCID, rtp); err != nil {
		t.Fatal(err)
	}
	if !connection.L2.avdtp.streaming {
		t.Fatal("AVDTP Start did not activate streaming through USB/IP")
	}
	connection.L2.avdtp.closeCapture()
	wav, err := os.ReadFile(filepath.Join(outputDir, "Cable-1", "a2dp-decoded-44100Hz-2ch.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if len(wav) != 44+512 || string(wav[:4]) != "RIFF" || binary.LittleEndian.Uint32(wav[24:28]) != 44100 || binary.LittleEndian.Uint16(wav[22:24]) != 2 {
		t.Fatalf("USB/IP A2DP produced malformed decoded WAV: %d bytes", len(wav))
	}
	var peak int32
	for offset := 44; offset+1 < len(wav); offset += 2 {
		sample := int32(int16(binary.LittleEndian.Uint16(wav[offset : offset+2])))
		if sample < 0 {
			sample = -sample
		}
		if sample > peak {
			peak = sample
		}
	}
	if peak == 0 {
		t.Fatal("USB/IP A2DP decoded WAV contains only silence")
	}
}
