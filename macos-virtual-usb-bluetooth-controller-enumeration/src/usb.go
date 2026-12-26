package main

import "encoding/binary"

const (
	usbVendorID = 0xCAFE
	usbProductA = 0x4011
	usbProductB = 0x4012
)

func appendLE16(dst []byte, v uint16) []byte {
	return append(dst, byte(v), byte(v>>8))
}

type USBIdentityProfile struct {
	VendorID          uint16
	ProductID         uint16
	BCDUSB            uint16
	BCDDevice         uint16
	DeviceClass       byte
	DeviceSubClass    byte
	DeviceProtocol    byte
	Manufacturer      string
	Product           string
	ManufacturerIndex byte
	ProductIndex      byte
	SerialIndex       byte
}

func genericUSBIdentity(product uint16) USBIdentityProfile {
	return USBIdentityProfile{
		VendorID: usbVendorID, ProductID: product, BCDUSB: 0x0200, BCDDevice: 0x0703,
		DeviceClass: 0xE0, DeviceSubClass: 0x01, DeviceProtocol: 0x01,
		Manufacturer: "Tarek Wasfy and AI", ManufacturerIndex: 1, ProductIndex: 2, SerialIndex: 3,
	}
}

// intel80870032TestIdentity clones only the USB descriptor identity of this
// test Mac's built-in Intel controller. It is for a capture-first local test:
// never run it while the physical 8087:0032 is attached and never ship it.
func intel80870032TestIdentity() USBIdentityProfile {
	return USBIdentityProfile{
		VendorID: 0x8087, ProductID: 0x0032, BCDUSB: 0x0201, BCDDevice: 0,
		DeviceClass: 0xE0, DeviceSubClass: 0x01, DeviceProtocol: 0x01,
		ManufacturerIndex: 0, ProductIndex: 0, SerialIndex: 0,
	}
}

// broadcomBCM20702TestIdentity is a local interoperability test profile only.
// It uses a published Broadcom BCM20702A0 VID/PID and must never be
// used for a released product or attached to hardware that is not that device.
func broadcomBCM20702TestIdentity() USBIdentityProfile {
	return USBIdentityProfile{
		VendorID: 0x0A5C, ProductID: 0x21E8, BCDUSB: 0x0200, BCDDevice: 0x0112,
		// The published BCM20702A0 lsusb dump uses a vendor-specific device
		// class tuple; the HCI transport tuple is on interface 0.
		DeviceClass: 0xFF, DeviceSubClass: 0x01, DeviceProtocol: 0x01,
		// Match the product string in the published 0A5C:21E8 lsusb capture.
		Manufacturer: "Broadcom Corp", Product: "BCM920702 Bluetooth 4.0",
		ManufacturerIndex: 1, ProductIndex: 2, SerialIndex: 3,
	}
}

// csrUSBHCITestIdentity is a local discovery experiment for the common CSR
// 0A12:0001 USB HCI identity. It is not a claim that the emulator reproduces
// any particular CSR firmware or a physical CSR dongle's exact descriptors.
func csrUSBHCITestIdentity() USBIdentityProfile {
	return USBIdentityProfile{
		// The published CSR8510 A10 descriptor dump reports bcdDevice as 52.76
		// (raw USB BCD 0x344C) and has no manufacturer/product/serial strings.
		VendorID: 0x0A12, ProductID: 0x0001, BCDUSB: 0x0200, BCDDevice: 0x344C,
		DeviceClass: 0xE0, DeviceSubClass: 0x01, DeviceProtocol: 0x01,
		ManufacturerIndex: 0, ProductIndex: 0, SerialIndex: 0,
	}
}

