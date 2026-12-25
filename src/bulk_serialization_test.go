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

func TestBulkSerializationHCIAndSCOAudioRoundTrip(t *testing.T) {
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
	// Bulk Serialization carries HCI ISO Data with packet indicator 0x05. The
	// current controller has no LE ISO data plane, but the USB/IP transfer must
	// be validated and completed instead of being rejected as malformed.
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
	// The virtual endpoint advertises 64-byte bulk packets. Read the HCI event
	// through consecutive 64-byte USB transfers to exercise remainder retention.
	supportedCommands, err := transfer(2, usbipDirIn, [8]byte{}, nil, 64)
	if err != nil {
		t.Fatal(err)
	}
	if len(supportedCommands) != 64 || !bytes.Equal(supportedCommands[:7], []byte{0x04, 0x0E, 68, 1, 0x02, 0x10, 0}) {
		t.Fatalf("Read Local Supported Commands event over bulk = % X", supportedCommands)
	}
	continuation, err := transfer(2, usbipDirIn, [8]byte{}, nil, 64)
	if err != nil {
		t.Fatal(err)
	}
	supportedCommands = append(supportedCommands, continuation...)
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

	setupSCO := []byte{0x01, 0x28, 0x04, 17, 0x0b, 0}
	setupSCO = append(setupSCO, 0x40, 0x1f, 0, 0, 0x40, 0x1f, 0, 0, 12, 0, 0x60, 0, 2, 0x08, 0)
	if _, err := transfer(2, usbipDirOut, [8]byte{}, setupSCO, uint32(len(setupSCO))); err != nil {
		t.Fatal(err)
	}
	scoStatus, err := transfer(2, usbipDirIn, [8]byte{}, nil, 64)
	if err != nil || len(scoStatus) != 7 || !bytes.Equal(scoStatus, []byte{0x04, 0x0f, 0x04, 0, 1, 0x28, 0x04}) {
		t.Fatalf("SCO Setup Command Status over bulk = % X, err=%v", scoStatus, err)
	}
	scoComplete, err := transfer(2, usbipDirIn, [8]byte{}, nil, 64)
	if err != nil || len(scoComplete) != 20 || scoComplete[0] != 0x04 || scoComplete[1] != 0x2c || scoComplete[3] != 0 {
		t.Fatalf("Synchronous Connection Complete over bulk = % X, err=%v", scoComplete, err)
	}
	if err := clientConn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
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
