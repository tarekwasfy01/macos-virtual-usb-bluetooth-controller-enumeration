package main

import (
	"encoding/binary"
	"fmt"
)

func testSDPRequest(pdu byte, tid uint16, params []byte) []byte {
	return sdpPacket(pdu, tid, params)
}

func runSelfTest() error {
	dd := deviceDescriptor(usbProductA)
	if len(dd) != 18 || dd[1] != 1 || dd[4] != 0xE0 || dd[5] != 0x01 || dd[6] != 0x01 {
		return fmt.Errorf("invalid Bluetooth USB device descriptor")
	}
	cfg := configurationDescriptor()
	if len(cfg) < 100 || int(binary.LittleEndian.Uint16(cfg[2:4])) != len(cfg) {
		return fmt.Errorf("invalid configuration descriptor length")
	}
	bulkAlt := false
	bulkEndpoints := 0
	for offset := 9; offset+2 <= len(cfg); {
		size := int(cfg[offset])
		if size < 2 || offset+size > len(cfg) {
			return fmt.Errorf("invalid descriptor while checking bulk serialization")
		}
		if cfg[offset+1] == 4 && size == 9 {
			bulkAlt = cfg[offset+2] == 0 && cfg[offset+3] == 1 && cfg[offset+4] == 2
		}
		if cfg[offset+1] == 5 && bulkAlt && size >= 7 && cfg[offset+3] == 2 {
			bulkEndpoints++
		}
		offset += size
	}
	if bulkEndpoints != 2 {
		return fmt.Errorf("bulk serialization alternate setting must expose two bulk endpoints")
	}

	a := NewAccessory("02:00:00:CA:00:11", "Virtual Bluetooth Audio Cable A", 1)

	// Search for Audio Sink. Only the A2DP record may be returned.
	searchParams := append(deSeq(deUUID16(0x110B)), 0x00, 0x10, 0x00)
	searchResp := handleSDP(testSDPRequest(sdpPDUServiceSearchRequest, 0x1234, searchParams), a)
	if len(searchResp) < 14 || searchResp[0] != sdpPDUServiceSearchResponse || binary.BigEndian.Uint16(searchResp[1:3]) != 0x1234 {
		return fmt.Errorf("invalid SDP ServiceSearchResponse")
	}
	if binary.BigEndian.Uint16(searchResp[5:7]) != 1 || binary.BigEndian.Uint16(searchResp[7:9]) != 1 {
		return fmt.Errorf("SDP Audio Sink search did not return exactly one record")
	}
	a2dpHandle := binary.BigEndian.Uint32(searchResp[9:13])

	// Fetch all attributes for exactly that handle.
	attrParams := make([]byte, 0, 32)
	var handleBytes [4]byte
	binary.BigEndian.PutUint32(handleBytes[:], a2dpHandle)
	attrParams = append(attrParams, handleBytes[:]...)
	attrParams = append(attrParams, 0x02, 0x00)
	attrParams = append(attrParams, deSeq(deUint32(0x0000FFFF))...)
	attrParams = append(attrParams, 0)
	attrResp := handleSDP(testSDPRequest(sdpPDUServiceAttributeRequest, 0x2234, attrParams), a)
	if len(attrResp) < 12 || attrResp[0] != sdpPDUServiceAttributeResponse {
		return fmt.Errorf("invalid SDP ServiceAttributeResponse")
	}
	attrBytes := int(binary.BigEndian.Uint16(attrResp[5:7]))
	if 7+attrBytes >= len(attrResp) {
		return fmt.Errorf("invalid SDP attribute byte count")
	}
	uuids := make(map[uint16]bool)
	collectUUID16(attrResp[7:7+attrBytes], &uuids)
	if !uuids[0x110B] || !uuids[0x110D] || uuids[0x111E] {
		return fmt.Errorf("A2DP record contains wrong service UUIDs")
	}

	// The virtual accessory is the Hands-Free unit; macOS is the Audio
	// Gateway. Search and validate the advertised HF service UUID.
	ssaParams := append(deSeq(deUUID16(0x111E)), 0x02, 0x00)
	ssaParams = append(ssaParams, deSeq(deUint32(0x0000FFFF))...)
	ssaParams = append(ssaParams, 0)
	ssaResp := handleSDP(testSDPRequest(sdpPDUServiceSearchAttributeRequest, 0x3234, ssaParams), a)
	if len(ssaResp) < 12 || ssaResp[0] != sdpPDUServiceSearchAttributeResponse {
		return fmt.Errorf("invalid SDP ServiceSearchAttributeResponse")
	}
	ssaBytes := int(binary.BigEndian.Uint16(ssaResp[5:7]))
	if 7+ssaBytes >= len(ssaResp) {
		return fmt.Errorf("invalid SDP search-attribute byte count")
	}
	uuids = make(map[uint16]bool)
	collectUUID16(ssaResp[7:7+ssaBytes], &uuids)
	if !uuids[0x111E] || uuids[0x111F] || !uuids[0x0003] || uuids[0x110B] {
		return fmt.Errorf("HFP Hands-Free record contains wrong service UUIDs")
	}

	events := make(chan []byte, 8)
	h := NewHCIController("02:00:00:BA:00:11", "test", ".", false, []Accessory{a}, func(p []byte) { events <- p }, func([]byte) {}, func([]byte) {})
	h.HandleCommand([]byte{0x09, 0x10, 0}) // Read BD_ADDR
	e := <-events
	if len(e) < 12 || e[0] != 0x0E {
		return fmt.Errorf("invalid HCI command complete event")
	}
	h.HandleCommand([]byte{0x23, 0x0C, 0}) // Read Class of Device
	e = <-events
	if len(e) != 9 || e[0] != 0x0E {
		return fmt.Errorf("invalid HCI Read Class of Device reply")
	}

	// Extended Inquiry Result must contain Num_Responses before BD_ADDR.
	inq := make(chan []byte, 8)
	hi := NewHCIController("02:00:00:BA:00:11", "test", ".", false, []Accessory{a}, func(p []byte) { inq <- p }, func([]byte) {}, func([]byte) {})
	// Extended Inquiry Result is event 0x2F, above the reset-default mask.
	// Enable it as a real host does before expecting the asynchronous result.
	eventMask := defaultHCIEventMask()
	inqResultBit := uint16(0x2F - 1)
	eventMask[inqResultBit/8] |= 1 << (inqResultBit % 8)
	setMask := append([]byte{0x01, 0x0C, 0x08}, eventMask[:]...)
	hi.HandleCommand(setMask)
	<-inq // Set Event Mask Command Complete.
	hi.HandleCommand([]byte{0x01, 0x04, 5, 0x33, 0x8B, 0x9E, 0x08, 0x00})
	<-inq // Command Status
	ie := <-inq
	if len(ie) < 3 || ie[0] != 0x2F || ie[2] != 1 {
		return fmt.Errorf("invalid Extended Inquiry Result Num_Responses")
	}

	frame := rfcommFrame(2, 0xEF, []byte("AT+BRSF=0\r"))
	if len(frame) < 6 {
		return fmt.Errorf("invalid RFCOMM frame")
	}

	// Stage 0.8 profile matrix.
	spk := NewAccessoryTyped("02:00:00:CA:00:12", "Speaker", 2, DeviceAudioSpeaker)
	if len(sdpRecords(spk)) != 2 || len(accessoryServiceUUIDs(spk)) != 2 {
		return fmt.Errorf("A2DP-only profile matrix is invalid")
	}
	hf := NewAccessoryTyped("02:00:00:CA:00:13", "Hands-Free", 3, DeviceAudioHandsFree)
	if len(sdpRecords(hf)) != 2 || len(accessoryServiceUUIDs(hf)) != 2 {
		return fmt.Errorf("HFP-only profile matrix is invalid")
	}
	kbd := NewAccessoryTyped("02:00:00:CA:00:14", "Keyboard", 4, DeviceKeyboard)
	if len(hidReportDescriptor(kbd.Kind)) == 0 || len(sdpRecords(kbd)) != 2 {
		return fmt.Errorf("Bluetooth HID keyboard profile is invalid")
	}
	if len(keyboardReport(0, 0x04, false)) != 8 || len(mouseReport(0, 1, -1, 0, false)) != 4 {
		return fmt.Errorf("Bluetooth HID report formatting is invalid")
	}
	return nil
}
