//go:build (darwin || linux) && cgo

package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type testPCMOutput struct {
	blocks  chan pcmBlock
	started bool
	closed  bool
}
type pcmBlock struct {
	samples        []int16
	rate, channels int
}

func (o *testPCMOutput) Start() error { o.started = true; return nil }
func (o *testPCMOutput) Close() error { o.closed = true; return nil }
func (o *testPCMOutput) WritePCM(samples []int16, rate, channels int) {
	o.blocks <- pcmBlock{append([]int16(nil), samples...), rate, channels}
}

func TestAVDTPResetClosesAudioAndCaptureResources(t *testing.T) {
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "media.bin")
	pcmPath := filepath.Join(dir, "pcm.wav")
	media, err := os.Create(mediaPath)
	if err != nil {
		t.Fatal(err)
	}
	pcm, err := os.Create(pcmPath)
	if err != nil {
		_ = media.Close()
		t.Fatal(err)
	}
	output := &testPCMOutput{blocks: make(chan pcmBlock, 1)}
	a := NewAVDTPState(&BTConnection{Accessory: NewAccessory("02:00:00:CA:00:21", "test headset", 1)}, dir, false, nil, nil)
	a.streaming, a.opened, a.configured = true, true, true
	a.audioOutput, a.capture, a.pcmCapture = output, media, pcm
	a.pcmCaptureRate, a.pcmCaptureChannels, a.pcmCaptureBytes = 8000, 1, 0

	a.Close()
	if !output.closed {
		t.Fatal("USB/HCI reset did not close the active A2DP audio output")
	}
	if a.streaming || a.opened || a.configured || a.audioOutput != nil || a.capture != nil || a.pcmCapture != nil {
		t.Fatalf("AVDTP state/resources remained active after reset: streaming=%t opened=%t configured=%t output=%v media=%v pcm=%v", a.streaming, a.opened, a.configured, a.audioOutput, a.capture, a.pcmCapture)
	}
	if _, err := media.Write([]byte{1}); err == nil {
		t.Fatal("media capture file remained open after reset")
	}
	if _, err := pcm.Write([]byte{1}); err == nil {
		t.Fatal("decoded PCM capture file remained open after reset")
	}
	header, err := os.ReadFile(pcmPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(header) < 44 || string(header[:4]) != "RIFF" || string(header[8:12]) != "WAVE" {
		t.Fatalf("reset did not finalize the decoded PCM WAV header: % X", header)
	}
}

func TestParseSBCConfiguration(t *testing.T) {
	got, err := parseSBCConfiguration([]byte{0x04, 0x08, 0x01, 0x00, 0x07, 0x06, 0x00, 0x00, 0x21, 0x15, 0x02, 0x35})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x00, 0x00, 0x21, 0x15, 0x02, 0x35}
	if string(got) != string(want) {
		t.Fatalf("SBC config = % X, want % X", got, want)
	}
}

func TestRejectInvalidSBCConfiguration(t *testing.T) {
	invalid := [][]byte{
		{0x04, 0x08, 0x07, 0x06, 0x00, 0x00, 0x30, 0x01, 0x02, 0x35},             // two rates
		{0x04, 0x08, 0x01, 0x00, 0x07, 0x05, 0x00},                               // short codec record
		{0x04, 0x08, 0x01, 0x00, 0x07, 0x06, 0x00, 0x00, 0x20, 0x01, 0x35, 0x02}, // reversed bitpool
		{0x04, 0x08, 0x01, 0x00, 0x07, 0x06, 0x00, 0x00, 0x21, 0x15, 0x02, 0x36}, // beyond advertised max
	}
	for _, payload := range invalid {
		if _, err := parseSBCConfiguration(payload); err == nil {
			t.Fatalf("accepted invalid SBC config % X", payload)
		}
	}
}

func TestExtractRTPSBCPayload(t *testing.T) {
	packet := []byte{0xB1, 0x60, 0, 1, 0, 0, 0, 2, 1, 2, 3, 4, 5, 6, 7, 8, 0xBE, 0xDE, 0, 1, 9, 8, 7, 6, 1, 2, 3, 4, 1}
	got, ok := rtpSBCPayload(packet)
	if !ok || len(got) != 4 || got[0] != 1 || got[3] != 4 {
		t.Fatalf("RTP payload = % X, ok=%v; want 01 02 03 04", got, ok)
	}
}