// csr8510ReferenceConfiguration reproduces the published 0A12:0001 CSR8510
// A10 full-speed configuration: conventional HCI alt 0 plus SCO alt settings
// 0..5. This is a local descriptor fixture; it does not emulate CSR firmware.
func csr8510ReferenceConfiguration() []byte {
	b := make([]byte, 0, 177)
	b = append(b, 9, 2, 0, 0, 2, 1, 0, 0x80, 100) // bus powered, 200 mA
	b = append(b, 9, 4, 0, 0, 3, 0xE0, 0x01, 0x01, 0)
	b = append(b, 7, 5, 0x81, 0x03, 16, 0, 1) // HCI events
	b = append(b, 7, 5, 0x02, 0x02, 64, 0, 1) // ACL OUT
	b = append(b, 7, 5, 0x82, 0x02, 64, 0, 1) // ACL IN
	for alt, packet := range []uint16{0, 9, 17, 25, 33, 49} {
		b = append(b, 9, 4, 1, byte(alt), 2, 0xE0, 0x01, 0x01, 0)
		// Preserve the endpoint order and sizes from the reference dump.
		b = append(b, 7, 5, 0x03, 0x01, byte(packet), byte(packet>>8), 1)
		b = append(b, 7, 5, 0x83, 0x01, byte(packet), byte(packet>>8), 1)
	}
	binary.LittleEndian.PutUint16(b[2:4], uint16(len(b)))
	return b
}

// broadcomBCM20702ReferenceConfiguration reproduces the public Plugable
// USB-BT4LE / BCM20702A0 descriptor topology (0a5c:21e8) for local tests.
// The source dump reports a full-speed device and a 218-byte configuration.
// This is an identity-emulation fixture, not a production device descriptor.
func broadcomBCM20702ReferenceConfiguration() []byte {
	return broadcomBCM20702ReferenceConfigurationWithClass(0xFF, false)
}

// broadcomBCM20702ReferenceConfigurationWithClass preserves the four-interface
// BCM20702A0 topology while allowing a spec-oriented Bluetooth class/IAD A/B.
// classTuple is applied to the device and the two Bluetooth interfaces only.
func broadcomBCM20702ReferenceConfigurationWithClass(classTuple byte, includeIAD bool) []byte {
	b := make([]byte, 0, 218)
	b = append(b, 9, 2, 0, 0, 4, 1, 0, 0xE0, 0) // self-powered, remote wake
	if includeIAD {
		// Interfaces 0 and 1 form the Bluetooth controller function; interfaces
		// 2 and 3 remain the reference diagnostic and DFU functions.
		b = append(b, 8, 0x0B, 0, 2, classTuple, 0x01, 0x01, 0)
	}
	// HCI: event interrupt IN and ACL bulk IN/OUT.
	b = append(b, 9, 4, 0, 0, 3, classTuple, 0x01, 0x01, 0)
	b = append(b, 7, 5, 0x81, 0x03, 16, 0, 1)
	b = append(b, 7, 5, 0x82, 0x02, 64, 0, 1)
	b = append(b, 7, 5, 0x02, 0x02, 64, 0, 1)
	// SCO interface: bandwidth-free alt 0 plus the five observed packet sizes.
	for alt, packet := range []uint16{0, 9, 17, 25, 33, 49} {
		b = append(b, 9, 4, 1, byte(alt), 2, classTuple, 0x01, 0x01, 0)
		b = append(b, 7, 5, 0x83, 0x01, byte(packet), byte(packet>>8), 1)
		b = append(b, 7, 5, 0x03, 0x01, byte(packet), byte(packet>>8), 1)
	}
	// Vendor diagnostic interface and a DFU download interface.
	b = append(b, 9, 4, 2, 0, 2, 0xFF, 0xFF, 0xFF, 0)
	b = append(b, 7, 5, 0x84, 0x02, 32, 0, 1)
	b = append(b, 7, 5, 0x04, 0x02, 32, 0, 1)
	b = append(b, 9, 4, 3, 0, 0, 0xFE, 0x01, 0x01, 0)
	b = append(b, 9, 0x21, 0x05, 0x88, 0x13, 64, 0, 0x10, 0x01)
	binary.LittleEndian.PutUint16(b[2:4], uint16(len(b)))
	return b
}

