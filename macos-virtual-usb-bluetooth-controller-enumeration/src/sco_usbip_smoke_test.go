package main

import (
	"encoding/binary"
	"errors"
	"strings"
	"testing"
)

func smokeSerializedACL(handle, cid uint16, payload []byte) []byte {
	l2cap := make([]byte, 4+len(payload))
	binary.LittleEndian.PutUint16(l2cap[0:2], uint16(len(payload)))
	binary.LittleEndian.PutUint16(l2cap[2:4], cid)
	copy(l2cap[4:], payload)
	acl := make([]byte, 4+len(l2cap))
	binary.LittleEndian.PutUint16(acl[0:2], handle|0x2000)
	binary.LittleEndian.PutUint16(acl[2:4], uint16(len(l2cap)))
	copy(acl[4:], l2cap)
	return append([]byte{0x02}, acl...)
}

func TestUSBIPHFPServiceLevelSmokeReportsRFCOMMRejection(t *testing.T) {
	response := make([]byte, 8)
	binary.LittleEndian.PutUint16(response[0:2], 0x0040)
	binary.LittleEndian.PutUint16(response[2:4], 0x0041)
	binary.LittleEndian.PutUint16(response[4:6], 2) // PSM not supported.
	packets := [][]byte{smokeSerializedACL(0x000b, l2capCIDSignaling, sigPacket(0x03, 0x31, response))}
	readHCI := func() ([]byte, error) {
		if len(packets) == 0 {
			return nil, errors.New("mock peer has no more packets")
		}
		packet := packets[0]
		packets = packets[1:]
		return packet, nil
	}
	transfer := func(uint32, uint32, [8]byte, []byte, uint32) ([]byte, error) { return nil, nil }
	err := runUSBIPHFPServiceLevelSmoke(transfer, readHCI, 0x000b)
	if err == nil || !strings.Contains(err.Error(), "RFCOMM L2CAP connection rejected") {
		t.Fatalf("RFCOMM rejection error = %v", err)
	}
}

func TestUSBIPHFPServiceLevelSmokeNamesMissingHFPCommand(t *testing.T) {
	connection := make([]byte, 8)
	binary.LittleEndian.PutUint16(connection[0:2], 0x0040)
	binary.LittleEndian.PutUint16(connection[2:4], 0x0041)
	configRequest := make([]byte, 4)
	binary.LittleEndian.PutUint16(configRequest[0:2], 0x0041)
	configResponse := make([]byte, 6)
	binary.LittleEndian.PutUint16(configResponse[0:2], 0x0041)
	packets := [][]byte{
		smokeSerializedACL(0x000b, l2capCIDSignaling, sigPacket(0x03, 0x31, connection)),
		smokeSerializedACL(0x000b, l2capCIDSignaling, sigPacket(0x04, 0x41, configRequest)),
		smokeSerializedACL(0x000b, l2capCIDSignaling, sigPacket(0x05, 0x32, configResponse)),
		smokeSerializedACL(0x000b, 0x0041, rfcommFrame(0, 0x73, nil)),
		smokeSerializedACL(0x000b, 0x0041, rfcommFrame(0, 0xef, []byte{0x81, 0x11, 0x03})),
		smokeSerializedACL(0x000b, 0x0041, rfcommFrame(0, 0xef, []byte{0xE3, 0x05, 0x0F, 0x8D})),
		smokeSerializedACL(0x000b, 0x0041, rfcommFrame(3, 0xef, []byte("AT+BRSF=0\r"))),
	}
	readHCI := func() ([]byte, error) {
		if len(packets) == 0 {
			return nil, errors.New("mock peer withheld AT+CIND=?")
		}
		packet := packets[0]
		packets = packets[1:]
		return packet, nil
	}
	transfer := func(uint32, uint32, [8]byte, []byte, uint32) ([]byte, error) { return nil, nil }
	err := runUSBIPHFPServiceLevelSmoke(transfer, readHCI, 0x000b)
	if err == nil || !strings.Contains(err.Error(), "wait for AT+CIND=? after HFP response") {
		t.Fatalf("missing HFP command error = %v", err)
	}
}
