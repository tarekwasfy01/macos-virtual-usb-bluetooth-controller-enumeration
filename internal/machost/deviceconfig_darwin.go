//go:build darwin && cgo

package machost

/*
#cgo LDFLAGS: -framework Foundation -framework IOKit -framework IOUSBHost
#include <stdlib.h>
int vcom_configure_usb_host_device(unsigned short vendorID, unsigned short productID,
                                   unsigned char configuration, char **resultJSON);
*/
import "C"

import (
	"encoding/json"
	"errors"
	"fmt"
	"unsafe"
)

// ConfigureUSBHostDevice is a local diagnostic for an already-enumerated USB
// device. It uses Apple's public IOUSBHostDevice API and asks the OS to match
// the resulting interfaces. It is not a substitute for the normal driver match.
// Keep the allowlist limited to our synthetic Bluetooth test identities. The
// Broadcom and CSR VID/PIDs are interoperability fixtures, never physical targets.
func ConfigureUSBHostDevice(vendorID, productID uint16, configuration uint8) (map[string]any, error) {
	allowed := isSyntheticBluetoothTestID(vendorID, productID)
	if !allowed {
		return nil, fmt.Errorf("this diagnostic is restricted to known virtual Bluetooth test identities")
	}
	var result *C.char
	rc := C.vcom_configure_usb_host_device(C.ushort(vendorID), C.ushort(productID), C.uchar(configuration), &result)
	if result != nil {
		defer C.free(unsafe.Pointer(result))
	}
	if result == nil {
		return nil, fmt.Errorf("IOUSBHostDevice diagnostic returned no result (code %d)", int(rc))
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(C.GoString(result)), &report); err != nil {
		return nil, fmt.Errorf("decode IOUSBHostDevice diagnostic result: %w", err)
	}
	if rc != 0 {
		message, _ := report["error"].(string)
		if message == "" {
			message = "IOUSBHostDevice diagnostic failed"
		}
		return report, errors.New(message)
	}
	return report, nil
}
