package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBulkOnlyExperimentRemovesVoicePipes(t *testing.T) {
	original := intel80870032ReferenceConfigurationWithBulkSerializationAlt()
	config := withoutSCOStreamingAlternates(original)
	if int(binary.LittleEndian.Uint16(config[2:4])) != len(config) {
		t.Fatal("incorrect configuration length")
	}
	if !interfaceAlternateExists(config, 0, 1) || !interfaceAlternateExists(config, 1, 0) ||
		interfaceAlternateExists(config, 1, 2) {
		t.Fatal("bulk alternate missing or voice streaming alternate remains")
	}
	var iface, alt byte
	var bulkEndpoints, isoEndpoints int
	for off := 9; off < len(config); {
		n := int(config[off])
		if n < 2 || off+n > len(config) {
			t.Fatal("invalid descriptor length")
		}
		switch config[off+1] {
		case 4:
			iface = config[off+2]
			alt = config[off+3]
		case 5:
			if config[off+3]&3 == 1 {
				isoEndpoints++
				if iface != 1 || alt != 0 || binary.LittleEndian.Uint16(config[off+4:off+6]) != 0 {
					t.Fatalf("unexpected active SCO endpoint in bulk-only profile: iface=%d alt=%d descriptor=% X", iface, alt, config[off:off+n])
				}
			}
			if iface == 0 && config[off+3]&3 == 2 {
				bulkEndpoints++
			}
		}
		off += n
	}
	if isoEndpoints != 2 || bulkEndpoints != 4 {
		t.Fatalf("iso endpoints=%d, HCI bulk endpoints=%d", isoEndpoints, bulkEndpoints)
	}
	if !bytes.Equal(original, intel80870032ReferenceConfigurationWithBulkSerializationAlt()) {
		t.Fatal("experiment mutated the reference descriptor")
	}
}

func TestBulkOnlySCOWarningRequiresActiveSCOAndUnselectedBulk(t *testing.T) {
	if !bulkOnlySCOTransportUnavailable(true, false, true) {
		t.Fatal("bulk-only active SCO without host alternate selection should be reported")
	}
	for _, state := range [][3]bool{
		{false, false, true},
		{true, true, true},
		{true, false, false},
	} {
		if bulkOnlySCOTransportUnavailable(state[0], state[1], state[2]) {
			t.Fatalf("reported missing bulk SCO for state bulkOnly=%t bulkSelected=%t scoActive=%t", state[0], state[1], state[2])
		}
	}
}

