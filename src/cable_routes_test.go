package main

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestRoutedCableProducesSCOForSelectedMicrophone(t *testing.T) {
	router := &cableRouter{}
	router.update(cableRoutePlan{Count: 2, Routes: []cableRoute{
		testRoute("redirect", []int{1}, []int{2}),
		testRoute("redirect", []int{2}, []int{1}),
	}})
	output := &routedCableOutput{router: router, index: 1}
	mic := &routedCableBridge{router: router, index: 2}
	other := &routedCableBridge{router: router, index: 1}
	hci := NewHCIController("02:00:00:BA:00:11", "Test radio", "", false, nil, nil, nil, nil)
	var received []int32
	for frame := 0; frame < 80; frame++ {
		samples := make([]int16, 30)
		for i := range samples {
			samples[i] = int16(10000 * math.Sin(2*math.Pi*440*float64(frame*30+i)/8000))
		}
		output.WritePCM(samples, 8000, 1)
		if other.ReadPCMFrame() != nil {
			t.Fatal("audio leaked to the unselected microphone")
		}
		pcm := mic.ReadPCMFrame()
		if len(pcm) != scoPCMFrameBytes {
			t.Fatalf("frame %d: got %d PCM bytes", frame, len(pcm))
		}
		packet := hci.makeSCOAudioPacketLocked(0x0042, nil, samplesFromPCM(pcm))
		if binary.LittleEndian.Uint16(packet[:2]) != 0x0042 || len(packet) != 63 {
			t.Fatalf("invalid SCO packet: % X", packet)
		}
		for i := 3; i < len(packet); i += 2 {
			received = append(received, int32(int16(binary.LittleEndian.Uint16(packet[i:i+2]))))
		}
	}
	if pitch := measuredPCMPitch(received); pitch < 430 || pitch > 450 {
		t.Fatalf("routed microphone pitch %.1f Hz, want 440 Hz", pitch)
	}
}

func samplesFromPCM(frame []byte) []int16 {
	samples := make([]int16, len(frame)/2)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(frame[i*2:]))
	}
	return samples
}

func testRoute(mode string, in, out []int) cableRoute {
	return cableRoute{Mode: mode, Inputs: in, Outputs: out}
}
func testSignal(v int16) []int16 {
	samples := make([]int16, 30)
	for i := range samples {
		samples[i] = v
	}
	return samples
}
func assertRouteFrame(t *testing.T, frame []byte, want int16) {
	t.Helper()
	if len(frame) != scoPCMFrameBytes {
		t.Fatalf("frame length %d", len(frame))
	}
	for i := 0; i < len(frame); i += 2 {
		if got := int16(binary.LittleEndian.Uint16(frame[i:])); got != want {
			t.Fatalf("sample %d: got %d want %d", i/2, got, want)
		}
	}
}
func TestCableRouterPairSplitMergeSwitch(t *testing.T) {
	r := &cableRouter{}
	r.update(cableRoutePlan{Count: 3, Routes: []cableRoute{
		testRoute("split", []int{1}, []int{1, 2}),
		testRoute("merge", []int{1, 2}, []int{3}),
		{Mode: "switch", Inputs: []int{2, 3}, Outputs: []int{2}, Active: 1},
	}})
	r.write(1, testSignal(12000), 8000, 1)
	r.write(2, testSignal(4000), 8000, 1)
	r.write(3, testSignal(8000), 8000, 1)
	assertRouteFrame(t, r.read(1), 12000)
	// Output 2 has two sources, input 1 and switched input 3.
	assertRouteFrame(t, r.read(2), 10000)
	assertRouteFrame(t, r.read(3), 8000)
}
func TestCableRouterUpdateDropsOldAudioAndDeduplicates(t *testing.T) {
	r := &cableRouter{}
	plan := cableRoutePlan{Count: 2, Routes: []cableRoute{
		testRoute("pair-split", []int{1}, []int{1, 2}),
		testRoute("pair", []int{1}, []int{1}),
	}}
	if err := validateCableRoutes(plan, 2); err != nil {
		t.Fatal(err)
	}
	r.update(plan)
	if len(r.sources[1]) != 1 {
		t.Fatal("duplicate edge")
	}
	r.write(1, testSignal(12000), 8000, 1)
	r.update(plan)
	if r.read(1) != nil {
		t.Fatal("stale audio survived route update")
	}
}
func TestCableRouteValidation(t *testing.T) {
	p := cableRoutePlan{Count: 2, Routes: []cableRoute{testRoute("pair", []int{1}, []int{1}), testRoute("switch", []int{1, 2}, []int{2})}}
	if err := validateCableRoutes(p, 2); err != nil {
		t.Fatal(err)
	}
	p.Routes[1].Active = 2
	if validateCableRoutes(p, 2) == nil {
		t.Fatal("invalid active accepted")
	}
	p.Routes[1] = testRoute("merge", []int{1, 1}, []int{2})
	if validateCableRoutes(p, 2) == nil {
		t.Fatal("duplicate accepted")
	}
	p.Routes[1] = testRoute("pair", []int{3}, []int{2})
	if validateCableRoutes(p, 2) == nil {
		t.Fatal("out-of-range accepted")
	}
}
