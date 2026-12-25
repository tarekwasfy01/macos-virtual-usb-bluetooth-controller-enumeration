package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"testing"
	"time"
)

func TestIntelReferenceCanExposeEmptyIdleSCOAlternate(t *testing.T) {
	d := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:CA:00:21", "", false, nil)
	d.intelReference = true
	before := d.configurationDescriptor()
	d.advertiseIdleSCO = false
	after := d.configurationDescriptor()
	idle := []byte{9, 4, 1, 0, 0, 0xe0, 1, 1, 0}
	if len(after) != len(before)-14 || int(binary.LittleEndian.Uint16(after[2:4])) != len(after) {
		t.Fatal("configuration must omit exactly two endpoint descriptors")
	}
	alt0 := bytes.Index(after, idle)
	active := []byte{9, 4, 1, 1, 2, 0xe0, 1, 1, 0}
	if alt0 < 0 || !bytes.HasPrefix(after[alt0+len(idle):], active) {
		t.Fatalf("idle SCO alternate is not empty or active alternate was removed: % X", after)
	}
}

func TestBluetoothUSBDescriptorTopology(t *testing.T) {
	device := deviceDescriptor(usbProductA)
	if got := device[4:7]; string(got) != string([]byte{0xE0, 0x01, 0x01}) {
		t.Fatalf("Bluetooth device class tuple = % X, want E0 01 01", got)
	}
	if device[7] != 64 || binary.LittleEndian.Uint16(device[2:4]) != 0x0200 {
		t.Fatalf("unexpected USB version/control max packet: bcdUSB=%04x EP0=%d", binary.LittleEndian.Uint16(device[2:4]), device[7])
	}

	config := configurationDescriptor()
	if len(config) != int(binary.LittleEndian.Uint16(config[2:4])) || config[4] != 2 || config[5] != 1 {
		t.Fatalf("invalid USB configuration header: len=%d total=%d interfaces=%d value=%d", len(config), binary.LittleEndian.Uint16(config[2:4]), config[4], config[5])
	}
	if config[7]&0x20 != 0 || config[7]&0x80 == 0 {
		t.Fatalf("configuration advertises unsupported remote wake or omits mandatory bit: bmAttributes=0x%02X", config[7])
	}
	if bytes.Contains(config, []byte{8, 0x0B, 0, 2, 0xE0, 0x01, 0x01, 0}) {
		t.Fatal("single-function Bluetooth controller should use the standard non-IAD profile")
	}
	type ifaceKey struct{ number, alternate byte }
	type endpoint struct {
		address, attributes byte
		packet              uint16
		interval            byte
	}
	interfaces := map[ifaceKey][]endpoint{}
	current := ifaceKey{}
	for offset := 9; offset < len(config); {
		length := int(config[offset])
		if length < 2 || offset+length > len(config) {
			t.Fatalf("invalid descriptor at byte %d (length %d)", offset, length)
		}
		switch config[offset+1] {
		case 4:
			if length != 9 {
				t.Fatalf("interface descriptor at %d has length %d", offset, length)
			}
			current = ifaceKey{config[offset+2], config[offset+3]}
			if _, exists := interfaces[current]; exists {
				t.Fatalf("duplicate interface setting %+v", current)
			}
			interfaces[current] = nil
			if config[offset+4] != 0 {
				// Store the declared endpoint count in a sentinel at the end below.
				interfaces[current] = append(interfaces[current], endpoint{address: 0xff, packet: uint16(config[offset+4])})
			}
		case 5:
			if length != 7 {
				t.Fatalf("unexpected endpoint descriptor length %d at %d", length, offset)
			}
			interfaces[current] = append(interfaces[current], endpoint{config[offset+2], config[offset+3], binary.LittleEndian.Uint16(config[offset+4 : offset+6]), config[offset+6]})
		}
		offset += length
	}
	if len(interfaces) != 9 {
		t.Fatalf("found %d interface alternate settings, want 9", len(interfaces))
	}
	check := func(key ifaceKey, want ...endpoint) {
		t.Helper()
		got := interfaces[key]
		declared := 0
		if len(got) > 0 && got[0].address == 0xff {
			declared = int(got[0].packet)
			got = got[1:]
		}
		if declared != len(want) || len(got) != len(want) {
			t.Fatalf("interface %d alt %d declares %d endpoints and has %d; want %d", key.number, key.alternate, declared, len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("interface %d alt %d endpoint %d = %+v, want %+v", key.number, key.alternate, i, got[i], want[i])
			}
		}
	}
	check(ifaceKey{0, 0}, endpoint{0x81, 0x03, 16, 1}, endpoint{0x82, 0x02, 512, 0}, endpoint{0x02, 0x02, 512, 0})
	check(ifaceKey{0, 1}, endpoint{0x82, 0x02, 512, 0}, endpoint{0x02, 0x02, 512, 0})
	check(ifaceKey{1, 0}, endpoint{0x83, 0x01, 0, 1}, endpoint{0x03, 0x01, 0, 1})
	for alternate, packetSize := range []uint16{9, 17, 25, 33, 49, 63} {
		alt := byte(alternate + 1)
		check(ifaceKey{1, alt}, endpoint{0x83, 0x01, packetSize, 4}, endpoint{0x03, 0x01, packetSize, 4})
	}
}

func TestFullSpeedBluetoothUSBDescriptorsUseLegalBulkPacketSizes(t *testing.T) {
	config := configurationDescriptorForSpeed(2)
	if len(config) != int(binary.LittleEndian.Uint16(config[2:4])) {
		t.Fatalf("full-speed configuration length mismatch: actual=%d declared=%d", len(config), binary.LittleEndian.Uint16(config[2:4]))
	}
	bulkEndpoints := 0
	isoEndpoints := 0
	for offset := 9; offset < len(config); {
		length := int(config[offset])
		if length < 2 || offset+length > len(config) {
			t.Fatalf("invalid descriptor at byte %d (length %d)", offset, length)
		}
		if config[offset+1] == 5 {
			attributes := config[offset+3] & 0x03
			packet := binary.LittleEndian.Uint16(config[offset+4:offset+6]) & 0x07ff
			switch attributes {
			case 2:
				bulkEndpoints++
				if packet != 64 {
					t.Fatalf("full-speed bulk endpoint packet size=%d, want 64", packet)
				}
			case 1:
				isoEndpoints++
				if packet > 1023 {
					t.Fatalf("illegal full-speed isochronous packet size=%d", packet)
				}
				if packet == 0 && (config[offset+6] != 1) {
					t.Fatalf("zero-bandwidth full-speed isochronous endpoint bInterval=%d, want 1", config[offset+6])
				}
				if packet > 0 && config[offset+6] != 1 {
					t.Fatalf("full-speed isochronous bInterval=%d, want 1", config[offset+6])
				}
			}
		}
		offset += length
	}
	if bulkEndpoints != 4 || isoEndpoints != 14 {
		t.Fatalf("full-speed configuration endpoint counts: bulk=%d isochronous=%d, want 4 and 14 including two zero-bandwidth endpoints", bulkEndpoints, isoEndpoints)
	}
}

