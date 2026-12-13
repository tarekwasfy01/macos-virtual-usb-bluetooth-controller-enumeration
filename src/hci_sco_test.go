package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSCOTestToneStreamsPCMOverEmittedSCOPackets(t *testing.T) {
	accessory := NewAccessory("02:00:00:CA:00:21", "Test headset", 1)
	packets := make(chan []byte, 4)
	events := make(chan []byte, 2)
	hci := NewHCIController("02:00:00:BA:00:11", "Test radio", t.TempDir(), false,
		[]Accessory{accessory}, func(p []byte) { events <- append([]byte(nil), p...) }, nil,
		func(p []byte) { packets <- append([]byte(nil), p...) })
	hci.connections[0x000b] = &BTConnection{Handle: 0x000b, Accessory: accessory, VoiceSetting: 0x0060}
	hci.SetSCOTestTone(true)
	hci.syncConnectionComplete(0x000b)
	defer hci.SetSCOTestTone(false)

	select {
	case eventPacket := <-events:
		if len(eventPacket) < 3 || eventPacket[0] != 0x2c || eventPacket[1] != 17 {
			t.Fatalf("malformed Synchronous Connection Complete event: % X", eventPacket)
		}
		params := eventPacket[2:]
		// These lengths describe the over-air CVSD EV3 frame, not HCI PCM.
		if params[9] != 0x02 || params[10] != 6 || params[11] != 2 ||
			binary.LittleEndian.Uint16(params[12:14]) != 30 ||
			binary.LittleEndian.Uint16(params[14:16]) != 30 || params[16] != 0x02 {
			t.Fatalf("unexpected eSCO air-link parameters: % X", params[9:])
		}
	case <-time.After(time.Second):
		t.Fatal("Synchronous Connection Complete event was not emitted")
	}

	select {
	case packet := <-packets:
		if len(packet) != 63 || binary.LittleEndian.Uint16(packet[:2])&0x0fff != 0x0041 || packet[2] != 60 {
			t.Fatalf("invalid 16-bit PCM HCI SCO packet header: % X", packet)
		}
		if int16(binary.LittleEndian.Uint16(packet[3:5])) != 0 || int16(binary.LittleEndian.Uint16(packet[5:7])) <= 0 {
			t.Fatalf("440-Hz PCM test packet has unexpected initial samples: % X", packet[3:11])
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("no PCM SCO packet emitted after link setup")
	}
}

func TestPCMTestToneMeasuresNear440Hz(t *testing.T) {
	hci := NewHCIController("02:00:00:BA:00:11", "Test radio", t.TempDir(), false, nil, nil, nil, nil)
	var packets [][]byte
	for i := 0; i < 80; i++ { // 80 * 3.75 ms = 300 ms.
		packets = append(packets, hci.MakeSCOTestTonePacket(0x0041))
	}
	pcm := pcmSamplesFromHCIPackets(packets)
	hz := measuredPCMPitch(pcm)
	t.Logf("HCI PCM tone: samples=%d pitch=%.1fHz", len(pcm), hz)
	if hz < 350 || hz > 530 {
		t.Fatalf("HCI PCM payload is not near 440 Hz: measured %.1f Hz", hz)
	}
}

func TestHostSCOAudioIsRecordedAsValidPCMWAV(t *testing.T) {
	output := t.TempDir()
	accessory := NewAccessory("02:00:00:CA:00:21", "Test headset", 1)
	hci := NewHCIController("02:00:00:BA:00:11", "Test radio", output, false, []Accessory{accessory}, nil, nil, nil)
	hci.connections[0x000b] = &BTConnection{Handle: 0x000b, Accessory: accessory, SCOHandle: 0x0041, VoiceSetting: 0x0060}
	for i := 0; i < 80; i++ {
		hci.HandleSCO(hci.MakeSCOTestTonePacket(0x0041))
	}
	hci.Reset() // Finalizes the RIFF/WAV sizes.

	wavPath := filepath.Join(output, "Cable-1", scoWAVName)
	wav, err := os.ReadFile(wavPath)
	if err != nil {
		t.Fatalf("read captured SCO WAV: %v", err)
	}
	const expectedPCMBytes = 80 * 30 * 2
	if len(wav) != 44+expectedPCMBytes || string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" || string(wav[36:40]) != "data" {
		t.Fatalf("invalid or incomplete SCO WAV capture: length=%d header=% X", len(wav), wav[:min(len(wav), 44)])
	}
	if got := binary.LittleEndian.Uint32(wav[4:8]); got != uint32(36+expectedPCMBytes) {
		t.Fatalf("RIFF chunk length=%d, want %d", got, 36+expectedPCMBytes)
	}
	if got := binary.LittleEndian.Uint32(wav[40:44]); got != expectedPCMBytes {
		t.Fatalf("WAV data length=%d, want %d", got, expectedPCMBytes)
	}
	pcm := make([]int32, expectedPCMBytes/2)
	for i := range pcm {
		pcm[i] = int32(int16(binary.LittleEndian.Uint16(wav[44+i*2 : 46+i*2])))
	}
	if pitch := measuredPCMPitch(pcm); pitch < 350 || pitch > 530 {
		t.Fatalf("captured SCO PCM audio is %.1f Hz, want approximately 440 Hz", pitch)
	}
}