// broadcomBCM20702SpecConfigurationWithClass is an A/B diagnostic fixture. It
// keeps the public BCM20702A0 interface topology and adds the Bluetooth USB
// specification's sixth SCO alternate setting (63-byte mSBC packets). The
// observed reference dump remains available unchanged above.
func broadcomBCM20702SpecConfigurationWithClass(classTuple byte, includeIAD bool) []byte {
	b := broadcomBCM20702ReferenceConfigurationWithClass(classTuple, includeIAD)
	// The reference fixture contains SCO alternate settings 0..5. Insert the
	// missing alternate setting 6 directly before interface 2, preserving the
	// descriptor ordering and contiguous interface numbers.
	insertAt := -1
	for offset := 9; offset+2 <= len(b); {
		length := int(b[offset])
		if length < 2 || offset+length > len(b) {
			return b // The base fixture is compile-time constructed; fail safe.
		}
		if b[offset+1] == 4 && b[offset+2] == 2 {
			insertAt = offset
			break
		}
		offset += length
	}
	if insertAt < 0 {
		return b
	}
	alt6 := []byte{
		9, 4, 1, 6, 2, classTuple, 0x01, 0x01, 0,
		7, 5, 0x83, 0x01, 63, 0, 1,
		7, 5, 0x03, 0x01, 63, 0, 1,
	}
	config := make([]byte, 0, len(b)+len(alt6))
	config = append(config, b[:insertAt]...)
	config = append(config, alt6...)
	config = append(config, b[insertAt:]...)
	binary.LittleEndian.PutUint16(config[2:4], uint16(len(config)))
	return config
}

// broadcomMinimalHCIConfiguration is an isolated discovery fixture: it keeps
// only the standard Bluetooth HCI interface and its SCO interface. It removes
// the reference device's vendor diagnostic and DFU interfaces and does not add
// an IAD, so a failed scan can be attributed to the HCI/SCO descriptors or the
// UserHCI transport rather than unrelated composite interfaces.
func broadcomMinimalHCIConfiguration(eventPacketSize uint16) []byte {
	config := make([]byte, 0, 200)
	config = append(config, 9, 2, 0, 0, 2, 1, 0, 0xE0, 0x32)
	config = append(config, 9, 4, 0, 0, 3, 0xE0, 0x01, 0x01, 0)
	config = append(config, 7, 5, 0x81, 0x03, byte(eventPacketSize), byte(eventPacketSize>>8), 1)
	config = append(config, 7, 5, 0x02, 0x02, 64, 0, 1)
	config = append(config, 7, 5, 0x82, 0x02, 64, 0, 1)
	for alt, packet := range []uint16{0, 9, 17, 25, 33, 49, 63} {
		config = append(config, 9, 4, 1, byte(alt), 2, 0xE0, 0x01, 0x01, 0)
		config = append(config, 7, 5, 0x03, 0x01, byte(packet), byte(packet>>8), 1)
		config = append(config, 7, 5, 0x83, 0x01, byte(packet), byte(packet>>8), 1)
	}
	binary.LittleEndian.PutUint16(config[2:4], uint16(len(config)))
	return config
}

// intel80870032ReferenceConfiguration reproduces the captured configuration
// descriptor of this test Mac's built-in 8087:0032 controller. Keep this
// profile local-only; it exists to isolate USB descriptor matching during
// capture-first tests and is not suitable for a released or network-facing
// virtual Bluetooth product.
func intel80870032ReferenceConfiguration() []byte {
	return intel80870032ReferenceConfigurationWithEventPacketSize(64)
}

// highSpeedBluetoothConfiguration adapts a full-speed HCI fixture to USB 2.0
// high speed. Periodic intervals remain 1 ms (2^(4-1) microframes).
// This is an experimental topology, not a byte-for-byte Intel capture.
func highSpeedBluetoothConfiguration(config []byte) []byte {
	out := append([]byte(nil), config...)
	for offset := 9; offset+2 <= len(out); {
		n := int(out[offset])
		if n < 2 || offset+n > len(out) {
			return config
		}
		if out[offset+1] == 5 && n >= 7 {
			switch out[offset+3] & 3 {
			case 2:
				binary.LittleEndian.PutUint16(out[offset+4:], 512)
				out[offset+6] = 0
			case 1, 3:
				out[offset+6] = 4
			}
		}
		offset += n
	}
	return out
}

// The reference builders provide a complete, validated descriptor list.
// withoutSCOStreamingAlternates removes voice-capable alternates but preserves
// interface 1 alt 0's zero-bandwidth isochronous endpoints. The Bluetooth USB
// descriptor table defines that pair for the no-active-voice setting. The host
// must still select interface 0 alt 1 to carry SCO using Bulk Serialization.
func withoutSCOStreamingAlternates(config []byte) []byte {
	if len(config) < 9 || config[0] != 9 || config[1] != 2 {
		return config
	}
	out := append([]byte(nil), config[:9]...)
	skip := false
	for offset := 9; offset < len(config); {
		if len(config)-offset < 2 || config[offset] < 2 || int(config[offset]) > len(config)-offset {
			return config
		}
		n := int(config[offset])
		if config[offset+1] == 4 {
			if n < 9 {
				return config
			}
			skip = config[offset+2] == 1 && config[offset+3] != 0
		}
		if !skip {
			out = append(out, config[offset:offset+n]...)
		}
		offset += n
	}
	binary.LittleEndian.PutUint16(out[2:4], uint16(len(out)))
	return out
}