func TestBluetoothCompositeAndOmittedIdleSCOProfilesAreDistinct(t *testing.T) {
	standard := configurationDescriptorForSpeed(2)
	composite := configurationDescriptorWithOptions(2, true, true)
	omitted := configurationDescriptorWithOptions(2, false, false)
	iad := []byte{8, 0x0B, 0, 2, 0xE0, 0x01, 0x01, 0}
	if bytes.Contains(standard, iad) || !bytes.Contains(composite, iad) {
		t.Fatal("standard/composite profiles do not differ by IAD as expected")
	}
	if len(standard) == len(omitted) || bytes.Contains(omitted, []byte{7, 5, 0x83, 0x01, 0, 0, 1}) {
		t.Fatal("omitted-idle-SCO profile still advertises a zero-bandwidth endpoint")
	}
}

func TestBluetoothHCIEventEndpointPacketSizeDiagnosticProfiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		size uint16
	}{
		{name: "standard", size: 16},
		{name: "intel-reference", size: 64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := configurationDescriptorWithEventPacketSize(2, true, false, tc.size)
			found := false
			for offset := 9; offset < len(config); {
				length := int(config[offset])
				if length < 2 || offset+length > len(config) {
					t.Fatalf("invalid descriptor at byte %d (length %d)", offset, length)
				}
				if length == 7 && config[offset+1] == 5 && config[offset+2] == 0x81 {
					got := binary.LittleEndian.Uint16(config[offset+4 : offset+6])
					if got != tc.size {
						t.Fatalf("HCI event endpoint packet size=%d, want %d", got, tc.size)
					}
					found = true
					break
				}
				offset += length
			}
			if !found {
				t.Fatal("HCI event endpoint 0x81 not found")
			}
		})
	}
}

func TestDiagnosticSCOBulkSpoofChangesOnlyActiveInterfaceOneEndpoints(t *testing.T) {
	original := configurationDescriptorWithEventPacketSize(2, true, false, 64)
	spoofed := diagnosticSCOAsBulk(original)
	var iface, alt byte
	seenActiveSCO := 0
	for offset := 9; offset < len(spoofed); {
		length := int(spoofed[offset])
		if length < 2 || offset+length > len(spoofed) {
			t.Fatalf("invalid descriptor at byte %d (length %d)", offset, length)
		}
		if spoofed[offset+1] == 4 && length >= 9 {
			iface, alt = spoofed[offset+2], spoofed[offset+3]
		}
		if spoofed[offset+1] == 5 && length >= 7 && iface == 1 {
			if alt == 0 {
				if spoofed[offset+3]&0x03 != 1 {
					t.Fatal("idle SCO alternate setting must remain isochronous")
				}
			} else {
				seenActiveSCO++
				if spoofed[offset+3]&0x03 != 2 || binary.LittleEndian.Uint16(spoofed[offset+4:offset+6]) != 64 || spoofed[offset+6] != 0 {
					t.Fatalf("active SCO endpoint alt %d was not converted to legal full-speed bulk: attrs=%02X packet=%d interval=%d", alt, spoofed[offset+3], binary.LittleEndian.Uint16(spoofed[offset+4:offset+6]), spoofed[offset+6])
				}
			}
		}
		if spoofed[offset+1] == 5 && length >= 7 && iface == 0 && !bytes.Equal(spoofed[offset:offset+length], original[offset:offset+length]) {
			t.Fatal("SCO diagnostic altered an interface-0 HCI endpoint")
		}
		offset += length
	}
	if seenActiveSCO != 12 {
		t.Fatalf("converted active SCO endpoints=%d, want 12", seenActiveSCO)
	}
	if got := int(binary.LittleEndian.Uint16(spoofed[2:4])); got != len(spoofed) {
		t.Fatalf("configuration total length=%d, actual=%d", got, len(spoofed))
	}
}

func TestOmittedHCIBulkSerializationAlternateIsValidDiagnosticProfile(t *testing.T) {
	config := configurationDescriptorWithOptionsAndEventPacketSize(2, true, false, 64, false)
	if got := int(binary.LittleEndian.Uint16(config[2:4])); got != len(config) {
		t.Fatalf("configuration total length=%d, actual=%d", got, len(config))
	}
	var interfaceZeroAlt0, interfaceZeroAlt1 bool
	for offset := 9; offset < len(config); {
		length := int(config[offset])
		if length < 2 || offset+length > len(config) {
			t.Fatalf("invalid descriptor at byte %d (length %d)", offset, length)
		}
		if length == 9 && config[offset+1] == 4 && config[offset+2] == 0 {
			switch config[offset+3] {
			case 0:
				interfaceZeroAlt0 = config[offset+4] == 3
			case 1:
				interfaceZeroAlt1 = true
			}
		}
		offset += length
	}
	if !interfaceZeroAlt0 || interfaceZeroAlt1 {
		t.Fatalf("HCI interface alt settings: alt0=%t alt1=%t; want only conventional alt0", interfaceZeroAlt0, interfaceZeroAlt1)
	}
}

func TestIntelLikeUSBDeviceMetadataDiagnosticProfile(t *testing.T) {
	identity := genericUSBIdentity(usbProductA)
	identity.BCDUSB = 0x0201
	identity.BCDDevice = 0
	identity.ManufacturerIndex = 0
	identity.ProductIndex = 0
	identity.SerialIndex = 0
	descriptor := deviceDescriptorForIdentity(identity)
	if got := binary.LittleEndian.Uint16(descriptor[2:4]); got != 0x0201 {
		t.Fatalf("bcdUSB=%04X, want Intel reference value 0201", got)
	}
	if got := binary.LittleEndian.Uint16(descriptor[12:14]); got != 0 {
		t.Fatalf("bcdDevice=%04X, want Intel reference value 0000", got)
	}
	if !bytes.Equal(descriptor[14:17], []byte{0, 0, 0}) {
		t.Fatalf("string descriptor indices=% X, want no device strings", descriptor[14:17])
	}
	if got := getUSBDescriptorForIdentity(identity, "ignored", "ignored", 3, 1, 2); got != nil {
		t.Fatalf("manufacturer string should be absent, got % X", got)
	}
}

func TestIntel80870032IdentityCloneIsLocalOnlyShape(t *testing.T) {
	identity := intel80870032TestIdentity()
	if identity.VendorID != 0x8087 || identity.ProductID != 0x0032 ||
		identity.BCDUSB != 0x0201 || identity.BCDDevice != 0 ||
		identity.DeviceClass != 0xE0 || identity.DeviceSubClass != 1 || identity.DeviceProtocol != 1 ||
		identity.ManufacturerIndex != 0 || identity.ProductIndex != 0 || identity.SerialIndex != 0 {
		t.Fatalf("Intel local test identity does not match the captured USB descriptor: %+v", identity)
	}
	descriptor := deviceDescriptorForIdentity(identity)
	if got := binary.LittleEndian.Uint16(descriptor[8:10]); got != 0x8087 {
		t.Fatalf("idVendor=%04X, want 8087", got)
	}
	if got := binary.LittleEndian.Uint16(descriptor[10:12]); got != 0x0032 {
		t.Fatalf("idProduct=%04X, want 0032", got)
	}
	config := configurationDescriptorWithOptionsAndEventPacketSize(2, true, false, 64, false)
	if got := int(binary.LittleEndian.Uint16(config[2:4])); got != len(config) {
		t.Fatalf("configuration total length=%d, actual=%d", got, len(config))
	}
	if bytes.Contains(config, []byte{9, 4, 0, 1, 2, 0xE0, 0x01, 0x01, 0}) {
		t.Fatal("Intel descriptor clone unexpectedly contains the optional HCI alt setting")
	}
	if !bytes.Contains(config, []byte{7, 5, 0x81, 0x03, 64, 0, 1}) ||
		!bytes.Contains(config, []byte{7, 5, 0x02, 0x02, 64, 0, 0}) ||
		!bytes.Contains(config, []byte{7, 5, 0x82, 0x02, 64, 0, 0}) {
		t.Fatal("Intel descriptor clone does not contain its captured event/ACL endpoint tuple")
	}
}