func TestEnhancedCVSDSCOAudioDecodesToPCM(t *testing.T) {
	output := t.TempDir()
	accessory := NewAccessory("02:00:00:CA:00:21", "Test headset", 1)
	hci := NewHCIController("02:00:00:BA:00:11", "Test radio", output, false, []Accessory{accessory}, nil, nil, nil)
	hci.connections[0x000b] = &BTConnection{
		Handle: 0x000b, Accessory: accessory, SCOHandle: 0x0041, VoiceSetting: 0x0060,
		scoFormat: scoAudioCVSD8,
	}
	for i := 0; i < 80; i++ {
		hci.HandleSCO(hci.MakeSCOTestTonePacket(0x0041))
	}
	hci.Reset()
	wav, err := os.ReadFile(filepath.Join(output, "Cable-1", scoWAVName))
	if err != nil {
		t.Fatalf("read decoded Enhanced Setup SCO capture: %v", err)
	}
	const samples = 80 * 30
	if len(wav) != 44+samples*2 {
		t.Fatalf("decoded 8-bit CVSD to %d PCM bytes, want %d", len(wav)-44, samples*2)
	}
	pcm := make([]int32, samples)
	for i := range pcm {
		pcm[i] = int32(int16(binary.LittleEndian.Uint16(wav[44+i*2 : 46+i*2])))
	}
	if pitch := measuredPCMPitch(pcm); pitch < 350 || pitch > 530 {
		t.Fatalf("decoded Enhanced Setup CVSD audio is %.1f Hz, want approximately 440 Hz", pitch)
	}
}

func pcmSamplesFromHCIPackets(packets [][]byte) []int32 {
	var samples []int32
	for _, packet := range packets {
		if len(packet) < 3 || len(packet) != 3+int(packet[2]) || packet[2]%2 != 0 {
			continue
		}
		for offset := 3; offset < len(packet); offset += 2 {
			samples = append(samples, int32(int16(binary.LittleEndian.Uint16(packet[offset:offset+2]))))
		}
	}
	return samples
}

func measuredPCMPitch(samples []int32) float64 {
	start := len(samples) / 6 // Ignore the first 50 ms for settling.
	var crossings int
	for i := start + 1; i < len(samples); i++ {
		if samples[i-1] <= 0 && samples[i] > 0 {
			crossings++
		}
	}
	if len(samples) <= start {
		return 0
	}
	seconds := float64(len(samples)-start) / 8000
	return float64(crossings) / seconds
}

