package main

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHFPReturnReachesDriverSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/private/tmp", "vac-return-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "routes.json")
	if err := os.WriteFile(path, []byte(`{"count":1,"routes":[{"mode":"pair","inputs":[1],"outputs":[1]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	peer, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(dir, "return.sock"), Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	d := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:BA:00:11", dir, false, nil)
	s := &USBIPServer{devices: map[string]*virtualUSBDevice{"1-1": d}}
	stop, err := s.watchCableRoutes(path, 1, filepath.Join(dir, "driver.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	bridge := &routedCableBridge{router: d.hci.cableRouter, index: 1}
	bridge.WritePCMFrame([]int16{1234, -1234})
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1024)
	n, _, err := peer.ReadFromUnix(buf)
	if err != nil {
		t.Fatal(err)
	}
	if n != 24 || int16(binary.LittleEndian.Uint16(buf[:2])) != 1234 || int16(binary.LittleEndian.Uint16(buf[12:14])) != -1234 {
		t.Fatalf("incorrect 48 kHz return PCM: %x", buf[:n])
	}
}

func TestCablePeerExpansionKeepsExistingConnections(t *testing.T) {
	cfg, err := audioCablePairConfig(1)
	if err != nil {
		t.Fatal(err)
	}
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:BA:00:11", t.TempDir(), false, enabledAccessories(cfg))
	server := &USBIPServer{devices: map[string]*virtualUSBDevice{"1-1": device}}
	path := filepath.Join(t.TempDir(), "routes.json")
	write := func(count int) {
		t.Helper()
		p := cableRoutePlan{Count: count}
		for i := 1; i <= count; i++ {
			p.Routes = append(p.Routes, testRoute("pair", []int{i}, []int{i}))
		}
		data, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(1)
	stop, err := server.watchCableRoutes(path, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	original := enabledAccessories(cfg)[0]
	device.hci.mu.Lock()
	device.hci.connections[0x0b] = &BTConnection{Handle: 0x0b, Accessory: original}
	device.hci.mu.Unlock()
	write(3)
	deadline := time.Now().Add(3 * time.Second)
	for {
		device.hci.mu.Lock()
		_, added := device.hci.byAddress["02:00:00:CA:11:07"]
		connected := device.hci.connections[0x0b]
		device.hci.mu.Unlock()
		if added {
			if connected == nil || connected.Accessory.Address != original.Address {
				t.Fatal("expansion interrupted the existing connection")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("new peers were not published")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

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
	assertRouteFrame(t, r.read(1), 12000)
}

func TestCableRouterPreservesUnchangedDestinationDuringEdit(t *testing.T) {
	r := &cableRouter{}
	plan := cableRoutePlan{Count: 3, Routes: []cableRoute{
		testRoute("pair", []int{1}, []int{1}),
		testRoute("pair", []int{2}, []int{2}),
		testRoute("pair", []int{3}, []int{3}),
	}}
	r.update(plan)
	r.write(1, testSignal(12000), 8000, 1)
	r.write(2, testSignal(4000), 8000, 1)
	plan.Routes[1] = testRoute("pair", []int{3}, []int{2})
	r.update(plan)
	assertRouteFrame(t, r.read(1), 12000)
	if r.read(2) != nil {
		t.Fatal("changed destination retained audio from the old source")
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

func TestCableRouterThirtyTwoIndependentRoutes(t *testing.T) {
	const count = 32
	plan := cableRoutePlan{Count: count, Routes: make([]cableRoute, count)}
	for i := 1; i <= count; i++ {
		// Rotate destinations so that a mistaken identity route is visible.
		plan.Routes[i-1] = testRoute("redirect", []int{i}, []int{i%count + 1})
	}
	if err := validateCableRoutes(plan, count); err != nil {
		t.Fatal(err)
	}
	router := &cableRouter{}
	router.update(plan)
	for i := 1; i <= count; i++ {
		router.write(i, testSignal(int16(i*300)), scoPCMRate, 1)
	}
	for destination := 1; destination <= count; destination++ {
		source := (destination+count-2)%count + 1
		assertRouteFrame(t, router.read(destination), int16(source*300))
		if frame := router.read(destination); frame != nil {
			t.Fatalf("destination %d retained an unexpected frame", destination)
		}
	}
	// A route update must flush queued audio from every previous destination.
	for i := 1; i <= count; i++ {
		router.write(i, testSignal(1234), scoPCMRate, 1)
		plan.Routes[i-1] = testRoute("pair", []int{i}, []int{i})
	}
	router.update(plan)
	for i := 1; i <= count; i++ {
		if router.read(i) != nil {
			t.Fatalf("destination %d retained audio after route change", i)
		}
	}
}

func TestDriverPCMFeedsHFPMicrophoneDirectly(t *testing.T) {
	router := &cableRouter{driverPCM: &cablePCM{}}
	router.update(cableRoutePlan{Count: 1, Routes: []cableRoute{{Mode: "pair", Inputs: []int{1}, Outputs: []int{1}}}})
	// A2DP data must not replace the driver when direct mode is enabled.
	router.write(1, make([]int16, 480), 48000, 1)
	if got := router.read(1); got != nil {
		t.Fatalf("unexpected A2DP frame: %x", got)
	}
	samples := make([]int16, 480)
	for i := range samples {
		samples[i] = 1234
	}
	router.driverPCM.write(samples, 48000, 1)
	got := router.read(1)
	if len(got) != scoPCMFrameBytes {
		t.Fatalf("frame length %d", len(got))
	}
	for i := 0; i < len(got); i += 2 {
		if int16(binary.LittleEndian.Uint16(got[i:])) != 1234 {
			t.Fatalf("incorrect sample at %d", i/2)
		}
	}
}
