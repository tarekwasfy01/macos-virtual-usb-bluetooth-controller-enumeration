package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCableControllerReadyRequiresSuccessfulHCIInitialization(t *testing.T) {
	dir := t.TempDir()
	h := NewHCIController("02:00:00:BA:00:11", "test", dir, false, nil, func([]byte) {}, nil, nil)
	h.captureWindowSeconds = 5
	marker := filepath.Join(dir, "controller-hci-ready")
	h.HandleCommand([]byte{0x03, 0x0C, 0})
	h.HandleCommand([]byte{0x01, 0x10, 0})
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("premature readiness")
	}
	h.HandleCommand([]byte{0x09, 0x10, 1, 0}) // malformed Read BD_ADDR
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("invalid command marked ready")
	}
	h.HandleCommand([]byte{0x09, 0x10, 0})
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("missing HCI readiness marker: %v", err)
	}
	h.HandleCommand([]byte{0x03, 0x0C, 0})
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("reset left stale readiness")
	}
}

func TestCableMonitorBoundsSCOFile(t *testing.T) {
	capture, err := newSCOWAVCaptureNamedForAccessory(t.TempDir(), Accessory{
		Index: 1, CableIndex: 1, Kind: DeviceAudioHandsFree, CaptureWindowSeconds: 1,
	}, scoWAVName)
	if err != nil {
		t.Fatal(err)
	}
	defer capture.close()
	for i := 0; i < 3; i++ {
		if err := capture.write(make([]int16, 6000)); err != nil {
			t.Fatal(err)
		}
	}
	info, err := capture.file.Stat()
	if err != nil || info.Size() > 44+16000 {
		t.Fatalf("unbounded SCO capture: %v, %v", info, err)
	}
}

func TestCableMonitorDoesNotWriteRawMedia(t *testing.T) {
	dir := t.TempDir()
	a := NewAVDTPState(&BTConnection{Accessory: Accessory{Index: 1, CableIndex: 1,
		Kind: DeviceAudioSpeaker, CaptureWindowSeconds: 1}}, dir, false, nil, nil)
	a.openCapture()
	if _, err := os.Stat(filepath.Join(dir, "Cable-1", "Output", "a2dp-media.rtp-sbc")); !os.IsNotExist(err) {
		t.Fatalf("raw media should not be stored: %v", err)
	}
	a.writeDecodedCapture(8000, 1, make([]int16, 12000))
	a.writeDecodedCapture(8000, 1, make([]int16, 6000))
	a.closeCapture()
	info, err := os.Stat(filepath.Join(dir, "Cable-1", "Output", "a2dp-decoded-8000Hz-1ch.wav"))
	if err != nil || info.Size() > 44+16000 {
		t.Fatalf("unbounded A2DP capture: %v, %v", info, err)
	}
}