func TestHCICommandDropsDeclaredLengthMismatch(t *testing.T) {
	events := make(chan []byte, 1)
	hci := NewHCIController("02:00:00:BA:00:11", "Test radio", t.TempDir(), false, nil,
		func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)

	// Reset has no parameters. A trailing byte beyond the declared length must
	// not be silently ignored by the HCI parser.
	hci.HandleCommand([]byte{0x03, 0x0c, 0, 0xff})
	select {
	case got := <-events:
		t.Fatalf("malformed HCI command unexpectedly produced an event: % X", got)
	case <-time.After(25 * time.Millisecond):
	}

	// Trailing bytes are rejected too; otherwise different USB transports could
	// interpret the same command frame differently.
	hci.HandleCommand([]byte{0x03, 0x0c, 0})
	select {
	case got := <-events:
		if len(got) != 6 || got[0] != 0x0e || got[5] != 0 {
			t.Fatalf("valid HCI Reset returned an unexpected event: % X", got)
		}
	case <-time.After(time.Second):
		t.Fatal("valid HCI Reset command was not accepted")
	}
}

func TestHCIConfigurationCommandsRejectIncorrectFixedLengths(t *testing.T) {
	cases := []struct {
		name   string
		opcode uint16
		params []byte
	}{
		{name: "write scan enable", opcode: 0x0C1A, params: nil},
		{name: "write local name", opcode: 0x0C13, params: []byte("short")},
		{name: "write LE host support", opcode: 0x0C6D, params: []byte{1}},
		{name: "write extended inquiry response", opcode: 0x0C52, params: []byte{0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			events := make(chan []byte, 1)
			hci := NewHCIController("02:00:00:BA:00:11", "Test radio", t.TempDir(), false, nil,
				func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)
			command := make([]byte, 3+len(tc.params))
			binary.LittleEndian.PutUint16(command[:2], tc.opcode)
			command[2] = byte(len(tc.params))
			copy(command[3:], tc.params)
			hci.HandleCommand(command)
			got := <-events
			want := []byte{0x0E, 0x04, 0x01, byte(tc.opcode), byte(tc.opcode >> 8), 0x12}
			if !bytes.Equal(got, want) {
				t.Fatalf("invalid-parameter completion = % X, want % X", got, want)
			}
		})
	}
}

func TestCreateConnectionRequiresAllThirteenParameters(t *testing.T) {
	events := make(chan []byte, 2)
	accessory := NewAccessory("02:00:00:CA:00:21", "Test headset", 1)
	hci := NewHCIController("02:00:00:BA:00:11", "Test radio", t.TempDir(), false,
		[]Accessory{accessory}, func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)

	// This frame contains the address but omits the seven connection options.
	hci.HandleCommand([]byte{0x05, 0x04, 6, 0x21, 0, 0xca, 0, 0, 2})
	select {
	case got := <-events:
		if len(got) != 6 || got[0] != 0x0f || got[2] != 0x12 || got[4] != 0x05 || got[5] != 0x04 {
			t.Fatalf("expected Invalid HCI Command Parameters for short Create Connection, got % X", got)
		}
	case <-time.After(time.Second):
		t.Fatal("short Create Connection did not return Command Status")
	}
	hci.mu.Lock()
	connections := len(hci.connections)
	hci.mu.Unlock()
	if connections != 0 {
		t.Fatal("short Create Connection unexpectedly created an ACL link")
	}
}

func TestSetupSynchronousConnectionRejectsMissingEV3(t *testing.T) {
	accessory := NewAccessory("02:00:00:CA:00:21", "Test headset", 1)
	events := make(chan []byte, 2)
	hci := NewHCIController("02:00:00:BA:00:11", "Test radio", t.TempDir(), false,
		[]Accessory{accessory}, func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)
	hci.connections[0x000b] = &BTConnection{Handle: 0x000b, Accessory: accessory}

	// Correct parameter length and CVSD voice setting, but bit 3 (EV3) is not
	// enabled. The Controller must report an HCI command-status error.
	params := []byte{0x0b, 0x00, 0x40, 0x1f, 0, 0, 0x40, 0x1f, 0, 0, 12, 0, 0x60, 0, 2, 0x80, 0x03}
	command := append([]byte{0x28, 0x04, byte(len(params))}, params...)
	hci.HandleCommand(command)

	select {
	case got := <-events:
		if len(got) != 6 || got[0] != 0x0f || got[2] != 0x11 || got[3] != 1 || got[4] != 0x28 || got[5] != 0x04 {
			t.Fatalf("expected Unsupported Feature/Parameter Value Command Status, got % X", got)
		}
	case <-time.After(time.Second):
		t.Fatal("no HCI Command Status returned for unsupported eSCO parameters")
	}
}