func TestBulkSerializationHFPServiceLevelAndSCOAudioRoundTrip(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	accessory := NewAccessory("02:00:00:CA:00:21", "Test headset", 1)
	output := t.TempDir()
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", output, false, []Accessory{accessory})
	session := &usbSession{conn: serverConn, r: bufio.NewReader(serverConn), device: device}
	done := make(chan error, 1)
	go func() { done <- session.run() }()
	defer func() { clientConn.Close(); <-done }()
	var seq uint32
	transfer := func(ep uint32, direction uint32, setup [8]byte, payload []byte, length uint32) ([]byte, error) {
		seq++
		req := make([]byte, 48+len(payload))
		binary.BigEndian.PutUint32(req[0:4], usbipCmdSubmit)
		binary.BigEndian.PutUint32(req[4:8], seq)
		binary.BigEndian.PutUint32(req[8:12], 0x00010001)
		binary.BigEndian.PutUint32(req[12:16], direction)
		binary.BigEndian.PutUint32(req[16:20], ep)
		binary.BigEndian.PutUint32(req[24:28], length)
		binary.BigEndian.PutUint32(req[32:36], 0xffffffff)
		copy(req[40:48], setup[:])
		copy(req[48:], payload)
		if _, err := clientConn.Write(req); err != nil {
			return nil, err
		}
		reply := make([]byte, 48)
		if _, err := io.ReadFull(clientConn, reply); err != nil {
			return nil, err
		}
		if binary.BigEndian.Uint32(reply[0:4]) != usbipRetSubmit || binary.BigEndian.Uint32(reply[4:8]) != seq || int32(binary.BigEndian.Uint32(reply[20:24])) != 0 {
			t.Fatalf("bad USB/IP reply: %x", reply[:24])
		}
		n := binary.BigEndian.Uint32(reply[24:28])
		data := make([]byte, n)
		if direction == usbipDirIn && n > 0 {
			_, err := io.ReadFull(clientConn, data)
			return data, err
		}
		return data, nil
	}
	var setup [8]byte
	setup = [8]byte{0, 9, 1, 0, 0, 0, 0, 0}
	if _, err := transfer(0, usbipDirOut, setup, nil, 0); err != nil {
		t.Fatal(err)
	}
	setup = [8]byte{1, 11, 1, 0, 0, 0, 0, 0}
	if _, err := transfer(0, usbipDirOut, setup, nil, 0); err != nil {
		t.Fatal(err)
	}
	if !device.isBulkSerialized() {
		t.Fatal("SET_INTERFACE did not enable bulk serialization")
	}
	// This separate parser smoke check covers HCI ISO Data (indicator 0x05).
	// It is not the HFP/SCO audio path: classic synchronous SCO data uses
	// indicator 0x03, exercised below after the RFCOMM/SLC setup. The current
	// controller has no LE ISO data plane, but must validate and complete a
	// structurally valid packet instead of rejecting its USB/IP transfer.
	isoPacket := []byte{0x01, 0x20, 0x03, 0x00, 0xA1, 0xB2, 0xC3}
	isoTransfer := append([]byte{0x05}, isoPacket...)
	if _, err := transfer(2, usbipDirOut, [8]byte{}, isoTransfer, uint32(len(isoTransfer))); err != nil {
		t.Fatalf("well-formed bulk HCI ISO packet was rejected: %v", err)
	}
	if _, err := transfer(2, usbipDirOut, [8]byte{}, []byte{1, 3, 12, 0}, 4); err != nil {
		t.Fatal(err)
	}
	result := make(chan []byte, 1)
	go func() { data, _ := transfer(2, usbipDirIn, [8]byte{}, nil, 64); result <- data }()
	select {
	case event := <-result:
		if len(event) != 7 || event[0] != 4 || event[1] != 0x0e || event[2] != 4 || event[5] != 0x0c {
			t.Fatalf("unexpected bulk HCI event %x", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for HCI event over bulk")
	}
	if _, err := transfer(2, usbipDirOut, [8]byte{}, []byte{0x01, 0x02, 0x10, 0x00}, 4); err != nil {
		t.Fatal(err)
	}
	// A USB transfer may contain multiple 64-byte bus transactions.
	// The host supplies enough space for the complete serialized HCI event.
	supportedCommands, err := transfer(2, usbipDirIn, [8]byte{}, nil, 256)
	if err != nil {
		t.Fatal(err)
	}
	if len(supportedCommands) != 71 || !bytes.Equal(supportedCommands[:7], []byte{0x04, 0x0E, 68, 1, 0x02, 0x10, 0}) {
		t.Fatalf("Read Local Supported Commands event over bulk = % X", supportedCommands)
	}
	if len(supportedCommands) != 71 {
		t.Fatalf("Read Local Supported Commands event length over bulk = %d, want 71", len(supportedCommands))
	}
	wantSupported := supportedCommandBitmap()
	if !bytes.Equal(supportedCommands[7:], wantSupported[:]) {
		t.Fatalf("bulk supported-command bitmap = % X, want % X", supportedCommands[7:], wantSupported)
	}
	// The default HCI event mask after Reset does not include every classic
	// event. Mirror the host's startup setup before asserting asynchronous
	// connection events such as Link Supervision Timeout Changed.
	setEventMask := []byte{0x01, 0x01, 0x0C, 0x08, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x3F}
	if _, err := transfer(2, usbipDirOut, [8]byte{}, setEventMask, uint32(len(setEventMask))); err != nil {
		t.Fatal(err)
	}
	setEventMaskComplete, err := transfer(2, usbipDirIn, [8]byte{}, nil, 64)
	if err != nil || !bytes.Equal(setEventMaskComplete, []byte{0x04, 0x0E, 0x04, 0x01, 0x01, 0x0C, 0x00}) {
		t.Fatalf("Set Event Mask completion over bulk = % X, err=%v", setEventMaskComplete, err)
	}

	device.hci.SetSCOTestTone(true)
	createConnection := []byte{0x01, 0x05, 0x04, 13}
	createConnection = append(createConnection, accessory.AddressLE[:]...)
	createConnection = append(createConnection, 0, 0, 0, 0, 0, 0, 0)
	if _, err := transfer(2, usbipDirOut, [8]byte{}, createConnection, uint32(len(createConnection))); err != nil {
		t.Fatal(err)
	}
	commandStatus, err := transfer(2, usbipDirIn, [8]byte{}, nil, 64)
	if err != nil || len(commandStatus) != 7 || !bytes.Equal(commandStatus, []byte{0x04, 0x0f, 0x04, 0, 1, 0x05, 0x04}) {
		t.Fatalf("Create Connection status over bulk = % X, err=%v", commandStatus, err)
	}
	connectionComplete, err := transfer(2, usbipDirIn, [8]byte{}, nil, 64)
	if err != nil || len(connectionComplete) != 14 || connectionComplete[0] != 0x04 || connectionComplete[1] != 0x03 || connectionComplete[3] != 0 {
		t.Fatalf("ACL Connection Complete over bulk = % X, err=%v", connectionComplete, err)
	}
	if _, err := transfer(2, usbipDirIn, [8]byte{}, nil, 64); err != nil { // Link Supervision Timeout Changed.
		t.Fatal(err)
	}
	aclHandle := binary.LittleEndian.Uint16(connectionComplete[4:6]) & 0x0fff
	if aclHandle == 0 {
		t.Fatalf("ACL Connection Complete returned invalid handle: % X", connectionComplete)
	}
	if err := clientConn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	sendACL := func(cid uint16, payload []byte) {
		t.Helper()
		l2cap := make([]byte, 4+len(payload))
		binary.LittleEndian.PutUint16(l2cap[0:2], uint16(len(payload)))
		binary.LittleEndian.PutUint16(l2cap[2:4], cid)
		copy(l2cap[4:], payload)
		acl := make([]byte, 4+len(l2cap))
		binary.LittleEndian.PutUint16(acl[0:2], aclHandle|0x2000) // PB=first, broadcast=point-to-point.
		binary.LittleEndian.PutUint16(acl[2:4], uint16(len(l2cap)))
		copy(acl[4:], l2cap)
		if _, err := transfer(2, usbipDirOut, [8]byte{}, append([]byte{0x02}, acl...), uint32(len(acl)+1)); err != nil {
			t.Fatalf("send ACL/L2CAP CID 0x%04X over bulk: %v", cid, err)
		}
	}
	readACL := func(wantCID uint16) []byte {
		t.Helper()
		for i := 0; i < 12; i++ {
			packet, err := transfer(2, usbipDirIn, [8]byte{}, nil, 512)
			if err != nil {
				t.Fatalf("read ACL/L2CAP over bulk: %v", err)
			}
			if len(packet) < 9 || packet[0] != 0x02 {
				continue // HCI events may share the endpoint with ACL packets.
			}
			l2cap := packet[5:]
			if binary.LittleEndian.Uint16(l2cap[2:4]) != wantCID {
				continue
			}
			l := int(binary.LittleEndian.Uint16(l2cap[:2]))
			if l > len(l2cap)-4 {
				t.Fatalf("truncated L2CAP packet over bulk: % X", packet)
			}
			return append([]byte(nil), l2cap[4:4+l]...)
		}
		t.Fatalf("timed out waiting for ACL/L2CAP CID 0x%04X over bulk", wantCID)
		return nil
	}
	assertACLContains := func(cid uint16, want []byte) {
		t.Helper()
		for i := 0; i < 10; i++ {
			got := readACL(cid)
			if bytes.Contains(got, want) {
				return
			}
		}
		t.Fatalf("did not observe %q in ACL/L2CAP CID 0x%04X after 10 packets", want, cid)
	}
	readEvent := func(eventCode byte) []byte {
		t.Helper()
		for i := 0; i < 32; i++ {
			event, err := transfer(2, usbipDirIn, [8]byte{}, nil, 512)
			if err != nil {
				t.Fatalf("read HCI event 0x%02X over bulk: %v", eventCode, err)
			}
			if len(event) >= 2 && event[0] == 0x04 && event[1] == eventCode {
				return event
			}
		}
		t.Fatalf("did not receive HCI event 0x%02X over bulk", eventCode)
		return nil
	}

	// Open RFCOMM PSM 0x0003 using real L2CAP signaling frames. Both peers must
	// finish configuration before RFCOMM/HFP data is accepted by the emulator.
	const hostRFCOMMCID = 0x0041
	sendACL(l2capCIDSignaling, sigPacket(0x02, 0x31, []byte{0x03, 0x00, 0x41, 0x00}))
	connectionResponse := readACL(l2capCIDSignaling)
	if len(connectionResponse) < 12 || connectionResponse[0] != 0x03 || binary.LittleEndian.Uint16(connectionResponse[6:8]) != hostRFCOMMCID || binary.LittleEndian.Uint16(connectionResponse[8:10]) != 0 {
		t.Fatalf("RFCOMM L2CAP connection response = % X", connectionResponse)
	}
	remoteRFCOMMCID := binary.LittleEndian.Uint16(connectionResponse[4:6])
	configRequest := readACL(l2capCIDSignaling)
	if len(configRequest) < 8 || configRequest[0] != 0x04 || binary.LittleEndian.Uint16(configRequest[4:6]) != hostRFCOMMCID {
		t.Fatalf("RFCOMM L2CAP configuration request = % X", configRequest)
	}
	configResponseBody := make([]byte, 6)
	binary.LittleEndian.PutUint16(configResponseBody[0:2], remoteRFCOMMCID)
	binary.LittleEndian.PutUint16(configResponseBody[4:6], 0)
	sendACL(l2capCIDSignaling, sigPacket(0x05, configRequest[1], configResponseBody))
	remoteConfigRequest := make([]byte, 4)
	binary.LittleEndian.PutUint16(remoteConfigRequest[0:2], remoteRFCOMMCID)
	sendACL(l2capCIDSignaling, sigPacket(0x04, 0x32, remoteConfigRequest))
	remoteConfigResponse := readACL(l2capCIDSignaling)
	if len(remoteConfigResponse) < 10 || remoteConfigResponse[0] != 0x05 || binary.LittleEndian.Uint16(remoteConfigResponse[4:6]) != hostRFCOMMCID {
		t.Fatalf("RFCOMM L2CAP configuration response = % X", remoteConfigResponse)
	}
	device.hci.mu.Lock()
	link := device.hci.connections[aclHandle]
	device.hci.mu.Unlock()
	if link == nil {
		t.Fatalf("ACL handle 0x%03X disappeared before RFCOMM setup", aclHandle)
	}
	link.L2.mu.Lock()
	var configured bool
	for _, channel := range link.L2.channelsByRemote {
		if channel.PSM == psmRFCOMM {
			configured = channel.Ready
		}
	}
	link.L2.mu.Unlock()
	if !configured {
		t.Fatal("RFCOMM L2CAP channel did not become ready after configuration exchange")
	}

	sendRFCOMM := func(frame []byte) { sendACL(remoteRFCOMMCID, frame) }
	sendRFCOMM(rfcommFrameWithCR(0, 0x3f, nil, 1))
	assertACLContains(hostRFCOMMCID, []byte{0x73})
	// Negotiate the standard RFCOMM control channel and open the HFP DLCI.
	pn := []byte{0x83, 0x11, 3, 0xF0, 7, 0, 122, 0, 0, 7}
	sendRFCOMM(rfcommFrameWithCR(0, 0xef, pn, 1))
	assertACLContains(hostRFCOMMCID, []byte{0xef})
	sendRFCOMM(rfcommFrameWithCR(3, 0x3f, nil, 1))
	assertACLContains(hostRFCOMMCID, []byte("AT+BRSF="))
	for _, exchange := range []struct{ response, next string }{
		{"+BRSF: 0\r\nOK\r\n", "AT+CIND=?"},
		{"+CIND: (\"service\",(0,1)),(\"call\",(0,1)),(\"callsetup\",(0,3)),(\"battchg\",(0,5)),(\"signal\",(0,5)),(\"roam\",(0,1)),(\"callheld\",(0,2))\r\nOK\r\n", "AT+CIND?"},
		{"+CIND: 1,0,0,5,0,0,0\r\nOK\r\n", "AT+CMER=3,0,0,1"},
	} {
		sendRFCOMM(rfcommFrameWithCR(3, 0xef, []byte(exchange.response), 1))
		assertACLContains(hostRFCOMMCID, []byte(exchange.next))
	}
	sendRFCOMM(rfcommFrameWithCR(3, 0xef, []byte("OK\r\n"), 1))
	rfcomm := link.L2.rfcomm
	rfcomm.mu.Lock()
	slcEstablished := rfcomm.slcEstablished
	rfcomm.mu.Unlock()
	if !slcEstablished {
		t.Fatal("HFP service-level connection did not reach established state over Bulk Serialization")
	}

	setupSCO := []byte{0x01, 0x28, 0x04, 17, 0x0b, 0}
	setupSCO = append(setupSCO, 0x40, 0x1f, 0, 0, 0x40, 0x1f, 0, 0, 12, 0, 0x60, 0, 2, 0x08, 0)
	if _, err := transfer(2, usbipDirOut, [8]byte{}, setupSCO, uint32(len(setupSCO))); err != nil {
		t.Fatal(err)
	}
	scoStatus := readEvent(0x0f)
	if len(scoStatus) != 7 || !bytes.Equal(scoStatus, []byte{0x04, 0x0f, 0x04, 0, 1, 0x28, 0x04}) {
		t.Fatalf("SCO Setup Command Status over bulk = % X", scoStatus)
	}
	scoComplete := readEvent(0x2c)
	if len(scoComplete) != 20 || scoComplete[3] != 0 {
		t.Fatalf("Synchronous Connection Complete over bulk = % X", scoComplete)
	}
	var scoPCMPackets [][]byte
	for i := 0; i < 80; i++ { // 300 ms of contiguous audio over the real USB/IP bulk path.
		tonePacket, err := transfer(2, usbipDirIn, [8]byte{}, nil, 64)
		if err != nil || len(tonePacket) != 64 || tonePacket[0] != 0x03 || tonePacket[1] != 0x41 || tonePacket[2] != 0 || tonePacket[3] != 60 {
			t.Fatalf("16-bit PCM SCO tone packet %d over bulk = % X, err=%v", i, tonePacket, err)
		}
		scoPCMPackets = append(scoPCMPackets, tonePacket[1:])
	}
	decoded := pcmSamplesFromHCIPackets(scoPCMPackets)
	pitch := measuredPCMPitch(decoded)
	if pitch < 350 || pitch > 530 {
		t.Fatalf("USB/IP Bulk Serialization PCM measured %.1f Hz, want approximately 440 Hz", pitch)
	}
	if err := clientConn.SetDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}

	device.hci.SetSCOTestTone(false)
	scoPCMFromHost := device.hci.MakeSCOTestTonePacket(0x0041)
	scoFromHost := append([]byte{0x03}, scoPCMFromHost...)
	if _, err := transfer(2, usbipDirOut, [8]byte{}, scoFromHost, uint32(len(scoFromHost))); err != nil {
		t.Fatal(err)
	}
	device.hci.mu.Lock()
	gotSCO := append([]byte(nil), device.hci.lastSCOPacket...)
	gotCount := device.hci.scoPacketCount
	device.hci.mu.Unlock()
	if gotCount != 1 || !bytes.Equal(gotSCO, scoFromHost[1:]) {
		t.Fatalf("SCO packet from host was not routed back through USB/IP: count=%d data=% X", gotCount, gotSCO)
	}
	device.hci.Reset()
	wav, err := os.ReadFile(filepath.Join(output, "Cable-1", scoWAVName))
	if err != nil {
		t.Fatalf("read HCI SCO audio recording from USB/IP roundtrip: %v", err)
	}
	if len(wav) != 44+len(scoPCMFromHost)-3 || !bytes.Equal(wav[44:], scoPCMFromHost[3:]) {
		t.Fatalf("USB/IP SCO PCM was not decoded to the matching WAV samples: wav=%d packet=%d", len(wav), len(scoPCMFromHost))
	}
}

func TestEntitlementFreeUSBIPAudioSmokeWritesPlayableWAV(t *testing.T) {
	output := t.TempDir()
	if err := runSCOUSBIPSmoke(output, false, false, false, ""); err != nil {
		t.Fatal(err)
	}
	wav, err := os.ReadFile(filepath.Join(output, "Cable-1", scoWAVName))
	if err != nil {
		t.Fatalf("read captured USB/IP smoke WAV: %v", err)
	}
	if len(wav) != 44+80*30*2 || string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		t.Fatalf("USB/IP smoke WAV has invalid header or length: %d bytes", len(wav))
	}
	samples := make([]int32, (len(wav)-44)/2)
	for i := range samples {
		samples[i] = int32(int16(binary.LittleEndian.Uint16(wav[44+i*2 : 46+i*2])))
	}
	if pitch := measuredPCMPitch(samples); pitch < 350 || pitch > 530 {
		t.Fatalf("USB/IP smoke WAV pitch %.1f Hz is outside the expected 350–530 Hz range", pitch)
	}
	serverWAV, err := os.ReadFile(filepath.Join(output, "usbip-server", "Cable-1", scoWAVName))
	if err != nil {
		t.Fatalf("read reverse-direction USB/IP SCO WAV: %v", err)
	}
	if len(serverWAV) != 44+80*30*2 || string(serverWAV[:4]) != "RIFF" {
		t.Fatalf("reverse-direction USB/IP WAV has invalid header or length: %d bytes", len(serverWAV))
	}
	reverseSamples := make([]int32, (len(serverWAV)-44)/2)
	for i := range reverseSamples {
		reverseSamples[i] = int32(int16(binary.LittleEndian.Uint16(serverWAV[44+i*2 : 46+i*2])))
	}
	if pitch := measuredPCMPitch(reverseSamples); pitch < 350 || pitch > 530 {
		t.Fatalf("reverse-direction USB/IP WAV pitch %.1f Hz is outside the expected 350–530 Hz range", pitch)
	}
}

