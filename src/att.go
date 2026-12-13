package main

import (
	"encoding/binary"
	"unicode/utf8"
)

const (
	l2capCIDATT   = 0x0004
	attDefaultMTU = 23
	attServerMTU  = 517
)

type attAttribute struct {
	handle uint16
	uuid   uint16
	value  []byte
}

type attPrepareWrite struct {
	handle uint16
	offset uint16
	value  []byte
}

func attDatabase(a Accessory, interval, latency, supervision uint16) []attAttribute {
	name := []byte(a.Name)
	if len(name) > 248 {
		name = name[:248]
	}
	preferred := make([]byte, 8)
	binary.LittleEndian.PutUint16(preferred[0:2], interval)
	binary.LittleEndian.PutUint16(preferred[2:4], interval)
	binary.LittleEndian.PutUint16(preferred[4:6], latency)
	binary.LittleEndian.PutUint16(preferred[6:8], supervision)
	return []attAttribute{
		{handle: 0x0001, uuid: 0x2800, value: []byte{0x00, 0x18}},                   // Generic Access service.
		{handle: 0x0002, uuid: 0x2803, value: []byte{0x0A, 0x03, 0x00, 0x00, 0x2A}}, // Device Name, read/write.
		{handle: 0x0003, uuid: 0x2A00, value: name},
		{handle: 0x0004, uuid: 0x2803, value: []byte{0x02, 0x05, 0x00, 0x04, 0x2A}}, // Preferred Connection Parameters, read.
		{handle: 0x0005, uuid: 0x2A04, value: preferred},
	}
}