func TestSetupSynchronousConnectionRejectsPCMFormatItCannotTransport(t *testing.T) {
	accessory := NewAccessory("02:00:00:CA:00:21", "Test headset", 1)
	events := make(chan []byte, 1)
	hci := NewHCIController("02:00:00:BA:00:11", "Test radio", t.TempDir(), false,
		[]Accessory{accessory}, func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)
	hci.connections[0x000b] = &BTConnection{Handle: 0x000b, Accessory: accessory}
	params := []byte{0x0b, 0x00, 0x40, 0x1f, 0, 0, 0x40, 0x1f, 0, 0, 12, 0, 0x00, 0, 2, 0x08, 0}
	hci.HandleCommand(append([]byte{0x28, 0x04, byte(len(params))}, params...))
	select {
	case got := <-events:
		if len(got) != 6 || got[0] != 0x0f || got[2] != 0x11 || got[4] != 0x28 || got[5] != 0x04 {
			t.Fatalf("expected unsupported voice-setting Command Status, got % X", got)
		}
	case <-time.After(time.Second):
		t.Fatal("unsupported HCI PCM format was not rejected")
	}
}

func TestEnhancedSetupSynchronousConnectionAcceptsCVSDEV3(t *testing.T) {
	accessory := NewAccessory("02:00:00:CA:00:21", "Test headset", 1)
	events := make(chan []byte, 2)
	hci := NewHCIController("02:00:00:BA:00:11", "Test radio", t.TempDir(), false,
		[]Accessory{accessory}, func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)
	hci.connections[0x000b] = &BTConnection{Handle: 0x000b, Accessory: accessory}

	params := []byte{0x0b, 0x00}                                // handle
	params = append(params, 0x40, 0x1f, 0, 0, 0x40, 0x1f, 0, 0) // radio bandwidths
	params = append(params, 0x02, 0, 0, 0, 0, 0x02, 0, 0, 0, 0) // CVSD radio formats
	params = append(params, 30, 0, 30, 0)                       // codec frame sizes
	params = append(params, 0x40, 0x1f, 0, 0, 0x40, 0x1f, 0, 0) // HCI bandwidths
	params = append(params, 0x02, 0, 0, 0, 0, 0x02, 0, 0, 0, 0) // CVSD HCI formats
	params = append(params, 8, 0, 8, 0, 0, 0, 0, 0)             // coded sizes and PCM fields
	params = append(params, 0, 0, 0, 0, 12, 0, 0x08, 0x00, 2)   // HCI paths, latency, EV3, retransmission
	if len(params) != 59 {
		t.Fatalf("test fixture has invalid Enhanced Setup parameter length %d", len(params))
	}
	command := append([]byte{0x3d, 0x04, byte(len(params))}, params...)
	hci.HandleCommand(command)

	select {
	case got := <-events:
		if len(got) != 6 || got[0] != 0x0f || got[2] != 0 || got[4] != 0x3d || got[5] != 0x04 {
			t.Fatalf("expected successful Enhanced Setup Command Status, got % X", got)
		}
	case <-time.After(time.Second):
		t.Fatal("no HCI Command Status returned for supported Enhanced Setup")
	}
	select {
	case got := <-events:
		if len(got) != 19 || got[0] != 0x2c || got[1] != 17 || got[2] != 0 || got[18] != 0x02 {
			t.Fatalf("expected successful CVSD Synchronous Connection Complete, got % X", got)
		}
	case <-time.After(time.Second):
		t.Fatal("supported Enhanced Setup did not complete")
	}
}