func TestBulkSerializationRejectsMalformedHCIPackets(t *testing.T) {
	cases := []struct {
		name string
		typ  byte
		data []byte
		want bool
	}{
		{name: "command", typ: 0x01, data: []byte{0x03, 0x0c, 0x00}, want: true},
		{name: "acl", typ: 0x02, data: []byte{0x41, 0x00, 0x02, 0x00, 0xaa, 0xbb}, want: true},
		{name: "sco", typ: 0x03, data: []byte{0x41, 0x00, 0x02, 0xaa, 0xbb}, want: true},
		{name: "short command", typ: 0x01, data: []byte{0x03, 0x0c}, want: false},
		{name: "truncated acl", typ: 0x02, data: []byte{0x41, 0x00, 0x02, 0x00, 0xaa}, want: false},
		{name: "extra sco byte", typ: 0x03, data: []byte{0x41, 0x00, 0x01, 0xaa, 0xbb}, want: false},
		{name: "controller event from host", typ: 0x04, data: []byte{0x0e, 0x00}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := validHCIPacket(tc.typ, tc.data); got != tc.want {
				t.Fatalf("validHCIPacket(%02x, % X) = %t, want %t", tc.typ, tc.data, got, tc.want)
			}
		})
	}
}

func TestReadSubmitRejectsOversizedTransferBeforeAllocation(t *testing.T) {
	body := make([]byte, 28)
	binary.BigEndian.PutUint32(body[4:8], (1<<20)+1)
	binary.BigEndian.PutUint32(body[12:16], 0xffffffff)
	if _, err := readSubmit(bytes.NewReader(body), usbipBasic{Command: usbipCmdSubmit}); err == nil {
		t.Fatal("readSubmit accepted a transfer larger than its safety limit")
	}
}

