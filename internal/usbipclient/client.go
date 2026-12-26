// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
// Package usbipclient implements standard USB/IP management and control, bulk,
// interrupt, and isochronous transfers. It does not register devices with the OS.
package usbipclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

const maxTransfer = 16 << 20

type Device struct {
	Path, BusID        string
	Bus, Number, Speed uint32
	Vendor, Product    uint16
	Interfaces         [][4]byte
}

func exchangeHeader(c net.Conn, op uint16) error {
	if err := binary.Write(c, binary.BigEndian, [2]uint32{uint32(protocolVersion)<<16 | uint32(op), 0}); err != nil {
		return err
	}
	var h [8]byte
	if _, err := io.ReadFull(c, h[:]); err != nil {
		return err
	}
	if binary.BigEndian.Uint16(h[:2]) != protocolVersion || binary.BigEndian.Uint16(h[2:4]) != op&0x7fff || binary.BigEndian.Uint32(h[4:]) != 0 {
		return fmt.Errorf("USB/IP management rejected: %x", h)
	}
	return nil
}
func readDevice(r io.Reader) (Device, uint8, error) {
	var b [312]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return Device{}, 0, err
	}
	d := Device{Path: strings.TrimRight(string(b[:256]), "\x00"), BusID: strings.TrimRight(string(b[256:288]), "\x00"), Bus: binary.BigEndian.Uint32(b[288:292]), Number: binary.BigEndian.Uint32(b[292:296]), Speed: binary.BigEndian.Uint32(b[296:300]), Vendor: binary.BigEndian.Uint16(b[300:302]), Product: binary.BigEndian.Uint16(b[302:304])}
	return d, b[311], nil
}
func dial(ctx context.Context, address string) (net.Conn, error) {
	c, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", address)
	if err == nil {
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	}
	return c, err
}
func List(ctx context.Context, address string) ([]Device, error) {
	c, err := dial(ctx, address)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if err = exchangeHeader(c, opReqDevlist); err != nil {
		return nil, err
	}
	var count uint32
	if err = binary.Read(c, binary.BigEndian, &count); err != nil {
		return nil, err
	}
	if count > 256 {
		return nil, fmt.Errorf("device count %d exceeds limit", count)
	}
	devices := make([]Device, 0, count)
	for i := uint32(0); i < count; i++ {
		d, n, e := readDevice(c)
		if e != nil {
			return nil, e
		}
		d.Interfaces = make([][4]byte, n)
		if e = binary.Read(c, binary.BigEndian, &d.Interfaces); e != nil {
			return nil, e
		}
		devices = append(devices, d)
	}
	return devices, nil
}

func Import(ctx context.Context, address, busid string) (*Session, error) {
	if len(busid) == 0 || len(busid) > 31 || strings.ContainsRune(busid, 0) {
		return nil, fmt.Errorf("invalid bus ID")
	}
	c, err := dial(ctx, address)
	if err != nil {
		return nil, err
	}
	// Import requests carry the bus ID before the response header.
	var request [40]byte
	binary.BigEndian.PutUint16(request[:2], protocolVersion)
	binary.BigEndian.PutUint16(request[2:4], opReqImport)
	copy(request[8:], busid)
	if _, err = io.Copy(c, bytes.NewReader(request[:])); err != nil {
		c.Close()
		return nil, err
	}
	var h [8]byte
	if _, err = io.ReadFull(c, h[:]); err != nil {
		c.Close()
		return nil, err
	}
	if binary.BigEndian.Uint16(h[:2]) != protocolVersion || binary.BigEndian.Uint16(h[2:4]) != 3 || binary.BigEndian.Uint32(h[4:]) != 0 {
		c.Close()
		return nil, fmt.Errorf("import rejected: %x", h)
	}
	d, _, err := readDevice(c)
	if err != nil {
		c.Close()
		return nil, err
	}
	if d.BusID != busid || d.Bus > 65535 || d.Number > 65535 {
		c.Close()
		return nil, fmt.Errorf("invalid imported device identity")
	}
	return newSession(c, d), nil
}