func TestA2DPRTPFrameDecodesIntoAudioOutput(t *testing.T) {
	fixture := []byte{0x9c, 0xbd, 0x23, 0x10, 0xfe, 0xed, 0xcc, 0xbb, 0xba, 0x00, 0x00, 0x00, 0x0a, 0x7f, 0x7b, 0xdd, 0xb6, 0xb0, 0x0f, 0x7b, 0xb6, 0xd6, 0x0d, 0xef, 0x76, 0xda, 0xc3, 0x3a, 0x0e, 0xdb, 0x5a, 0x48, 0xb9, 0x9c, 0x6b, 0x4d, 0x15, 0xbc, 0x6a, 0x96, 0x97, 0x19, 0x69, 0x52, 0x8b, 0x6a, 0xe5, 0xc0, 0xa5, 0x9b, 0x55, 0xc8, 0x15, 0xb1, 0x4b, 0xd6, 0xa9, 0x65, 0x71, 0x96, 0x95, 0x28, 0xb6, 0xae, 0x5c, 0x0a, 0x59, 0xb5, 0x5c, 0x81, 0x5b, 0x14, 0xbd, 0x6a, 0x96, 0x57, 0x19, 0x69, 0x52, 0x8b, 0x6a, 0xe5, 0xc0}
	output := &testPCMOutput{blocks: make(chan pcmBlock, 1)}
	a := NewAVDTPState(&BTConnection{Accessory: NewAccessory("02:00:00:CA:00:21", "test headset", 1)}, t.TempDir(), false, nil, nil)
	a.streaming, a.audioOutput = true, output
	packet := append([]byte{0x80, 96, 0, 1, 0, 0, 0, 2, 1, 2, 3, 4, 1}, fixture...)
	a.handleMedia(packet)
	select {
	case block := <-output.blocks:
		if block.rate != 44100 || block.channels != 2 || len(block.samples) != 256 {
			t.Fatalf("A2DP output block rate=%d channels=%d samples=%d", block.rate, block.channels, len(block.samples))
		}
	case <-time.After(time.Second):
		t.Fatal("decoded A2DP PCM did not reach the audio output")
	}
}

func TestA2DPFragmentedSBCFrameDecodesIntoAudioOutput(t *testing.T) {
	fixture := []byte{0x9c, 0xbd, 0x23, 0x10, 0xfe, 0xed, 0xcc, 0xbb, 0xba, 0x00, 0x00, 0x00, 0x0a, 0x7f, 0x7b, 0xdd, 0xb6, 0xb0, 0x0f, 0x7b, 0xb6, 0xd6, 0x0d, 0xef, 0x76, 0xda, 0xc3, 0x3a, 0x0e, 0xdb, 0x5a, 0x48, 0xb9, 0x9c, 0x6b, 0x4d, 0x15, 0xbc, 0x6a, 0x96, 0x97, 0x19, 0x69, 0x52, 0x8b, 0x6a, 0xe5, 0xc0, 0xa5, 0x9b, 0x55, 0xc8, 0x15, 0xb1, 0x4b, 0xd6, 0xa9, 0x65, 0x71, 0x96, 0x95, 0x28, 0xb6, 0xae, 0x5c, 0x0a, 0x59, 0xb5, 0x5c, 0x81, 0x5b, 0x14, 0xbd, 0x6a, 0x96, 0x57, 0x19, 0x69, 0x52, 0x8b, 0x6a, 0xe5, 0xc0}
	output := &testPCMOutput{blocks: make(chan pcmBlock, 1)}
	a := NewAVDTPState(&BTConnection{Accessory: NewAccessory("02:00:00:CA:00:21", "test headset", 1)}, t.TempDir(), false, nil, nil)
	a.streaming, a.audioOutput = true, output
	packet := func(sequence byte, codecHeader byte, part []byte) []byte {
		p := []byte{0x80, 96, 0, sequence, 0, 0, 0, 2, 1, 2, 3, 4, codecHeader}
		return append(p, part...)
	}
	a.handleMedia(packet(1, 0xC1, fixture[:29])) // first fragment
	a.handleMedia(packet(2, 0xA1, fixture[29:])) // final fragment
	select {
	case block := <-output.blocks:
		if block.rate != 44100 || block.channels != 2 || len(block.samples) != 256 {
			t.Fatalf("fragmented A2DP output rate=%d channels=%d samples=%d", block.rate, block.channels, len(block.samples))
		}
	case <-time.After(time.Second):
		t.Fatal("reassembled A2DP SBC frame did not reach the audio output")
	}
}