func withoutIntelIdleSCOEndpoints(config []byte) []byte {
	out := append([]byte(nil), config[:9]...)
	idleSCO := false
	for offset := 9; offset < len(config); {
		length := int(config[offset])
		descriptor := config[offset : offset+length]
		offset += length
		switch descriptor[1] {
		case 4:
			idleSCO = descriptor[2] == 1 && descriptor[3] == 0
			if idleSCO {
				descriptor = append([]byte(nil), descriptor...)
				descriptor[4] = 0
			}
		case 5:
			if idleSCO {
				continue
			}
		}
		out = append(out, descriptor...)
	}
	binary.LittleEndian.PutUint16(out[2:4], uint16(len(out)))
	return out
}

// intel80870032ReferenceConfigurationWithEventPacketSize preserves the
// captured Intel topology while allowing a local interrupt-budget experiment.
// Some macOS USB host-controller states reject a 64-byte interrupt pipe with
// IOUSBHostErrorDomain -536870181; 16 bytes is a legal HCI event max packet
// size and lets us separate descriptor budgeting from HFP/SCO behavior.
func intel80870032ReferenceConfigurationWithEventPacketSize(eventPacketSize uint16) []byte {
	if eventPacketSize != 16 && eventPacketSize != 64 {
		eventPacketSize = 64
	}
	b := make([]byte, 0, 200)
	b = append(b, 9, 2, 0, 0, 2, 1, 0, 0xE0, 0x32)

	// Interface 0: interrupt events, then bulk OUT/IN ACL endpoints.
	b = append(b, 9, 4, 0, 0, 3, 0xE0, 0x01, 0x01, 0)
	b = append(b, 7, 5, 0x81, 0x03, byte(eventPacketSize), byte(eventPacketSize>>8), 1)
	b = append(b, 7, 5, 0x02, 0x02, 64, 0, 1)
	b = append(b, 7, 5, 0x82, 0x02, 64, 0, 1)

	// Interface 1: the captured controller exposes isochronous OUT before IN
	// at alt 0 and alts 1..6. Preserve packet sizes and order byte-for-byte.
	for alt, packet := range []uint16{0, 9, 17, 25, 33, 49, 63} {
		b = append(b, 9, 4, 1, byte(alt), 2, 0xE0, 0x01, 0x01, 0)
		b = append(b, 7, 5, 0x03, 0x01, byte(packet), byte(packet>>8), 1)
		b = append(b, 7, 5, 0x83, 0x01, byte(packet), byte(packet>>8), 1)
	}
	binary.LittleEndian.PutUint16(b[2:4], uint16(len(b)))
	return b
}

// intel80870032ReferenceConfigurationWithBulkSerializationAlt keeps every
// captured Intel descriptor byte unchanged and inserts only the optional
// Bluetooth USB Bulk Serialization alternate setting that the successful
// 10/10 IOUSBLib probe explicitly selected. This avoids falling back to the
// unrelated generic configuration when testing the captured HCI response
// profile over the proven bulk path.
func intel80870032ReferenceConfigurationWithBulkSerializationAlt() []byte {
	return intel80870032ReferenceConfigurationWithBulkSerializationAltAndEventPacketSize(64)
}

func intel80870032ReferenceConfigurationWithBulkSerializationAltAndEventPacketSize(eventPacketSize uint16) []byte {
	config := intel80870032ReferenceConfigurationWithEventPacketSize(eventPacketSize)
	insertAt := -1
	for offset := 9; offset+2 <= len(config); {
		length := int(config[offset])
		if length < 2 || offset+length > len(config) {
			return config
		}
		if config[offset+1] == 4 && length >= 9 && config[offset+2] == 1 && config[offset+3] == 0 {
			insertAt = offset
			break
		}
		offset += length
	}
	if insertAt < 0 {
		return config
	}
	// Full-speed bulk endpoints use 64-byte maximum packets and bInterval 0.
	alt1 := []byte{
		9, 4, 0, 1, 2, 0xE0, 0x01, 0x01, 0,
		7, 5, 0x02, 0x02, 64, 0, 0,
		7, 5, 0x82, 0x02, 64, 0, 0,
	}
	withAlt := make([]byte, 0, len(config)+len(alt1))
	withAlt = append(withAlt, config[:insertAt]...)
	withAlt = append(withAlt, alt1...)
	withAlt = append(withAlt, config[insertAt:]...)
	binary.LittleEndian.PutUint16(withAlt[2:4], uint16(len(withAlt)))
	return withAlt
}

