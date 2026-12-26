//go:build darwin && cgo

package machost

/*
#include "profile_bridge.h"
*/
import "C"

import "unsafe"

func validateNativeUSBProfile(device, configuration []byte, speed uint32) bool {
	if len(device) == 0 || len(configuration) == 0 {
		return false
	}
	return C.vcom_validate_usb_profile((*C.uint8_t)(unsafe.Pointer(&device[0])), C.size_t(len(device)),
		(*C.uint8_t)(unsafe.Pointer(&configuration[0])), C.size_t(len(configuration)), C.uint32_t(speed)) == 0
}
