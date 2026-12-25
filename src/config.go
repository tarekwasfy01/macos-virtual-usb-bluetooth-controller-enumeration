package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type DeviceKind string

const (
	DeviceAudioHeadset   DeviceKind = "audio-headset"
	DeviceAudioSpeaker   DeviceKind = "audio-speaker"
	DeviceAudioHandsFree DeviceKind = "audio-handsfree"
	DeviceAudioLegacy    DeviceKind = "audio"
	DeviceKeyboard       DeviceKind = "keyboard"
	DeviceMouse          DeviceKind = "mouse"
	DeviceCombo          DeviceKind = "keyboard-mouse"
	DeviceGamepad        DeviceKind = "gamepad"
)

type DeviceConfig struct {
	ID         int        `json:"id"`
	Enabled    bool       `json:"enabled"`
	Name       string     `json:"name"`
	Address    string     `json:"address"`
	Kind       DeviceKind `json:"kind"`
	CableIndex int        `json:"cable_index,omitempty"`
}

type AppConfig struct {
	Devices               []DeviceConfig `json:"devices"`
	AutoConnect           bool           `json:"auto_connect,omitempty"`
	AutoConnectAddress    string         `json:"auto_connect_address,omitempty"`
	AutoConnectOutputName string         `json:"auto_connect_output_name,omitempty"`
}

var configMu sync.RWMutex
var currentConfig AppConfig

func defaultConfig() AppConfig {
	return AppConfig{Devices: []DeviceConfig{
		{ID: 1, Enabled: true, Name: "Virtual Bluetooth Headset", Address: "02:00:00:CA:00:21", Kind: DeviceAudioHeadset},
		{ID: 2, Enabled: true, Name: "Virtual Bluetooth Keyboard", Address: "02:00:00:CA:00:22", Kind: DeviceKeyboard},
		{ID: 3, Enabled: true, Name: "Virtual Bluetooth Mouse", Address: "02:00:00:CA:00:23", Kind: DeviceMouse},
	}}
}

func configPath() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = "."
	}
	return filepath.Join(base, "VirtualBluetoothDeviceStudio", "devices.json")
}

func loadConfig() AppConfig {
	path := configPath()
	b, err := os.ReadFile(path)
	if err != nil {
		cfg := defaultConfig()
		setCurrentConfig(cfg)
		return cfg
	}
	var cfg AppConfig
	if json.Unmarshal(b, &cfg) != nil || len(cfg.Devices) == 0 {
		cfg = defaultConfig()
	}
	normalizeConfig(&cfg)
	setCurrentConfig(cfg)
	return cfg
}

func saveConfig(cfg AppConfig) error {
	normalizeConfig(&cfg)
	path := configPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return err
	}
	setCurrentConfig(cfg)
	return nil
}

func normalizeConfig(cfg *AppConfig) {
	if cfg.AutoConnectAddress != "" {
		if _, err := parseBDAddr(cfg.AutoConnectAddress); err == nil {
			cfg.AutoConnectAddress = strings.ToUpper(cfg.AutoConnectAddress)
		}
	}
	used := map[int]bool{}
	next := 1
	for i := range cfg.Devices {
		d := &cfg.Devices[i]
		if d.ID <= 0 || used[d.ID] {
			for used[next] {
				next++
			}
			d.ID = next
		}
		used[d.ID] = true
		if strings.TrimSpace(d.Name) == "" {
			d.Name = fmt.Sprintf("Virtual Bluetooth Device %d", d.ID)
		}
		if _, err := parseBDAddr(d.Address); err != nil {
			d.Address = autoAddress(d.ID)
		}
		switch d.Kind {
		case DeviceAudioLegacy:
			d.Kind = DeviceAudioHeadset
		case DeviceAudioHeadset, DeviceAudioSpeaker, DeviceAudioHandsFree, DeviceKeyboard, DeviceMouse, DeviceCombo, DeviceGamepad:
		default:
			d.Kind = DeviceKeyboard
		}
	}
	sort.SliceStable(cfg.Devices, func(i, j int) bool { return cfg.Devices[i].ID < cfg.Devices[j].ID })
}

func setCurrentConfig(cfg AppConfig) {
	configMu.Lock()
	currentConfig = cfg
	configMu.Unlock()
}

func getCurrentConfig() AppConfig {
	configMu.RLock()
	defer configMu.RUnlock()
	out := currentConfig
	out.Devices = append([]DeviceConfig(nil), currentConfig.Devices...)
	return out
}

func autoAddress(id int) string {
	if id < 1 {
		id = 1
	}
	return fmt.Sprintf("02:00:00:CA:%02X:%02X", (id>>8)&0xFF, id&0xFF)
}

func enabledAccessories(cfg AppConfig) []Accessory {
	out := make([]Accessory, 0, len(cfg.Devices))
	for _, d := range cfg.Devices {
		if !d.Enabled {
			continue
		}
		a := NewAccessoryTyped(d.Address, d.Name, d.ID, d.Kind)
		a.CableIndex = d.CableIndex
		out = append(out, a)
	}
	return out
}

// audioCablePairConfig creates separate Bluetooth peers for playback and
// microphone capture. It is an opt-in diagnostic profile: the normal combined
// headset profile remains untouched. CoreAudio is still responsible for
// creating the host's input/output routes after the corresponding profiles
// connect.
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
		// The requested cable labels follow the user's cable direction: the
		// HFP microphone exposed under macOS Sound > Input is called "Output",
		// while the A2DP speaker exposed under Sound > Output is called "Input".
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

func kindDisplayName(k DeviceKind) string {
	switch k {
	case DeviceAudioHeadset:
		return "Audio Headset (A2DP + Hands-Free)"
	case DeviceAudioSpeaker:
		return "Audio Speaker / Headphones (A2DP)"
	case DeviceAudioHandsFree:
		return "Hands-Free Audio (HFP)"
	case DeviceKeyboard:
		return "Keyboard"
	case DeviceMouse:
		return "Mouse"
	case DeviceCombo:
		return "Keyboard + Mouse"
	case DeviceGamepad:
		return "Gamepad"
	default:
		return string(k)
	}
}
