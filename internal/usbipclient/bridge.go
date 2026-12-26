// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
package usbipclient

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"sync"
)

// DeviceBridge routes endpoint addresses to an imported USB/IP session. It does
// not publish a native device. Control requests serialize with one another,
// while endpoint requests may remain pending concurrently. A long-polling
// interrupt-IN request must not block EP0 HCI commands behind the state lock.
type DeviceBridge struct {
	session    *Session
	plan       AttachmentPlan
	controlMu  sync.Mutex
	mu         sync.RWMutex
	configured bool
	address    uint8
	alternates map[uint8]uint8
}

func NewDeviceBridge(session *Session, report DescriptorReport) (*DeviceBridge, error) {
	if session == nil {
		return nil, fmt.Errorf("nil USB/IP session")
	}
	if session.Device.BusID != report.Device.BusID || session.Device.Bus != report.Device.Bus || session.Device.Number != report.Device.Number || session.Device.Speed != report.Device.Speed || session.Device.Vendor != report.Device.Vendor || session.Device.Product != report.Device.Product {
		return nil, fmt.Errorf("plan does not belong to imported device")
	}
	plan, err := report.Plan()
	if err != nil {
		return nil, err
	}
	bridge := &DeviceBridge{session: session, plan: plan, alternates: make(map[uint8]uint8)}
	for _, intf := range plan.Interfaces {
		bridge.alternates[intf.Number] = 0
	}
	return bridge, nil
}

// Configured reports whether macOS has successfully selected the imported
// device's nonzero USB configuration. It is safe to poll while control requests
// run on endpoint workers.
func (b *DeviceBridge) Configured() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.configured
}

// IsPendingInterruptIN identifies interrupt-IN endpoints whose USB/IP poll
// should remain outstanding until data arrives or the host cancels it.
func (b *DeviceBridge) IsPendingInterruptIN(address uint8) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, ep := range b.plan.Endpoints {
		if ep.Address == address && ep.TransferType == "interrupt" && address&0x80 != 0 {
			return true
		}
	}
	return false
}

// Control forwards endpoint-zero setup packets. SET_ADDRESS belongs to the
// local virtual bus and must never readdress the already imported remote USB
// device. Configuration is enabled only after successful remote completion.
func (b *DeviceBridge) Control(ctx context.Context, setup [8]byte, data []byte) ([]byte, error) {
	completion, err := b.ControlDetailed(ctx, setup, data)
	if err == nil && setup[0]&0x80 == 0 && completion.ActualLength != uint32(binary.LittleEndian.Uint16(setup[6:8])) {
		err = io.ErrShortWrite
	}
	return completion.Data, err
}

func (b *DeviceBridge) ControlDetailed(ctx context.Context, setup [8]byte, data []byte) (TransferCompletion, error) {
	b.controlMu.Lock()
	defer b.controlMu.Unlock()
	if err := ctx.Err(); err != nil {
		return TransferCompletion{}, err
	}
	length := binary.LittleEndian.Uint16(setup[6:8])
	value := binary.LittleEndian.Uint16(setup[2:4])
	index := binary.LittleEndian.Uint16(setup[4:6])
	in := setup[0]&0x80 != 0
	if (in && len(data) != 0) || (!in && len(data) != int(length)) {
		return TransferCompletion{}, fmt.Errorf("control payload does not match setup")
	}
	standard := setup[0]&0x60 == 0
	if standard && setup[1] == 5 {
		b.mu.RLock()
		configured := b.configured
		b.mu.RUnlock()
		if setup[0] != 0 || value > 127 || index != 0 || length != 0 || configured {
			return TransferCompletion{}, fmt.Errorf("invalid SET_ADDRESS")
		}
		b.mu.Lock()
		b.address = uint8(value)
		b.mu.Unlock()
		return TransferCompletion{}, nil
	}
	setConfig := standard && setup[1] == 9
	if setConfig && (setup[0] != 0 || index != 0 || length != 0 || (value != 0 && value != uint16(b.plan.Configuration))) {
		return TransferCompletion{}, fmt.Errorf("unsupported SET_CONFIGURATION")
	}
	setInterface := standard && setup[1] == 11
	if setInterface {
		b.mu.RLock()
		configured := b.configured
		b.mu.RUnlock()
		if setup[0] != 0x01 || length != 0 || index > 255 || !configured {
			return TransferCompletion{}, fmt.Errorf("unsupported SET_INTERFACE")
		}
		knownAlternate := false
		for _, intf := range b.plan.Interfaces {
			if uint16(intf.Number) == index && uint16(intf.AlternateSetting) == value {
				knownAlternate = true
				break
			}
		}
		if !knownAlternate {
			return TransferCompletion{}, fmt.Errorf("SET_INTERFACE targets an unknown alternate setting")
		}
	}
	result, err := b.session.TransferDetailed(ctx, 0, in, setup, data, uint32(length))
	if err == nil {
		b.mu.Lock()
		if setConfig {
			b.configured = value != 0
			for interfaceNumber := range b.alternates {
				b.alternates[interfaceNumber] = 0
			}
		}
		if setInterface {
			b.alternates[uint8(index)] = uint8(value)
		}
		b.mu.Unlock()
	}
	if setConfig && os.Getenv("VCOM_USBIP_TRACE_CI") != "" {
		fmt.Fprintf(os.Stderr, "VCOM USB/IP SET_CONFIGURATION value=%d err=%v configured=%t\n", value, err, b.Configured())
	}
	return result, err
}

