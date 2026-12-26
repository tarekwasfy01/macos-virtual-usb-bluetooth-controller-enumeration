// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
package usbipclient

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
)

// DescriptorReport reads standard descriptors without setting configuration,
// modifying line state, or registering a device in the local operating system.
type DescriptorReport struct {
	Device                  Device `json:"device"`
	DeviceDescriptor        string `json:"deviceDescriptorHex"`
	ConfigurationDescriptor string `json:"configurationDescriptorHex"`
	InterfaceCount          int    `json:"interfaceCount"`
	EndpointCount           int    `json:"endpointCount"`
}

func (s *Session) Inspect(ctx context.Context) (DescriptorReport, error) {
	r := DescriptorReport{Device: s.Device}
	read := func(kind byte, length uint16) ([]byte, error) {
		setup := [8]byte{0x80, 6, 0, kind, 0, 0, byte(length), byte(length >> 8)}
		return s.Transfer(ctx, 0, true, setup, nil, uint32(length))
	}
	device, err := read(1, 18)
	if err != nil {
		return r, err
	}
	if len(device) != 18 || device[0] != 18 || device[1] != 1 {
		return r, fmt.Errorf("invalid USB device descriptor")
	}
	if binary.LittleEndian.Uint16(device[8:10]) != s.Device.Vendor || binary.LittleEndian.Uint16(device[10:12]) != s.Device.Product {
		return r, fmt.Errorf("descriptor identity differs from imported device")
	}
	r.DeviceDescriptor = hex.EncodeToString(device)
	header, err := read(2, 9)
	if err != nil {
		return r, err
	}
	if len(header) != 9 || header[0] != 9 || header[1] != 2 {
		return r, fmt.Errorf("invalid configuration header")
	}
	length := binary.LittleEndian.Uint16(header[2:4])
	if length < 9 {
		return r, fmt.Errorf("invalid configuration total length")
	}
	config, err := read(2, length)
	if err != nil {
		return r, err
	}
	if len(config) != int(length) || config[0] != 9 || config[1] != 2 || binary.LittleEndian.Uint16(config[2:4]) != length {
		return r, fmt.Errorf("truncated or inconsistent configuration")
	}
	for offset := 0; offset < len(config); {
		if len(config)-offset < 2 {
			return r, fmt.Errorf("truncated descriptor at %d", offset)
		}
		size := int(config[offset])
		if size < 2 || size > len(config)-offset {
			return r, fmt.Errorf("invalid descriptor length at %d", offset)
		}
		switch config[offset+1] {
		case 4:
			if size < 9 {
				return r, fmt.Errorf("short interface descriptor")
			}
			r.InterfaceCount++
		case 5:
			if size < 7 {
				return r, fmt.Errorf("short endpoint descriptor")
			}
			r.EndpointCount++
		}
		offset += size
	}
	r.ConfigurationDescriptor = hex.EncodeToString(config)
	return r, nil
}
