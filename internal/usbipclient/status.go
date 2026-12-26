// SPDX-License-Identifier: BSD-2-Clause
// Error numbers and classification adapted from usbip-win2
// drivers/libdrv/usbd_helper.cpp, to_windows_status_ex, commit
// 77a781eaedc7f6b6cb171a92d378dee408ad7408.
// Copyright (c) 2022-2026 Vadym Hrynchyshyn <vadimgrn@gmail.com>
// Copyright (c) 2026 Tarek Wasfy (Go adaptation).
// See licenses/usbip-win2-BSD-2-Clause.txt.
package usbipclient

import "fmt"

type USBStatusClass uint8

const (
	USBStatusSuccess USBStatusClass = iota
	USBStatusTransaction
	USBStatusStall
	USBStatusTimeout
	USBStatusOffline
	USBStatusProtocol
	USBStatusOverrun
	USBStatusResources
	USBStatusArgument
	USBStatusCanceled
	USBStatusShortTransfer
)

// These are Linux wire errno values. Darwin's native errno numbering differs.
func ClassifyUSBStatus(status int32) USBStatusClass {
	code := int64(status)
	if code < 0 {
		code = -code
	}
	switch code {
	case 0:
		return USBStatusSuccess
	case 32:
		return USBStatusStall // EPIPE
	case 62, 110:
		return USBStatusTimeout // ETIME, ETIMEDOUT
	case 19, 108, 113:
		return USBStatusOffline // ENODEV, ESHUTDOWN, EHOSTUNREACH
	case 71, 84:
		return USBStatusProtocol // EPROTO, EILSEQ
	case 70, 75:
		return USBStatusOverrun // ECOMM, EOVERFLOW
	case 12, 28:
		return USBStatusResources // ENOMEM, ENOSPC
	case 22:
		return USBStatusArgument // EINVAL
	case 2, 104:
		return USBStatusCanceled // ENOENT, ECONNRESET; not Apple's EndpointStopped.
	case 121:
		return USBStatusShortTransfer // EREMOTEIO
	default:
		return USBStatusTransaction
	}
}

// USBTransferError retains the original RET_SUBMIT status. TransferDetailed
// separately preserves the actual length/data even when this error is returned.
type USBTransferError struct{ Status int32 }

func (e *USBTransferError) Error() string { return fmt.Sprintf("USB transfer status %d", e.Status) }
