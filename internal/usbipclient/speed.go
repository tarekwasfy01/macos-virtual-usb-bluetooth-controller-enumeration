// SPDX-License-Identifier: MIT
// Adapted from jiegec/usbip src/consts.rs (UsbSpeed) and
// src/device.rs (set_speed), commit d5774284bfc2a63f2237b095fb9d118b1a08a720.
// Copyright (c) 2020-2025 Jiajie Chen
// Copyright (c) 2026 Tarek Wasfy (Go adaptation).
// See licenses/jiegec-usbip-MIT.txt.
package usbipclient

// USB/IP uses Linux usb_device_speed values, not libusb's speed numbering.
const (
	SpeedUnknown uint32 = iota
	SpeedLow
	SpeedFull
	SpeedHigh
	SpeedWireless
	SpeedSuper
	SpeedSuperPlus
)

// DefaultControlPacketField is the descriptor byte, not always a byte count:
// SuperSpeed uses exponent 9 for 512 bytes. It does not imply plan support.
func DefaultControlPacketField(speed uint32) uint8 {
	switch speed {
	case SpeedLow:
		return 8
	case SpeedSuper, SpeedSuperPlus:
		return 9
	default:
		return 64
	}
}
