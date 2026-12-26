package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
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
	driverPCM    *cablePCM
	driverReturn func([]int16)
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
	// Keep buffers for destinations whose complete source set is unchanged.
	// Changed destinations receive fresh buffers so old audio cannot leak
	// into a newly selected route.
	for out, next := range sources {
		previous := r.sources[out]
		if len(previous) != len(next) {
			continue
		}
		same := true
		for i := range next {
			if previous[i] != next[i] {
				same = false
				break
			}
		}
		if same {
			for _, in := range next {
				key := [2]int{in, out}
				if old := r.edges[key]; old != nil {
					edges[key] = old
				}
			}
		}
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
	if output == 1 && r.driverPCM != nil {
		return r.driverPCM.read()
	}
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
func (b *routedCableBridge) WritePCMFrame(samples []int16) {
	if b.index == 1 && b.router.driverReturn != nil {
		b.router.driverReturn(samples)
	}
}

// The file is atomically replaced by the GUI. Reject malformed updates and
// retain the last valid graph while the controller remains attached.
func (s *USBIPServer) watchCableRoutes(path string, count int, driverSocket ...string) (func(), error) {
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
	var pcmConn *net.UnixConn
	var bulkListener *net.UnixListener
	returnDone := make(chan struct{})
	if len(driverSocket) > 0 && driverSocket[0] != "" {
		addr := &net.UnixAddr{Name: driverSocket[0], Net: "unixgram"}
		pcmConn, err = net.ListenUnixgram("unixgram", addr)
		if err != nil {
			return nil, fmt.Errorf("driver PCM socket: %w", err)
		}
		if err = os.Chmod(driverSocket[0], 0600); err != nil {
			pcmConn.Close()
			os.Remove(driverSocket[0])
			return nil, err
		}
		bulkPath := filepath.Join(filepath.Dir(driverSocket[0]), "bulk.sock")
		bulkListener, err = net.ListenUnix("unix", &net.UnixAddr{Name: bulkPath, Net: "unix"})
		if err != nil {
			pcmConn.Close()
			os.Remove(driverSocket[0])
			return nil, fmt.Errorf("driver bulk socket: %w", err)
		}
		if err = os.Chmod(bulkPath, 0600); err != nil {
			bulkListener.Close()
			pcmConn.Close()
			os.Remove(driverSocket[0])
			return nil, err
		}
		// Return host-to-headset SCO audio to the driver's virtual input.
		// The signed bridge binds this private peer socket before exchanging PCM.
		returnAddr := &net.UnixAddr{Name: filepath.Join(filepath.Dir(driverSocket[0]), "return.sock"), Net: "unixgram"}
		returnQueue := make(chan []byte, 8)
		go func(conn *net.UnixConn) {
			for {
				select {
				case <-returnDone:
					return
				case data := <-returnQueue:
					_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Millisecond))
					_, _ = conn.WriteToUnix(data, returnAddr)
				}
			}
		}(pcmConn)
		router.driverReturn = func(samples []int16) {
			if len(samples) == 0 {
				return
			}
			rate := 8000
			if len(samples) == 120 {
				rate = 16000
			}
			factor := 48000 / rate
			data := make([]byte, len(samples)*factor*2)
			for i, sample := range samples {
				for j := 0; j < factor; j++ {
					binary.LittleEndian.PutUint16(data[(i*factor+j)*2:], uint16(sample))
				}
			}
			select {
			case returnQueue <- data:
			default:
			}
		}
		router.driverPCM = &cablePCM{}
		go serveDriverBulkPCM(bulkListener, router.driverPCM, returnDone)

		go func(conn *net.UnixConn, target *cablePCM) {
			buf := make([]byte, 1024)
			for {
				n, _, err := conn.ReadFromUnix(buf)
				if err != nil {
					return
				}
				if n == 0 || n%2 != 0 {
					continue
				}
				samples := make([]int16, n/2)
				for i := range samples {
					samples[i] = int16(binary.LittleEndian.Uint16(buf[2*i:]))
				}
				target.write(samples, 48000, 1)
			}
		}(pcmConn, router.driverPCM)
		log.Printf("Driver PCM input ready for HFP cable 1")
	}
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
					e = validateCableRoutes(p, p.Count)
				}
				if e != nil {
					log.Printf("Ignoring invalid cable route update: %v", e)
					continue
				}
				if p.Count > count {
					cfg, err := audioCablePairConfig(p.Count)
					if err != nil {
						log.Printf("Ignoring cable peer expansion: %v", err)
						continue
					}
					peers := enabledAccessories(cfg)
					for _, device := range s.devices {
						device.hci.SetAccessories(peers)
					}
					log.Printf("Bluetooth cable peers expanded to %d pairs without USB detach", p.Count)
				}
				count = p.Count
				router.update(p)
				log.Printf("Bluetooth cable routing updated")
			}
		}
	}()
	return func() {
		close(stop)
		close(returnDone)
		if bulkListener != nil {
			bulkListener.Close()
		}
		if pcmConn != nil {
			pcmConn.Close()
			os.Remove(driverSocket[0])
		}
	}, nil
}

// The local driver stream carries length-prefixed 48 kHz mono PCM. USB HCI
// Bulk Serialization is negotiated independently by the USB host.
func readDriverBulkPCM(r io.Reader, target *cablePCM) error {
	var header [2]byte
	var payload [1024]byte
	for {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return err
		}
		n := int(binary.LittleEndian.Uint16(header[:]))
		if n == 0 || n > len(payload) || n%2 != 0 {
			return fmt.Errorf("invalid PCM block length %d", n)
		}
		if _, err := io.ReadFull(r, payload[:n]); err != nil {
			return err
		}
		samples := make([]int16, n/2)
		for i := range samples {
			samples[i] = int16(binary.LittleEndian.Uint16(payload[2*i:]))
		}
		target.write(samples, 48000, 1)
	}
}

func serveDriverBulkPCM(listener *net.UnixListener, target *cablePCM, done <-chan struct{}) {
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			return
		}
		go func() {
			finished := make(chan struct{})
			defer close(finished)
			go func() {
				select {
				case <-done:
					conn.Close()
				case <-finished:
				}
			}()
			defer conn.Close()
			if err := readDriverBulkPCM(conn, target); err != nil && err != io.EOF {
				log.Printf("Driver bulk PCM stream ended: %v", err)
			}
		}()
	}
}