// handleATTRequest is a deliberately small ATT server for the fixed LE ATT
// channel. It supports discovery and read procedures for the Generic Access
// service; it is not a full GATT database or an over-the-air BLE stack.
func handleATTRequest(pdu []byte, a Accessory, interval, latency, supervision uint16, deviceName *[]byte, prepareWrites *[]attPrepareWrite, mtu uint16) (response []byte, newMTU uint16) {
	newMTU = mtu
	if newMTU < attDefaultMTU || newMTU > attServerMTU {
		newMTU = attDefaultMTU
	}
	if deviceName == nil {
		name := []byte(a.Name)
		deviceName = &name
	}
	if prepareWrites == nil {
		queue := make([]attPrepareWrite, 0)
		prepareWrites = &queue
	}
	a.Name = string(*deviceName)
	db := attDatabase(a, interval, latency, supervision)
	errorResponse := func(request byte, handle uint16, code byte) ([]byte, uint16) {
		return []byte{0x01, request, byte(handle), byte(handle >> 8), code}, newMTU
	}
	if len(pdu) == 0 {
		return errorResponse(0, 0, 0x04) // Invalid PDU.
	}
	maxResponse := int(newMTU)
	if maxResponse < 1 {
		maxResponse = attDefaultMTU
	}
	switch pdu[0] {
	case 0x02: // Exchange MTU Request.
		if len(pdu) != 3 {
			return errorResponse(pdu[0], 0, 0x04)
		}
		clientMTU := binary.LittleEndian.Uint16(pdu[1:3])
		if clientMTU < attDefaultMTU {
			return errorResponse(pdu[0], 0, 0x04)
		}
		newMTU = clientMTU
		if newMTU > attServerMTU {
			newMTU = attServerMTU
		}
		return []byte{0x03, byte(attServerMTU & 0xFF), byte(attServerMTU >> 8)}, newMTU
	case 0x04: // Find Information Request.
		if len(pdu) != 5 {
			return errorResponse(pdu[0], 0, 0x04)
		}
		start, end := binary.LittleEndian.Uint16(pdu[1:3]), binary.LittleEndian.Uint16(pdu[3:5])
		if start == 0 || start > end {
			return errorResponse(pdu[0], start, 0x01)
		}
		entries := make([]byte, 0)
		format := byte(1) // 16-bit UUIDs.
		for _, attr := range db {
			if attr.handle < start || attr.handle > end {
				continue
			}
			entry := []byte{byte(attr.handle), byte(attr.handle >> 8), byte(attr.uuid), byte(attr.uuid >> 8)}
			if len(entries)+len(entry)+2 > maxResponse {
				break
			}
			entries = append(entries, entry...)
		}
		if len(entries) == 0 {
			return errorResponse(pdu[0], start, 0x0A) // Attribute Not Found.
		}
		return append([]byte{0x05, format}, entries...), newMTU
	case 0x08, 0x10: // Read By Type / Read By Group Type.
		if len(pdu) != 7 {
			return errorResponse(pdu[0], 0, 0x04)
		}
		start, end := binary.LittleEndian.Uint16(pdu[1:3]), binary.LittleEndian.Uint16(pdu[3:5])
		typ := binary.LittleEndian.Uint16(pdu[5:7])
		if start == 0 || start > end {
			return errorResponse(pdu[0], start, 0x01)
		}
		if pdu[0] == 0x10 && typ != 0x2800 {
			return errorResponse(pdu[0], start, 0x10) // Unsupported Group Type.
		}
		entries := make([]byte, 0)
		entryLength := 0
		for _, attr := range db {
			if attr.handle < start || attr.handle > end || attr.uuid != typ {
				continue
			}
			var entry []byte
			if pdu[0] == 0x10 {
				// The Generic Access service is a group from handles 1 through 5.
				entry = []byte{byte(attr.handle), byte(attr.handle >> 8), 0x05, 0x00}
				entry = append(entry, attr.value...)
			} else {
				entry = []byte{byte(attr.handle), byte(attr.handle >> 8)}
				entry = append(entry, attr.value...)
			}
			if entryLength == 0 {
				entryLength = len(entry)
			} else if len(entry) != entryLength {
				break
			}
			if len(entries)+len(entry)+2 > maxResponse {
				break
			}
			entries = append(entries, entry...)
		}
		if len(entries) == 0 {
			return errorResponse(pdu[0], start, 0x0A)
		}
		return append([]byte{pdu[0] + 1, byte(entryLength)}, entries...), newMTU
	case 0x0A, 0x0C: // Read / Read Blob Request.
		if (pdu[0] == 0x0A && len(pdu) != 3) || (pdu[0] == 0x0C && len(pdu) != 5) {
			return errorResponse(pdu[0], 0, 0x04)
		}
		handle := binary.LittleEndian.Uint16(pdu[1:3])
		var attr *attAttribute
		for i := range db {
			if db[i].handle == handle {
				attr = &db[i]
				break
			}
		}
		if attr == nil {
			return errorResponse(pdu[0], handle, 0x01)
		}
		if attr.uuid == 0x2800 || attr.uuid == 0x2803 {
			return errorResponse(pdu[0], handle, 0x02) // Read Not Permitted on declarations.
		}
		offset := uint16(0)
		responseOpcode := byte(0x0B)
		if pdu[0] == 0x0C {
			offset = binary.LittleEndian.Uint16(pdu[3:5])
			responseOpcode = 0x0D
		}
		if offset > uint16(len(attr.value)) {
			return errorResponse(pdu[0], handle, 0x07) // Invalid Offset.
		}
		value := attr.value[offset:]
		limit := maxResponse - 1
		if len(value) > limit {
			value = value[:limit]
		}
		return append([]byte{responseOpcode}, value...), newMTU
	case 0x0E: // Read Multiple Request.
		if len(pdu) < 5 || len(pdu)%2 != 1 {
			return errorResponse(pdu[0], 0, 0x04)
		}
		value := make([]byte, 0)
		for i := 1; i+1 < len(pdu); i += 2 {
			handle := binary.LittleEndian.Uint16(pdu[i : i+2])
			found := false
			for _, attr := range db {
				if attr.handle == handle && attr.uuid != 0x2800 && attr.uuid != 0x2803 {
					found = true
					n := len(attr.value)
					if n > maxResponse-1-len(value) {
						n = maxResponse - 1 - len(value)
					}
					value = append(value, attr.value[:n]...)
					break
				}
			}
			if !found {
				return errorResponse(pdu[0], handle, 0x01)
			}
			if len(value) == maxResponse-1 {
				break
			}
		}
		return append([]byte{0x0F}, value...), newMTU
	case 0x20: // Read Multiple Variable Request.
		if len(pdu) < 5 || len(pdu)%2 != 1 {
			return errorResponse(pdu[0], 0, 0x04)
		}
		value := []byte{0x21}
		for i := 1; i+1 < len(pdu); i += 2 {
			handle := binary.LittleEndian.Uint16(pdu[i : i+2])
			var attr *attAttribute
			for j := range db {
				if db[j].handle == handle {
					attr = &db[j]
					break
				}
			}
			if attr == nil {
				return errorResponse(pdu[0], handle, 0x01)
			}
			if attr.uuid == 0x2800 || attr.uuid == 0x2803 {
				return errorResponse(pdu[0], handle, 0x02)
			}
			remaining := maxResponse - len(value) - 2
			if remaining < 0 {
				break
			}
			readValue := attr.value
			if len(readValue) > remaining {
				readValue = readValue[:remaining]
			}
			value = append(value, byte(len(readValue)), byte(len(readValue)>>8))
			value = append(value, readValue...)
			if len(readValue) < len(attr.value) {
				break
			}
		}
		return value, newMTU
	case 0x12, 0x52: // Write Request / Write Command for the writable Device Name.
		if len(pdu) < 3 {
			if pdu[0] == 0x52 {
				return nil, newMTU
			}
			return errorResponse(pdu[0], 0, 0x04)
		}
		handle := binary.LittleEndian.Uint16(pdu[1:3])
		if handle != 0x0003 {
			if pdu[0] == 0x52 {
				return nil, newMTU
			}
			return errorResponse(pdu[0], handle, 0x03)
		}
		value := pdu[3:]
		if len(value) > 248 || len(pdu) > maxResponse || !utf8.Valid(value) {
			if pdu[0] == 0x52 {
				return nil, newMTU
			}
			if len(pdu) > maxResponse {
				return errorResponse(pdu[0], handle, 0x04)
			}
			return errorResponse(pdu[0], handle, 0x0D)
		}
		*deviceName = append((*deviceName)[:0], value...)
		if pdu[0] == 0x52 {
			return nil, newMTU
		}
		return []byte{0x13}, newMTU
	case 0x16: // Prepare Write Request for the Device Name.
		if len(pdu) < 5 {
			return errorResponse(pdu[0], 0, 0x04)
		}
		handle := binary.LittleEndian.Uint16(pdu[1:3])
		offset := binary.LittleEndian.Uint16(pdu[3:5])
		if handle != 0x0003 {
			return errorResponse(pdu[0], handle, 0x03)
		}
		if len(pdu) > maxResponse {
			return errorResponse(pdu[0], handle, 0x04)
		}
		if int(offset)+len(pdu)-5 > 248 {
			return errorResponse(pdu[0], handle, 0x0D)
		}
		expectedOffset := 0
		for _, queued := range *prepareWrites {
			if queued.handle != handle || int(queued.offset) != expectedOffset {
				return errorResponse(pdu[0], handle, 0x0E)
			}
			expectedOffset += len(queued.value)
		}
		if int(offset) != expectedOffset {
			return errorResponse(pdu[0], handle, 0x07)
		}
		if len(*prepareWrites) >= 64 {
			return errorResponse(pdu[0], handle, 0x09)
		}
		part := append([]byte(nil), pdu[5:]...)
		*prepareWrites = append(*prepareWrites, attPrepareWrite{handle: handle, offset: offset, value: part})
		return append([]byte{0x17}, pdu[1:]...), newMTU
	case 0x18: // Execute Write Request.
		if len(pdu) != 2 || pdu[1] > 1 {
			return errorResponse(pdu[0], 0, 0x04)
		}
		if pdu[1] == 0 {
			*prepareWrites = nil
			return []byte{0x19}, newMTU
		}
		value := make([]byte, 0)
		for _, queued := range *prepareWrites {
			if queued.handle != 0x0003 || int(queued.offset) != len(value) {
				*prepareWrites = nil
				return errorResponse(pdu[0], queued.handle, 0x0E)
			}
			value = append(value, queued.value...)
		}
		if !utf8.Valid(value) {
			*prepareWrites = nil
			return errorResponse(pdu[0], 0x0003, 0x13)
		}
		*deviceName = append((*deviceName)[:0], value...)
		*prepareWrites = nil
		return []byte{0x19}, newMTU
	case 0xD2: // Signed Write Command is ignored without a verified bond signature.
		return nil, newMTU
	default:
		return errorResponse(pdu[0], 0, 0x06) // Request Not Supported.
	}
}
