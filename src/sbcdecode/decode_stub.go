//go:build !cgo || (!darwin && !linux)

package sbcdecode

import "errors"

type Decoder struct{}
type Frame struct {
	PCM                            []int16
	Rate, Channels, Samples, Bytes int
}

func New() *Decoder { return &Decoder{} }
func (*Decoder) Decode([]byte) (Frame, error) {
	return Frame{}, errors.New("bundled SBC decoder is currently enabled on macOS and Linux builds")
}
