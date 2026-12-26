package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestBroadcomBCM20702TestIdentityDescriptor(t *testing.T) {
	identity := broadcomBCM20702TestIdentity()
	descriptor := deviceDescriptorForIdentity(identity)
	if len(descriptor) != 18 || descriptor[0] != 18 || descriptor[1] != 1 {
		t.Fatalf("bad USB device descriptor length/header: % X", descriptor)
	}
	if got := uint16(descriptor[8]) | uint16(descriptor[9])<<8; got != 0x0A5C {
		t.Fatalf("VID=%04X, want Broadcom test VID 0A5C", got)
	}
	if got := uint16(descriptor[10]) | uint16(descriptor[11])<<8; got != 0x21E8 {
		t.Fatalf("PID=%04X, want BCM20702A1 test PID 21E8", got)
	}
	if !bytes.Equal(descriptor[4:7], []byte{0xFF, 0x01, 0x01}) {
		t.Fatalf("unexpected Bluetooth class tuple: % X", descriptor[4:7])
	}
	if got := getUSBDescriptorForIdentity(identity, "ignored controller label", "SERIAL", 3, 2, 3); !bytes.Equal(got, stringDescriptor("BCM920702 Bluetooth 4.0")) {
		t.Fatalf("unexpected Broadcom test product string: % X", got)
	}
}

