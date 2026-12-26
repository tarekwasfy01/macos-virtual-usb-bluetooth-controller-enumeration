package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestDriverBulkPCMFraming(t *testing.T) {
	var stream bytes.Buffer
	payload := make([]byte, 360)
	for i := 0; i < len(payload)/2; i++ {
		binary.LittleEndian.PutUint16(payload[i*2:], uint16(int16(1234)))
	}
	for i := 0; i < 2; i++ {
		binary.Write(&stream, binary.LittleEndian, uint16(len(payload)))
		stream.Write(payload)
	}
	target := &cablePCM{}
	if err := readDriverBulkPCM(&stream, target); err == nil {
		t.Fatal("expected end of stream")
	}
	frame := target.read()
	if len(frame) != scoPCMFrameBytes || int16(binary.LittleEndian.Uint16(frame)) != 1234 {
		t.Fatalf("missing or corrupted PCM: %v", frame)
	}
}

func TestDriverBulkPCMRejectsInvalidLengths(t *testing.T) {
	for _, header := range [][]byte{{0, 0}, {1, 0}, {2, 4}} {
		if err := readDriverBulkPCM(bytes.NewReader(header), &cablePCM{}); err == nil {
			t.Fatalf("accepted invalid header %v", header)
		}
	}
}
