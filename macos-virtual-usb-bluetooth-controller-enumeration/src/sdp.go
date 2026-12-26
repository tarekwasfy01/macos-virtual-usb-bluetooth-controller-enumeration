package main

import (
	"encoding/binary"
	"log"

	"github.com/tarekwasfy01/macos-virtual-usb-bluetooth-controller-enumeration/src/sbcdecode"
)

const (
	sdpPDUErrorResponse                  = 0x01
	sdpPDUServiceSearchRequest           = 0x02
	sdpPDUServiceSearchResponse          = 0x03
	sdpPDUServiceAttributeRequest        = 0x04
	sdpPDUServiceAttributeResponse       = 0x05
	sdpPDUServiceSearchAttributeRequest  = 0x06
	sdpPDUServiceSearchAttributeResponse = 0x07

	sdpErrInvalidRecordHandle = 0x0002
	sdpErrInvalidSyntax       = 0x0003
)

type sdpAttribute struct {
	ID    uint16
	Value []byte
}

type sdpRecord struct {
	Handle     uint32
	Attributes []sdpAttribute
	UUIDs      map[uint16]bool
}

type sdpRange struct {
	First uint16
	Last  uint16
}

func deUint8(v byte) []byte { return []byte{0x08, v} }
func deBool(v bool) []byte {
	if v {
		return []byte{0x28, 1}
	}
	return []byte{0x28, 0}
}
func deUint16(v uint16) []byte { return []byte{0x09, byte(v >> 8), byte(v)} }
func deUint32(v uint32) []byte {
	return []byte{0x0A, byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}
}
func deUUID16(v uint16) []byte { return []byte{0x19, byte(v >> 8), byte(v)} }
func deString(s string) []byte {
	b := []byte(s)
	if len(b) < 256 {
		return append([]byte{0x25, byte(len(b))}, b...)
	}
	out := []byte{0x26, byte(len(b) >> 8), byte(len(b))}
	return append(out, b...)
}
func deBytes(b []byte) []byte {
	if len(b) < 256 {
		return append([]byte{0x25, byte(len(b))}, b...)
	}
	out := []byte{0x26, byte(len(b) >> 8), byte(len(b))}
	return append(out, b...)
}
func deSeq(items ...[]byte) []byte {
	n := 0
	for _, x := range items {
		n += len(x)
	}
	var out []byte
	if n < 256 {
		out = []byte{0x35, byte(n)}
	} else {
		out = []byte{0x36, byte(n >> 8), byte(n)}
	}
	for _, x := range items {
		out = append(out, x...)
	}
	return out
}
func attr(id uint16, v []byte) []byte { return append(deUint16(id), v...) }

func makeRecord(handle uint32, attributes []sdpAttribute) sdpRecord {
	r := sdpRecord{Handle: handle, Attributes: attributes, UUIDs: make(map[uint16]bool)}
	for _, a := range attributes {
		collectUUID16(a.Value, &r.UUIDs)
	}
	return r
}

func a2dpRecord(a Accessory) sdpRecord {
	handle := uint32(0x10000 + a.Index*16 + 1)
	return makeRecord(handle, []sdpAttribute{
		{0x0000, deUint32(handle)},
		{0x0001, deSeq(deUUID16(0x110B))}, // Audio Sink
		{0x0004, deSeq(
			deSeq(deUUID16(0x0100), deUint16(psmAVDTP)),
			deSeq(deUUID16(0x0019), deUint16(0x0103)),
		)},
		{0x0005, deSeq(deUUID16(0x1002))},
		{0x0009, deSeq(deSeq(deUUID16(0x110D), deUint16(0x0103)))},
		{0x0100, deString(a.Name + " Stereo")},
		{0x0101, deString("Virtual A2DP Audio Sink")},
		{0x0102, deString("Tarek Wasfy and AI")},
		{0x0311, deUint16(0x0001)}, // Headphone
	})
}

func hfpRecord(a Accessory) sdpRecord {
	handle := uint32(0x10000 + a.Index*16 + 2)
	var features uint16
	if sbcdecode.MSBCAvailable {
		features = 1 << 5 // HF SDP Wide Band Speech.
	}
	return makeRecord(handle, []sdpAttribute{
		{0x0000, deUint32(handle)},
		// The emulator sends HFP AT commands as the remote Hands-Free unit
		// (HF); macOS is the Audio Gateway (AG).
		{0x0001, deSeq(deUUID16(0x111E), deUUID16(0x1203))}, // Handsfree + Generic Audio
		{0x0004, deSeq(
			deSeq(deUUID16(0x0100)),
			deSeq(deUUID16(0x0003), deUint8(1)), // RFCOMM channel 1
		)},
		{0x0005, deSeq(deUUID16(0x1002))},
		{0x0009, deSeq(deSeq(deUUID16(0x111E), deUint16(0x0107)))},
		{0x0100, deString(a.Name + " Hands-Free")},
		{0x0101, deString("Virtual HFP Hands-Free Unit")},
		{0x0102, deString("Tarek Wasfy and AI")},
		{0x0311, deUint16(features)},
	})
}