// intelReferenceBOSDescriptor reproduces the BOS captured from this test Mac's
// built-in 8087:0032 controller. Keep it restricted to local Intel descriptor
// experiments; production does not impersonate Intel hardware.
func intelReferenceBOSDescriptor() []byte {
	return []byte{5, 0x0F, 0x0C, 0, 1, 7, 0x10, 2, 0x0E, 4, 0, 0}
}

func deviceDescriptor(product uint16) []byte {
	return deviceDescriptorForIdentity(genericUSBIdentity(product))
}

func deviceDescriptorForIdentity(identity USBIdentityProfile) []byte {
	b := []byte{
		18, 1, byte(identity.BCDUSB), byte(identity.BCDUSB >> 8),
		identity.DeviceClass, identity.DeviceSubClass, identity.DeviceProtocol, 64,
	}
	b = appendLE16(b, identity.VendorID)
	b = appendLE16(b, identity.ProductID)
	b = appendLE16(b, identity.BCDDevice)
	b = append(b, identity.ManufacturerIndex, identity.ProductIndex, identity.SerialIndex, 1)
	return b
}

func normalizeBluetoothUSBSpeed(speed uint32) uint32 {
	// USB Bluetooth HCI devices use Full-Speed or High-Speed. Low-speed USB
	// does not permit the bulk and isochronous endpoints this device exposes.
	if speed != 2 && speed != 3 {
		return 3
	}
	return speed
}

func configurationDescriptor() []byte { return configurationDescriptorForSpeed(3) }

func configurationDescriptorForSpeed(speed uint32) []byte {
	return configurationDescriptorWithOptions(normalizeBluetoothUSBSpeed(speed), true, false)
}

func configurationDescriptorWithIdleSCO(speed uint32, advertiseIdleSCO bool) []byte {
	return configurationDescriptorWithOptions(speed, advertiseIdleSCO, false)
}

func configurationDescriptorWithOptions(speed uint32, advertiseIdleSCO, includeIAD bool) []byte {
	return configurationDescriptorWithEventPacketSize(speed, advertiseIdleSCO, includeIAD, 16)
}

func configurationDescriptorWithEventPacketSize(speed uint32, advertiseIdleSCO, includeIAD bool, eventPacketSize uint16) []byte {
	return configurationDescriptorWithOptionsAndEventPacketSize(speed, advertiseIdleSCO, includeIAD, eventPacketSize, true)
}

