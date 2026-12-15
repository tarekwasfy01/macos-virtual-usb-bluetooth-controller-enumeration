package main

import (
	"encoding/binary"
	"testing"
)

func TestTapCableRoutesAndMix(t *testing.T) {
	var r cableRouter
	plan := cableRoutePlan{Count: 2, Routes: []cableRoute{
		{Mode: "split", Inputs: []int{1}, Outputs: []int{1, 2}},
		{Mode: "merge", Inputs: []int{1, 2}, Outputs: []int{2}},
	}}
	r.update(plan)
	tap := &tapCableOutputs{}
	tap.reset(r.sources)
	r.taps = tap
	a := make([]int16, 480)
	b := make([]int16, 480)
	for i := range a {
		a[i] = 12000
		b[i] = 4000
	}
	r.write(1, a, 48000, 1)
	r.write(2, b, 48000, 1)
	first := tap.frame(1)
	second := tap.frame(2)
	if got := int16(binary.LittleEndian.Uint16(first)); got != 12000 {
		t.Fatalf("first: %d", got)
	}
	if got := int16(binary.LittleEndian.Uint16(second)); got != 8000 {
		t.Fatalf("mixed: %d", got)
	}
	r.update(cableRoutePlan{Count: 2, Routes: []cableRoute{
		{Mode: "pair", Inputs: []int{2}, Outputs: []int{1}},
		{Mode: "pair", Inputs: []int{2}, Outputs: []int{2}},
	}})
	if got := int16(binary.LittleEndian.Uint16(tap.frame(1))); got != 0 {
		t.Fatalf("stale audio: %d", got)
	}
}

func TestTapCableResamplesAndBounds(t *testing.T) {
	tap := &tapCableOutputs{}
	tap.reset(map[int][]int{1: {1}})
	samples := make([]int16, 441)
	for i := range samples {
		samples[i] = 1234
	}
	tap.write(1, []int{1}, samples, 44100, 1)
	if n := len(tap.edges[[2]int{1, 1}].samples); n != 480 {
		t.Fatalf("resampled length %d", n)
	}
	if got := int16(binary.LittleEndian.Uint16(tap.frame(1))); got != 1234 {
		t.Fatalf("sample %d", got)
	}
	for i := 0; i < 100; i++ {
		tap.write(1, []int{1}, samples, 44100, 1)
	}
	if n := len(tap.edges[[2]int{1, 1}].samples); n > 9600 {
		t.Fatalf("unbounded queue %d", n)
	}
}
