//go:build (darwin || linux) && cgo

package sbcdecode

/*
#cgo CFLAGS: -std=c11 -I${SRCDIR}
#include <stdlib.h>
#include "sbc.h"
*/
import "C"

import (
	"errors"
	"unsafe"
)

type Decoder struct{ state C.sbc_t }

const MSBCAvailable = true

type Encoder struct {
	state    C.sbc_t
	sequence uint8
}

type Frame struct {
	PCM      []int16 // interleaved, signed 16-bit samples
	Rate     int
	Channels int
	Samples  int // samples per channel
	Bytes    int
}

// DecodeH2MSBC decodes one complete HFP mSBC H2 packet. The H2 transport
// packet is 60 bytes: two H2 bytes, a 57-byte mSBC SBC frame, and one padding
// byte. HFP uses the sequence markers 0x08, 0x38, 0xC8 and 0xF8 in byte 1.
// The sequence marker is validated here so malformed SCO data is not silently
// handed to the PCM bridge.
func (d *Decoder) DecodeH2MSBC(packet []byte) (Frame, error) {
	if len(packet) != 60 {
		return Frame{}, errors.New("mSBC H2 packet must be exactly 60 bytes")
	}
	switch packet[1] {
	case 0x08, 0x38, 0xc8, 0xf8:
	default:
		return Frame{}, errors.New("invalid mSBC H2 sequence marker")
	}
	if packet[0] != 0x01 || packet[2] != 0xad {
		return Frame{}, errors.New("invalid mSBC H2 or SBC sync header")
	}
	frame, err := d.Decode(packet[2:59])
	if err != nil {
		return Frame{}, err
	}
	if frame.Rate != 16000 || frame.Channels != 1 || frame.Samples != 120 {
		return Frame{}, errors.New("mSBC frame has unexpected format")
	}
	return frame, nil
}

func New() *Decoder        { return &Decoder{} }
func NewEncoder() *Encoder { return &Encoder{} }

// EncodeH2MSBC produces one 60-byte HFP packet containing H2 + a 57-byte
// mSBC frame + the mandatory padding byte.
func (e *Encoder) EncodeH2MSBC(pcm []int16) ([]byte, error) {
	if len(pcm) != 120 {
		return nil, errors.New("mSBC encoder requires exactly 120 mono samples")
	}
	var frame C.struct_sbc_frame
	frame.msbc = true
	encoded := make([]byte, 57)
	if C.sbc_encode(&e.state, (*C.int16_t)(unsafe.Pointer(&pcm[0])), 1, nil, 1, &frame, unsafe.Pointer(&encoded[0]), C.uint(len(encoded))) != 0 {
		return nil, errors.New("mSBC encoder rejected PCM frame")
	}
	markers := [...]byte{0x08, 0x38, 0xc8, 0xf8}
	packet := make([]byte, 60)
	packet[0], packet[1] = 0x01, markers[e.sequence&3]
	copy(packet[2:59], encoded)
	packet[59] = 0
	e.sequence++
	return packet, nil
}

func (d *Decoder) Decode(data []byte) (Frame, error) {
	if len(data) < 4 {
		return Frame{}, errors.New("SBC frame shorter than header")
	}
	var info C.struct_sbc_frame
	if C.sbc_probe(unsafe.Pointer(&data[0]), &info) != 0 {
		return Frame{}, errors.New("invalid SBC frame header")
	}
	frameSize := int(C.sbc_get_frame_size(&info))
	if frameSize == 0 || frameSize > len(data) {
		return Frame{}, errors.New("truncated SBC frame")
	}
	channels := 1
	if info.mode != C.SBC_MODE_MONO {
		channels = 2
	}
	samples := int(info.nblocks * info.nsubbands)
	var left, right [128]C.int16_t
	if C.sbc_decode(&d.state, unsafe.Pointer(&data[0]), C.uint(frameSize), &info,
		&left[0], 1, &right[0], 1) != 0 {
		return Frame{}, errors.New("SBC decoder rejected frame")
	}
	pcm := make([]int16, samples*channels)
	for i := 0; i < samples; i++ {
		pcm[i*channels] = int16(left[i])
		if channels == 2 {
			pcm[i*2+1] = int16(right[i])
		}
	}
	return Frame{PCM: pcm, Rate: int(C.sbc_get_freq_hz(info.freq)), Channels: channels, Samples: samples, Bytes: frameSize}, nil
}
