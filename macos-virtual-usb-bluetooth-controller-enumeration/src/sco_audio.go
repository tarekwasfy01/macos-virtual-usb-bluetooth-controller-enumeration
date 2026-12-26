package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	scoPCMRate = 8000
	scoWAVName = "Received-SCO-PCM.wav"
)

type scoAudioFormat uint8

const (
	scoAudioPCM16 scoAudioFormat = iota
	scoAudioCVSD8
	scoAudioMSBC
)

func (format scoAudioFormat) pcmRate() int {
	if format == scoAudioMSBC {
		return 16000
	}
	return scoPCMRate
}

func (format scoAudioFormat) frameSamples() int {
	if format == scoAudioMSBC {
		return 120
	}
	return 30
}

type cvsdEncoder struct {
	integrator int32
	step       int32
	previous   bool
	runLength  int
}

func (e *cvsdEncoder) encodeBit(sample int16) bool {
	if e.step == 0 {
		e.step = 10
	}
	predicted := e.integrator * 31 / 32
	bitOne := int32(sample)-predicted < 0
	if bitOne == e.previous {
		if e.runLength < 4 {
			e.runLength++
		}
	} else {
		e.previous = bitOne
		e.runLength = 1
	}
	if e.runLength >= 4 {
		e.step += 10
		if e.step > 1280 {
			e.step = 1280
		}
	} else {
		e.step = e.step * 1023 / 1024
		if e.step < 10 {
			e.step = 10
		}
	}
	delta := e.step
	if bitOne {
		delta = -delta
	}
	e.integrator = predicted + delta
	if e.integrator > 32767 {
		e.integrator = 32767
	} else if e.integrator < -32768 {
		e.integrator = -32768
	}
	return bitOne
}

type cvsdDecoder struct {
	integrator int32
	step       int32
	previous   bool
	runLength  int
}

func (d *cvsdDecoder) decode(encoded []byte) []int16 {
	pcm := make([]int16, 0, len(encoded))
	for _, octet := range encoded {
		for bit := uint(0); bit < 8; bit++ {
			bitOne := octet&(1<<bit) != 0
			predicted := d.integrator * 31 / 32
			if bitOne == d.previous {
				if d.runLength < 4 {
					d.runLength++
				}
			} else {
				d.previous = bitOne
				d.runLength = 1
			}
			if d.runLength >= 4 {
				d.step += 10
				if d.step > 1280 {
					d.step = 1280
				}
			} else {
				d.step = d.step * 1023 / 1024
				if d.step < 10 {
					d.step = 10
				}
			}
			delta := d.step
			if bitOne {
				delta = -delta
			}
			d.integrator = predicted + delta
			if d.integrator > 32767 {
				d.integrator = 32767
			} else if d.integrator < -32768 {
				d.integrator = -32768
			}
			if bit == 7 {
				pcm = append(pcm, int16(d.integrator))
			}
		}
	}
	return pcm
}

// Voice Setting 0x0060 is 16-bit, two's-complement linear PCM in the HCI
// transport, with CVSD selected separately for the over-air codec.
func decodeSCOPCM(payload []byte, voiceSetting uint16) ([]int16, error) {
	if voiceSetting != 0x0060 {
		return nil, fmt.Errorf("unsupported HCI voice setting 0x%04x; WAV capture requires 16-bit linear PCM 0x0060", voiceSetting)
	}
	if len(payload)%2 != 0 {
		return nil, fmt.Errorf("16-bit SCO PCM payload has odd length %d", len(payload))
	}
	pcm := make([]int16, len(payload)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(payload[i*2 : i*2+2]))
	}
	return pcm, nil
}

type scoWAVCapture struct {
	file        *os.File
	dataSize    uint32
	windowBytes uint32
}

func newSCOWAVCapture(output string, deviceIndex int) (*scoWAVCapture, error) {
	return newSCOWAVCaptureAt(filepath.Join(output, fmt.Sprintf("Cable-%d", deviceIndex)))
}