func TestReadSubmitRejectsInvalidUSBIPAddressFields(t *testing.T) {
	body := make([]byte, 28)
	for _, tc := range []struct {
		name  string
		basic usbipBasic
	}{
		{name: "direction", basic: usbipBasic{Direction: 2}},
		{name: "endpoint number", basic: usbipBasic{Endpoint: 16}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := readSubmit(bytes.NewReader(body), tc.basic); err == nil {
				t.Fatal("readSubmit accepted an invalid direction or endpoint number")
			}
		})
	}
}

func TestControlHCICommandRejectsPayloadLengthMismatch(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", t.TempDir(), false, nil)
	session := &usbSession{conn: serverConn, device: device}
	defer serverConn.Close()
	defer clientConn.Close()

	req := &submitRequest{
		Basic:                usbipBasic{Command: usbipCmdSubmit, SeqNum: 7, Direction: usbipDirOut},
		TransferBufferLength: 4,
		Payload:              []byte{0x03, 0x0c, 0}, // Valid reset frame, wrong USB wLength below.
		NumberOfPackets:      0,
	}
	req.Setup = [8]byte{0x20, 0x00, 0, 0, 0, 0, 4, 0}
	done := make(chan error, 1)
	go func() { done <- session.handleControl(req) }()

	reply := make([]byte, 48)
	if _, err := io.ReadFull(clientConn, reply); err != nil {
		t.Fatal(err)
	}
	if int32(binary.BigEndian.Uint32(reply[20:24])) != -22 {
		t.Fatalf("control HCI length mismatch returned status %d, want -22", int32(binary.BigEndian.Uint32(reply[20:24])))
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	device.mu.Lock()
	eventsQueued := len(device.queues[1])
	device.mu.Unlock()
	if eventsQueued != 0 {
		t.Fatal("mismatched USB control payload was processed as an HCI command")
	}
}

func TestControlRequestRequiresConsistentUSBIPAndSetupHeaders(t *testing.T) {
	cases := []struct {
		name string
		req  submitRequest
	}{
		{
			name: "direction mismatch",
			req: submitRequest{
				Basic:                usbipBasic{Command: usbipCmdSubmit, Direction: usbipDirOut},
				TransferBufferLength: 1,
				Setup:                [8]byte{0x80, 0x06, 0, 1, 0, 0, 1, 0},
			},
		},
		{
			name: "setup and transfer lengths differ",
			req: submitRequest{
				Basic:                usbipBasic{Command: usbipCmdSubmit, Direction: usbipDirIn},
				TransferBufferLength: 2,
				Setup:                [8]byte{0x80, 0x06, 0, 1, 0, 0, 1, 0},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			serverConn, clientConn := net.Pipe()
			defer serverConn.Close()
			defer clientConn.Close()
			device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", t.TempDir(), false, nil)
			session := &usbSession{conn: serverConn, device: device}
			req := tc.req
			done := make(chan error, 1)
			go func() { done <- session.handleControl(&req) }()
			reply := make([]byte, 48)
			if _, err := io.ReadFull(clientConn, reply); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if status := int32(binary.BigEndian.Uint32(reply[20:24])); status != -22 {
				t.Fatalf("USB/IP control status=%d, want -22", status)
			}
		})
	}
}

func TestIsochronousSCOInputCarriesQueuedHCIDataAcrossFrames(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", t.TempDir(), false, nil)
	device.configuration = 1
	device.altSetting[1] = 1
	session := &usbSession{conn: serverConn, device: device}
	packet := make([]byte, 63)
	binary.LittleEndian.PutUint16(packet[:2], 0x0041)
	packet[2] = 60
	for i := 3; i < len(packet); i++ {
		packet[i] = 0xaa
	}
	device.enqueueHCI(0x03, packet)

	req := &submitRequest{
		Basic:                usbipBasic{Command: usbipCmdSubmit, SeqNum: 19, Direction: usbipDirIn, Endpoint: 3},
		TransferBufferLength: 64,
		NumberOfPackets:      2,
		IsoDescriptors:       make([]byte, 32),
	}
	binary.BigEndian.PutUint32(req.IsoDescriptors[0:4], 0)
	binary.BigEndian.PutUint32(req.IsoDescriptors[4:8], 32)
	binary.BigEndian.PutUint32(req.IsoDescriptors[16:20], 32)
	binary.BigEndian.PutUint32(req.IsoDescriptors[20:24], 32)
	done := make(chan error, 1)
	go func() { done <- session.handleSubmit(req) }()

	const replyLength = 20 + 28 + 64 + 32
	reply := make([]byte, replyLength)
	if _, err := io.ReadFull(clientConn, reply); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := binary.BigEndian.Uint32(reply[24:28]); got != 63 {
		t.Fatalf("isochronous actual_length=%d, want the 63-byte HCI SCO packet", got)
	}
	if !bytes.Equal(reply[48:111], packet) {
		t.Fatalf("isochronous transfer did not carry the queued HCI SCO packet intact: % X", reply[48:111])
	}
	if got := binary.BigEndian.Uint32(reply[48+64+8 : 48+64+12]); got != 32 {
		t.Fatalf("first frame actual_length=%d, want 32 bytes", got)
	}
	if got := binary.BigEndian.Uint32(reply[48+64+16+8 : 48+64+16+12]); got != 31 {
		t.Fatalf("second frame actual_length=%d, want 31 bytes after splitting packet across frames", got)
	}
}

func TestIsochronousSCOOutputReturnsPerFrameCompletion(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", t.TempDir(), false, nil)
	device.configuration = 1
	device.altSetting[1] = 1
	session := &usbSession{conn: serverConn, device: device}
	packet := make([]byte, 36)
	for i := range packet {
		packet[i] = byte(i + 1)
	}
	packet[0], packet[1], packet[2] = 0x41, 0x00, byte(len(packet)-3)
	req := &submitRequest{
		Basic:                usbipBasic{Command: usbipCmdSubmit, SeqNum: 20, Direction: usbipDirOut, Endpoint: 3},
		TransferBufferLength: 36,
		Payload:              packet,
		NumberOfPackets:      2,
		IsoDescriptors:       make([]byte, 32),
	}
	binary.BigEndian.PutUint32(req.IsoDescriptors[4:8], 18)
	binary.BigEndian.PutUint32(req.IsoDescriptors[16:20], 18)
	binary.BigEndian.PutUint32(req.IsoDescriptors[20:24], 18)
	done := make(chan error, 1)
	go func() { done <- session.handleSubmit(req) }()

	reply := make([]byte, 20+28+32)
	if _, err := io.ReadFull(clientConn, reply); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := binary.BigEndian.Uint32(reply[24:28]); got != 36 {
		t.Fatalf("isochronous SCO OUT actual_length=%d, want 36", got)
	}
	if got := binary.BigEndian.Uint32(reply[32:36]); got != 2 {
		t.Fatalf("isochronous SCO OUT packet count=%d, want 2", got)
	}
	device.hci.mu.Lock()
	gotPacket := append([]byte(nil), device.hci.lastSCOPacket...)
	device.hci.mu.Unlock()
	if !bytes.Equal(gotPacket, packet) {
		t.Fatalf("isochronous SCO OUT data was not reassembled in frame order: % X", gotPacket)
	}
}

func TestNonControlTransfersRequireActiveDeclaredEndpoint(t *testing.T) {
	cases := []struct {
		name       string
		configured bool
		endpoint   uint32
		direction  uint32
		packets    uint32
		wantStatus int32
	}{
		{name: "unconfigured device", endpoint: 2, direction: usbipDirOut, wantStatus: -32},
		{name: "wrong endpoint direction", configured: true, endpoint: 1, direction: usbipDirOut, wantStatus: -32},
		{name: "iso without frame list", configured: true, endpoint: 3, direction: usbipDirIn, wantStatus: -22},
		{name: "bulk with iso frame list", configured: true, endpoint: 2, direction: usbipDirOut, packets: 1, wantStatus: -22},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			serverConn, clientConn := net.Pipe()
			defer serverConn.Close()
			defer clientConn.Close()
			device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", t.TempDir(), false, nil)
			if tc.configured {
				device.configuration = 1
				device.altSetting[1] = 1
			}
			session := &usbSession{conn: serverConn, device: device}
			req := &submitRequest{
				Basic:                usbipBasic{Command: usbipCmdSubmit, SeqNum: 29, Direction: tc.direction, Endpoint: tc.endpoint},
				TransferBufferLength: 4,
				Payload:              []byte{1, 2, 3, 4},
				NumberOfPackets:      tc.packets,
			}
			done := make(chan error, 1)
			go func() { done <- session.handleSubmit(req) }()
			reply := make([]byte, 48)
			if _, err := io.ReadFull(clientConn, reply); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if status := int32(binary.BigEndian.Uint32(reply[20:24])); status != tc.wantStatus {
				t.Fatalf("USB/IP status=%d, want %d", status, tc.wantStatus)
			}
		})
	}
}

