package main

import (
	"encoding/binary"
	"sync"
)

// cablePCM connects one A2DP sink to its paired HFP microphone. The bounded
// buffer keeps only recent audio if the receiving peer is not streaming.
type cablePCM struct {
	mu           sync.Mutex
	samples      []int16
	rate         int
	phase, count int
	sum          int64
}

// The caller holds h.mu while looking up a cable.
func (h *HCIController) cablePCMLocked(index int) *cablePCM {
	if h.cablePCM == nil {
		h.cablePCM = make(map[int]*cablePCM)
	}
	if h.cablePCM[index] == nil {
		h.cablePCM[index] = &cablePCM{}
	}
	return h.cablePCM[index]
}

func (c *cablePCM) write(samples []int16, rate, channels int) {
	if rate < scoPCMRate || channels < 1 || channels > 2 || len(samples)%channels != 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rate != rate {
		c.rate, c.phase, c.count, c.sum = rate, 0, 0, 0
		c.samples = nil
	}
	for i := 0; i < len(samples); i += channels {
		v := int64(samples[i])
		if channels == 2 {
			v = (v + int64(samples[i+1])) / 2
		}
		c.sum += v
		c.count++
		c.phase += scoPCMRate
		if c.phase >= rate {
			c.samples = append(c.samples, int16(c.sum/int64(c.count)))
			c.phase -= rate
			c.sum, c.count = 0, 0
		}
	}
	const maxSamples = scoPCMRate / 5
	if len(c.samples) > maxSamples {
		c.samples = append([]int16(nil), c.samples[len(c.samples)-maxSamples:]...)
	}
}

func (c *cablePCM) read() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.samples) < 30 {
		return nil
	}
	frame := make([]byte, scoPCMFrameBytes)
	for i, v := range c.samples[:30] {
		binary.LittleEndian.PutUint16(frame[i*2:], uint16(v))
	}
	c.samples = c.samples[30:]
	return frame
}

type cablePCMOutput struct{ cable *cablePCM }

func (o *cablePCMOutput) Start() error { return nil }
func (o *cablePCMOutput) Close() error { return nil }
func (o *cablePCMOutput) WritePCM(samples []int16, rate, channels int) {
	o.cable.write(samples, rate, channels)
}

type cableSCOBridge struct{ cable *cablePCM }

func (b *cableSCOBridge) Start() error          { return nil }
func (b *cableSCOBridge) Close() error          { return nil }
func (b *cableSCOBridge) ReadPCMFrame() []byte  { return b.cable.read() }
func (b *cableSCOBridge) WritePCMFrame([]int16) {}
