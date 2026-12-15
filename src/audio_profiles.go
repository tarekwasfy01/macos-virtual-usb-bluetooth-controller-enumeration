package main

import (
	"fmt"
	"path/filepath"
)

// audioCablePairConfig builds the optional split A2DP-output/HFP-input example.
// It is separate from the USB/HCI controller path and is enabled only by the
// explicit --audio-cable-pairs flag. CoreAudio creates host routes after the
// emulated profiles connect.
func audioCablePairConfig(count int) (AppConfig, error) {
	if count < 1 || count > 32 {
		return AppConfig{}, fmt.Errorf("audio cable count must be between 1 and 32")
	}
	devices := make([]DeviceConfig, 0, count*2)
	for cable := 1; cable <= count; cable++ {
		// Use a fresh address generation after changing peer names. macOS caches
		// Bluetooth/CoreAudio route names by peer address and can keep the old
		// label (for example Cable N Input) even when SDP now reports Output.
		base := 0x1100 + cable*2
		devices = append(devices,
			// These labels follow the virtual cable direction: the HFP microphone
			// in macOS Sound > Input is called "Output", while the A2DP speaker in
			// Sound > Output is called "Input".
			DeviceConfig{ID: cable*2 - 1, Enabled: true, Name: fmt.Sprintf("Cable %d Input", cable), Address: fmt.Sprintf("02:00:00:CA:%02X:%02X", (base>>8)&0xff, base&0xff), Kind: DeviceAudioSpeaker, CableIndex: cable},
			DeviceConfig{ID: cable * 2, Enabled: true, Name: fmt.Sprintf("Cable %d Output", cable), Address: fmt.Sprintf("02:00:00:CA:%02X:%02X", (base>>8)&0xff, (base+1)&0xff), Kind: DeviceAudioHandsFree, CableIndex: cable},
		)
	}
	cfg := AppConfig{Devices: devices}
	normalizeConfig(&cfg)
	return cfg, nil
}

func accessoryCableIndex(a Accessory) int {
	if a.CableIndex > 0 {
		return a.CableIndex
	}
	return a.Index
}

func accessoryAudioDir(output string, a Accessory) string {
	root := filepath.Join(output, fmt.Sprintf("Cable-%d", accessoryCableIndex(a)))
	if a.CableIndex > 0 {
		switch a.Kind {
		case DeviceAudioSpeaker:
			return filepath.Join(root, "Output")
		case DeviceAudioHandsFree:
			return filepath.Join(root, "Input")
		}
	}
	return root
}