func newSCOWAVCaptureForAccessory(output string, accessory Accessory) (*scoWAVCapture, error) {
	return newSCOWAVCaptureNamedForAccessory(output, accessory, scoWAVName)
}

func newSCOWAVCaptureNamedForAccessory(output string, accessory Accessory, name string) (*scoWAVCapture, error) {
	return newSCOWAVCaptureAtRateForAccessory(output, accessory, name, scoPCMRate)
}

func newSCOWAVCaptureAtRateForAccessory(output string, accessory Accessory, name string, rate int) (*scoWAVCapture, error) {
	dir := accessoryAudioDir(output, accessory)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	capture, err := newSCOWAVCaptureAtRate(dir, name, rate)
	if err == nil && accessory.CaptureWindowSeconds > 0 {
		capture.windowBytes = uint32(rate * 2 * accessory.CaptureWindowSeconds)
	}
	return capture, err
}

func newSCOWAVCaptureAt(dir string) (*scoWAVCapture, error) {
	return newSCOWAVCaptureAtNamed(dir, scoWAVName)
}

func newSCOWAVCaptureAtNamed(dir, name string) (*scoWAVCapture, error) {
	return newSCOWAVCaptureAtRate(dir, name, scoPCMRate)
}

func newSCOWAVCaptureAtRate(dir, name string, rate int) (*scoWAVCapture, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	header := make([]byte, 44)
	copy(header[0:4], "RIFF")
	copy(header[8:16], "WAVEfmt ")
	binary.LittleEndian.PutUint32(header[16:20], 16)
	binary.LittleEndian.PutUint16(header[20:22], 1) // Linear PCM.
	binary.LittleEndian.PutUint16(header[22:24], 1) // Mono.
	binary.LittleEndian.PutUint32(header[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(header[28:32], uint32(rate*2))
	binary.LittleEndian.PutUint16(header[32:34], 2)
	binary.LittleEndian.PutUint16(header[34:36], 16)
	copy(header[36:40], "data")
	if err := writeAll(file, header); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &scoWAVCapture{file: file}, nil
}

func (w *scoWAVCapture) write(pcm []int16) error {
	if w == nil || w.file == nil || len(pcm) == 0 {
		return nil
	}
	if w.windowBytes > 0 && uint64(len(pcm))*2 > uint64(w.windowBytes) {
		pcm = pcm[len(pcm)-int(w.windowBytes/2):]
	}
	byteCount := uint64(len(pcm)) * 2
	if w.windowBytes > 0 && uint64(w.dataSize)+byteCount > uint64(w.windowBytes) {
		if err := w.file.Truncate(44); err != nil {
			return err
		}
		if _, err := w.file.Seek(44, 0); err != nil {
			return err
		}
		w.dataSize = 0
	}
	if byteCount > uint64(^uint32(0)-w.dataSize) {
		return fmt.Errorf("SCO WAV capture exceeds the RIFF 4-GiB limit")
	}
	data := make([]byte, int(byteCount))
	for i, sample := range pcm {
		binary.LittleEndian.PutUint16(data[i*2:i*2+2], uint16(sample))
	}
	if err := writeAll(w.file, data); err != nil {
		return err
	}
	w.dataSize += uint32(byteCount)
	var sizes [8]byte
	binary.LittleEndian.PutUint32(sizes[:4], 36+w.dataSize)
	binary.LittleEndian.PutUint32(sizes[4:], w.dataSize)
	if n, err := w.file.WriteAt(sizes[:4], 4); err != nil || n != 4 {
		if err != nil {
			return err
		}
		return fmt.Errorf("short WAV RIFF-size update: %d bytes", n)
	}
	if n, err := w.file.WriteAt(sizes[4:], 40); err != nil || n != 4 {
		if err != nil {
			return err
		}
		return fmt.Errorf("short WAV data-size update: %d bytes", n)
	}
	return nil
}

func (w *scoWAVCapture) close() error {
	if w == nil || w.file == nil {
		return nil
	}
	file := w.file
	w.file = nil
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func writeAll(file io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := file.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("short write while recording SCO audio")
		}
		data = data[n:]
	}
	return nil
}
