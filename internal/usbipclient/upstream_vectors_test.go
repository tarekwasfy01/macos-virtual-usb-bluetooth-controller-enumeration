// SPDX-License-Identifier: MIT
// Test vector adapted from jiegec/usbip src/usbip_protocol.rs (MIT),
// commit d5774284bfc2a63f2237b095fb9d118b1a08a720.
// Copyright (c) 2020-2025 Jiajie Chen
// Copyright (c) 2026 Tarek Wasfy (Go test adaptation).
package usbipclient

import (
	"encoding/hex"
	"testing"
)

func TestUpstreamBasicHeaderVector(t *testing.T) {
	// The upstream serialization test uses synthetic values 1..5, including
	// direction=4; it tests field layout, not validity of a USB transfer.
	expected, _ := hex.DecodeString("0000000100000002000000030000000400000005")
	input := basicHeader{1, 2, 3, 4, 5}
	encoded := input.encode()
	if string(encoded[:]) != string(expected) {
		t.Fatalf("upstream layout differs: %x", encoded)
	}
	if got := decodeBasic(encoded); got != input {
		t.Fatalf("decode: %+v", got)
	}
}

func TestUpstreamSubmitVector(t *testing.T) {
	// Exact upstream byte_serialize_usbip_cmd_submit field values.
	p := submitPacket{Header: basicHeader{1, 2, 3, 4, 5}, StartFrame: 6, Interval: 7, Setup: [8]byte{255, 255, 255, 255, 255, 255, 255, 255}}
	expected, _ := hex.DecodeString("00000001000000020000000300000004000000050000000000000000000000060000000000000007ffffffffffffffff")
	got := p.encode()
	if string(got[:]) != string(expected) {
		t.Fatalf("submit vector differs: %x", got)
	}
}
func TestUpstreamUnlinkVector(t *testing.T) {
	// Upstream deliberately uses command=0 to isolate serialization behavior.
	expected, _ := hex.DecodeString("000000000000000100000002000000030000000400000005000000000000000000000000000000000000000000000000")
	got := unlinkPacket(basicHeader{0, 1, 2, 3, 4}, 5)
	if string(got[:]) != string(expected) {
		t.Fatalf("unlink vector differs: %x", got)
	}
}
