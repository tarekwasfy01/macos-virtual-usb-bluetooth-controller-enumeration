package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Each destination has independent 48 kHz mono queues per source. A bounded
// queue prevents a stopped audio client from accumulating old speech.
type tapCableOutputs struct {
	mu    sync.Mutex
	edges map[[2]int]*tapPCMQueue
}
type tapPCMQueue struct {
	samples     []int16
	phase       int
	rate        int
	previous    int32
	hasPrevious bool
}

func (t *tapCableOutputs) reset(sources map[int][]int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.edges = make(map[[2]int]*tapPCMQueue)
	for out, ins := range sources {
		for _, in := range ins {
			t.edges[[2]int{in, out}] = &tapPCMQueue{}
		}
	}
}
func (t *tapCableOutputs) write(in int, outs []int, samples []int16, rate, channels int) {
	if rate < 8000 || channels < 1 || channels > 2 || len(samples)%channels != 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, out := range outs {
		q := t.edges[[2]int{in, out}]
		if q == nil {
			continue
		}
		if q.rate != rate {
			q.rate = rate
			q.phase = 0
			q.samples = nil
			q.hasPrevious = false
		}
		// Rational sample-rate conversion. Preserve phase between decoded packets.
		for i := 0; i < len(samples); i += channels {
			v := int32(samples[i])
			if channels == 2 {
				v = (v + int32(samples[i+1])) / 2
			}
			if !q.hasPrevious {
				q.previous = v
				q.hasPrevious = true
			}
			q.phase += 48000
			for q.phase >= rate {
				q.phase -= rate
				// Interpolate between adjacent input samples. The remainder is
				// expressed in output-clock units for this input interval.
				value := v - int32(int64(v-q.previous)*int64(q.phase)/48000)
				q.samples = append(q.samples, int16(value))
			}
			q.previous = v
		}
		if len(q.samples) > 9600 {
			q.samples = append([]int16(nil), q.samples[len(q.samples)-9600:]...)
		}
	}
}
func (t *tapCableOutputs) frame(out int) []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	sums := [480]int32{}
	active := 0
	for edge, q := range t.edges {
		if edge[1] != out {
			continue
		}
		active++
		n := len(q.samples)
		if n > len(sums) {
			n = len(sums)
		}
		for i := 0; i < n; i++ {
			sums[i] += int32(q.samples[i])
		}
		q.samples = q.samples[n:]
	}
	b := make([]byte, 960)
	if active > 0 {
		for i, v := range sums {
			binary.LittleEndian.PutUint16(b[i*2:], uint16(int16(v/int32(active))))
		}
	}
	return b
}

type tapChild struct {
	cmd   *exec.Cmd
	input io.WriteCloser
}

