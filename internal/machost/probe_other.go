//go:build !darwin || !cgo

package machost

import "fmt"

func Probe() (ProbeResult, error) {
	return ProbeResult{}, fmt.Errorf("native host probe requires macOS and CGO_ENABLED=1")
}
