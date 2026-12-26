//go:build (darwin || linux) && cgo

package sbcdecode

import "testing"

func TestDecodeH2MSBCRejectsInvalidTransportShape(t *testing.T) {
	decoder := New()
	for _, packet := range [][]byte{nil, make([]byte, 59), make([]byte, 61)} {
		if _, err := decoder.DecodeH2MSBC(packet); err == nil {
			t.Fatalf("accepted mSBC packet with length %d", len(packet))
		}
	}
}

func TestDecodeH2MSBCRejectsInvalidHeaders(t *testing.T) {
	decoder := New()
	packet := make([]byte, 60)
	packet[0], packet[1], packet[2] = 0x01, 0x08, 0xad
	for name, mutate := range map[string]func([]byte){
		"bad marker": func(p []byte) { p[0] = 0x00 },
		"bad sequence": func(p []byte) { p[1] = 0x18 },
		"bad sync": func(p []byte) { p[2] = 0x9c },
	} {
		candidate := append([]byte(nil), packet...)
		mutate(candidate)
		if _, err := decoder.DecodeH2MSBC(candidate); err == nil {
			t.Fatalf("accepted %s", name)
		}
	}
}

func TestDecodeH2MSBCZeroPacket(t *testing.T) {
	packet := []byte{
		0x01, 0x08, 0xad, 0x00, 0x00, 0xc5, 0x00, 0x00, 0x00, 0x00, 0x77, 0x6d, 0xb6, 0xdd, 0xdb, 0x6d, 0xb7,
		0x76, 0xdb, 0x6d, 0xdd, 0xb6, 0xdb, 0x77, 0x6d, 0xb6, 0xdd, 0xdb, 0x6d, 0xb7, 0x76, 0xdb, 0x6d, 0xdd,
		0xb6, 0xdb, 0x77, 0x6d, 0xb6, 0xdd, 0xdb, 0x6d, 0xb7, 0x76, 0xdb, 0x6d, 0xdd, 0xb6, 0xdb, 0x77, 0x6d,
		0xb6, 0xdd, 0xdb, 0x6d, 0xb7, 0x76, 0xdb, 0x6c, 0x00,
	}
	frame, err := New().DecodeH2MSBC(packet)
	if err != nil {
		t.Fatal(err)
	}
	if frame.Rate != 16000 || frame.Channels != 1 || frame.Samples != 120 || len(frame.PCM) != 120 {
		t.Fatalf("unexpected mSBC frame metadata: %+v", frame)
	}
	for i, sample := range frame.PCM {
		if sample != 0 {
			t.Fatalf("zero mSBC packet produced nonzero sample %d: %d", i, sample)
		}
	}
}

func TestEncodeH2MSBCPacketAndSequence(t *testing.T) {
	encoder := NewEncoder()
	decoder := New()
	wantMarkers := []byte{0x08, 0x38, 0xc8, 0xf8}
	for i, marker := range wantMarkers {
		pcm := make([]int16, 120)
		for sample := range pcm { pcm[sample] = int16((sample*173 + i*31) % 12000) }
		packet, err := encoder.EncodeH2MSBC(pcm)
		if err != nil { t.Fatalf("encode packet %d: %v", i, err) }
		if len(packet) != 60 || packet[0] != 0x01 || packet[1] != marker || packet[2] != 0xad || packet[59] != 0 {
			t.Fatalf("packet %d has invalid H2/mSBC shape: % X", i, packet[:min(len(packet), 4)])
		}
		frame, err := decoder.DecodeH2MSBC(packet)
		if err != nil || frame.Rate != 16000 || frame.Samples != 120 {
			t.Fatalf("round-trip packet %d decode=%+v err=%v", i, frame, err)
		}
	}
	if _, err := encoder.EncodeH2MSBC(make([]int16, 119)); err == nil { t.Fatal("accepted short PCM frame") }
}