// startCableSpeakerTaps accepts PCM directly from the public CoreAudio
// playback endpoints. This path does not require a USB or Bluetooth transfer.
// The helper emits 48 kHz mono signed PCM after its READY line.
func (s *USBIPServer) startCableSpeakerTaps(helper string, count int) (func(), error) {
	if count < 1 || count > 32 {
		return nil, fmt.Errorf("invalid cable count %d", count)
	}
	var router *cableRouter
	for _, device := range s.devices {
		if device.hci.cableRouter != nil {
			router = device.hci.cableRouter
			break
		}
	}
	if router == nil {
		return nil, fmt.Errorf("cable router unavailable")
	}
	var commands []*exec.Cmd
	var readers sync.WaitGroup
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			for _, cmd := range commands {
				_ = cmd.Process.Signal(os.Interrupt)
			}
			for _, cmd := range commands {
				done := make(chan struct{})
				go func(cmd *exec.Cmd) { _ = cmd.Wait(); close(done) }(cmd)
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					_ = cmd.Process.Kill()
					<-done
				}
			}
			readers.Wait()
		})
	}
	for n := 1; n <= count; n++ {
		cmd := exec.Command(helper, fmt.Sprint(n))
		cmd.Stderr = os.Stderr
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			cleanup()
			return nil, err
		}
		if err = cmd.Start(); err != nil {
			cleanup()
			return nil, fmt.Errorf("start Cable %d playback helper: %w", n, err)
		}
		commands = append(commands, cmd)
		reader := bufio.NewReader(pipe)
		ready := make(chan string, 1)
		go func() { line, _ := reader.ReadString('\n'); ready <- line }()
		select {
		case line := <-ready:
			if line != "READY\n" {
				cleanup()
				return nil, fmt.Errorf("Cable %d playback helper failed to initialize", n)
			}
		case <-time.After(45 * time.Second):
			cleanup()
			return nil, fmt.Errorf("Cable %d playback helper timed out", n)
		}
		readers.Add(1)
		go func(index int, reader io.Reader) {
			defer readers.Done()
			buf := make([]byte, 960)
			for {
				if _, err := io.ReadFull(reader, buf); err != nil {
					log.Printf("Cable %d playback tap stopped: %v", index, err)
					return
				}
				samples := make([]int16, 480)
				for i := range samples {
					samples[i] = int16(binary.LittleEndian.Uint16(buf[2*i:]))
				}
				router.write(index, samples, 48000, 1)
			}
		}(n, reader)
	}
	log.Printf("Direct CoreAudio playback taps created for %d cable(s)", count)
	return cleanup, nil
}

func (s *USBIPServer) startCableTapOutputs(helper string, count int) (func(), error) {
	if count < 1 || count > 32 {
		return nil, fmt.Errorf("cable router unavailable")
	}
	var router *cableRouter
	for _, device := range s.devices {
		if device.hci.cableRouter != nil {
			router = device.hci.cableRouter
			break
		}
	}
	if router == nil {
		return nil, fmt.Errorf("cable router unavailable")
	}
	taps := &tapCableOutputs{}
	router.mu.Lock()
	taps.reset(router.sources)
	router.taps = taps
	router.mu.Unlock()
	var children []tapChild
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			close(stop)
			for _, c := range children {
				_ = c.input.Close()
			}
			for _, c := range children {
				done := make(chan struct{})
				go func(cmd *exec.Cmd) { _ = cmd.Wait(); close(done) }(c.cmd)
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					_ = c.cmd.Process.Kill()
					<-done
				}
			}
			wg.Wait()
			router.mu.Lock()
			router.taps = nil
			router.mu.Unlock()
		})
	}
	for n := 1; n <= count; n++ {
		cmd := exec.Command(helper, fmt.Sprint(n))
		cmd.Stderr = os.Stderr
		input, err := cmd.StdinPipe()
		if err != nil {
			cleanup()
			return nil, err
		}
		output, err := cmd.StdoutPipe()
		if err != nil {
			cleanup()
			return nil, err
		}
		if err = cmd.Start(); err != nil {
			cleanup()
			return nil, err
		}
		children = append(children, tapChild{cmd, input})
		ready := make(chan string, 1)
		go func() { line, _ := bufio.NewReader(output).ReadString('\n'); ready <- line }()
		select {
		case line := <-ready:
			if line != "READY\n" {
				cleanup()
				return nil, fmt.Errorf("Cable %d helper failed to initialize", n)
			}
		case <-time.After(45 * time.Second):
			cleanup()
			return nil, fmt.Errorf("Cable %d helper timed out", n)
		}
		wg.Add(1)
		go func(index int, writer io.WriteCloser) {
			defer wg.Done()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-stop:
					return
				case <-ticker.C:
					if _, err := writer.Write(taps.frame(index)); err != nil {
						log.Printf("Cable %d audio input stopped: %v", index, err)
						return
					}
				}
			}
		}(n, input)
	}
	log.Printf("CoreAudio tap inputs created for %d cable(s)", count)
	return cleanup, nil
}
