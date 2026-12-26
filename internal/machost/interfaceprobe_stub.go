//go:build !darwin || !cgo

package machost

import (
	"errors"
	"fmt"
)

func ProbeUSBHostInterface(vendorID, productID uint16, configuration, interfaceNumber, alternateSetting uint8) (map[string]any, error) {
	allowed := isSyntheticBluetoothTestID(vendorID, productID)
	if !allowed {
		return nil, fmt.Errorf("this diagnostic is restricted to known virtual Bluetooth test identities")
	}
	return nil, errors.New("IOUSBHost interface probing is available only on macOS with cgo")
}

func SelectUSBHostBulkAlternate(vendorID, productID uint16, configuration uint8) (map[string]any, error) {
	if !isSyntheticBluetoothTestID(vendorID, productID) {
		return nil, fmt.Errorf("this diagnostic is restricted to known virtual Bluetooth test identities")
	}
	return nil, errors.New("IOUSBHost bulk alternate selection is available only on macOS with cgo")
}