func hidRecord(a Accessory) sdpRecord {
	handle := uint32(0x10000 + a.Index*16 + 3)
	desc := hidReportDescriptor(a.Kind)
	return makeRecord(handle, []sdpAttribute{
		{0x0000, deUint32(handle)},
		{0x0001, deSeq(deUUID16(0x1124))}, // Human Interface Device
		{0x0004, deSeq(
			deSeq(deUUID16(0x0100), deUint16(psmHIDControl)),
			deSeq(deUUID16(0x0011)),
		)},
		{0x0005, deSeq(deUUID16(0x1002))},
		{0x0006, deSeq(deUint16(0x656E), deUint16(0x006A), deUint16(0x0100))},
		{0x0009, deSeq(deSeq(deUUID16(0x1124), deUint16(0x0111)))},
		{0x000D, deSeq(deSeq(
			deSeq(deUUID16(0x0100), deUint16(psmHIDInterrupt)),
			deSeq(deUUID16(0x0011)),
		))},
		{0x0100, deString(a.Name)},
		{0x0101, deString("Virtual Bluetooth HID Device")},
		{0x0102, deString("Tarek Wasfy and AI")},
		{0x0200, deUint16(0x0111)}, // HID Device Release Number
		{0x0201, deUint16(0x0111)}, // HID Parser Version 1.11
		{0x0202, deUint8(hidSubclass(a.Kind))},
		{0x0203, deUint8(0)},
		{0x0204, deBool(true)}, // Virtual Cable
		{0x0205, deBool(true)}, // Reconnect Initiate
		{0x0206, deSeq(deSeq(deUint8(0x22), deBytes(desc)))},
		{0x0207, deSeq(deSeq(deUint16(0x0409), deUint16(0x0100)))},
		{0x0209, deBool(false)},
		{0x020A, deBool(true)},
		{0x020C, deUint16(0x0C80)},
		{0x020D, deBool(true)},
		{0x020E, deBool(a.Kind == DeviceKeyboard || a.Kind == DeviceMouse || a.Kind == DeviceCombo)},
	})
}

func pnpRecord(a Accessory) sdpRecord {
	handle := uint32(0x10000 + a.Index*16 + 4)
	return makeRecord(handle, []sdpAttribute{
		{0x0000, deUint32(handle)},
		{0x0001, deSeq(deUUID16(0x1200))},
		{0x0004, deSeq(deSeq(deUUID16(0x0100)), deSeq(deUUID16(0x0001)))},
		{0x0005, deSeq(deUUID16(0x1002))},
		{0x0100, deString("Device ID")},
		{0x0200, deUint16(0x0103)},
		{0x0201, deUint16(usbVendorID)},
		{0x0202, deUint16(uint16(0x5000 + (a.Index & 0x0FFF)))},
		{0x0203, deUint16(0x0100)},
		{0x0204, deBool(true)},
		{0x0205, deUint16(0x0001)},
	})
}

func sdpRecords(a Accessory) []sdpRecord {
	switch a.Kind {
	case DeviceAudioHeadset:
		return []sdpRecord{a2dpRecord(a), hfpRecord(a), pnpRecord(a)}
	case DeviceAudioSpeaker:
		return []sdpRecord{a2dpRecord(a), pnpRecord(a)}
	case DeviceAudioHandsFree:
		return []sdpRecord{hfpRecord(a), pnpRecord(a)}
	default:
		return []sdpRecord{hidRecord(a), pnpRecord(a)}
	}
}

func accessoryServiceUUIDs(a Accessory) []uint16 {
	switch a.Kind {
	case DeviceAudioHeadset:
		return []uint16{0x110B, 0x111E, 0x1200}
	case DeviceAudioSpeaker:
		return []uint16{0x110B, 0x1200}
	case DeviceAudioHandsFree:
		return []uint16{0x111E, 0x1200}
	default:
		return []uint16{0x1124, 0x1200}
	}
}

