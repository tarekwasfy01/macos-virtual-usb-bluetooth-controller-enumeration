package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"sync"
	"time"
)

// Each row contributes edges from A2DP playback peers to HFP microphone peers.
// Multiple rows may target the same microphone; duplicate edges are collapsed.
type cableRoute struct {
	Mode    string `json:"mode"`
	Inputs  []int  `json:"inputs"`
	Outputs []int  `json:"outputs"`
	Active  int    `json:"active"`
}

type cableRoutePlan struct {
	Count  int          `json:"count"`
	Routes []cableRoute `json:"routes"`
}

func validateCableRoutes(p cableRoutePlan, count int) error {
	if count < 1 || count > 32 || p.Count != count || len(p.Routes) != count {
		return fmt.Errorf("route count must match %d cables", count)
	}
	for i, r := range p.Routes {
		for _, ports := range [][]int{r.Inputs, r.Outputs} {
			if len(ports) == 0 {
				return fmt.Errorf("cable %d: empty port selection", i+1)
			}
			seen := map[int]bool{}
			for _, n := range ports {
				if n < 1 || n > count || seen[n] {
					return fmt.Errorf("cable %d: invalid or duplicate port %d", i+1, n)
				}
				seen[n] = true
			}
		}
		ni, no := len(r.Inputs), len(r.Outputs)
		valid := false
		switch r.Mode {
		case "pair", "redirect":
			valid = ni == 1 && no == 1
		case "split":
			valid = ni == 1
		case "pair-split":
			valid = ni == 1 && no >= 2
		case "merge", "join":
			valid = ni >= 2 && no == 1
		case "switch":
			valid = ni >= 2 && no == 1 && r.Active >= 0 && r.Active < ni
		case "custom":
			valid = true
		}
		if !valid {
			return fmt.Errorf("cable %d: invalid %s selection", i+1, r.Mode)
		}
	}
	return nil
}

type cableRouter struct {
	mu           sync.Mutex
	destinations map[int][]int
	sources      map[int][]int
	edges        map[[2]int]*cablePCM
	taps         *tapCableOutputs
}

func (r *cableRouter) update(plan cableRoutePlan) {
	r.mu.Lock()
	defer r.mu.Unlock()
	destinations := map[int][]int{}
	sources := map[int][]int{}
	edges := map[[2]int]*cablePCM{}
	add := func(in, out int) {
		key := [2]int{in, out}
		if edges[key] != nil {
			return
		}
		// Drop old samples on a routing change to avoid leaking audio to a new route.
		edges[key] = &cablePCM{}
		destinations[in] = append(destinations[in], out)
		sources[out] = append(sources[out], in)
	}
	for i, row := range plan.Routes {
		inputs := row.Inputs
		if row.Mode == "switch" {
			inputs = inputs[row.Active : row.Active+1]
		}
		for _, in := range inputs {
			for _, out := range row.Outputs {
				add(in, out)
			}
		}
		if row.Mode == "pair-split" {
			add(i+1, i+1)
		}
	}
	for _, v := range sources {
		sort.Ints(v)
	}
	r.destinations, r.sources, r.edges = destinations, sources, edges
	if r.taps != nil {
		r.taps.reset(sources)
	}
}

func (r *cableRouter) write(input int, samples []int16, rate, channels int) {
	r.mu.Lock()
	if r.taps != nil {
		r.taps.write(input, r.destinations[input], samples, rate, channels)
	}
	for _, out := range r.destinations[input] {
		r.edges[[2]int{input, out}].write(samples, rate, channels)
	}
	r.mu.Unlock()
}

func (r *cableRouter) read(output int) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	inputs := r.sources[output]
	if len(inputs) == 0 {
		return nil
	}
	sums := make([]int32, 30)
	anyFrame := false
	for _, in := range inputs {
		frame := r.edges[[2]int{in, output}].read()
		if len(frame) != scoPCMFrameBytes {
			continue
		}
		anyFrame = true
		for i := range sums {
			sums[i] += int32(int16(binary.LittleEndian.Uint16(frame[i*2:])))
		}
	}
	if !anyFrame {
		return nil
	}
	frame := make([]byte, scoPCMFrameBytes)
	for i, v := range sums {
		binary.LittleEndian.PutUint16(frame[i*2:], uint16(int16(v/int32(len(inputs)))))
	}
	return frame
}

type routedCableOutput struct {
	router *cableRouter
	index  int
}

func (*routedCableOutput) Start() error { return nil }
func (*routedCableOutput) Close() error { return nil }
func (o *routedCableOutput) WritePCM(s []int16, rate, channels int) {
	o.router.write(o.index, s, rate, channels)
}

type routedCableBridge struct {
	router *cableRouter
	index  int
}

func (*routedCableBridge) Start() error           { return nil }
func (*routedCableBridge) Close() error           { return nil }
func (b *routedCableBridge) ReadPCMFrame() []byte { return b.router.read(b.index) }
func (*routedCableBridge) WritePCMFrame([]int16)  {}

// The file is atomically replaced by the GUI. Reject malformed updates and
// retain the last valid graph while the controller remains attached.
func (s *USBIPServer) watchCableRoutes(path string, count int) (func(), error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var plan cableRoutePlan
	if err = json.Unmarshal(data, &plan); err != nil {
		return nil, err
	}
	if err = validateCableRoutes(plan, count); err != nil {
		return nil, err
	}
	router := &cableRouter{}
	router.update(plan)
	for _, d := range s.devices {
		d.hci.cableRouter = router
	}
	stop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(300 * time.Millisecond)
		defer ticker.Stop()
		last := data
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				next, e := os.ReadFile(path)
				if e != nil || bytes.Equal(last, next) {
					continue
				}
				last = next
				var p cableRoutePlan
				if e = json.Unmarshal(next, &p); e == nil {
					e = validateCableRoutes(p, count)
				}
				if e != nil {
					log.Printf("Ignoring invalid cable route update: %v", e)
					continue
				}
				router.update(p)
				log.Printf("Bluetooth cable routing updated")
			}
		}
	}()
	return func() {
		close(stop)
	}, nil
}