// Transfer uses the USB endpoint address (including bit 7 for IN), while the
// USB/IP wire carries the endpoint number and direction in separate fields.
func (b *DeviceBridge) Transfer(ctx context.Context, address uint8, data []byte, length uint32) ([]byte, error) {
	completion, err := b.TransferDetailed(ctx, address, data, length)
	if err == nil && address&0x80 == 0 && completion.ActualLength != length {
		err = io.ErrShortWrite
	}
	return completion.Data, err
}

func (b *DeviceBridge) TransferDetailed(ctx context.Context, address uint8, data []byte, length uint32) (TransferCompletion, error) {
	b.mu.RLock()
	if !b.configured {
		b.mu.RUnlock()
		if os.Getenv("VCOM_USBIP_TRACE_CI") != "" {
			fmt.Fprintf(os.Stderr, "VCOM USB/IP transfer rejected: not configured endpoint=0x%02x\n", address)
		}
		return TransferCompletion{}, fmt.Errorf("device is not configured")
	}
	for _, ep := range b.plan.Endpoints {
		if ep.Address != address || b.alternates[ep.Interface] != ep.AlternateSetting {
			continue
		}
		b.mu.RUnlock()
		in := address&0x80 != 0
		if in && len(data) != 0 || !in && uint32(len(data)) != length {
			return TransferCompletion{}, fmt.Errorf("endpoint payload does not match direction/length")
		}
		if ep.TransferType == "isochronous" {
			return b.transferIsochronous(ctx, ep, address, data, length)
		}
		if ep.TransferType == "interrupt" {
			if in {
				return b.session.TransferInterruptINPending(ctx, uint32(address&0xf), length, ep.USBIPInterval)
			}
			return b.session.TransferDetailedWithInterval(ctx, uint32(address&0xf), in, [8]byte{}, data, length, ep.USBIPInterval)
		}
		if ep.TransferType == "bulk" && in {
			return b.session.TransferBulkINPending(ctx, uint32(address&0xf), length)
		}
		result, err := b.session.TransferDetailed(ctx, uint32(address&0xf), in, [8]byte{}, data, length)
		return result, err
	}
	b.mu.RUnlock()
	return TransferCompletion{}, fmt.Errorf("endpoint 0x%02x is not in the active configuration", address)
}

// IsPendingIN reports whether an active input endpoint uses an event-driven
// read that should remain outstanding until data arrives or the endpoint is
// paused. USB/IP has no per-URB timeout field; the caller's context is the
// cancellation mechanism for both interrupt events and bulk HCI ACL data.
func (b *DeviceBridge) IsPendingIN(address uint8) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if !b.configured || address&0x80 == 0 {
		return false
	}
	for _, ep := range b.plan.Endpoints {
		if ep.Address == address && b.alternates[ep.Interface] == ep.AlternateSetting {
			return ep.TransferType == "interrupt" || ep.TransferType == "bulk"
		}
	}
	return false
}

// TransferIsochronousDetailed forwards one native isochronous service opportunity.
// The supplied frame is local to the virtual controller, so the remote controller
// schedules the transfer on its first available frame.
func (b *DeviceBridge) TransferIsochronousDetailed(ctx context.Context, address uint8, data []byte, length, _ uint32) (TransferCompletion, error) {
	b.mu.RLock()
	if !b.configured {
		b.mu.RUnlock()
		return TransferCompletion{}, fmt.Errorf("device is not configured")
	}
	for _, ep := range b.plan.Endpoints {
		if ep.Address == address && b.alternates[ep.Interface] == ep.AlternateSetting {
			b.mu.RUnlock()
			if ep.TransferType != "isochronous" {
				return TransferCompletion{}, fmt.Errorf("endpoint is not isochronous")
			}
			if (address&0x80 != 0 && len(data) != 0) || (address&0x80 == 0 && uint32(len(data)) != length) {
				return TransferCompletion{}, fmt.Errorf("endpoint payload does not match direction/length")
			}
			return b.transferIsochronous(ctx, ep, address, data, length)
		}
	}
	b.mu.RUnlock()
	return TransferCompletion{}, fmt.Errorf("endpoint 0x%02x is not in the active configuration", address)
}

func (b *DeviceBridge) transferIsochronous(ctx context.Context, ep EndpointPlan, address uint8, data []byte, length uint32) (TransferCompletion, error) {
	if err := ctx.Err(); err != nil {
		return TransferCompletion{}, err
	}
	if ep.MaxPacket == 0 {
		return TransferCompletion{}, fmt.Errorf("isochronous endpoint 0x%02x reserves no bandwidth", address)
	}
	if length == 0 {
		// The native adapter represents one service opportunity as one ISO
		// packet. Preserve that shape even when the opportunity has no data.
		return TransferCompletion{IsoPackets: []IsoPacket{{}}}, nil
	}
	packet := IsoPacket{Offset: 0, Length: length}
	result, err := b.session.isochronousTransfer(ctx, uint32(address&0xf), address&0x80 != 0,
		data, length, 0, ep.USBIPInterval, isoASAP, []IsoPacket{packet})
	if err == nil && len(result.IsoPackets) == 1 && result.IsoPackets[0].Status != 0 {
		err = &USBTransferError{Status: result.IsoPackets[0].Status}
	}
	return result, err
}
