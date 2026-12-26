//go:build darwin && cgo

// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
package machost

/*
#cgo CFLAGS: -fblocks
#cgo LDFLAGS: -framework Foundation -framework IOKit -framework IOUSBHost
#include "host.h"
#include <stdlib.h>
*/
import "C"

import (
	"encoding/json"
	"fmt"
	"unsafe"
)

// Probe calls our native Objective-C bridge. It is a capability diagnostic,
// not a USB/IP attachment operation.
func Probe() (ProbeResult, error) {
	var output *C.char
	status := C.vcom_host_probe(&output)
	if output == nil {
		return ProbeResult{}, fmt.Errorf("native USB host probe failed (%d)", int(status))
	}
	defer C.free(unsafe.Pointer(output))
	var result ProbeResult
	if err := json.Unmarshal([]byte(C.GoString(output)), &result); err != nil {
		return result, err
	}
	if status != 0 {
		return result, fmt.Errorf("native USB host controller unavailable: %s (%s %d)", result.Error, result.ErrorDomain, result.ErrorCode)
	}
	return result, nil
}