func TestIntelReferenceBOSDescriptorMatchesCapture(t *testing.T) {
	bos := intelReferenceBOSDescriptor()
	want := []byte{5, 0x0F, 0x0C, 0, 1, 7, 0x10, 2, 0x0E, 4, 0, 0}
	if !bytes.Equal(bos, want) {
		t.Fatalf("Intel reference BOS = % X, want captured descriptor % X", bos, want)
	}
}

func TestIntelReferenceDescriptorRequestsMatchSavedCapture(t *testing.T) {
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:BA:00:11", t.TempDir(), false, nil)
	device.identity = intel80870032TestIdentity()
	device.intelReference = true
	device.omitBulkSerializationAlt = true

	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()
	session := &usbSession{conn: serverConn, device: device}
	getDescriptor := func(value, length uint16) ([]byte, int32) {
		t.Helper()
		req := &submitRequest{
			Basic:                usbipBasic{Command: usbipCmdSubmit, SeqNum: 1, Direction: usbipDirIn, Endpoint: 0},
			TransferBufferLength: uint32(length),
			Setup:                [8]byte{0x80, 0x06, byte(value), byte(value >> 8), 0, 0, byte(length), byte(length >> 8)},
		}
		done := make(chan error, 1)
		go func() { done <- session.handleControl(req) }()
		header := make([]byte, 48)
		if _, err := io.ReadFull(clientConn, header); err != nil {
			t.Fatalf("read GET_DESCRIPTOR reply header: %v", err)
		}
		if got := binary.BigEndian.Uint32(header[0:4]); got != usbipRetSubmit {
			t.Fatalf("reply command=0x%08X, want RET_SUBMIT", got)
		}
		status := int32(binary.BigEndian.Uint32(header[20:24]))
		n := binary.BigEndian.Uint32(header[24:28])
		payload := make([]byte, n)
		if n > 0 {
			if _, err := io.ReadFull(clientConn, payload); err != nil {
				t.Fatalf("read GET_DESCRIPTOR payload: %v", err)
			}
		}
		if err := <-done; err != nil {
			t.Fatalf("handle GET_DESCRIPTOR: %v", err)
		}
		return payload, status
	}

	for _, tc := range []struct {
		name  string
		value uint16
		want  string
	}{
		{name: "device", value: 0x0100, want: "12010102E001014087803200000000000001"},
		{name: "configuration", value: 0x0200, want: "0902C800020100E0320904000003E00101000705810340000107050202400001070582024000010904010002E001010007050301000001070583010000010904010102E001010007050301090001070583010900010904010202E001010007050301110001070583011100010904010302E001010007050301190001070583011900010904010402E001010007050301210001070583012100010904010502E001010007050301310001070583013100010904010602E0010100070503013F0001070583013F0001"},
		{name: "BOS", value: 0x0F00, want: "050F0C00010710020E040000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, status := getDescriptor(tc.value, 512)
			want, err := hex.DecodeString(tc.want)
			if err != nil {
				t.Fatal(err)
			}
			if status != 0 || !bytes.Equal(got, want) {
				t.Fatalf("served descriptor status=%d bytes=% X, want captured bytes % X", status, got, want)
			}
		})
	}

	if got, status := getDescriptor(0x0301, 255); status != -32 || len(got) != 0 {
		t.Fatalf("manufacturer string with captured zero index: status=%d bytes=% X, want STALL", status, got)
	}
}

func TestUnsupportedLowSpeedFallsBackToValidBluetoothSpeed(t *testing.T) {
	device := newVirtualUSBDeviceWithSpeed("1-1", 1, usbProductA, "test", "02:00:00:BA:00:11", t.TempDir(), false, nil, 1)
	if device.speed != 3 || device.info.Speed != 3 {
		t.Fatalf("low-speed Bluetooth device normalized to speed/device-info %d/%d, want High-Speed (3)", device.speed, device.info.Speed)
	}
	config := configurationDescriptorForSpeed(1)
	var firstBulkPacket uint16
	for offset := 9; offset < len(config); {
		length := int(config[offset])
		if length < 2 || offset+length > len(config) {
			t.Fatalf("invalid descriptor at byte %d (length %d)", offset, length)
		}
		if config[offset+1] == 5 && config[offset+3]&0x03 == 2 {
			firstBulkPacket = binary.LittleEndian.Uint16(config[offset+4 : offset+6])
			break
		}
		offset += length
	}
	if firstBulkPacket != 512 {
		t.Fatalf("low-speed request produced bulk max packet %d, want the normalized High-Speed value 512", firstBulkPacket)
	}
}

func startUSBIPTestServer(t *testing.T) (net.Addr, *USBIPServer, func()) {
	return startUSBIPTestServerWithProfile(t, false)
}

func startUSBIPTestServerWithProfile(t *testing.T, broadcomTest bool) (net.Addr, *USBIPServer, func()) {
	return startUSBIPTestServerWithSetup(t, broadcomTest, nil)
}

func startUSBIPTestServerWithSetup(t *testing.T, broadcomTest bool, setup func(*USBIPServer)) (net.Addr, *USBIPServer, func()) {
	t.Helper()
	server := NewUSBIPServerWithIdentity("127.0.0.1:0", t.TempDir(), false, 2, broadcomTest)
	if setup != nil {
		setup(server)
	}
	done := make(chan error, 1)
	go func() { done <- server.Run() }()
	deadline := time.Now().Add(2 * time.Second)
	for !server.Running() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !server.Running() {
		select {
		case err := <-done:
			t.Fatalf("USB/IP server did not start: %v", err)
		default:
			t.Fatal("USB/IP server did not start before timeout")
		}
	}
	server.mu.Lock()
	addr := server.listener.Addr()
	server.mu.Unlock()
	cleanup := func() {
		_ = server.Stop()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("USB/IP server shutdown: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Error("USB/IP server did not stop")
		}
	}
	return addr, server, cleanup
}

