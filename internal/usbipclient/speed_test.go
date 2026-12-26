// SPDX-License-Identifier: MIT
// Speed/EP0 cases adapted from jiegec/usbip src/device.rs tests,
// commit d5774284bfc2a63f2237b095fb9d118b1a08a720.
// Copyright (c) 2020-2025 Jiajie Chen
// Copyright (c) 2026 Tarek Wasfy (Go adaptation).
package usbipclient

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestUpstreamSpeedAndEP0Cases(t *testing.T) {
	for _, tc := range []struct {
		speed uint32
		field uint8
	}{{SpeedLow, 8}, {SpeedFull, 64}, {SpeedHigh, 64}, {SpeedSuper, 9}, {SpeedSuperPlus, 9}} {
		if got := DefaultControlPacketField(tc.speed); got != tc.field {
			t.Fatalf("speed %d: EP0=%d, want %d", tc.speed, got, tc.field)
		}
	}
	if SpeedHigh != 3 || SpeedSuper != 5 || SpeedSuperPlus != 6 {
		t.Fatal("USB/IP wire speed numbering changed")
	}
}
func endpointVectorReport(speed uint32, endpoint []byte) DescriptorReport {
	r := planFixture()
	r.Device.Speed = speed
	config := []byte{9, 2, 25, 0, 1, 1, 0, 0x80, 50, 9, 4, 0, 0, 1, 0xff, 0, 0, 0}
	config = append(config, endpoint...)
	r.ConfigurationDescriptor = hex.EncodeToString(config)
	return r
}
func TestUpstreamPythonEndpointVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/upstream-endpoints.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Name        string
		Speed       uint32
		EndpointHex string
	}
	if err = json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	for _, vector := range vectors {
		t.Run(vector.Name, func(t *testing.T) {
			endpoint, err := hex.DecodeString(vector.EndpointHex)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := endpointVectorReport(vector.Speed, endpoint).Plan()
			if vector.Speed == SpeedSuper {
				if err == nil {
					t.Fatal("SuperSpeed accepted before companion support")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			ep := plan.Endpoints[0]
			raw := binary.LittleEndian.Uint16(endpoint[4:6])
			if ep.DescriptorMaxPacket != raw || ep.MaxPacket != raw&0x7ff || ep.Address != endpoint[2] {
				t.Fatalf("Python vector decoded incorrectly: %+v", ep)
			}
			if vector.Name == "hs-interrupt" && (ep.ServiceIntervalMicros != 1000 || ep.Transactions != 1) {
				t.Fatalf("wrong high-speed polling interval: %+v", ep)
			}
			if vector.Name == "hs-interrupt-three" && (ep.ServiceIntervalMicros != 125 || ep.Transactions != 3) {
				t.Fatalf("high-bandwidth metadata lost: %+v", ep)
			}
		})
	}
}
func TestHighSpeedDescriptorBounds(t *testing.T) {
	for _, tc := range []struct {
		name     string
		endpoint []byte
	}{
		{"bulk64", []byte{7, 5, 1, 2, 64, 0, 0}},
		{"bulk multiplier", []byte{7, 5, 1, 2, 0, 10, 0}},
		{"interrupt interval zero", []byte{7, 5, 0x81, 3, 0, 4, 0}},
		{"interrupt interval 17", []byte{7, 5, 0x81, 3, 0, 4, 17}},
		{"interrupt packet zero", []byte{7, 5, 0x81, 3, 0, 0, 1}},
		{"interrupt reserved multiplier", []byte{7, 5, 0x81, 3, 0, 28, 1}},
		{"interrupt reserved bit", []byte{7, 5, 0x81, 3, 0, 36, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := endpointVectorReport(SpeedHigh, tc.endpoint).Plan(); err == nil {
				t.Fatal("invalid HS endpoint accepted")
			}
		})
	}
	r := endpointVectorReport(SpeedHigh, []byte{7, 5, 1, 2, 0, 2, 0})
	device, _ := hex.DecodeString(r.DeviceDescriptor)
	device[7] = 8
	r.DeviceDescriptor = hex.EncodeToString(device)
	if _, err := r.Plan(); err == nil {
		t.Fatal("invalid high-speed control packet accepted")
	}
}

func TestUpstreamPythonConfigurationVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/upstream-configurations.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Name             string
		Speed            uint32
		ConfigurationHex string
	}
	if err = json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	for _, vector := range vectors {
		t.Run(vector.Name, func(t *testing.T) {
			report := planFixture()
			report.Device.Speed = vector.Speed
			device, _ := hex.DecodeString(report.DeviceDescriptor)
			device[7] = DefaultControlPacketField(vector.Speed)
			report.DeviceDescriptor = hex.EncodeToString(device)
			report.ConfigurationDescriptor = vector.ConfigurationHex
			plan, err := report.Plan()
			if err != nil {
				t.Fatal(err)
			}
			switch vector.Name {
			case "alternate-setting-reference":
				if len(plan.Interfaces) != 2 || len(plan.Endpoints) != 1 || plan.Endpoints[0].AlternateSetting != 1 {
					t.Fatalf("alternate-setting topology not preserved: %+v", plan)
				}
			case "low-speed-interrupt":
				if plan.ControlMaxPacket != 8 || len(plan.Endpoints) != 1 || plan.Endpoints[0].MaxPacket != 8 || plan.Endpoints[0].ServiceIntervalMicros != 10000 {
					t.Fatalf("invalid low-speed plan: %+v", plan)
				}
			case "two-generic-interfaces":
				if len(plan.Interfaces) != 2 || len(plan.Endpoints) != 2 || plan.Endpoints[1].Interface != 1 {
					t.Fatalf("interfaces not preserved: %+v", plan)
				}
			}
		})
	}
}
func TestLowSpeedEndpointBounds(t *testing.T) {
	for _, endpoint := range [][]byte{{7, 5, 1, 2, 8, 0, 10}, {7, 5, 0x81, 3, 9, 0, 10}, {7, 5, 0x81, 3, 8, 0, 0}} {
		report := endpointVectorReport(SpeedLow, endpoint)
		device, _ := hex.DecodeString(report.DeviceDescriptor)
		device[7] = 8
		report.DeviceDescriptor = hex.EncodeToString(device)
		if _, err := report.Plan(); err == nil {
			t.Fatalf("invalid low-speed endpoint accepted: %x", endpoint)
		}
	}
	report := endpointVectorReport(SpeedLow, []byte{7, 5, 0x81, 3, 8, 0, 10})
	if _, err := report.Plan(); err == nil {
		t.Fatal("low-speed EP0 size 64 accepted")
	}
}