func TestBulkSerializationPreservesQueuedPacketsAcrossModeSwitch(t *testing.T) {
	device := newVirtualUSBDevice("1-2", 2, usbProductA, "test", "02:00:00:CA:00:22", t.TempDir(), false, nil)
	event := []byte{0x0e, 0x04, 0x01, 0x03, 0x0c, 0x00}
	acl := []byte{0x01, 0x00, 0x02, 0x00, 0xaa, 0xbb}
	sco := []byte{0x01, 0x00, 0x02, 0xcc, 0xdd}
	device.enqueueHCI(0x04, event)
	device.enqueueHCI(0x02, acl)
	device.enqueueHCI(0x03, sco)

	device.setBulkSerialized(true)
	want := map[string]bool{
		string(append([]byte{0x04}, event...)): false,
		string(append([]byte{0x02}, acl...)):   false,
		string(append([]byte{0x03}, sco...)):   false,
	}
	for i := 0; i < len(want); i++ {
		got := device.popQueue(2)
		if _, ok := want[string(got)]; !ok {
			t.Fatalf("unexpected queued bulk packet: %x", got)
		}
		want[string(got)] = true
	}
	for packet, seen := range want {
		if !seen {
			t.Fatalf("queued HCI packet was lost during mode switch: %x", []byte(packet))
		}
	}

	device.enqueueHCI(0x04, event)
	device.enqueueHCI(0x02, acl)
	device.enqueueHCI(0x03, sco)
	device.setBulkSerialized(false)
	if got := device.popQueue(1); !bytes.Equal(got, event) {
		t.Fatalf("bulk event was not restored to legacy event endpoint: %x", got)
	}
	if got := device.popQueue(2); !bytes.Equal(got, acl) {
		t.Fatalf("bulk ACL packet was not restored to legacy ACL endpoint: %x", got)
	}
	if got := device.popQueue(3); !bytes.Equal(got, sco) {
		t.Fatalf("bulk SCO packet was not restored to legacy SCO endpoint: %x", got)
	}
}

