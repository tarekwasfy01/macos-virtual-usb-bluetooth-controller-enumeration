package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSCOBridgeWidebandPCMFraming(t *testing.T) {
	bridge := newProcessSCOAudioBridge("")
	bridge.wideband = true
	first := bytes.Repeat([]byte{0x12, 0x34}, 120)
	second := bytes.Repeat([]byte{0x56, 0x78}, 120)
	bridge.readFrames(bytes.NewReader(append(append([]byte(nil), first...), second...)))
	for _, want := range [][]byte{first, second} {
		if got := bridge.ReadPCMFrame(); !bytes.Equal(got, want) {
			t.Fatalf("capture frame has %d bytes or incorrect samples", len(got))
		}
	}
	samples := make([]int16, 120)
	samples[119] = -650
	bridge.WritePCMFrame(samples)
	select {
	case packet := <-bridge.play:
		if len(packet) != 247 || binary.LittleEndian.Uint32(packet[:4]) != 16000 ||
			packet[4] != 1 || binary.LittleEndian.Uint16(packet[5:7]) != 120 ||
			int16(binary.LittleEndian.Uint16(packet[245:])) != -650 {
			t.Fatalf("incorrect wideband playback frame: % x", packet)
		}
	default:
		t.Fatal("wideband playback frame was not queued")
	}
}

func TestSCOBridgeWaitsForCoreAudioReadiness(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ready   error
		exit    bool
		timeout time.Duration
		want    string
	}{
		{name: "ready", timeout: time.Second},
		{name: "startup error survives simultaneous process exit", ready: errors.New("Core Audio unavailable: output unit missing"), exit: true, timeout: time.Second, want: "output unit missing"},
		{name: "helper exits", exit: true, timeout: time.Second, want: "exited before it became ready"},
		{name: "startup timeout", timeout: time.Millisecond, want: "timed out waiting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bridge := &processSCOAudioBridge{ready: make(chan error, 1), done: make(chan struct{})}
			if tc.ready != nil || tc.name == "ready" {
				bridge.ready <- tc.ready
			}
			if tc.exit {
				close(bridge.done)
			}
			err := bridge.waitUntilReady("SCO", tc.timeout)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("waitUntilReady() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("waitUntilReady() error = %v, want text %q", err, tc.want)
			}
		})
	}
}

type testSCOAudioBridge struct {
	frames chan []byte
	played chan []int16
}

func (b *testSCOAudioBridge) Start() error { return nil }
func (b *testSCOAudioBridge) Close() error { return nil }
func (b *testSCOAudioBridge) ReadPCMFrame() []byte {
	select {
	case frame := <-b.frames:
		return frame
	default:
		return nil
	}
}
func (b *testSCOAudioBridge) WritePCMFrame(samples []int16) {
	b.played <- append([]int16(nil), samples...)
}

func TestSCOAudioBridgeConnectsMicrophoneFramesToHCI(t *testing.T) {
	bridge := &testSCOAudioBridge{frames: make(chan []byte, 2), played: make(chan []int16, 2)}
	frame := make([]byte, scoPCMFrameBytes)
	want := make([]int16, 30)
	for i := range want {
		want[i] = int16(i*211 - 2500)
		binary.LittleEndian.PutUint16(frame[i*2:i*2+2], uint16(want[i]))
	}
	bridge.frames <- frame
	packets := make(chan []byte, 2)
	events := make(chan []byte, 2)
	hci := NewHCIController("02:00:00:BA:00:11", "test", "", false,
		[]Accessory{NewAccessory("02:00:00:CA:00:21", "test headset", 1)}, func(event []byte) { events <- event }, nil,
		func(packet []byte) { packets <- append([]byte(nil), packet...) })
	hci.SetSCOAudioBridgeFactory(func() (SCOAudioBridge, error) { return bridge, nil })
	hci.connections[0x000B] = &BTConnection{Handle: 0x000B, Accessory: NewAccessory("02:00:00:CA:00:21", "test headset", 1), scoFormat: scoAudioPCM16}

	hci.syncConnectionComplete(0x000B)
	select {
	case packet := <-packets:
		if len(packet) != 63 || packet[0] != 0x41 || packet[1] != 0 || packet[2] != 60 {
			t.Fatalf("HCI microphone packet header = % X, want handle 0x0041 and 60 PCM bytes", packet[:min(len(packet), 4)])
		}
		for i, sample := range want {
			if got := int16(binary.LittleEndian.Uint16(packet[3+i*2 : 5+i*2])); got != sample {
				t.Fatalf("HCI microphone sample %d = %d, want %d", i, got, sample)
			}
		}
	case <-time.After(time.Second):
		t.Fatal("Core Audio microphone frame was not emitted as an HCI SCO packet")
	}
	hci.completeDisconnect(0x000B, 0x13)
}

func TestSCOAudioBridgeRoutesHostPCMToSpeaker(t *testing.T) {
	bridge := &testSCOAudioBridge{frames: make(chan []byte, 1), played: make(chan []int16, 1)}
	accessory := NewAccessory("02:00:00:CA:00:21", "test headset", 1)
	hci := NewHCIController("02:00:00:BA:00:11", "test", "", false, []Accessory{accessory}, nil, nil, nil)
	hci.connections[0x000B] = &BTConnection{Handle: 0x000B, Accessory: accessory, SCOHandle: 0x0041, VoiceSetting: 0x0060, scoFormat: scoAudioPCM16, audioBridge: bridge}
	packet := make([]byte, 3+60)
	binary.LittleEndian.PutUint16(packet[:2], 0x0041)
	packet[2] = 60
	want := make([]int16, 30)
	for i := range want {
		want[i] = int16(18000 - i*257)
		binary.LittleEndian.PutUint16(packet[3+i*2:5+i*2], uint16(want[i]))
	}
	hci.HandleSCO(packet)
	select {
	case got := <-bridge.played:
		if len(got) != len(want) {
			t.Fatalf("speaker got %d samples, want %d", len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("speaker sample %d = %d, want %d", i, got[i], want[i])
			}
		}
	case <-time.After(time.Second):
		t.Fatal("host-to-headset SCO PCM was not routed to the Core Audio speaker bridge")
	}
}
