// SPDX-License-Identifier: MIT
// Portions adapted from jiegec/usbip src/usbip_protocol.rs,
// commit d5774284bfc2a63f2237b095fb9d118b1a08a720.
// Copyright (c) 2020-2025 Jiajie Chen
// Copyright (c) 2026 Tarek Wasfy (Go adaptation).
// See licenses/jiegec-usbip-MIT.txt.
package usbipclient

import "encoding/binary"

const (
	protocolVersion uint16 = 0x0111
	opReqDevlist    uint16 = 0x8005
	opReqImport     uint16 = 0x8003
	cmdSubmit       uint32 = 1
	cmdUnlink       uint32 = 2
	retSubmit       uint32 = 3
	retUnlink       uint32 = 4
	isoASAP         uint32 = 0x0002 // Linux USB/IP transfer flag URB_ISO_ASAP.
)

// basicHeader is the post-import 20-byte header. Unlike management messages,
// it has a 32-bit command and no version field.
// Go adaptation of upstream UsbIpHeaderBasic and its to_bytes/from_bytes.
// Fixed arrays make truncated input impossible at this layer; callers use ReadFull.
type basicHeader struct {
	Command, Sequence, DeviceID, Direction, Endpoint uint32
}

func (h basicHeader) encode() [20]byte {
	var b [20]byte
	binary.BigEndian.PutUint32(b[0:4], h.Command)
	binary.BigEndian.PutUint32(b[4:8], h.Sequence)
	binary.BigEndian.PutUint32(b[8:12], h.DeviceID)
	binary.BigEndian.PutUint32(b[12:16], h.Direction)
	binary.BigEndian.PutUint32(b[16:20], h.Endpoint)
	return b
}
func decodeBasic(b [20]byte) basicHeader {
	return basicHeader{binary.BigEndian.Uint32(b[0:4]), binary.BigEndian.Uint32(b[4:8]), binary.BigEndian.Uint32(b[8:12]), binary.BigEndian.Uint32(b[12:16]), binary.BigEndian.Uint32(b[16:20])}
}

// submitPacket serializes the fixed USB/IP_CMD_SUBMIT header. Isochronous
// packet descriptors and transfer buffers follow this header in the session.
type submitPacket struct {
	Header                                       basicHeader
	Flags, Length, StartFrame, Packets, Interval uint32
	Setup                                        [8]byte
}

func (p submitPacket) encode() [48]byte {
	var b [48]byte
	header := p.Header.encode()
	copy(b[:20], header[:])
	binary.BigEndian.PutUint32(b[20:24], p.Flags)
	binary.BigEndian.PutUint32(b[24:28], p.Length)
	binary.BigEndian.PutUint32(b[28:32], p.StartFrame)
	binary.BigEndian.PutUint32(b[32:36], p.Packets)
	binary.BigEndian.PutUint32(b[36:40], p.Interval)
	copy(b[40:48], p.Setup[:])
	return b
}

// unlinkPacket adapts upstream UsbIpCmdUnlink serialization, including its
// mandatory 24-byte zero padding. It is a codec, not yet a session cancel API.
func unlinkPacket(header basicHeader, target uint32) [48]byte {
	var b [48]byte
	h := header.encode()
	copy(b[:20], h[:])
	binary.BigEndian.PutUint32(b[20:24], target)
	return b
}

func encodeIsoPackets(packets []IsoPacket) []byte {
	encoded := make([]byte, len(packets)*16)
	for i, packet := range packets {
		base := i * 16
		binary.BigEndian.PutUint32(encoded[base:base+4], packet.Offset)
		binary.BigEndian.PutUint32(encoded[base+4:base+8], packet.Length)
		binary.BigEndian.PutUint32(encoded[base+8:base+12], packet.ActualLength)
		binary.BigEndian.PutUint32(encoded[base+12:base+16], uint32(packet.Status))
	}
	return encoded
}