func TestCSRUSBHCITestProfileUSBIPDescriptorAndVersionRoundTrip(t *testing.T) {
	addr, _, stop := startUSBIPTestServerWithSetup(t, false, func(server *USBIPServer) {
		for _, device := range server.devices {
			device.identity = csrUSBHCITestIdentity()
			device.csrReference = true
			device.info.VendorID = device.identity.VendorID
			device.info.ProductID = device.identity.ProductID
			device.info.BCDDevice = device.identity.BCDDevice
			device.info.DeviceClass = device.identity.DeviceClass
			device.info.DeviceSubClass = device.identity.DeviceSubClass
			device.info.DeviceProtocol = device.identity.DeviceProtocol
			device.hci.SetCSRTestProfile(true)
		}
	})
	defer stop()
	c, err := net.DialTimeout("tcp", addr.String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	importReq := make([]byte, 40)
	binary.BigEndian.PutUint16(importReq[:2], usbipVersion)
	binary.BigEndian.PutUint16(importReq[2:4], opReqImport)
	copy(importReq[8:], "1-1")
	if _, err := c.Write(importReq); err != nil {
		t.Fatal(err)
	}
	importReply := make([]byte, 8+312)
	if _, err := io.ReadFull(c, importReply); err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(importReply[4:8]) != 0 {
		t.Fatalf("CSR profile import failed: % X", importReply[:8])
	}
	device := exchangeUSBIPSubmit(t, c, 2, 0, usbipDirIn, 18, [8]byte{0x80, 0x06, 0, 1, 0, 0, 18, 0}, nil)
	if len(device) != 18 || binary.LittleEndian.Uint16(device[8:10]) != 0x0A12 || binary.LittleEndian.Uint16(device[10:12]) != 0x0001 {
		t.Fatalf("unexpected CSR test identity descriptor: % X", device)
	}
	config := exchangeUSBIPSubmit(t, c, 3, 0, usbipDirIn, 177, [8]byte{0x80, 0x06, 0, 2, 0, 0, 177, 0}, nil)
	if len(config) != 177 || binary.LittleEndian.Uint16(config[2:4]) != 177 || config[4] != 2 || config[7] != 0x80 {
		t.Fatalf("unexpected CSR reference configuration response: len=%d bytes=% X", len(config), config[:min(len(config), 16)])
	}
	setConfiguration := [8]byte{0, 9, 1, 0, 0, 0, 0, 0}
	exchangeUSBIPSubmit(t, c, 4, 0, usbipDirOut, 0, setConfiguration, nil)
	readVersion := [8]byte{0x20, 0, 0, 0, 0, 0, 3, 0}
	exchangeUSBIPSubmit(t, c, 5, 0, usbipDirOut, 3, readVersion, []byte{0x01, 0x10, 0x00})
	versionEvent := exchangeUSBIPSubmit(t, c, 6, 1, usbipDirIn, 16, [8]byte{}, nil)
	if len(versionEvent) != 14 || versionEvent[0] != 0x0E || versionEvent[5] != 0 {
		t.Fatalf("invalid CSR Read Local Version event: % X", versionEvent)
	}
	if got := binary.LittleEndian.Uint16(versionEvent[10:12]); got != 0x000A {
		t.Fatalf("CSR manufacturer in HCI response=%04X, want 000A", got)
	}
}

func TestBroadcomReferenceProfileUSBIPDescriptorAndHCIReset(t *testing.T) {
	addr, server, stop := startUSBIPTestServerWithProfile(t, true)
	defer stop()
	device := server.devices["1-1"]
	if device.info.NumInterfaces != 4 || !device.broadcomReference {
		t.Fatalf("server did not create the four-interface Broadcom reference device: interfaces=%d reference=%t", device.info.NumInterfaces, device.broadcomReference)
	}
	c, err := net.DialTimeout("tcp", addr.String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	importReq := make([]byte, 40)
	binary.BigEndian.PutUint16(importReq[:2], usbipVersion)
	binary.BigEndian.PutUint16(importReq[2:4], opReqImport)
	copy(importReq[8:], "1-1")
	if _, err := c.Write(importReq); err != nil {
		t.Fatal(err)
	}
	importReply := make([]byte, 8+312)
	if _, err := io.ReadFull(c, importReply); err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(importReply[4:8]) != 0 {
		t.Fatalf("Broadcom reference import failed: % X", importReply[:8])
	}
	deviceSetup := [8]byte{0x80, 0x06, 0, 1, 0, 0, 18, 0}
	dd := exchangeUSBIPSubmit(t, c, 2, 0, usbipDirIn, 18, deviceSetup, nil)
	if len(dd) != 18 || !bytes.Equal(dd[4:7], []byte{0xFF, 0x01, 0x01}) ||
		binary.LittleEndian.Uint16(dd[8:10]) != 0x0A5C || binary.LittleEndian.Uint16(dd[10:12]) != 0x21E8 {
		t.Fatalf("unexpected exported BCM20702 identity: % X", dd)
	}
	configSetup := [8]byte{0x80, 0x06, 0, 2, 0, 0, 0xFF, 0}
	config := exchangeUSBIPSubmit(t, c, 3, 0, usbipDirIn, 255, configSetup, nil)
	if len(config) != 218 || config[4] != 4 || binary.LittleEndian.Uint16(config[2:4]) != 218 {
		t.Fatalf("unexpected exported BCM20702 configuration header/length: len=%d header=% X", len(config), config[:min(len(config), 9)])
	}
	setConfiguration := [8]byte{0, 9, 1, 0, 0, 0, 0, 0}
	exchangeUSBIPSubmit(t, c, 4, 0, usbipDirOut, 0, setConfiguration, nil)
	for seq, bmRequestType := range []byte{0x20, 0x21} {
		hciReset := [8]byte{bmRequestType, 0, 0, 0, 0, 0, 3, 0}
		exchangeUSBIPSubmit(t, c, uint32(5+2*seq), 0, usbipDirOut, 3, hciReset, []byte{0x03, 0x0C, 0x00})
		event := exchangeUSBIPSubmit(t, c, uint32(6+2*seq), 1, usbipDirIn, 16, [8]byte{}, nil)
		if !bytes.Equal(event, []byte{0x0E, 0x04, 0x01, 0x03, 0x0C, 0x00}) {
			t.Fatalf("HCI Reset roundtrip for bmRequestType 0x%02x returned % X", bmRequestType, event)
		}
	}
}

func TestUSBIPLEACLATTReadRoundTrip(t *testing.T) {
	accessory := NewAccessory("12:34:56:78:9A:BC", "USBIP LE GATT", 0)
	addr, _, stop := startUSBIPTestServerWithSetup(t, false, func(server *USBIPServer) {
		server.SetAccessories([]Accessory{accessory})
		for _, device := range server.devices {
			device.hci.SetIntelTestProfile(true)
		}
	})
	defer stop()
	c, err := net.DialTimeout("tcp", addr.String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	importReq := make([]byte, 40)
	binary.BigEndian.PutUint16(importReq[:2], usbipVersion)
	binary.BigEndian.PutUint16(importReq[2:4], opReqImport)
	copy(importReq[8:], "1-1")
	if _, err := c.Write(importReq); err != nil {
		t.Fatal(err)
	}
	importReply := make([]byte, 8+312)
	if _, err := io.ReadFull(c, importReply); err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(importReply[4:8]) != 0 {
		t.Fatalf("USB/IP import failed: % X", importReply[:8])
	}
	var seq uint32
	nextSeq := func() uint32 { seq++; return seq }
	setConfiguration := [8]byte{0, 9, 1, 0, 0, 0, 0, 0}
	exchangeUSBIPSubmit(t, c, nextSeq(), 0, usbipDirOut, 0, setConfiguration, nil)
	// The controller correctly filters asynchronous events through both the
	// classic HCI Event_Mask (for LE Meta Event) and LE Event_Mask (for the
	// Connection Complete subevent). A real host configures these before it
	// starts an LE connection procedure.
	for _, eventMaskCommand := range [][]byte{
		{0x01, 0x0C, 0x08, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF},
		{0x01, 0x20, 0x08, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF},
	} {
		maskSetup := [8]byte{0x20, 0, 0, 0, 0, 0, byte(len(eventMaskCommand)), 0}
		exchangeUSBIPSubmit(t, c, nextSeq(), 0, usbipDirOut, uint32(len(eventMaskCommand)), maskSetup, eventMaskCommand)
		maskComplete := exchangeUSBIPSubmit(t, c, nextSeq(), 1, usbipDirIn, 16, [8]byte{}, nil)
		if len(maskComplete) < 6 || maskComplete[0] != 0x0E || maskComplete[5] != 0 ||
			binary.LittleEndian.Uint16(maskComplete[3:5]) != binary.LittleEndian.Uint16(eventMaskCommand[0:2]) {
			t.Fatalf("event mask command 0x%04X completion over USB/IP=% X", binary.LittleEndian.Uint16(eventMaskCommand[0:2]), maskComplete)
		}
	}

	createCommand := makeLECreateConnection(accessory.AddressLE)
	command := append([]byte{0x0D, 0x20, byte(len(createCommand))}, createCommand...)
	setup := [8]byte{0x20, 0, 0, 0, 0, 0, byte(len(command)), 0}
	exchangeUSBIPSubmit(t, c, nextSeq(), 0, usbipDirOut, uint32(len(command)), setup, command)
	status := exchangeUSBIPSubmit(t, c, nextSeq(), 1, usbipDirIn, 16, [8]byte{}, nil)
	if len(status) < 6 || status[0] != 0x0F || status[2] != 0 || binary.LittleEndian.Uint16(status[4:6]) != 0x200D {
		t.Fatalf("LE Create Connection status over USB/IP=% X", status)
	}
	connected := exchangeUSBIPSubmit(t, c, nextSeq(), 1, usbipDirIn, 16, [8]byte{}, nil)
	if len(connected) < 6 || connected[0] != 0x3E || connected[2] != 0x01 || connected[3] != 0 {
		t.Fatalf("LE Connection Complete over USB/IP=% X", connected)
	}
	handle := binary.LittleEndian.Uint16(connected[4:6])

	att := []byte{0x0A, 0x03, 0x00} // ATT Read Request: GAP Device Name value handle.
	l2cap := make([]byte, 4+len(att))
	binary.LittleEndian.PutUint16(l2cap[:2], uint16(len(att)))
	binary.LittleEndian.PutUint16(l2cap[2:4], l2capCIDATT)
	copy(l2cap[4:], att)
	acl := make([]byte, 4+len(l2cap))
	binary.LittleEndian.PutUint16(acl[:2], handle|0x2000)
	binary.LittleEndian.PutUint16(acl[2:4], uint16(len(l2cap)))
	copy(acl[4:], l2cap)
	exchangeUSBIPSubmit(t, c, nextSeq(), 2, usbipDirOut, uint32(len(acl)), [8]byte{}, acl)
	response := exchangeUSBIPSubmit(t, c, nextSeq(), 2, usbipDirIn, 64, [8]byte{}, nil)
	if len(response) < 4+4+1 || binary.LittleEndian.Uint16(response[:2])&0x0FFF != handle ||
		binary.LittleEndian.Uint16(response[4:6]) != uint16(1+len(accessory.Name)) ||
		binary.LittleEndian.Uint16(response[6:8]) != l2capCIDATT || response[8] != 0x0B || string(response[9:]) != accessory.Name {
		t.Fatalf("LE ATT Device Name response over USB/IP=% X", response)
	}
}

func exchangeUSBIPSubmit(t *testing.T, c net.Conn, seq, endpoint, direction, length uint32, setup [8]byte, payload []byte) []byte {
	t.Helper()
	request := make([]byte, 48+len(payload))
	binary.BigEndian.PutUint32(request[0:4], usbipCmdSubmit)
	binary.BigEndian.PutUint32(request[4:8], seq)
	binary.BigEndian.PutUint32(request[8:12], 0x00010001)
	binary.BigEndian.PutUint32(request[12:16], direction)
	binary.BigEndian.PutUint32(request[16:20], endpoint)
	binary.BigEndian.PutUint32(request[24:28], length)
	binary.BigEndian.PutUint32(request[32:36], 0xffffffff)
	copy(request[40:48], setup[:])
	copy(request[48:], payload)
	if _, err := c.Write(request); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 48)
	if _, err := io.ReadFull(c, reply); err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(reply[0:4]) != usbipRetSubmit || binary.BigEndian.Uint32(reply[4:8]) != seq || int32(binary.BigEndian.Uint32(reply[20:24])) != 0 {
		t.Fatalf("USB/IP SUBMIT %d failed: %x", seq, reply[:24])
	}
	n := binary.BigEndian.Uint32(reply[24:28])
	data := make([]byte, n)
	if direction == usbipDirIn && n > 0 {
		if _, err := io.ReadFull(c, data); err != nil {
			t.Fatal(err)
		}
	}
	return data
}

func runUSBControlRequestForTest(t *testing.T, device *virtualUSBDevice, setup [8]byte, payloads ...[]byte) (int32, []byte) {
	t.Helper()
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()
	wLength := binary.LittleEndian.Uint16(setup[6:8])
	direction := uint32(usbipDirOut)
	if setup[0]&0x80 != 0 {
		direction = usbipDirIn
	}
	req := &submitRequest{
		Basic:                usbipBasic{Command: usbipCmdSubmit, SeqNum: 1, Direction: direction, Endpoint: 0},
		TransferBufferLength: uint32(wLength),
		Setup:                setup,
	}
	if len(payloads) > 0 {
		req.Payload = payloads[0]
	}
	session := &usbSession{conn: serverConn, device: device}
	done := make(chan error, 1)
	go func() { done <- session.handleControl(req) }()
	header := make([]byte, 48)
	if _, err := io.ReadFull(clientConn, header); err != nil {
		t.Fatalf("read control response header: %v", err)
	}
	if binary.BigEndian.Uint32(header[0:4]) != usbipRetSubmit {
		t.Fatalf("response command=0x%08X, want RET_SUBMIT", binary.BigEndian.Uint32(header[0:4]))
	}
	status := int32(binary.BigEndian.Uint32(header[20:24]))
	length := binary.BigEndian.Uint32(header[24:28])
	var payload []byte
	// USB/IP RET_SUBMIT carries returned data only for IN transfers. OUT
	// transfers report their actual length in the header but have no payload.
	if direction == usbipDirIn && length > 0 {
		payload = make([]byte, length)
		if _, err := io.ReadFull(clientConn, payload); err != nil {
			t.Fatalf("read control response payload: %v", err)
		}
	}
	if err := <-done; err != nil {
		t.Fatalf("handle control request: %v", err)
	}
	return status, payload
}

func TestHCIClassControlAcceptsDeviceAndInterfaceRecipients(t *testing.T) {
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:BA:00:11", t.TempDir(), false, nil)
	device.configuration = 1
	for _, bmRequestType := range []byte{0x20, 0x21} {
		setup := [8]byte{bmRequestType, 0, 0, 0, 0, 0, 3, 0}
		status, _ := runUSBControlRequestForTest(t, device, setup, []byte{0x03, 0x0c, 0x00})
		if status != 0 {
			t.Fatalf("HCI command request bmRequestType=0x%02x returned USB status %d", bmRequestType, status)
		}
		device.mu.Lock()
		queuedEvents := device.queues[1]
		device.queues[1] = nil
		device.mu.Unlock()
		if len(queuedEvents) != 1 || !bytes.Equal(queuedEvents[0], []byte{0x0e, 0x04, 0x01, 0x03, 0x0c, 0x00}) {
			t.Fatalf("bmRequestType=0x%02x queued HCI events % X", bmRequestType, queuedEvents)
		}
	}
}

func TestUSBGetStatusReportsSelfPowerAndRemoteWakeState(t *testing.T) {
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:BA:00:11", t.TempDir(), false, nil)
	device.configuration = 1
	status, payload := runUSBControlRequestForTest(t, device, [8]byte{0x80, 0x00, 0, 0, 0, 0, 2, 0})
	if status != 0 || !bytes.Equal(payload, []byte{0x01, 0}) {
		t.Fatalf("self-powered GET_STATUS status=%d payload=% X, want success and 01 00", status, payload)
	}

	device.broadcomReference = true // This reference configuration advertises remote-wakeup capability.
	if status, _ := runUSBControlRequestForTest(t, device, [8]byte{0x00, 0x03, 1, 0, 0, 0, 0, 0}); status != 0 {
		t.Fatalf("SET_FEATURE(DEVICE_REMOTE_WAKEUP) status=%d, want success", status)
	}
	status, payload = runUSBControlRequestForTest(t, device, [8]byte{0x80, 0x00, 0, 0, 0, 0, 2, 0})
	if status != 0 || !bytes.Equal(payload, []byte{0x03, 0}) {
		t.Fatalf("enabled remote-wakeup GET_STATUS status=%d payload=% X, want 03 00", status, payload)
	}
	if status, _ := runUSBControlRequestForTest(t, device, [8]byte{0x00, 0x01, 1, 0, 0, 0, 0, 0}); status != 0 {
		t.Fatalf("CLEAR_FEATURE(DEVICE_REMOTE_WAKEUP) status=%d, want success", status)
	}
}

func TestUSBEndpointHaltStatusAndInvalidAlternateSetting(t *testing.T) {
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:BA:00:11", t.TempDir(), false, nil)
	device.configuration = 1
	if status, _ := runUSBControlRequestForTest(t, device, [8]byte{0x02, 0x03, 0, 0, 0x02, 0, 0, 0}); status != 0 {
		t.Fatalf("SET_FEATURE(ENDPOINT_HALT) status=%d, want success", status)
	}
	status, payload := runUSBControlRequestForTest(t, device, [8]byte{0x82, 0x00, 0, 0, 0x02, 0, 2, 0})
	if status != 0 || !bytes.Equal(payload, []byte{0x01, 0}) {
		t.Fatalf("halted endpoint GET_STATUS status=%d payload=% X, want 01 00", status, payload)
	}
	if status, _ := runUSBControlRequestForTest(t, device, [8]byte{0x02, 0x01, 0, 0, 0x02, 0, 0, 0}); status != 0 {
		t.Fatalf("CLEAR_FEATURE(ENDPOINT_HALT) status=%d, want success", status)
	}
	if status, _ := runUSBControlRequestForTest(t, device, [8]byte{0x01, 0x0B, 0, 1, 0, 0, 0, 0}); status == 0 {
		t.Fatal("SET_INTERFACE accepted an alternate setting with nonzero high byte")
	}
	if status, _ := runUSBControlRequestForTest(t, device, [8]byte{0x81, 0x0B, 0, 1, 0, 0, 0, 0}); status == 0 {
		t.Fatal("SET_INTERFACE accepted an IN-direction request")
	}
}

func TestUSBDescriptorRequestsRejectInvalidRecipientAndIndex(t *testing.T) {
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:BA:00:11", t.TempDir(), false, nil)
	for _, setup := range [][8]byte{
		{0x81, 0x06, 0, 1, 0, 0, 18, 0}, // descriptor request to interface recipient
		{0x80, 0x06, 1, 2, 0, 0, 9, 0},  // nonzero configuration descriptor index
		{0x80, 0x06, 0, 2, 1, 0, 9, 0},  // nonzero configuration language/index
	} {
		if status, payload := runUSBControlRequestForTest(t, device, setup); status == 0 || len(payload) != 0 {
			t.Fatalf("invalid descriptor request % X returned status=%d payload=% X; want STALL", setup, status, payload)
		}
	}
}

func TestUSBHCIControlRejectsInvalidClassRequestShape(t *testing.T) {
	device := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:BA:00:11", t.TempDir(), false, nil)
	device.configuration = 1
	for _, setup := range [][8]byte{
		{0x21, 0x00, 0, 0, 0, 0, 3, 0}, // class request to interface recipient
		{0x20, 0x01, 0, 0, 0, 0, 3, 0}, // nonzero HCI class bRequest
		{0x20, 0x00, 1, 0, 0, 0, 3, 0}, // reserved wValue must be zero
		{0x20, 0x00, 0, 0, 1, 0, 3, 0}, // reserved wIndex must be zero
	} {
		if status, payload := runUSBControlRequestForTest(t, device, setup); status == 0 || len(payload) != 0 {
			t.Fatalf("invalid HCI control request % X returned status=%d payload=% X; want STALL", setup, status, payload)
		}
	}
}

func TestIsochronousUSBIPFrameDescriptorsAreBoundedAndOrdered(t *testing.T) {
	valid := &submitRequest{
		TransferBufferLength: 64,
		NumberOfPackets:      2,
		IsoDescriptors:       make([]byte, 32),
	}
	binary.BigEndian.PutUint32(valid.IsoDescriptors[4:8], 32)
	binary.BigEndian.PutUint32(valid.IsoDescriptors[16:20], 32)
	binary.BigEndian.PutUint32(valid.IsoDescriptors[20:24], 32)
	if err := validateIsoFrameDescriptors(valid); err != nil {
		t.Fatalf("valid contiguous frame slots rejected: %v", err)
	}

	cases := []struct {
		name string
		req  *submitRequest
	}{
		{
			name: "out of bounds",
			req: &submitRequest{TransferBufferLength: 16, NumberOfPackets: 1, IsoDescriptors: func() []byte {
				d := make([]byte, 16)
				binary.BigEndian.PutUint32(d[0:4], 12)
				binary.BigEndian.PutUint32(d[4:8], 8)
				return d
			}()},
		},
		{
			name: "overlap",
			req: &submitRequest{TransferBufferLength: 16, NumberOfPackets: 2, IsoDescriptors: func() []byte {
				d := make([]byte, 32)
				binary.BigEndian.PutUint32(d[4:8], 10)
				binary.BigEndian.PutUint32(d[16:20], 8)
				binary.BigEndian.PutUint32(d[20:24], 8)
				return d
			}()},
		},
		{
			name: "descriptor byte count mismatch",
			req:  &submitRequest{TransferBufferLength: 16, NumberOfPackets: 1, IsoDescriptors: make([]byte, 15)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateIsoFrameDescriptors(tc.req); err == nil {
				t.Fatal("malformed frame descriptors unexpectedly accepted")
			}
		})
	}
}

func TestUSBIPServerDevlistAndImport(t *testing.T) {
	addr, server, stop := startUSBIPTestServer(t)
	defer stop()
	// Exercise the diagnostic override through a real USB/IP descriptor request.
	device := server.devices["1-1"]
	device.eventPacketSize = 64
	device.identity.BCDUSB = 0x0201
	device.identity.BCDDevice = 0
	device.info.BCDDevice = 0
	device.identity.ManufacturerIndex = 0
	device.identity.ProductIndex = 0
	device.identity.SerialIndex = 0

	c, err := net.DialTimeout("tcp", addr.String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	devlist := make([]byte, 8)
	binary.BigEndian.PutUint16(devlist[:2], usbipVersion)
	binary.BigEndian.PutUint16(devlist[2:4], opReqDevlist)
	if _, err := c.Write(devlist); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(c)
	header := make([]byte, 12)
	if _, err := io.ReadFull(r, header); err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint16(header[0:2]) != usbipVersion || binary.BigEndian.Uint16(header[2:4]) != opRepDevlist || binary.BigEndian.Uint32(header[8:12]) != 2 {
		t.Fatalf("unexpected USB/IP device-list reply: %x", header)
	}
	devices := make([]byte, 2*(312+8))
	if _, err := io.ReadFull(r, devices); err != nil {
		t.Fatal(err)
	}
	if string(devices[256:259]) != "1-1" || string(devices[320+256:320+259]) != "1-2" {
		t.Fatalf("device list omitted expected bus IDs: %q, %q", devices[256:288], devices[576:608])
	}
	_ = c.Close()

	c, err = net.DialTimeout("tcp", addr.String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	importReq := make([]byte, 40)
	binary.BigEndian.PutUint16(importReq[:2], usbipVersion)
	binary.BigEndian.PutUint16(importReq[2:4], opReqImport)
	copy(importReq[8:], "1-1")
	if _, err := c.Write(importReq); err != nil {
		t.Fatal(err)
	}
	importReply := make([]byte, 8+312)
	if _, err := io.ReadFull(c, importReply); err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint16(importReply[:2]) != usbipVersion || binary.BigEndian.Uint16(importReply[2:4]) != opRepImport || binary.BigEndian.Uint32(importReply[4:8]) != 0 {
		t.Fatalf("unexpected USB/IP import reply: %x", importReply[:8])
	}
	if string(importReply[8+256:8+259]) != "1-1" {
		t.Fatalf("import reply bus ID is wrong: %q", importReply[8+256:8+288])
	}
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	deviceSetup := [8]byte{0x80, 0x06, 0, 1, 0, 0, 18, 0}
	deviceDescriptor := exchangeUSBIPSubmit(t, c, 2, 0, usbipDirIn, 18, deviceSetup, nil)
	if len(deviceDescriptor) != 18 || binary.LittleEndian.Uint16(deviceDescriptor[2:4]) != 0x0201 ||
		binary.LittleEndian.Uint16(deviceDescriptor[12:14]) != 0 || !bytes.Equal(deviceDescriptor[14:17], []byte{0, 0, 0}) {
		t.Fatalf("USB/IP import did not export Intel-like metadata while retaining test VID/PID: % X", deviceDescriptor)
	}
	configSetup := [8]byte{0x80, 0x06, 0, 2, 0, 0, 0xff, 0}
	config := exchangeUSBIPSubmit(t, c, 3, 0, usbipDirIn, 255, configSetup, nil)
	if len(config) < 9 || config[1] != 2 || int(binary.LittleEndian.Uint16(config[2:4])) != len(config) {
		t.Fatalf("USB/IP import returned an invalid configuration descriptor (%d bytes)", len(config))
	}
	eventEndpoint := bytes.Index(config, []byte{7, 5, 0x81, 0x03})
	if eventEndpoint < 0 || binary.LittleEndian.Uint16(config[eventEndpoint+4:eventEndpoint+6]) != 64 {
		t.Fatalf("USB/IP import did not export the 64-byte HCI event endpoint: offset=%d", eventEndpoint)
	}
	if !bytes.Contains(config, []byte{7, 5, 0x83, 0x01, 0, 0, 1}) ||
		!bytes.Contains(config, []byte{7, 5, 0x03, 0x01, 0, 0, 1}) {
		t.Fatal("USB/IP server omitted Bluetooth's zero-bandwidth SCO alternate-0 endpoints")
	}
	if bytes.Contains(config, []byte{8, 0x0B, 0, 2, 0xE0, 0x01, 0x01, 0}) {
		t.Fatal("standard single-function Bluetooth profile unexpectedly contains an IAD")
	}
	setConfiguration := [8]byte{0, 9, 1, 0, 0, 0, 0, 0}
	exchangeUSBIPSubmit(t, c, 2, 0, usbipDirOut, 0, setConfiguration, nil)
	// Bluetooth HCI-USB alt setting 6 is the 63-byte mSBC SCO transport.
	setMSBCAlt := [8]byte{1, 11, 6, 0, 1, 0, 0, 0}
	exchangeUSBIPSubmit(t, c, 20, 0, usbipDirOut, 0, setMSBCAlt, nil)
	device.hci.mu.Lock()
	selectedSCOAlt := device.hci.scoAlt
	device.hci.mu.Unlock()
	if selectedSCOAlt != 6 {
		t.Fatalf("SET_INTERFACE selected SCO alt %d, want mSBC alt 6", selectedSCOAlt)
	}
	setSCOAltZero := [8]byte{1, 11, 0, 0, 1, 0, 0, 0}
	exchangeUSBIPSubmit(t, c, 21, 0, usbipDirOut, 0, setSCOAltZero, nil)
	setBulkAlt := [8]byte{1, 11, 1, 0, 0, 0, 0, 0}
	exchangeUSBIPSubmit(t, c, 3, 0, usbipDirOut, 0, setBulkAlt, nil)
	if !server.devices["1-1"].isBulkSerialized() {
		t.Fatal("imported device did not enter Bulk Serialization mode")
	}
	exchangeUSBIPSubmit(t, c, 4, 2, usbipDirOut, 4, [8]byte{}, []byte{0x01, 0x03, 0x0c, 0})
	got := make(chan []byte, 1)
	go func() { got <- exchangeUSBIPSubmit(t, c, 5, 2, usbipDirIn, 64, [8]byte{}, nil) }()
	select {
	case event := <-got:
		if len(event) != 7 || event[0] != 0x04 || event[1] != 0x0e {
			t.Fatalf("server import did not return a serialized HCI Reset event: %x", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the imported USB/IP radio's HCI event")
	}
	// HCI Reset restores the default event mask, which suppresses later
	// connection notifications used by this test. Mirror bluetoothd's startup
	// configuration before opening a link.
	setEventMask := []byte{0x01, 0x01, 0x0C, 0x08, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x3F}
	exchangeUSBIPSubmit(t, c, 6, 2, usbipDirOut, uint32(len(setEventMask)), [8]byte{}, setEventMask)
	setEventMaskComplete := exchangeUSBIPSubmit(t, c, 7, 2, usbipDirIn, 64, [8]byte{}, nil)
	if !bytes.Equal(setEventMaskComplete, []byte{0x04, 0x0E, 0x04, 0x01, 0x01, 0x0C, 0x00}) {
		t.Fatalf("Set Event Mask completion over imported USB/IP radio = % X", setEventMaskComplete)
	}
	server.SetSCOTestTone(true)
	accessory := NewAccessory("02:00:00:CA:00:21", "Test headset", 1)
	device.hci.SetAccessories([]Accessory{accessory})

	// Pair/connect the test headset through actual packet-type-prefixed HCI
	// commands, then negotiate SCO and read the generated tone from bulk IN.
	createConnection := []byte{0x01, 0x05, 0x04, 13}
	createConnection = append(createConnection, accessory.AddressLE[:]...)
	createConnection = append(createConnection, 0, 0, 0, 0, 0, 0, 0)
	exchangeUSBIPSubmit(t, c, 8, 2, usbipDirOut, uint32(len(createConnection)), [8]byte{}, createConnection)
	commandStatus := exchangeUSBIPSubmit(t, c, 9, 2, usbipDirIn, 64, [8]byte{}, nil)
	if len(commandStatus) < 6 || commandStatus[0] != 0x04 || commandStatus[1] != 0x0f {
		t.Fatalf("Create Connection did not return HCI Command Status: % X", commandStatus)
	}
	connectionComplete := exchangeUSBIPSubmit(t, c, 10, 2, usbipDirIn, 64, [8]byte{}, nil)
	if len(connectionComplete) < 4 || connectionComplete[0] != 0x04 || connectionComplete[1] != 0x03 {
		t.Fatalf("Create Connection did not complete over bulk IN: % X", connectionComplete)
	}
	_ = exchangeUSBIPSubmit(t, c, 11, 2, usbipDirIn, 64, [8]byte{}, nil) // Link supervision notification.

	setupSCO := []byte{0x01, 0x28, 0x04, 17, 0x0b, 0x00}
	// EV3 is bit 3 in Packet_Type; 0x0008 requests the 64-kbit/s eSCO mode.
	setupSCO = append(setupSCO, 0x40, 0x1f, 0, 0, 0x40, 0x1f, 0, 0, 12, 0, 0x60, 0, 2, 0x08, 0x00)
	exchangeUSBIPSubmit(t, c, 12, 2, usbipDirOut, uint32(len(setupSCO)), [8]byte{}, setupSCO)
	scoCommandStatus := exchangeUSBIPSubmit(t, c, 13, 2, usbipDirIn, 64, [8]byte{}, nil)
	if len(scoCommandStatus) < 6 || scoCommandStatus[0] != 0x04 || scoCommandStatus[1] != 0x0f {
		t.Fatalf("Setup Synchronous Connection did not return Command Status: % X", scoCommandStatus)
	}
	scoConnectionComplete := exchangeUSBIPSubmit(t, c, 14, 2, usbipDirIn, 64, [8]byte{}, nil)
	if len(scoConnectionComplete) != 20 || scoConnectionComplete[0] != 0x04 || scoConnectionComplete[1] != 0x2c || scoConnectionComplete[2] != 17 {
		t.Fatalf("invalid Synchronous Connection Complete event: % X", scoConnectionComplete)
	}
	tonePacket := exchangeUSBIPSubmit(t, c, 15, 2, usbipDirIn, 64, [8]byte{}, nil)
	if len(tonePacket) != 64 || tonePacket[0] != 0x03 || tonePacket[1] != 0x41 || tonePacket[2] != 0 || tonePacket[3] != 60 {
		t.Fatalf("generated 16-bit PCM tone was not sent as a bulk-serialized SCO packet: % X", tonePacket)
	}
	allZero := true
	for _, value := range tonePacket[4:] {
		allZero = allZero && value == 0
	}
	if allZero {
		t.Fatal("generated bulk SCO tone contains silence")
	}
	scoFromHost := []byte{0x03, 0x41, 0x00, 0x02, 0xaa, 0xbb}
	exchangeUSBIPSubmit(t, c, 14, 2, usbipDirOut, uint32(len(scoFromHost)), [8]byte{}, scoFromHost)
	device.hci.mu.Lock()
	receivedSCO := append([]byte(nil), device.hci.lastSCOPacket...)
	receivedSCOCount := device.hci.scoPacketCount
	device.hci.mu.Unlock()
	if receivedSCOCount != 1 || !bytes.Equal(receivedSCO, scoFromHost[1:]) {
		t.Fatalf("bulk-serialized SCO OUT packet routed incorrectly: % X", receivedSCO)
	}

	// Reconfiguring the device restores interface 0 alt 0 and clears the
	// transport mode so a reconnect cannot inherit stale endpoint state.
	device.hci.SetSCOTestTone(false)
	exchangeUSBIPSubmit(t, c, 15, 0, usbipDirOut, 0, setConfiguration, nil)
	if server.devices["1-1"].isBulkSerialized() {
		t.Fatal("SET_CONFIGURATION did not clear Bulk Serialization mode")
	}
	getInterface := [8]byte{0x81, 0x0a, 0, 0, 0, 0, 1, 0}
	if alt := exchangeUSBIPSubmit(t, c, 16, 0, usbipDirIn, 1, getInterface, nil); len(alt) != 1 || alt[0] != 0 {
		t.Fatalf("SET_CONFIGURATION did not reset the interface alternate setting: %x", alt)
	}
	_ = c.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		serverDevice := server.devices["1-1"]
		serverDevice.mu.Lock()
		imported := serverDevice.imported
		serverDevice.mu.Unlock()
		if !imported {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("import state was not cleared after the client disconnected")
		}
		time.Sleep(time.Millisecond)
	}
	serverDevice := server.devices["1-1"]
	serverDevice.mu.Lock()
	configuration := serverDevice.configuration
	reportedConfiguration := serverDevice.info.Configuration
	alt0, alt1 := serverDevice.altSetting[0], serverDevice.altSetting[1]
	serverDevice.mu.Unlock()
	if configuration != 0 || reportedConfiguration != 0 || alt0 != 0 || alt1 != 0 {
		t.Fatalf("device retained stale state after USB/IP disconnect: config=%d reported=%d alt0=%d alt1=%d", configuration, reportedConfiguration, alt0, alt1)
	}
}