func configurationDescriptorWithOptionsAndEventPacketSize(speed uint32, advertiseIdleSCO, includeIAD bool, eventPacketSize uint16, includeBulkSerializationAlt bool) []byte {
	speed = normalizeBluetoothUSBSpeed(speed)
	if eventPacketSize != 16 && eventPacketSize != 64 {
		eventPacketSize = 16
	}
	b := make([]byte, 0, 192)
	// Configuration header; total length is patched at the end.
	// This software device has no remote-wakeup implementation; advertise only
	// the mandatory configuration bit and self-powered virtual-device status.
	b = append(b, 9, 2, 0, 0, 2, 1, 0, 0xC0, 0)
	if includeIAD {
		// Bluetooth USB requires an IAD when the controller function belongs to
		// a composite device. Keep it selectable for the adoption matrix.
		b = append(b, 8, 0x0B, 0, 2, 0xE0, 0x01, 0x01, 0)
	}

	// HCI interface: commands on EP0, events on interrupt IN, ACL on bulk IN/OUT.
	b = append(b, 9, 4, 0, 0, 3, 0xE0, 0x01, 0x01, 0)
	b = append(b, 7, 5, 0x81, 0x03, byte(eventPacketSize), byte(eventPacketSize>>8), 1)
	bulkPacket := uint16(512)
	if speed != 3 {
		bulkPacket = 64
	}
	b = append(b, 7, 5, 0x82, 0x02, byte(bulkPacket), byte(bulkPacket>>8), 0)
	b = append(b, 7, 5, 0x02, 0x02, byte(bulkPacket), byte(bulkPacket>>8), 0)
	// USB Bulk Serialization is an optional Bluetooth HCI transport alternate.
	// Keep it available in the normal profile, but allow a physical-controller
	// comparison profile that exposes only the conventional single HCI setting.
	if includeBulkSerializationAlt {
		b = append(b, 9, 4, 0, 1, 2, 0xE0, 0x01, 0x01, 0)
		b = append(b, 7, 5, 0x82, 0x02, byte(bulkPacket), byte(bulkPacket>>8), 0)
		b = append(b, 7, 5, 0x02, 0x02, byte(bulkPacket), byte(bulkPacket>>8), 0)
	}

	// This compatibility profile exposes zero-bandwidth isochronous endpoint
	// descriptors in alternate setting 0. A strict/spec-oriented profile can
	// omit them so the default SCO setting has no endpoints.
	if advertiseIdleSCO {
		b = append(b, 9, 4, 1, 0, 2, 0xE0, 0x01, 0x01, 0)
		b = append(b, 7, 5, 0x83, 1, 0, 0, 1)
		b = append(b, 7, 5, 0x03, 1, 0, 0, 1)
	} else {
		b = append(b, 9, 4, 1, 0, 0, 0xE0, 0x01, 0x01, 0)
	}

	// Standard Bluetooth USB transport alternate settings.  Windows selects
	// one of these packet sizes when HFP audio becomes active.
	// Settings 1–5 cover legacy CVSD bandwidth levels; setting 6 is the
	// 63-byte mSBC transport required by the Bluetooth HCI-USB descriptor table.
	packetSizes := []uint16{9, 17, 25, 33, 49, 63}
	isoInterval := byte(1) // Full-speed frames are 1 ms.
	if speed == 3 {
		isoInterval = 4 // High-speed bInterval is logarithmic: 4 means 1 ms.
	}
	for i, sz := range packetSizes {
		alt := byte(i + 1)
		b = append(b, 9, 4, 1, alt, 2, 0xE0, 0x01, 0x01, 0)
		b = append(b, 7, 5, 0x83, 0x01, byte(sz), byte(sz>>8), isoInterval)
		b = append(b, 7, 5, 0x03, 0x01, byte(sz), byte(sz>>8), isoInterval)
	}

	binary.LittleEndian.PutUint16(b[2:4], uint16(len(b)))
	return b
}

func stringDescriptor(s string) []byte {
	runes := []rune(s)
	b := make([]byte, 2+len(runes)*2)
	b[0] = byte(len(b))
	b[1] = 3
	p := 2
	for _, r := range runes {
		binary.LittleEndian.PutUint16(b[p:p+2], uint16(r))
		p += 2
	}
	return b
}

func getUSBDescriptor(product uint16, controllerName, serial string, typ, index byte) []byte {
	return getUSBDescriptorForSpeed(product, controllerName, serial, typ, index, 3)
}

func getUSBDescriptorForSpeed(product uint16, controllerName, serial string, typ, index byte, speed uint32) []byte {
	return getUSBDescriptorForIdentity(genericUSBIdentity(product), controllerName, serial, typ, index, speed)
}

func getUSBDescriptorForIdentity(identity USBIdentityProfile, controllerName, serial string, typ, index byte, speed uint32) []byte {
	switch typ {
	case 1:
		return deviceDescriptorForIdentity(identity)
	case 2:
		return configurationDescriptorForSpeed(speed)
	case 3:
		switch {
		case index == 0:
			return []byte{4, 3, 0x09, 0x04}
		case identity.ManufacturerIndex != 0 && index == identity.ManufacturerIndex:
			manufacturer := identity.Manufacturer
			if manufacturer == "" {
				manufacturer = "Tarek Wasfy and AI"
			}
			return stringDescriptor(manufacturer)
		case identity.ProductIndex != 0 && index == identity.ProductIndex:
			if identity.Product != "" {
				return stringDescriptor(identity.Product)
			}
			return stringDescriptor(controllerName)
		case identity.SerialIndex != 0 && index == identity.SerialIndex:
			return stringDescriptor(serial)
		}
	}
	return nil
}