// parseDE returns the element type, payload and offset immediately after it.
func parseDE(data []byte, offset int) (byte, []byte, int, bool) {
	if offset < 0 || offset >= len(data) {
		return 0, nil, offset, false
	}
	d := data[offset]
	typ := d >> 3
	sizeIndex := d & 7
	offset++
	var n int
	switch sizeIndex {
	case 0:
		n = 1
	case 1:
		n = 2
	case 2:
		n = 4
	case 3:
		n = 8
	case 4:
		n = 16
	case 5:
		if offset+1 > len(data) {
			return 0, nil, offset, false
		}
		n = int(data[offset])
		offset++
	case 6:
		if offset+2 > len(data) {
			return 0, nil, offset, false
		}
		n = int(binary.BigEndian.Uint16(data[offset : offset+2]))
		offset += 2
	case 7:
		if offset+4 > len(data) {
			return 0, nil, offset, false
		}
		n64 := binary.BigEndian.Uint32(data[offset : offset+4])
		offset += 4
		if n64 > uint32(len(data)) {
			return 0, nil, offset, false
		}
		n = int(n64)
	}
	if n < 0 || offset+n > len(data) {
		return 0, nil, offset, false
	}
	return typ, data[offset : offset+n], offset + n, true
}

func collectUUID16(data []byte, out *map[uint16]bool) {
	typ, payload, _, ok := parseDE(data, 0)
	if !ok {
		return
	}
	collectUUID16Element(typ, payload, out)
}

func collectUUID16Element(typ byte, payload []byte, out *map[uint16]bool) {
	if typ == 3 && len(payload) == 2 { // UUID
		(*out)[binary.BigEndian.Uint16(payload)] = true
		return
	}
	if typ != 6 && typ != 7 { // Sequence / Alternative
		return
	}
	for off := 0; off < len(payload); {
		childType, childPayload, next, ok := parseDE(payload, off)
		if !ok || next <= off {
			return
		}
		collectUUID16Element(childType, childPayload, out)
		off = next
	}
}

func parseSearchPattern(data []byte, offset int) (map[uint16]bool, int, bool) {
	typ, payload, next, ok := parseDE(data, offset)
	if !ok || typ != 6 {
		return nil, offset, false
	}
	uuids := make(map[uint16]bool)
	collectUUID16Element(typ, payload, &uuids)
	if len(uuids) == 0 {
		return nil, offset, false
	}
	return uuids, next, true
}

func parseAttributeRanges(data []byte, offset int) ([]sdpRange, int, bool) {
	typ, payload, next, ok := parseDE(data, offset)
	if !ok || typ != 6 {
		return nil, offset, false
	}
	var ranges []sdpRange
	for off := 0; off < len(payload); {
		childType, childPayload, childNext, childOK := parseDE(payload, off)
		if !childOK || childNext <= off || childType != 1 {
			return nil, offset, false
		}
		switch len(childPayload) {
		case 2:
			v := binary.BigEndian.Uint16(childPayload)
			ranges = append(ranges, sdpRange{v, v})
		case 4:
			first := binary.BigEndian.Uint16(childPayload[0:2])
			last := binary.BigEndian.Uint16(childPayload[2:4])
			if first > last {
				return nil, offset, false
			}
			ranges = append(ranges, sdpRange{first, last})
		default:
			return nil, offset, false
		}
		off = childNext
	}
	if len(ranges) == 0 {
		return nil, offset, false
	}
	return ranges, next, true
}

func parseContinuation(data []byte, offset int) (int, bool) {
	if offset >= len(data) {
		return 0, false
	}
	n := int(data[offset])
	offset++
	if n == 0 {
		return 0, offset == len(data)
	}
	if n != 2 || offset+2 != len(data) {
		return 0, false
	}
	return int(binary.BigEndian.Uint16(data[offset : offset+2])), true
}

func appendContinuation(params []byte, next int, total int) []byte {
	if next >= total {
		return append(params, 0)
	}
	return append(params, 2, byte(next>>8), byte(next))
}

func matchesRecord(r sdpRecord, pattern map[uint16]bool) bool {
	for u := range pattern {
		if !r.UUIDs[u] {
			return false
		}
	}
	return true
}

func attributeRequested(id uint16, ranges []sdpRange) bool {
	for _, r := range ranges {
		if id >= r.First && id <= r.Last {
			return true
		}
	}
	return false
}

func encodeAttributeList(r sdpRecord, ranges []sdpRange) []byte {
	items := make([][]byte, 0, len(r.Attributes))
	for _, a := range r.Attributes {
		if attributeRequested(a.ID, ranges) {
			items = append(items, attr(a.ID, a.Value))
		}
	}
	return deSeq(items...)
}

func findRecord(records []sdpRecord, handle uint32) (sdpRecord, bool) {
	for _, r := range records {
		if r.Handle == handle {
			return r, true
		}
	}
	return sdpRecord{}, false
}

func fragmentBytes(all []byte, offset int, maximum int) ([]byte, int, bool) {
	if offset < 0 || offset > len(all) || maximum <= 0 {
		return nil, offset, false
	}
	end := offset + maximum
	if end > len(all) {
		end = len(all)
	}
	return all[offset:end], end, true
}

