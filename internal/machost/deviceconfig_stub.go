//go:build !darwin || !cgo

package machost

import "errors"

func ConfigureUSBHostDevice(vendorID, productID uint16, configuration uint8) (map[string]any, error) {
	return nil, errors.New("IOUSBHostDevice configuration diagnostics are available only on macOS with cgo")
}
