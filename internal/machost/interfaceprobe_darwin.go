//go:build darwin && cgo

package machost

/*
#cgo LDFLAGS: -framework Foundation -framework IOKit -framework IOUSBHost
#include <stdlib.h>
int vcom_probe_usb_host_interface(unsigned short vendorID, unsigned short productID,
                                  unsigned char configuration, unsigned char interfaceNumber,
                                  unsigned char alternateSetting,
                                  char **resultJSON);
int vcom_select_usb_host_bulk_alternate(unsigned short vendorID, unsigned short productID,
                                        unsigned char configuration,
                                        char **resultJSON);
*/
import "C"

import (
	"encoding/json"
	"errors"
	"fmt"
	"unsafe"
)

// ProbeUSBHostInterface opens one already-configured virtual USB interface and
// asks IOUSBHost for endpoint pipes. It is restricted to our synthetic test IDs.
func ProbeUSBHostInterface(vendorID, productID uint16, configuration, interfaceNumber, alternateSetting uint8) (map[string]any, error) {
	allowed := isSyntheticBluetoothTestID(vendorID, productID)
	if !allowed {
		return nil, fmt.Errorf("this diagnostic is restricted to known virtual Bluetooth test identities")
	}
	var result *C.char
	rc := C.vcom_probe_usb_host_interface(C.ushort(vendorID), C.ushort(productID), C.uchar(configuration), C.uchar(interfaceNumber), C.uchar(alternateSetting), &result)
	if result != nil {
		defer C.free(unsafe.Pointer(result))
	}
	if result == nil {
		return nil, fmt.Errorf("IOUSBHost interface probe returned no result (code %d)", int(rc))
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(C.GoString(result)), &report); err != nil {
		return nil, fmt.Errorf("decode IOUSBHost interface probe: %w", err)
	}
	if rc != 0 {
		message, _ := report["error"].(string)
		if message == "" {
			message = "IOUSBHost interface probe failed"
		}
		return report, errors.New(message)
	}
	return report, nil
}

// SelectUSBHostBulkAlternate attempts the host-side switch on interface 0
// alternate 1 for an already-enumerated synthetic controller. It does not
// issue HCI commands. Apple documents that switching alternates closes pipes
// on the interface, so callers should use this only for an explicitly
// authorized live diagnostic.
func SelectUSBHostBulkAlternate(vendorID, productID uint16, configuration uint8) (map[string]any, error) {
	if !isSyntheticBluetoothTestID(vendorID, productID) {
		return nil, fmt.Errorf("this diagnostic is restricted to known virtual Bluetooth test identities")
	}
	var result *C.char
	rc := C.vcom_select_usb_host_bulk_alternate(C.ushort(vendorID), C.ushort(productID), C.uchar(configuration), &result)
	if result != nil {
		defer C.free(unsafe.Pointer(result))
	}
	if result == nil {
		return nil, fmt.Errorf("IOUSBHost bulk alternate switch returned no result (code %d)", int(rc))
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(C.GoString(result)), &report); err != nil {
		return nil, fmt.Errorf("decode IOUSBHost bulk alternate switch result: %w", err)
	}
	if rc != 0 {
		message, _ := report["error"].(string)
		if message == "" {
			message = "IOUSBHost could not select interface 0 alternate 1"
		}
		return report, errors.New(message)
	}
	return report, nil
}
