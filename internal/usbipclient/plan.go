// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
package usbipclient

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
)

// AttachmentPlan describes a low/full/high-speed device's complete configuration.
// It is preparation for native attachment, not proof that macOS has attached it.
type AttachmentPlan struct {
	Speed            uint32          `json:"speed"`
	Configuration    uint8           `json:"configuration"`
	ControlMaxPacket uint8           `json:"controlMaxPacket"`
	Interfaces       []InterfacePlan `json:"interfaces"`
	Endpoints        []EndpointPlan  `json:"endpoints"`
}
type InterfacePlan struct {
	Number           uint8 `json:"number"`
	AlternateSetting uint8 `json:"alternateSetting"`
	Class            uint8 `json:"class"`
	Subclass         uint8 `json:"subclass"`
	Protocol         uint8 `json:"protocol"`
}
type EndpointPlan struct {
	Address               uint8  `json:"address"`
	Interface             uint8  `json:"interface"`
	AlternateSetting      uint8  `json:"alternateSetting"`
	TransferType          string `json:"transferType"`
	MaxPacket             uint16 `json:"maxPacket"`
	Interval              uint8  `json:"interval"`
	DescriptorMaxPacket   uint16 `json:"descriptorMaxPacket"`
	Transactions          uint8  `json:"transactionsPerMicroframe"`
	ServiceIntervalMicros uint32 `json:"serviceIntervalMicros,omitempty"`
	USBIPInterval         uint32 `json:"usbipInterval,omitempty"`
}

