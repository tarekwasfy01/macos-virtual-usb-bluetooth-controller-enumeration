package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const scoPCMFrameBytes = 30 * 2

// SCOAudioBridge connects host-side HCI SCO packets to the Mac's Core Audio
// microphone and speaker. PCM samples are mono, signed 16-bit little-endian,
// 8 kHz, in 30-sample (3.75 ms) frames.
type SCOAudioBridge interface {
	Start() error
	Close() error
	ReadPCMFrame() []byte
	WritePCMFrame([]int16)
}

type AudioPCMOutput interface {
	Start() error
	Close() error
	WritePCM(samples []int16, sampleRate, channels int)
}

type processSCOAudioBridge struct {
	helper       string
	playbackOnly bool
	wideband     bool
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	frames       chan []byte
	play         chan []byte
	done         chan struct{}
	ready        chan error
	mu           sync.Mutex
	closed       bool
}

func newProcessSCOAudioBridge(helper string) *processSCOAudioBridge {
	return &processSCOAudioBridge{
		helper: helper,
		frames: make(chan []byte, 8),
		play:   make(chan []byte, 64),
		done:   make(chan struct{}),
		ready:  make(chan error, 1),
	}
}

func newProcessA2DPAudioOutput(helper string) *processSCOAudioBridge {
	b := newProcessSCOAudioBridge(helper)
	b.playbackOnly = true
	return b
}

func (b *processSCOAudioBridge) Start() error {
	if b.helper == "" {
		return fmt.Errorf("SCO Core Audio helper path is empty")
	}
	args := []string(nil)
	if b.playbackOnly {
		args = append(args, "--playback-only")
	}
	if b.wideband {
		args = append(args, "--wideband")
	}
	b.cmd = exec.Command(b.helper, args...)
	stdout, err := b.cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open Core Audio helper stdout: %w", err)
	}
	stderr, err := b.cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("open Core Audio helper stderr: %w", err)
	}
	b.stdin, err = b.cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("open Core Audio helper stdin: %w", err)
	}
	if err := b.cmd.Start(); err != nil {
		return fmt.Errorf("start Core Audio helper: %w", err)
	}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			line := scanner.Text()
			log.Printf("Core Audio bridge: %s", line)
			if strings.Contains(line, "Core Audio engine started") {
				var formatErr error
				if b.wideband && !strings.Contains(line, "SCO PCM 16000 Hz") {
					formatErr = fmt.Errorf("Core Audio helper does not support 16 kHz SCO PCM; rebuild SCO-Audio-Bridge")
				}
				select {
				case b.ready <- formatErr:
				default:
				}
			} else if strings.Contains(line, "Core Audio unavailable") || strings.Contains(line, "Could not start Core Audio") {
				select {
				case b.ready <- fmt.Errorf("%s", line):
				default:
				}
			}
		}
	}()
	go b.readFrames(stdout)
	go b.writePlaybackFrames()
	go func() {
		if err := b.cmd.Wait(); err != nil {
			log.Printf("Core Audio helper stopped: %v", err)
		}
		// Drain stderr before publishing process exit so a final startup error
		// cannot race with the generic "exited before ready" result.
		<-stderrDone
		close(b.done)
	}()
	// Do not start the periodic SCO media pump until the shared Core Audio
	// engine has actually started. Previously only the A2DP playback-only helper
	// waited here; HFP could start feeding a dead helper and silently produce
	// empty microphone frames.
	mode := "SCO"
	if b.playbackOnly {
		mode = "playback"
	}
	return b.waitUntilReady(mode, 5*time.Second)
}

func (b *processSCOAudioBridge) waitUntilReady(mode string, timeout time.Duration) error {
	select {
	case err := <-b.ready:
		return err
	case <-b.done:
		select {
		case err := <-b.ready:
			if err != nil {
				return err
			}
		default:
		}
		return fmt.Errorf("Core Audio %s helper exited before it became ready", mode)
	case <-time.After(timeout):
		return fmt.Errorf("timed out waiting for Core Audio %s engine", mode)
	}
}

func (b *processSCOAudioBridge) readFrames(reader io.Reader) {
	frameBytes := scoPCMFrameBytes
	if b.wideband {
		frameBytes = 120 * 2
	}
	for {
		frame := make([]byte, frameBytes)
		if _, err := io.ReadFull(reader, frame); err != nil {
			return
		}
		select {
		case b.frames <- frame:
		default:
			select {
			case <-b.frames:
			default:
			}
			select {
			case b.frames <- frame:
			default:
			}
		}
	}
}

func (b *processSCOAudioBridge) writePlaybackFrames() {
	for frame := range b.play {
		if err := writeAll(b.stdin, frame); err != nil {
			log.Printf("Core Audio speaker pipe failed: %v", err)
			return
		}
	}
}

func (b *processSCOAudioBridge) ReadPCMFrame() []byte {
	select {
	case frame := <-b.frames:
		return frame
	default:
		return nil
	}
}

func (b *processSCOAudioBridge) WritePCMFrame(samples []int16) {
	if b.wideband {
		b.WritePCM(samples[:min(len(samples), 120)], 16000, 1)
		return
	}
	b.WritePCM(samples[:min(len(samples), 30)], 8000, 1)
}

// WritePCM sends a framed PCM16 block to the Core Audio helper. The helper
// accepts independent sample rates and channel counts, allowing the same
// playback path to serve HFP narrowband PCM and A2DP stereo SBC output.
func (b *processSCOAudioBridge) WritePCM(samples []int16, sampleRate, channels int) {
	if sampleRate <= 0 || channels < 1 || channels > 2 || len(samples) == 0 || len(samples)%channels != 0 {
		return
	}
	frameCount := len(samples) / channels
	if frameCount > 65535 {
		return
	}
	frame := make([]byte, 7+len(samples)*2)
	binary.LittleEndian.PutUint32(frame[0:4], uint32(sampleRate))
	frame[4] = byte(channels)
	binary.LittleEndian.PutUint16(frame[5:7], uint16(frameCount))
	for i, sample := range samples {
		binary.LittleEndian.PutUint16(frame[7+i*2:9+i*2], uint16(sample))
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	select {
	case b.play <- frame:
	default:
		select {
		case <-b.play:
		default:
		}
		select {
		case b.play <- frame:
		default:
		}
	}
}

func (b *processSCOAudioBridge) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	stdin := b.stdin
	cmd := b.cmd
	close(b.play)
	b.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		select {
		case <-b.done:
		case <-time.After(2 * time.Second):
			return fmt.Errorf("Core Audio helper did not exit after stop")
		}
	}
	return nil
}