func TestA2DPDecodedPCMIsCapturedWithoutCoreAudioDevice(t *testing.T) {
	fixture := []byte{0x9c, 0xbd, 0x23, 0x10, 0xfe, 0xed, 0xcc, 0xbb, 0xba, 0x00, 0x00, 0x00, 0x0a, 0x7f, 0x7b, 0xdd, 0xb6, 0xb0, 0x0f, 0x7b, 0xb6, 0xd6, 0x0d, 0xef, 0x76, 0xda, 0xc3, 0x3a, 0x0e, 0xdb, 0x5a, 0x48, 0xb9, 0x9c, 0x6b, 0x4d, 0x15, 0xbc, 0x6a, 0x96, 0x97, 0x19, 0x69, 0x52, 0x8b, 0x6a, 0xe5, 0xc0, 0xa5, 0x9b, 0x55, 0xc8, 0x15, 0xb1, 0x4b, 0xd6, 0xa9, 0x65, 0x71, 0x96, 0x95, 0x28, 0xb6, 0xae, 0x5c, 0x0a, 0x59, 0xb5, 0x5c, 0x81, 0x5b, 0x14, 0xbd, 0x6a, 0x96, 0x57, 0x19, 0x69, 0x52, 0x8b, 0x6a, 0xe5, 0xc0}
	dir := t.TempDir()
	a := NewAVDTPState(&BTConnection{Accessory: NewAccessory("02:00:00:CA:00:21", "test headset", 1)}, dir, false, nil, nil)
	a.streaming = true
	packet := append([]byte{0x80, 96, 0, 1, 0, 0, 0, 2, 1, 2, 3, 4, 1}, fixture...)
	a.handleMedia(packet)
	a.closeCapture()

	wav, err := os.ReadFile(filepath.Join(dir, "Cable-1", "a2dp-decoded-44100Hz-2ch.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if len(wav) != 44+256*2 || string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" || string(wav[12:16]) != "fmt " || string(wav[36:40]) != "data" {
		t.Fatalf("decoded PCM WAV has invalid framing or length: %d bytes", len(wav))
	}
	if got := binary.LittleEndian.Uint32(wav[24:28]); got != 44100 {
		t.Fatalf("WAV sample rate = %d, want 44100", got)
	}
	if got := binary.LittleEndian.Uint16(wav[22:24]); got != 2 {
		t.Fatalf("WAV channels = %d, want stereo", got)
	}
	if got := binary.LittleEndian.Uint32(wav[40:44]); got != 512 {
		t.Fatalf("WAV data size = %d, want 512", got)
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
		t.Fatal("decoded PCM WAV contains only silence")
	}
}

func TestAVDTPNegotiationStartsAndStopsA2DPAudio(t *testing.T) {
	output := &testPCMOutput{blocks: make(chan pcmBlock, 1)}
	sent := make(chan []byte, 4)
	conn := &BTConnection{Accessory: NewAccessory("02:00:00:CA:00:21", "test headset", 1)}
	a := NewAVDTPState(conn, t.TempDir(), false, func(_ *L2CAPChannel, packet []byte) {
		sent <- append([]byte(nil), packet...)
	}, func() (AudioPCMOutput, error) { return output, nil })
	signaling := &L2CAPChannel{}
	command := func(label, signal byte, body []byte) {
		packet := []byte{label << 4, signal}
		packet = append(packet, body...)
		a.Handle(signaling, packet)
	}
	command(1, 0x03, []byte{0x04, 0x08, 0x01, 0x00, 0x07, 0x06, 0x00, 0x00, 0x21, 0x15, 0x02, 0x35})
	if got := <-sent; len(got) != 2 || got[0] != 0x12 || got[1] != 0x03 {
		t.Fatalf("Set Configuration response = % X", got)
	}
	command(2, 0x06, []byte{0x04, 0x08}) // Open
	if got := <-sent; len(got) != 2 || got[0] != 0x22 || got[1] != 0x06 {
		t.Fatalf("Open response = % X", got)
	}
	command(3, 0x07, []byte{0x04, 0x08}) // Start
	if got := <-sent; len(got) != 2 || got[0] != 0x32 || got[1] != 0x07 {
		t.Fatalf("Start response = % X", got)
	}
	if !output.started || !a.streaming {
		t.Fatal("AVDTP Start did not activate its audio sink")
	}
	command(4, 0x09, []byte{0x04, 0x08}) // Suspend
	if got := <-sent; len(got) != 2 || got[0] != 0x42 || got[1] != 0x09 {
		t.Fatalf("Suspend response = % X", got)
	}
	if !output.closed || a.streaming {
		t.Fatal("AVDTP Suspend did not stop the playback sink")
	}
}