// Plan validates descriptors again so callers cannot bypass validation by
// constructing a DescriptorReport themselves. This topology model includes
// alternate settings and isochronous endpoints; native attachment may have a
// narrower supported profile.
func (r DescriptorReport) Plan() (AttachmentPlan, error) {
	var p AttachmentPlan
	device, err := hex.DecodeString(r.DeviceDescriptor)
	if err != nil || len(device) != 18 || device[0] != 18 || device[1] != 1 {
		return p, fmt.Errorf("invalid device descriptor")
	}
	if r.Device.Speed != SpeedLow && r.Device.Speed != SpeedFull && r.Device.Speed != SpeedHigh {
		return p, fmt.Errorf("transfer plan requires USB low, full or high speed")
	}
	p.Speed = r.Device.Speed
	if binary.LittleEndian.Uint16(device[8:10]) != r.Device.Vendor || binary.LittleEndian.Uint16(device[10:12]) != r.Device.Product {
		return p, fmt.Errorf("descriptor identity mismatch")
	}
	p.ControlMaxPacket = device[7]
	if p.Speed == SpeedLow && p.ControlMaxPacket != 8 {
		return p, fmt.Errorf("low-speed control packet must be 8 bytes")
	}
	if p.Speed == SpeedHigh && p.ControlMaxPacket != DefaultControlPacketField(SpeedHigh) {
		return p, fmt.Errorf("high-speed control packet must be 64 bytes")
	}
	switch p.ControlMaxPacket {
	case 8, 16, 32, 64:
	default:
		return p, fmt.Errorf("invalid full-speed control max packet")
	}
	config, err := hex.DecodeString(r.ConfigurationDescriptor)
	if err != nil || len(config) < 9 || config[0] != 9 || config[1] != 2 || int(binary.LittleEndian.Uint16(config[2:4])) != len(config) {
		return p, fmt.Errorf("invalid configuration descriptor")
	}
	p.Configuration = config[5]
	if p.Configuration == 0 {
		return p, fmt.Errorf("configuration value must be nonzero")
	}
	interfaces := map[uint8]map[uint8]bool{}
	// Keep owner IDs in a wider type: interface number 255 must not wrap to
	// the zero value used to mean "unowned".
	addressOwner := map[uint8]uint16{}
	altZero := map[uint8]bool{}
	current := -1
	currentAlt := uint8(0)
	expected, found := 0, 0
	finish := func() error {
		if current >= 0 && expected != found {
			return fmt.Errorf("interface %d alternate %d endpoint count mismatch", current, currentAlt)
		}
		return nil
	}
	for offset := 9; offset < len(config); {
		if len(config)-offset < 2 {
			return p, fmt.Errorf("truncated descriptor")
		}
		size := int(config[offset])
		if size < 2 || size > len(config)-offset {
			return p, fmt.Errorf("invalid descriptor length")
		}
		d := config[offset : offset+size]
		switch d[1] {
		case 2:
			return p, fmt.Errorf("nested configuration descriptor")
		case 4:
			if err := finish(); err != nil {
				return p, err
			}
			if len(d) != 9 {
				return p, fmt.Errorf("invalid interface descriptor")
			}
			if interfaces[d[2]] == nil {
				interfaces[d[2]] = map[uint8]bool{}
			}
			if interfaces[d[2]][d[3]] {
				return p, fmt.Errorf("duplicate interface alternate setting")
			}
			interfaces[d[2]][d[3]] = true
			if d[3] == 0 {
				altZero[d[2]] = true
			}
			current = int(d[2])
			currentAlt = d[3]
			expected = int(d[4])
			found = 0
			p.Interfaces = append(p.Interfaces, InterfacePlan{Number: d[2], AlternateSetting: d[3], Class: d[5], Subclass: d[6], Protocol: d[7]})
		case 5:
			if current < 0 || len(d) < 7 {
				return p, fmt.Errorf("invalid or orphan endpoint descriptor")
			}
			intf := p.Interfaces[len(p.Interfaces)-1]
			uac1Endpoint := len(d) == 9 && d[3]&3 == 1 &&
				intf.Class == 1 && intf.Subclass == 2 && intf.Protocol == 0
			if len(d) != 7 && !uac1Endpoint {
				return p, fmt.Errorf("invalid endpoint descriptor length")
			}
			address := d[2]
			owner := uint16(current) + 1
			if address&0x70 != 0 || address&0xf == 0 || (addressOwner[address] != 0 && addressOwner[address] != owner) {
				return p, fmt.Errorf("invalid endpoint address or address shared across interfaces")
			}
			kind := ""
			attributes := d[3] & 3
			switch attributes {
			case 2:
				if d[3] != 2 {
					return p, fmt.Errorf("invalid bulk endpoint attributes")
				}
				kind = "bulk"
			case 3:
				if d[3] != 3 {
					return p, fmt.Errorf("invalid interrupt endpoint attributes")
				}
				kind = "interrupt"
			case 1:
				if d[3]&0xc0 != 0 {
					return p, fmt.Errorf("reserved isochronous endpoint attributes")
				}
				kind = "isochronous"
			default:
				return p, fmt.Errorf("unsupported endpoint attributes 0x%02x", d[3])
			}
			rawPacket := binary.LittleEndian.Uint16(d[4:6])
			packet := rawPacket & 0x7ff
			bluetoothHCIInterface := (intf.Class == 0xe0 || intf.Class == 0xff) &&
				intf.Subclass == 1 && intf.Protocol == 1
			idleBluetoothSCO := rawPacket == 0 && d[3] == 1 && currentAlt == 0 &&
				bluetoothHCIInterface
			transactions := uint8(1)
			intervalMicros := uint32(0)
			usbipInterval := uint32(0)
			if p.Speed == SpeedLow {
				if kind == "isochronous" {
					return p, fmt.Errorf("low-speed isochronous endpoints are invalid")
				}
				if kind != "interrupt" || rawPacket != packet || packet == 0 || packet > 8 || d[6] == 0 {
					return p, fmt.Errorf("invalid low-speed interrupt endpoint")
				}
				intervalMicros = uint32(d[6]) * 1000
				usbipInterval = uint32(d[6])
			} else if p.Speed == SpeedFull {
				if rawPacket != packet {
					return p, fmt.Errorf("reserved full-speed packet bits")
				}
				if kind == "isochronous" {
					if (packet == 0 && !idleBluetoothSCO) || packet > 1023 || d[6] == 0 || d[6] > 16 {
						return p, fmt.Errorf("invalid full-speed isochronous endpoint")
					}
					intervalMicros = uint32(d[6]) * 1000
					usbipInterval = uint32(d[6])
				}
				if kind == "bulk" && packet != 8 && packet != 16 && packet != 32 && packet != 64 {
					return p, fmt.Errorf("invalid full-speed bulk packet size")
				}
				if kind == "interrupt" {
					if packet == 0 || packet > 64 || d[6] == 0 {
						return p, fmt.Errorf("invalid full-speed interrupt endpoint")
					}
					intervalMicros = uint32(d[6]) * 1000
					usbipInterval = uint32(d[6])
				}
			} else {
				if kind == "bulk" {
					if rawPacket != 512 {
						return p, fmt.Errorf("high-speed bulk packet must be 512 bytes")
					}
				} else {
					multiplier := (rawPacket >> 11) & 3
					if rawPacket&0xe000 != 0 || multiplier == 3 || (packet == 0 && !idleBluetoothSCO) || packet > 1024 || d[6] < 1 || d[6] > 16 {
						return p, fmt.Errorf("invalid high-speed interrupt endpoint")
					}
					transactions = uint8(multiplier + 1)
					if kind == "interrupt" || kind == "isochronous" {
						intervalMicros = 125 << (d[6] - 1)
						usbipInterval = 1 << (d[6] - 1)
					}
				}
			}
			addressOwner[address] = owner
			found++
			for _, previous := range p.Endpoints {
				if previous.Address == address && previous.Interface == uint8(current) && previous.AlternateSetting == currentAlt {
					return p, fmt.Errorf("duplicate endpoint address in interface alternate setting")
				}
			}
			p.Endpoints = append(p.Endpoints, EndpointPlan{Address: address, Interface: uint8(current), AlternateSetting: currentAlt, TransferType: kind, MaxPacket: packet, Interval: d[6], DescriptorMaxPacket: rawPacket, Transactions: transactions, ServiceIntervalMicros: intervalMicros, USBIPInterval: usbipInterval})
		}
		offset += size
	}
	if err := finish(); err != nil {
		return p, err
	}
	if len(interfaces) != int(config[4]) || len(interfaces) == 0 {
		return p, fmt.Errorf("configuration interface count mismatch")
	}
	for number, settings := range interfaces {
		if !altZero[number] {
			return p, fmt.Errorf("interface %d has no alternate setting zero", number)
		}
		for alt := range settings {
			if alt > 0 && !settings[0] {
				return p, fmt.Errorf("interface %d alternate setting without zero", number)
			}
		}
	}
	return p, nil
}