func TestCSRUSBHCITestIdentityAndVersionManufacturer(t *testing.T) {
	identity := csrUSBHCITestIdentity()
	device := deviceDescriptorForIdentity(identity)
	if got := binary.LittleEndian.Uint16(device[8:10]); got != 0x0A12 {
		t.Fatalf("CSR test VID=%04X, want 0A12", got)
	}
	if got := binary.LittleEndian.Uint16(device[10:12]); got != 0x0001 {
		t.Fatalf("CSR test PID=%04X, want 0001", got)
	}
	if !bytes.Equal(device[4:7], []byte{0xE0, 0x01, 0x01}) {
		t.Fatalf("CSR HCI class tuple=% X, want E0 01 01", device[4:7])
	}
	var events [][]byte
	hci := NewHCIController("02:00:00:BA:00:11", "CSR test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	hci.SetCSRTestProfile(true)
	hci.HandleCommand([]byte{0x01, 0x10, 0x00}) // HCI_Read_Local_Version_Information
	if len(events) != 1 || len(events[0]) != 14 || events[0][0] != 0x0E || events[0][5] != 0 {
		t.Fatalf("invalid successful Read Local Version response: % X", events)
	}
	if got := binary.LittleEndian.Uint16(events[0][10:12]); got != 0x000A {
		t.Fatalf("CSR test manufacturer=%04X, want 000A", got)
	}
}

func TestInternalNameLEMetaResponsesMatchPublishedTrace(t *testing.T) {
	cases := []struct {
		name   string
		params []byte
		want   []byte
	}{
		{"enable-features", []byte{0x01, 0x01, 0x10, 0x04, 0x00}, []byte{0x0E, 0x05, 0x01, 0xE9, 0xFC, 0x00, 0x01}},
		{"reset-advertising-matching-rules", []byte{0x1E}, []byte{0x0E, 0x07, 0x01, 0xE9, 0xFC, 0x00, 0x1E, 0x64, 0x64}},
		{"add-matching-rule-unsupported", append([]byte{0x32, 0x02}, make([]byte, 52)...), []byte{0x0E, 0x05, 0x01, 0xE9, 0xFC, 0x11, 0x32}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var events [][]byte
			h := NewHCIController("02:00:00:BA:00:11", "Intel reference", t.TempDir(), false, nil,
				func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
			h.SetIntelTestProfile(true)
			h.SetInternalNameVSCProfile(true)
			command := append([]byte{0xE9, 0xFC, byte(len(tc.params))}, tc.params...)
			h.HandleCommand(command)
			if len(events) != 1 || !bytes.Equal(events[0], tc.want) {
				t.Fatalf("FCE9 response=% X, want % X", events, tc.want)
			}
		})
	}
}

func TestFCE9KnownRepliesStayScopedToInternalNameProfile(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "generic", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	h.SetIntelTestProfile(true)
	h.HandleCommand([]byte{0xE9, 0xFC, 0x01, 0x1E})
	want := []byte{0x0E, 0x04, 0x01, 0xE9, 0xFC, 0x01}
	if len(events) != 1 || !bytes.Equal(events[0], want) {
		t.Fatalf("unscoped FCE9 response=% X, want conservative Unknown HCI Command % X", events, want)
	}
}

func TestCSR8510ReferenceDescriptors(t *testing.T) {
	identity := csrUSBHCITestIdentity()
	if identity.VendorID != 0x0A12 || identity.ProductID != 0x0001 ||
		identity.BCDUSB != 0x0200 || identity.BCDDevice != 0x344C ||
		identity.ManufacturerIndex != 0 || identity.ProductIndex != 0 || identity.SerialIndex != 0 {
		t.Fatalf("CSR identity does not match the published reference dump: %+v", identity)
	}
	config := csr8510ReferenceConfiguration()
	if len(config) != 177 || binary.LittleEndian.Uint16(config[2:4]) != 177 ||
		config[4] != 2 || config[5] != 1 || config[7] != 0x80 || config[8] != 100 {
		t.Fatalf("CSR reference configuration header mismatch: len=%d bytes=% X", len(config), config[:9])
	}
	var currentInterface, currentAlt byte
	var hciEndpointOrder []byte
	scoEndpointOrder := map[byte][]byte{}
	scoPacketSizes := map[byte][]uint16{}
	for offset := 9; offset < len(config); {
		length := int(config[offset])
		if length < 2 || offset+length > len(config) {
			t.Fatalf("malformed CSR descriptor at offset %d length=%d", offset, length)
		}
		switch config[offset+1] {
		case 4:
			currentInterface, currentAlt = config[offset+2], config[offset+3]
		case 5:
			address := config[offset+2]
			if currentInterface == 0 {
				hciEndpointOrder = append(hciEndpointOrder, address)
			} else {
				scoEndpointOrder[currentAlt] = append(scoEndpointOrder[currentAlt], address)
				scoPacketSizes[currentAlt] = append(scoPacketSizes[currentAlt], binary.LittleEndian.Uint16(config[offset+4:offset+6]))
			}
		}
		offset += length
	}
	if !bytes.Equal(hciEndpointOrder, []byte{0x81, 0x02, 0x82}) {
		t.Fatalf("CSR HCI endpoint order=% X, want 81 02 82", hciEndpointOrder)
	}
	wantPackets := []uint16{0, 9, 17, 25, 33, 49}
	for alt, want := range wantPackets {
		gotPackets := scoPacketSizes[byte(alt)]
		if !bytes.Equal(scoEndpointOrder[byte(alt)], []byte{0x03, 0x83}) ||
			len(gotPackets) != 2 || gotPackets[0] != want || gotPackets[1] != want {
			t.Fatalf("CSR SCO alt %d endpoints/sizes=% X/%v, want 03 83/%d %d", alt, scoEndpointOrder[byte(alt)], gotPackets, want, want)
		}
	}
}

func TestBroadcomPublishedReferenceConfigurationTopology(t *testing.T) {
	config := broadcomBCM20702ReferenceConfiguration()
	if len(config) != 218 || int(binary.LittleEndian.Uint16(config[2:4])) != 218 {
		t.Fatalf("reference configuration length=%d/%d, want 218", len(config), binary.LittleEndian.Uint16(config[2:4]))
	}
	if config[4] != 4 || config[5] != 1 || config[7] != 0xE0 {
		t.Fatalf("unexpected reference config header: interfaces=%d value=%d attributes=%02X", config[4], config[5], config[7])
	}
	interfaceSettings := map[[2]byte]byte{}
	endpoints := map[[2]byte][][]byte{}
	var current [2]byte
	for offset := 9; offset < len(config); {
		length := int(config[offset])
		if length < 2 || offset+length > len(config) {
			t.Fatalf("malformed descriptor at offset %d length %d", offset, length)
		}
		switch config[offset+1] {
		case 4:
			current = [2]byte{config[offset+2], config[offset+3]}
			interfaceSettings[current] = config[offset+4]
		case 5:
			endpoints[current] = append(endpoints[current], append([]byte(nil), config[offset:offset+length]...))
		case 0x21:
			if config[offset] != 9 || current != [2]byte{3, 0} {
				t.Fatalf("unexpected DFU functional descriptor location/content: % X", config[offset:offset+length])
			}
		}
		offset += length
	}
	if len(interfaceSettings) != 9 { // HCI 0/0, SCO 1/0..5, diagnostic 2/0, DFU 3/0
		t.Fatalf("got %d interface alternate settings, want 9", len(interfaceSettings))
	}
	if !bytes.Equal(config[14:17], []byte{0xFF, 0x01, 0x01}) {
		t.Fatalf("HCI interface class tuple=% X, want FF 01 01", config[14:17])
	}
	for alt, size := range []uint16{0, 9, 17, 25, 33, 49} {
		key := [2]byte{1, byte(alt)}
		got := endpoints[key]
		if interfaceSettings[key] != 2 || len(got) != 2 {
			t.Fatalf("SCO alt %d endpoints=%d declared=%d, want 2", alt, len(got), interfaceSettings[key])
		}
		for _, ep := range got {
			if ep[3] != 1 || binary.LittleEndian.Uint16(ep[4:6]) != size || ep[6] != 1 {
				t.Fatalf("SCO alt %d endpoint invalid: % X", alt, ep)
			}
		}
	}
	if interfaceSettings[[2]byte{2, 0}] != 2 || len(endpoints[[2]byte{2, 0}]) != 2 {
		t.Fatal("vendor diagnostic interface does not have its two bulk endpoints")
	}
	if interfaceSettings[[2]byte{3, 0}] != 0 {
		t.Fatal("DFU interface unexpectedly declares endpoints")
	}
}

func TestBroadcomSpecClassProfileAddsIADAndAllBluetoothAlternates(t *testing.T) {
	config := broadcomBCM20702SpecConfigurationWithClass(0xE0, true)
	if int(binary.LittleEndian.Uint16(config[2:4])) != len(config) || config[4] != 4 {
		t.Fatalf("bad composite config header: len=%d total=%d interfaces=%d", len(config), binary.LittleEndian.Uint16(config[2:4]), config[4])
	}
	if !bytes.Equal(config[9:17], []byte{8, 0x0B, 0, 2, 0xE0, 1, 1, 0}) {
		t.Fatalf("missing Bluetooth IAD for composite function: % X", config[9:17])
	}
	var bluetoothInterfaces int
	for offset := 17; offset < len(config); {
		length := int(config[offset])
		if length < 2 || offset+length > len(config) {
			t.Fatalf("malformed descriptor at %d length=%d", offset, length)
		}
		if config[offset+1] == 4 && config[offset+2] < 2 {
			if !bytes.Equal(config[offset+5:offset+8], []byte{0xE0, 1, 1}) {
				t.Fatalf("Bluetooth interface %d class tuple=% X", config[offset+2], config[offset+5:offset+8])
			}
			bluetoothInterfaces++
		}
		offset += length
	}
	if bluetoothInterfaces != 8 { // HCI alt 0 + SCO alts 0..6
		t.Fatalf("found %d Bluetooth interface descriptors; want 8", bluetoothInterfaces)
	}
	var foundMSBC bool
	for offset := 17; offset < len(config); {
		length := int(config[offset])
		if config[offset+1] == 4 && config[offset+2] == 1 && config[offset+3] == 6 {
			if config[offset+4] != 2 || offset+23 > len(config) ||
				!bytes.Equal(config[offset+9:offset+16], []byte{7, 5, 0x83, 0x01, 63, 0, 1}) ||
				!bytes.Equal(config[offset+16:offset+23], []byte{7, 5, 0x03, 0x01, 63, 0, 1}) {
				t.Fatalf("invalid SCO alternate setting 6 descriptor at offset %d", offset)
			}
			foundMSBC = true
		}
		offset += length
	}
	if !foundMSBC {
		t.Fatal("missing SCO alternate setting 6 for 63-byte mSBC packets")
	}
}

func TestBroadcomMinimalHCIConfigurationHasOnlyBluetoothInterfaces(t *testing.T) {
	config := broadcomMinimalHCIConfiguration(64)
	if int(binary.LittleEndian.Uint16(config[2:4])) != len(config) || config[4] != 2 {
		t.Fatalf("bad minimal config header: len=%d total=%d interfaces=%d", len(config), binary.LittleEndian.Uint16(config[2:4]), config[4])
	}
	if captured := intel80870032ReferenceConfiguration(); !bytes.Equal(config, captured) {
		for i := 0; i < len(config) && i < len(captured); i++ {
			if config[i] != captured[i] {
				t.Fatalf("64-byte minimal config differs from captured host descriptor at byte %d: emulator=%02X host=%02X", i, config[i], captured[i])
			}
		}
		t.Fatalf("64-byte minimal config length=%d, captured host config length=%d", len(config), len(captured))
	}
	var interfaceCount int
	var scoAlts int
	var hciEndpointOrder []byte
	scoEndpointOrder := map[byte][]byte{}
	var currentInterface, currentAlt byte
	for offset := 9; offset < len(config); {
		length := int(config[offset])
		if length < 2 || offset+length > len(config) {
			t.Fatalf("malformed minimal descriptor at %d length=%d", offset, length)
		}
		switch config[offset+1] {
		case 0x0B:
			t.Fatal("minimal Bluetooth descriptor unexpectedly contains an IAD")
		case 4:
			interfaceCount++
			currentInterface, currentAlt = config[offset+2], config[offset+3]
			if config[offset+2] > 1 || !bytes.Equal(config[offset+5:offset+8], []byte{0xE0, 1, 1}) {
				t.Fatalf("unexpected interface descriptor: % X", config[offset:offset+length])
			}
			if config[offset+2] == 1 {
				scoAlts++
			}
		case 5:
			address := config[offset+2]
			if currentInterface == 0 {
				hciEndpointOrder = append(hciEndpointOrder, address)
			} else {
				scoEndpointOrder[currentAlt] = append(scoEndpointOrder[currentAlt], address)
			}
		}
		offset += length
	}
	if interfaceCount != 8 || scoAlts != 7 {
		t.Fatalf("minimal interface topology: descriptors=%d SCO alts=%d", interfaceCount, scoAlts)
	}
	if !bytes.Equal(hciEndpointOrder, []byte{0x81, 0x02, 0x82}) {
		t.Fatalf("HCI endpoint order=% X, want captured order 81 02 82", hciEndpointOrder)
	}
	if got := binary.LittleEndian.Uint16(config[22:24]); got != 64 {
		t.Fatalf("HCI event endpoint max packet=%d, want requested 64", got)
	}
	for alt := byte(0); alt <= 6; alt++ {
		if !bytes.Equal(scoEndpointOrder[alt], []byte{0x03, 0x83}) {
			t.Fatalf("SCO alt %d endpoint order=% X, want captured order 03 83", alt, scoEndpointOrder[alt])
		}
	}
	defaultPacketConfig := broadcomMinimalHCIConfiguration(16)
	if got := binary.LittleEndian.Uint16(defaultPacketConfig[22:24]); got != 16 {
		t.Fatalf("default event endpoint max packet=%d, want 16", got)
	}
}

func TestBroadcomVendorCommandsAreConsistentWithAdvertisedManufacturer(t *testing.T) {
	var events [][]byte
	hci := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	command := func(op uint16, params ...byte) {
		hci.HandleCommand(append([]byte{byte(op), byte(op >> 8), byte(len(params))}, params...))
	}
	command(0x1001)
	if got := binary.LittleEndian.Uint16(events[0][10:12]); got != 0x000F {
		t.Fatalf("generic Read Local Version manufacturer=%04X, want Broadcom 000F", got)
	}
	events = nil
	command(0xFC79)
	if len(events) != 1 || events[0][0] != 0x0E || events[0][5] != 0 || len(events[0])-5 != 7 {
		t.Fatalf("generic profile advertises Broadcom but did not answer FC79 successfully: % X", events)
	}
	if !bytes.Equal(events[0][6:], []byte{63, 0, 0, 0, 0, 0}) {
		t.Fatalf("generic FC79 response=% X, want BCM20702 compatibility fixture", events[0][6:])
	}

	hci.SetBroadcomTestProfile(true)
	events = nil
	pcm := []byte{1, 2, 3, 4, 5}
	command(0xFC1C, pcm...)
	command(0xFC1D)
	command(0xFC79)
	command(0xFC6E)
	command(0xFC5A)
	if len(events) != 5 {
		t.Fatalf("got %d command events, want 5", len(events))
	}
	if events[1][5] != 0 || !bytes.Equal(events[1][6:], pcm) {
		t.Fatalf("PCM parameter round-trip failed: % X", events[1])
	}
	if got := len(events[2]) - 5; got != 7 { // status + six bytes, per Linux btbcm length check
		t.Fatalf("FC79 response parameter length=%d, want 7", got)
	}
	if got := len(events[3]) - 5; got != 9 { // status + eight bytes
		t.Fatalf("FC6E response parameter length=%d, want 9", got)
	}
	if events[3][6] != 0x07 {
		t.Fatalf("FC6E BCM20702 feature byte=%02X, want observed value 07", events[3][6])
	}
	if got := len(events[4]) - 5; got != 5 { // status + four bytes
		t.Fatalf("FC5A response parameter length=%d, want 5", got)
	}
}

func TestBroadcomReadLocalFirmwareInfoModeResponse(t *testing.T) {
	tests := []struct {
		name   string
		params []byte
		want   []byte
	}{
		{"unknown command fallback for Apple-only query", []byte{0x04}, []byte{0x0E, 0x04, 0x01, 0xFE, 0xFC, 0x01}},
		{"unsupported selector", []byte{0x03}, []byte{0x0E, 0x04, 0x01, 0xFE, 0xFC, 0x01}},
		{"missing selector", nil, []byte{0x0E, 0x04, 0x01, 0xFE, 0xFC, 0x12}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var events [][]byte
			hci := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
				func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
			hci.HandleCommand(append([]byte{0xFE, 0xFC, byte(len(tt.params))}, tt.params...))
			if len(events) != 1 || !bytes.Equal(events[0], tt.want) {
				t.Fatalf("FCFE response=% X, want % X", events, tt.want)
			}
		})
	}
}

func TestBroadcomReadLocalFirmwareInfoResponseOverride(t *testing.T) {
	t.Setenv("VCOM_BROADCOM_FCFE_RET_HEX", "00:04:00")
	var events [][]byte
	hci := NewHCIController("02:00:00:BA:00:11", "test", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	hci.HandleCommand([]byte{0xFE, 0xFC, 0x01, 0x04})
	want := []byte{0x0E, 0x06, 0x01, 0xFE, 0xFC, 0x00, 0x04, 0x00}
	if len(events) != 1 || !bytes.Equal(events[0], want) {
		t.Fatalf("FCFE override response=% X, want % X", events, want)
	}
}