func handleSDP(packet []byte, a Accessory) []byte {
	log.Printf("SDP[%s] RX len=%d hex=% X", a.Name, len(packet), packet)
	if len(packet) < 5 {
		return nil
	}
	pdu := packet[0]
	tid := binary.BigEndian.Uint16(packet[1:3])
	paramLen := int(binary.BigEndian.Uint16(packet[3:5]))
	if paramLen != len(packet)-5 {
		return sdpError(tid, sdpErrInvalidSyntax)
	}
	params := packet[5:]
	records := sdpRecords(a)

	switch pdu {
	case sdpPDUServiceSearchRequest:
		pattern, off, ok := parseSearchPattern(params, 0)
		if !ok || off+2 > len(params) {
			return sdpError(tid, sdpErrInvalidSyntax)
		}
		maxCount := int(binary.BigEndian.Uint16(params[off : off+2]))
		off += 2
		start, ok := parseContinuation(params, off)
		if !ok || maxCount <= 0 {
			return sdpError(tid, sdpErrInvalidSyntax)
		}
		var handles []uint32
		for _, r := range records {
			if matchesRecord(r, pattern) {
				handles = append(handles, r.Handle)
			}
		}
		if start > len(handles) {
			return sdpError(tid, sdpErrInvalidSyntax)
		}
		end := start + maxCount
		if end > len(handles) {
			end = len(handles)
		}
		out := make([]byte, 4, 4+(end-start)*4+3)
		binary.BigEndian.PutUint16(out[0:2], uint16(len(handles)))
		binary.BigEndian.PutUint16(out[2:4], uint16(end-start))
		for _, h := range handles[start:end] {
			var b [4]byte
			binary.BigEndian.PutUint32(b[:], h)
			out = append(out, b[:]...)
		}
		out = appendContinuation(out, end, len(handles))
		return sdpPacket(sdpPDUServiceSearchResponse, tid, out)

	case sdpPDUServiceAttributeRequest:
		if len(params) < 6 {
			return sdpError(tid, sdpErrInvalidSyntax)
		}
		handle := binary.BigEndian.Uint32(params[0:4])
		maximum := int(binary.BigEndian.Uint16(params[4:6]))
		ranges, off, ok := parseAttributeRanges(params, 6)
		if !ok {
			return sdpError(tid, sdpErrInvalidSyntax)
		}
		start, ok := parseContinuation(params, off)
		if !ok {
			return sdpError(tid, sdpErrInvalidSyntax)
		}
		r, found := findRecord(records, handle)
		if !found {
			return sdpError(tid, sdpErrInvalidRecordHandle)
		}
		all := encodeAttributeList(r, ranges)
		fragment, next, ok := fragmentBytes(all, start, maximum)
		if !ok {
			return sdpError(tid, sdpErrInvalidSyntax)
		}
		out := make([]byte, 2, 2+len(fragment)+3)
		binary.BigEndian.PutUint16(out[0:2], uint16(len(fragment)))
		out = append(out, fragment...)
		out = appendContinuation(out, next, len(all))
		return sdpPacket(sdpPDUServiceAttributeResponse, tid, out)

	case sdpPDUServiceSearchAttributeRequest:
		pattern, off, ok := parseSearchPattern(params, 0)
		if !ok || off+2 > len(params) {
			return sdpError(tid, sdpErrInvalidSyntax)
		}
		maximum := int(binary.BigEndian.Uint16(params[off : off+2]))
		off += 2
		ranges, off, ok := parseAttributeRanges(params, off)
		if !ok {
			return sdpError(tid, sdpErrInvalidSyntax)
		}
		start, ok := parseContinuation(params, off)
		if !ok {
			return sdpError(tid, sdpErrInvalidSyntax)
		}
		var lists [][]byte
		for _, r := range records {
			if matchesRecord(r, pattern) {
				lists = append(lists, encodeAttributeList(r, ranges))
			}
		}
		all := deSeq(lists...)
		fragment, next, ok := fragmentBytes(all, start, maximum)
		if !ok {
			return sdpError(tid, sdpErrInvalidSyntax)
		}
		out := make([]byte, 2, 2+len(fragment)+3)
		binary.BigEndian.PutUint16(out[0:2], uint16(len(fragment)))
		out = append(out, fragment...)
		out = appendContinuation(out, next, len(all))
		return sdpPacket(sdpPDUServiceSearchAttributeResponse, tid, out)
	}
	return sdpError(tid, sdpErrInvalidSyntax)
}

func sdpError(tid uint16, code uint16) []byte {
	return sdpPacket(sdpPDUErrorResponse, tid, []byte{byte(code >> 8), byte(code)})
}

func sdpPacket(pdu byte, tid uint16, params []byte) []byte {
	b := make([]byte, 5+len(params))
	b[0] = pdu
	binary.BigEndian.PutUint16(b[1:3], tid)
	binary.BigEndian.PutUint16(b[3:5], uint16(len(params)))
	copy(b[5:], params)
	return b
}
