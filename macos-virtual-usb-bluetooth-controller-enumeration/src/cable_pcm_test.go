package main

import (
	"encoding/binary"
	"testing"
)

func TestCablePCMDownmixResampleAndIsolation(t *testing.T) {
	h := &HCIController{}
	a, b := h.cablePCMLocked(1), h.cablePCMLocked(2)
	// Fragment boundaries must not reset the 44.1 kHz to 8 kHz phase.
	stereo := make([]int16, 4410*2)
	for i := 0; i < len(stereo); i += 2 {
		stereo[i], stereo[i+1] = 1000, 3000
	}
	for i := 0; i < len(stereo); i += 42 {
		end := i + 42
		if end > len(stereo) {
			end = len(stereo)
		}
		a.write(stereo[i:end], 44100, 2)
	}
	if len(a.samples) != 800 {
		t.Fatalf("got %d samples, want 800", len(a.samples))
	}
	frame := a.read()
	if len(frame) != scoPCMFrameBytes || int16(binary.LittleEndian.Uint16(frame)) != 2000 {
		t.Fatalf("invalid downmixed frame: % X", frame)
	}
	if b.read() != nil {
		t.Fatal("audio crossed cable boundary")
	}
}

func TestCablePCMBufferIsBounded(t *testing.T) {
	c := &cablePCM{}
	c.write(make([]int16, 8000), 8000, 1)
	if len(c.samples) != 1600 {
		t.Fatalf("buffer has %d samples, want 1600", len(c.samples))
	}
}

func TestCablePCMFeedsSCOWithoutPhysicalMicrophone(t *testing.T) {
	h := &HCIController{}
	cable := h.cablePCMLocked(1)
	out := &cablePCMOutput{cable: cable}
	bridge := &cableSCOBridge{cable: cable}
	samples := make([]int16, 30)
	for i := range samples {
		samples[i] = int16(1000 + i)
	}
	out.WritePCM(samples, 8000, 1)
	frame := bridge.ReadPCMFrame()
	if len(frame) != scoPCMFrameBytes {
		t.Fatalf("missing SCO PCM frame: %d bytes", len(frame))
	}
	for i, want := range samples {
		if got := int16(binary.LittleEndian.Uint16(frame[i*2:])); got != want {
			t.Fatalf("sample %d = %d, want %d", i, got, want)
		}
	}
	if bridge.ReadPCMFrame() != nil {
		t.Fatal("consumed frame was replayed")
	}
}

func TestDecodedWAVHeaderIsReadableWhileStreaming(t *testing.T) {
	h := decodedWAVHeader(44100, 2, 65536)
	if string(h[:4]) != "RIFF" || string(h[8:12]) != "WAVE" ||
		binary.LittleEndian.Uint32(h[40:44]) != 65536 ||
		binary.LittleEndian.Uint32(h[24:28]) != 44100 {
		t.Fatalf("invalid WAV header: % X", h)
	}
}