func TestSCOQueueRemainsBoundedAndPrefersFreshAudio(t *testing.T) {
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", t.TempDir(), false, nil)
	device.setBulkSerialized(true)
	for i := 0; i < maxQueuedSCOPackets+3; i++ {
		device.mu.Lock()
		device.enqueueLocked(2, []byte{0x03, byte(i), 0, 1, byte(i)})
		device.mu.Unlock()
	}
	device.mu.Lock()
	queued := len(device.queues[2])
	drops := device.audioQueueDrops
	first := append([]byte(nil), device.queues[2][0]...)
	device.mu.Unlock()
	if queued != maxQueuedSCOPackets || drops != 3 {
		t.Fatalf("SCO queue length/drops = %d/%d, want %d/3", queued, drops, maxQueuedSCOPackets)
	}
	if len(first) != 5 || first[0] != 0x03 || first[1] != 3 {
		t.Fatalf("stale SCO packets were retained instead of newest audio: % X", first)
	}
}

func TestBulkSCOCountersResetWithDevice(t *testing.T) {
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", t.TempDir(), false, nil)
	device.setBulkSerialized(true)
	device.enqueueHCI(0x03, []byte{1, 0, 1, 0x55})
	if device.scoBulkInPackets != 1 || device.scoBulkOutPackets != 0 {
		t.Fatal("bulk SCO queue counter did not update")
	}
	device.reset()
	if device.scoBulkInPackets != 0 || device.scoBulkOutPackets != 0 {
		t.Fatal("bulk SCO counters survived reset")
	}
}

func TestBulkINOverflowDoesNotCorruptNextHCIPacket(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", t.TempDir(), false, nil)
	device.setBulkSerialized(true)
	session := &usbSession{conn: server, device: device}
	done := make(chan struct{})
	go func() {
		session.completeIN(&submitRequest{Basic: usbipBasic{Endpoint: 2, Direction: usbipDirIn}, TransferBufferLength: 2},
			[]byte{0x03, 0x41, 0, 1, 0x55})
		close(done)
	}()
	reply := make([]byte, 50)
	if _, err := io.ReadFull(client, reply); err != nil {
		t.Fatal(err)
	}
	<-done
	if status := int32(binary.BigEndian.Uint32(reply[20:24])); status != -75 {
		t.Fatalf("overflow status=%d, want -75", status)
	}
	if device.popQueue(2) != nil {
		t.Fatal("an incomplete HCI packet leaked into the next USB transfer")
	}
}
