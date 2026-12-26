//go:build (darwin || linux) && cgo

package main

import (
	"bytes"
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
	media := &L2CAPChannel{PSM: psmAVDTP, HostCID: 0x0042, RemoteCID: 0x0041, AVDTPRole: "media", Ready: true}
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
	// Exercise the same decoded media through the cable used by the paired
	// HFP peer. This verifies the software path independently of macOS USB
	// isochronous scheduling.
	cable := hci.cablePCMLocked(1)
	connection.L2.avdtp.audioOutput = &cablePCMOutput{cable: cable}
	hci.HandleACL(acl)
	hci.HandleACL(acl) // Two SBC frames provide at least one 30-sample SCO frame.
	bridge := &cableSCOBridge{cable: cable}
	pcm := bridge.ReadPCMFrame()
	if len(pcm) != scoPCMFrameBytes {
		t.Fatalf("decoded A2DP did not produce an SCO frame: %d bytes", len(pcm))
	}
	var nonzero bool
	for i := 0; i+1 < len(pcm); i += 2 {
		if binary.LittleEndian.Uint16(pcm[i:]) != 0 {
			nonzero = true
		}
	}
	if !nonzero {
		t.Fatal("decoded A2DP to HFP cable produced silence")
	}
	secondCable := hci.cablePCMLocked(2)
	if secondCable.read() != nil {
		t.Fatal("audio crossed cable boundary")
	}
	// Route another peer to cable 2 while cable 1 still has queued audio.
	connection.L2.avdtp.audioOutput = &cablePCMOutput{cable: secondCable}
	hci.HandleACL(acl)
	hci.HandleACL(acl)
	if frame := (&cableSCOBridge{cable: secondCable}).ReadPCMFrame(); len(frame) != scoPCMFrameBytes {
		t.Fatalf("cable 2 did not receive its own SCO frame: %d bytes", len(frame))
	}
	// Exercise the actual GUI routing graph as well as the legacy pair.
	router := &cableRouter{}
	router.update(cableRoutePlan{Count: 2, Routes: []cableRoute{
		testRoute("redirect", []int{1}, []int{2}),
		testRoute("redirect", []int{2}, []int{1}),
	}})
	connection.L2.avdtp.audioOutput = &routedCableOutput{router: router, index: 1}
	hci.HandleACL(acl)
	hci.HandleACL(acl) // 256 source frames yield more than one 30-sample SCO frame.
	if router.read(1) != nil {
		t.Fatal("redirect leaked A2DP audio to microphone 1")
	}
	pcm = (&routedCableBridge{router: router, index: 2}).ReadPCMFrame()
	if len(pcm) != scoPCMFrameBytes {
		t.Fatalf("decoded SBC did not reach routed microphone 2: %d bytes", len(pcm))
	}
	// Continue through the legacy USB transport framing used by macOS.
	// This is an offline check; it does not establish that the host polls SCO.
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", t.TempDir(), false, nil)
	packet := hci.makeSCOAudioPacketLocked(0x0041, nil, samplesFromPCM(pcm))
	device.enqueueHCI(0x03, packet)
	var wire []byte
	req := &submitRequest{TransferBufferLength: 17, NumberOfPackets: 1}
	for len(wire) < len(packet) {
		data, descriptor := device.makeSCOFragment(req)
		n := int(binary.BigEndian.Uint32(descriptor[8:12]))
		if n <= 0 || n > len(data) {
			t.Fatalf("SCO USB fragment length %d after %d bytes", n, len(wire))
		}
		wire = append(wire, data[:n]...)
	}
	if !bytes.Equal(wire, packet) {
		t.Fatal("SCO USB transport changed the routed audio packet")
	}
}
