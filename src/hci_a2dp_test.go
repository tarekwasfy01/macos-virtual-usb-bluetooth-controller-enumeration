//go:build (darwin || linux) && cgo

package main

import (
	"encoding/binary"
	"testing"
	"time"
)

func TestHCIACLToA2DPSBCToPCMOutput(t *testing.T) {
	frame := []byte{0x9c, 0xbd, 0x23, 0x10, 0xfe, 0xed, 0xcc, 0xbb, 0xba, 0x00, 0x00, 0x00, 0x0a, 0x7f, 0x7b, 0xdd, 0xb6, 0xb0, 0x0f, 0x7b, 0xb6, 0xd6, 0x0d, 0xef, 0x76, 0xda, 0xc3, 0x3a, 0x0e, 0xdb, 0x5a, 0x48, 0xb9, 0x9c, 0x6b, 0x4d, 0x15, 0xbc, 0x6a, 0x96, 0x97, 0x19, 0x69, 0x52, 0x8b, 0x6a, 0xe5, 0xc0, 0xa5, 0x9b, 0x55, 0xc8, 0x15, 0xb1, 0x4b, 0xd6, 0xa9, 0x65, 0x71, 0x96, 0x95, 0x28, 0xb6, 0xae, 0x5c, 0x0a, 0x59, 0xb5, 0x5c, 0x81, 0x5b, 0x14, 0xbd, 0x6a, 0x96, 0x57, 0x19, 0x69, 0x52, 0x8b, 0x6a, 0xe5, 0xc0}
	output := &testPCMOutput{blocks: make(chan pcmBlock, 1)}
	accessory := NewAccessory("02:00:00:CA:00:21", "Test headset", 1)
	hci := NewHCIController("02:00:00:BA:00:11", "Test radio", t.TempDir(), false, []Accessory{accessory}, func([]byte) {}, nil, nil)
	hci.SetA2DPAudioOutputFactory(func() (AudioPCMOutput, error) { return output, nil })
	connection := &BTConnection{Handle: 0x000b, Accessory: accessory}
	connection.L2 = NewL2CAPPeer(connection, t.TempDir(), false, func(uint16, []byte) {}, func() (AudioPCMOutput, error) { return output, nil })
	media := &L2CAPChannel{PSM: psmAVDTP, HostCID: 0x0042, RemoteCID: 0x0041, AVDTPRole: "media"}
	connection.L2.channelsByRemote[media.RemoteCID] = media
	connection.L2.avdtp.signaling = &L2CAPChannel{PSM: psmAVDTP, AVDTPRole: "signaling"}
	connection.L2.avdtp.streaming = true
	connection.L2.avdtp.audioOutput = output
	hci.connections[connection.Handle] = connection

	avdtpRTP := append([]byte{0x80, 96, 0, 1, 0, 0, 0, 2, 1, 2, 3, 4, 1}, frame...)
	l2cap := make([]byte, 4+len(avdtpRTP))
	binary.LittleEndian.PutUint16(l2cap[:2], uint16(len(avdtpRTP)))
	binary.LittleEndian.PutUint16(l2cap[2:4], media.RemoteCID)
	copy(l2cap[4:], avdtpRTP)
	acl := make([]byte, 4+len(l2cap))
	binary.LittleEndian.PutUint16(acl[:2], 0x200b) // handle 0x000b, first ACL fragment
	binary.LittleEndian.PutUint16(acl[2:4], uint16(len(l2cap)))
	copy(acl[4:], l2cap)
	hci.HandleACL(acl)

	select {
	case block := <-output.blocks:
		if block.rate != 44100 || block.channels != 2 || len(block.samples) != 256 {
			t.Fatalf("HCI ACL A2DP PCM rate=%d channels=%d samples=%d", block.rate, block.channels, len(block.samples))
		}
	case <-time.After(time.Second):
		t.Fatal("USB-facing HCI ACL did not deliver SBC-decoded PCM to the audio output")
	}
}
