//go:build !cgo || (!darwin && !linux)

package sbcdecode

import "errors"

const MSBCAvailable = false

type Encoder struct{}

func NewEncoder() *Encoder { return &Encoder{} }
func (*Encoder) EncodeH2MSBC([]int16) ([]byte, error) {
	return nil, errors.New("mSBC encoder is unavailable in this build")
}
func (*Decoder) DecodeH2MSBC([]byte) (Frame, error) {
	return Frame{}, errors.New("mSBC decoder is unavailable in this build")
}

type Decoder struct{}
type Frame struct {
	PCM                            []int16
	Rate, Channels, Samples, Bytes int
}

func New() *Decoder { return &Decoder{} }
func (*Decoder) Decode([]byte) (Frame, error) {
	return Frame{}, errors.New("bundled SBC decoder is currently enabled on macOS and Linux builds")
}
