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

type Frame struct {
	PCM      []int16 // interleaved, signed 16-bit samples
	Rate     int
	Channels int
	Samples  int // samples per channel
	Bytes    int
}

func New() *Decoder { return &Decoder{} }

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
