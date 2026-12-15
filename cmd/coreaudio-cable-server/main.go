package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type route struct {
	Mode    string `json:"mode"`
	Inputs  []int  `json:"inputs"`
	Outputs []int  `json:"outputs"`
	Active  int    `json:"active"`
}
type plan struct {
	Count  int     `json:"count"`
	Routes []route `json:"routes"`
}
type child struct {
	command *exec.Cmd
	input   io.WriteCloser
	ring    *pcmRing
}
type pcmRing struct {
	mu    sync.Mutex
	data  []int16
	total uint64
	peak  int16
}

func (r *pcmRing) push(p []int16) {
	r.mu.Lock()
	r.total += uint64(len(p))
	for _, v := range p {
		if v < 0 {
			v = -v
		}
		if v > r.peak {
			r.peak = v
		}
	}
	defer r.mu.Unlock()
	if len(r.data)+len(p) > 48000 {
		drop := len(r.data) + len(p) - 48000
		if drop >= len(r.data) {
			r.data = nil
		} else {
			r.data = append([]int16(nil), r.data[drop:]...)
		}
	}
	r.data = append(r.data, p...)
}
func (r *pcmRing) pop(n int) []int16 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.data) < n {
		return nil
	}
	p := append([]int16(nil), r.data[:n]...)
	r.data = append(r.data[:0], r.data[n:]...)
	return p
}
func loadPlan(path string, count int) (plan, error) {
	b, e := os.ReadFile(path)
	if e != nil {
		return plan{}, e
	}
	var p plan
	if e = json.Unmarshal(b, &p); e != nil {
		return p, e
	}
	if p.Count != count || len(p.Routes) != count {
		return p, errors.New("route file cable count mismatch")
	}
	for i, r := range p.Routes {
		if len(r.Inputs) == 0 || len(r.Outputs) == 0 {
			return p, fmt.Errorf("cable %d has an empty route", i+1)
		}
		for _, n := range append(append([]int{}, r.Inputs...), r.Outputs...) {
			if n < 1 || n > count {
				return p, fmt.Errorf("route cable %d references cable %d", i+1, n)
			}
		}
		if r.Mode == "switch" && (r.Active < 0 || r.Active >= len(r.Inputs)) {
			return p, fmt.Errorf("cable %d has invalid switch selection", i+1)
		}
	}
	return p, nil
}
func graph(p plan) map[int][]int {
	g := map[int][]int{}
	seen := map[[2]int]bool{}
	add := func(in, out int) {
		k := [2]int{in, out}
		if !seen[k] {
			seen[k] = true
			g[out] = append(g[out], in)
		}
	}
	for i, r := range p.Routes {
		ins := r.Inputs
		if r.Mode == "switch" {
			ins = []int{r.Inputs[r.Active]}
		}
		for _, in := range ins {
			for _, out := range r.Outputs {
				add(in, out)
			}
		}
		if r.Mode == "pair-split" {
			add(i+1, i+1)
		}
	}
	for k := range g {
		sort.Ints(g[k])
	}
	return g
}
func runHelper(path string, args ...string) (*child, error) {
	cmd := exec.Command(path, args...)
	out, e := cmd.StdoutPipe()
	if e != nil {
		return nil, e
	}
	cmd.Stderr = os.Stderr
	in, e := cmd.StdinPipe()
	if e != nil {
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		return nil, e
	}
	rd := bufio.NewReader(out)
	ready := make(chan error, 1)
	go func() {
		line, e := rd.ReadString('\n')
		if e == nil && strings.TrimSpace(line) == "READY" {
			ready <- nil
		} else if e != nil {
			ready <- e
		} else {
			ready <- fmt.Errorf("helper startup failed: %s", strings.TrimSpace(line))
		}
	}()
	select {
	case e := <-ready:
		if e != nil {
			_ = cmd.Process.Kill()
			return nil, e
		}
	case <-time.After(45 * time.Second):
		_ = cmd.Process.Kill()
		return nil, errors.New("CoreAudio helper did not become ready")
	}
	c := &child{command: cmd, input: in, ring: &pcmRing{}}
	if strings.Contains(path, "CableSpeakerTap") {
		go readPCM(rd, c.ring)
	}
	return c, nil
}
func readPCM(r io.Reader, q *pcmRing) {
	buf := make([]byte, 960)
	for {
		if _, e := io.ReadFull(r, buf); e != nil {
			return
		}
		p := make([]int16, 480)
		for i := range p {
			p[i] = int16(binary.LittleEndian.Uint16(buf[2*i:]))
		}
		q.push(p)
	}
}
func stop(c *child) {
	if c == nil {
		return
	}
	_ = c.input.Close()
	if c.command.Process != nil {
		_ = c.command.Process.Signal(syscall.SIGTERM)
		done := make(chan struct{})
		go func() { _ = c.command.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = c.command.Process.Kill()
			<-done
		}
	}
}
func main() {
	count := flag.Int("count", 1, "cable count")
	routesPath := flag.String("routes", "", "route JSON")
	mic := flag.String("mic-helper", "", "CableTapInput path")
	speaker := flag.String("speaker-helper", "", "CableSpeakerTap path")
	owner := flag.Int("owner-pid", 0, "owning app PID")
	flag.Parse()
	if *count < 1 || *count > 32 || *routesPath == "" || *mic == "" || *speaker == "" {
		log.Fatal("usage requires --count N --routes FILE --mic-helper PATH --speaker-helper PATH")
	}
	cleanup := exec.Command(*speaker, "--cleanup-all")
	cleanup.Stdout = os.Stdout
	cleanup.Stderr = os.Stderr
	if err := cleanup.Run(); err != nil {
		log.Fatalf("stale CoreAudio endpoint cleanup failed: %v", err)
	}
	ctx, stopSignal := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignal()
	mics := make([]*child, *count)
	speakers := make([]*child, *count)
	defer func() {
		for i := *count - 1; i >= 0; i-- {
			stop(speakers[i])
			stop(mics[i])
		}
	}()
	for i := 0; i < *count; i++ {
		c, e := runHelper(*mic, strconv.Itoa(i+1))
		if e != nil {
			log.Fatalf("Cable %d input: %v", i+1, e)
		}
		mics[i] = c
		c, e = runHelper(*speaker, strconv.Itoa(i+1))
		if e != nil {
			log.Fatalf("Cable %d output: %v", i+1, e)
		}
		speakers[i] = c
	}
	fmt.Println("READY")
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	var current plan
	var mod time.Time
	var routes map[int][]int
	lastStats := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if *owner > 0 {
				if e := syscall.Kill(*owner, 0); e != nil {
					return
				}
			}
			if st, e := os.Stat(*routesPath); e == nil && st.ModTime().After(mod) {
				if p, e := loadPlan(*routesPath, *count); e == nil {
					current = p
					routes = graph(p)
					mod = st.ModTime()
				} else {
					log.Printf("route update rejected: %v", e)
				}
			}
			blocks := make([][]int16, *count)
			for i, c := range speakers {
				blocks[i] = c.ring.pop(480)
			}
			if time.Since(lastStats) >= 2*time.Second {
				lastStats = time.Now()
				for i, c := range speakers {
					c.ring.mu.Lock()
					total, peak := c.ring.total, c.ring.peak
					c.ring.mu.Unlock()
					log.Printf("Cable %d speaker frames=%d peak=%d", i+1, total, peak)
				}
			}
			for out, ins := range routes {
				var mix [480]int32
				var sources int32
				for _, in := range ins {
					p := blocks[in-1]
					if p == nil {
						continue
					}
					sources++
					for j, v := range p {
						mix[j] += int32(v)
					}
				}
				if sources == 0 {
					continue
				}
				buf := make([]byte, 960)
				for j, v := range mix {
					v /= sources
					if v > 32767 {
						v = 32767
					}
					if v < -32768 {
						v = -32768
					}
					binary.LittleEndian.PutUint16(buf[j*2:], uint16(int16(v)))
				}
				if _, e := mics[out-1].input.Write(buf); e != nil {
					return
				}
			}
			_ = current
		}
	}
}
