package usbipclient

import (
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func planFixture() DescriptorReport {
	return DescriptorReport{
		Device:                  Device{Speed: 2, Vendor: 0xffff, Product: 0x5340},
		DeviceDescriptor:        "1201000202020040ffff4053000101020301",
		ConfigurationDescriptor: "090243000201008032090400000102020100052400100105240100010424020605240600010705830310001009040100020a0000000705010240000007058202400000",
	}
}

func TestBluetoothFullSpeedIdleSCOEndpointsAreAccepted(t *testing.T) {
	device := []byte{18, 1, 0, 2, 0, 0, 0, 64, 0xfe, 0xca, 0x11, 0x40, 0, 1, 1, 2, 3, 1}
	config := []byte{
		9, 2, 55, 0, 1, 1, 0, 0x80, 50,
		9, 4, 1, 0, 2, 0xe0, 1, 1, 0,
		7, 5, 0x83, 1, 0, 0, 1,
		7, 5, 0x03, 1, 0, 0, 1,
		9, 4, 1, 1, 2, 0xe0, 1, 1, 0,
		7, 5, 0x83, 1, 9, 0, 1,
		7, 5, 0x03, 1, 9, 0, 1,
	}
	for _, class := range []byte{0xe0, 0xff} {
		for _, speed := range []uint32{SpeedFull, SpeedHigh} {
			name := map[byte]string{0xe0: "class-e0", 0xff: "vendor-class"}[class] + "/" +
				map[uint32]string{SpeedFull: "full-speed", SpeedHigh: "high-speed"}[speed]
			t.Run(name, func(t *testing.T) {
				deviceCase := append([]byte(nil), device...)
				deviceCase[4], deviceCase[5], deviceCase[6] = class, 1, 1
				configCase := append([]byte(nil), config...)
				configCase[14], configCase[37] = class, class
				report := DescriptorReport{
					Device:                  Device{Speed: speed, Vendor: 0xcafe, Product: 0x4011},
					DeviceDescriptor:        hex.EncodeToString(deviceCase),
					ConfigurationDescriptor: hex.EncodeToString(configCase),
				}
				plan, err := report.Plan()
				if err != nil {
					t.Fatalf("valid Bluetooth zero-bandwidth SCO alternate was rejected: %v", err)
				}
				if len(plan.Endpoints) != 4 || plan.Endpoints[0].Address != 0x83 || plan.Endpoints[0].MaxPacket != 0 || plan.Endpoints[0].AlternateSetting != 0 ||
					plan.Endpoints[1].Address != 0x03 || plan.Endpoints[1].MaxPacket != 0 || plan.Endpoints[1].AlternateSetting != 0 ||
					plan.Endpoints[2].Address != 0x83 || plan.Endpoints[2].MaxPacket != 9 || plan.Endpoints[2].AlternateSetting != 1 ||
					plan.Endpoints[3].Address != 0x03 || plan.Endpoints[3].MaxPacket != 9 || plan.Endpoints[3].AlternateSetting != 1 {
					t.Fatalf("unexpected Bluetooth SCO alternate plan: %+v", plan.Endpoints)
				}
			})
		}
	}
}

func TestCDCPlan(t *testing.T) {
	r := planFixture()
	p, err := r.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if p.Configuration != 1 || p.ControlMaxPacket != 64 || len(p.Interfaces) != 2 || len(p.Endpoints) != 3 {
		t.Fatalf("bad topology: %+v", p)
	}
	if p.Endpoints[0].Address != 0x83 || p.Endpoints[0].TransferType != "interrupt" || p.Endpoints[0].Interface != 0 {
		t.Fatalf("bad notification endpoint: %+v", p.Endpoints[0])
	}
	if p.Endpoints[0].USBIPInterval != 16 {
		t.Fatalf("full-speed interrupt interval was lost: %+v", p.Endpoints[0])
	}
	if p.Endpoints[1].Address != 1 || p.Endpoints[2].Address != 0x82 || p.Endpoints[1].Interface != 1 || p.Endpoints[1].MaxPacket != 64 {
		t.Fatalf("bad data endpoints: %+v", p.Endpoints)
	}
}

func TestPlanRejectsEndpointAddressSharedByInterface255AndZero(t *testing.T) {
	r := planFixture()
	config := []byte{
		9, 2, 41, 0, 2, 1, 0, 0x80, 50,
		9, 4, 255, 0, 1, 0xff, 0, 0, 0,
		7, 5, 0x81, 2, 64, 0, 0,
		9, 4, 0, 0, 1, 0xff, 0, 0, 0,
		7, 5, 0x81, 2, 64, 0, 0,
	}
	r.ConfigurationDescriptor = hex.EncodeToString(config)
	if _, err := r.Plan(); err == nil {
		t.Fatal("duplicate endpoint address across interfaces was accepted")
	}
}

func TestPlanRejectsInvalidDescriptors(t *testing.T) {
	cases := []struct {
		name   string
		change func(*DescriptorReport, []byte)
	}{
		{"identity", func(r *DescriptorReport, _ []byte) { r.Device.Vendor = 1 }},
		{"speed", func(r *DescriptorReport, _ []byte) { r.Device.Speed = 3 }},
		{"zero config", func(_ *DescriptorReport, c []byte) { c[5] = 0 }},
		{"total length", func(_ *DescriptorReport, c []byte) { c[2]++ }},
		{"interface count", func(_ *DescriptorReport, c []byte) { c[4]++ }},
		{"endpoint count", func(_ *DescriptorReport, c []byte) { c[13]++ }},
		{"alternate", func(_ *DescriptorReport, c []byte) { c[12] = 1 }},
		{"duplicate interface", func(_ *DescriptorReport, c []byte) { c[46] = 0 }},
		{"zero length", func(_ *DescriptorReport, c []byte) { c[18] = 0 }},
		{"overrun", func(_ *DescriptorReport, c []byte) { c[60] = 8 }},
		{"endpoint zero", func(_ *DescriptorReport, c []byte) { c[62] = 0x80 }},
		{"endpoint reserved bits", func(_ *DescriptorReport, c []byte) { c[62] = 0x92 }},
		{"duplicate endpoint", func(_ *DescriptorReport, c []byte) { c[62] = 1 }},
		{"isochronous", func(_ *DescriptorReport, c []byte) { c[63] = 1 }},
		{"bulk packet", func(_ *DescriptorReport, c []byte) { c[64] = 65 }},
		{"interrupt interval", func(_ *DescriptorReport, c []byte) { c[43] = 0 }},
		{"orphan endpoint", func(_ *DescriptorReport, c []byte) { c[10] = 5 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := planFixture()
			c, _ := hex.DecodeString(r.ConfigurationDescriptor)
			tc.change(&r, c)
			r.ConfigurationDescriptor = hex.EncodeToString(c)
			if _, err := r.Plan(); err == nil {
				t.Fatal("invalid descriptor accepted")
			}
		})
	}
}

// The transport and endpoint plan do not whitelist our CDC VID/PID or class.
func TestPlanAcceptsOtherDeviceIdentitiesAndClasses(t *testing.T) {
	r := planFixture()
	r.Device.Vendor = 0x1234
	r.Device.Product = 0x5678
	device, _ := hex.DecodeString(r.DeviceDescriptor)
	binary.LittleEndian.PutUint16(device[8:10], r.Device.Vendor)
	binary.LittleEndian.PutUint16(device[10:12], r.Device.Product)
	device[4] = 0xff
	config, _ := hex.DecodeString(r.ConfigurationDescriptor)
	config[14] = 0xff
	config[49] = 0xff
	r.DeviceDescriptor = hex.EncodeToString(device)
	r.ConfigurationDescriptor = hex.EncodeToString(config)
	plan, err := r.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Endpoints) != 3 || plan.Interfaces[0].Class != 0xff || plan.Interfaces[1].Class != 0xff {
		t.Fatalf("device class affected generic endpoint plan: %+v", plan)
	}
}
