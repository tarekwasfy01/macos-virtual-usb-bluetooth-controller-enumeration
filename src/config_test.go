package main

import (
	"fmt"
	"path/filepath"
	"testing"
)

func TestAudioCablePairConfigCreatesDistinctNamedProfiles(t *testing.T) {
	cfg, err := audioCablePairConfig(2)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Devices) != 4 {
		t.Fatalf("got %d peers, want 4", len(cfg.Devices))
	}
	want := []struct {
		name    string
		kind    DeviceKind
		address string
		cable   int
	}{
		{"Cable 1 Input", DeviceAudioSpeaker, "02:00:00:CA:11:02", 1},
		{"Cable 1 Output", DeviceAudioHandsFree, "02:00:00:CA:11:03", 1},
		{"Cable 2 Input", DeviceAudioSpeaker, "02:00:00:CA:11:04", 2},
		{"Cable 2 Output", DeviceAudioHandsFree, "02:00:00:CA:11:05", 2},
	}
	for i, expected := range want {
		got := cfg.Devices[i]
		if got.Name != expected.name || got.Kind != expected.kind || got.Address != expected.address || got.CableIndex != expected.cable {
			t.Errorf("peer %d = %+v, want %+v", i, got, expected)
		}
		accessory := enabledAccessories(AppConfig{Devices: []DeviceConfig{got}})[0]
		if filepath.Base(accessoryAudioDir("root", accessory)) != map[DeviceKind]string{DeviceAudioSpeaker: "Output", DeviceAudioHandsFree: "Input"}[got.Kind] {
			t.Errorf("unexpected audio role directory for %s: %s", got.Name, accessoryAudioDir("root", accessory))
		}
		if filepath.Base(filepath.Dir(accessoryAudioDir("root", accessory))) != fmt.Sprintf("Cable-%d", expected.cable) {
			t.Errorf("audio peer %s was not grouped under Cable %d", got.Name, expected.cable)
		}
	}
}

func TestAudioCablePairConfigRejectsInvalidCount(t *testing.T) {
	for _, count := range []int{0, -1, 33} {
		if _, err := audioCablePairConfig(count); err == nil {
			t.Errorf("audioCablePairConfig(%d) unexpectedly succeeded", count)
		}
	}
}
