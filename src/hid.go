package main

import (
	"fmt"
	"sync"
)

const (
	psmHIDControl   = 0x0011
	psmHIDInterrupt = 0x0013
)

type HIDPState struct {
	mu        sync.Mutex
	conn      *BTConnection
	verbose   bool
	send      func(ch *L2CAPChannel, data []byte)
	control   *L2CAPChannel
	interrupt *L2CAPChannel
	protocol  byte
}

func NewHIDPState(conn *BTConnection, verbose bool, send func(ch *L2CAPChannel, data []byte)) *HIDPState {
	return &HIDPState{conn: conn, verbose: verbose, send: send, protocol: 1}
}

func (h *HIDPState) ChannelReady(ch *L2CAPChannel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ch.PSM == psmHIDControl {
		h.control = ch
	}
	if ch.PSM == psmHIDInterrupt {
		h.interrupt = ch
	}
}

func (h *HIDPState) Handle(ch *L2CAPChannel, data []byte) {
	if len(data) == 0 {
		return
	}
	msg := data[0] & 0xF0
	param := data[0] & 0x0F
	switch msg {
	case 0x10: // HID_CONTROL
		// VIRTUAL_CABLE_UNPLUG (5) is acknowledged by dropping channels naturally.
		if param == 5 {
			return
		}
	case 0x40: // GET_REPORT
		// Return an empty current report in a form accepted by tolerant hosts.
		h.send(ch, append([]byte{0xA0 | 0x01}, zeroReportForKind(h.conn.Accessory.Kind)...))
	case 0x50: // SET_REPORT
		h.send(ch, []byte{0x00}) // HANDSHAKE successful
	case 0x60: // GET_PROTOCOL
		h.mu.Lock()
		p := h.protocol
		h.mu.Unlock()
		h.send(ch, []byte{0xA0 | (p & 1)})
	case 0x70: // SET_PROTOCOL
		h.mu.Lock()
		h.protocol = param & 1
		h.mu.Unlock()
		h.send(ch, []byte{0x00})
	case 0x80: // GET_IDLE
		h.send(ch, []byte{0xA0, 0})
	case 0x90: // SET_IDLE
		h.send(ch, []byte{0x00})
	case 0xA0: // DATA (typically output report e.g. keyboard LEDs)
		// No response required for interrupt-channel DATA.
	}
}

func (h *HIDPState) SendInput(report []byte) error {
	h.mu.Lock()
	ch := h.interrupt
	h.mu.Unlock()
	if ch == nil || !(ch.LocalConfigured || ch.RemoteConfigured) {
		return fmt.Errorf("HID interrupt channel is not connected")
	}
	packet := append([]byte{0xA1}, report...)
	h.send(ch, packet)
	return nil
}

func zeroReportForKind(kind DeviceKind) []byte {
	switch kind {
	case DeviceKeyboard:
		return make([]byte, 8)
	case DeviceMouse:
		return make([]byte, 4)
	case DeviceCombo:
		return []byte{1, 0, 0, 0, 0, 0, 0, 0, 0}
	case DeviceGamepad:
		return []byte{1, 0, 0, 0, 0, 0, 0}
	default:
		return nil
	}
}

func hidSubclass(kind DeviceKind) byte {
	switch kind {
	case DeviceKeyboard:
		return 0x40
	case DeviceMouse:
		return 0x80
	case DeviceCombo:
		return 0xC0
	default:
		return 0x00
	}
}

func hidReportDescriptor(kind DeviceKind) []byte {
	keyboard := []byte{
		0x05, 0x01, 0x09, 0x06, 0xA1, 0x01, 0x05, 0x07, 0x19, 0xE0, 0x29, 0xE7, 0x15, 0x00, 0x25, 0x01,
		0x75, 0x01, 0x95, 0x08, 0x81, 0x02, 0x95, 0x01, 0x75, 0x08, 0x81, 0x01, 0x95, 0x05, 0x75, 0x01,
		0x05, 0x08, 0x19, 0x01, 0x29, 0x05, 0x91, 0x02, 0x95, 0x01, 0x75, 0x03, 0x91, 0x01, 0x95, 0x06,
		0x75, 0x08, 0x15, 0x00, 0x25, 0x65, 0x05, 0x07, 0x19, 0x00, 0x29, 0x65, 0x81, 0x00, 0xC0,
	}
	mouse := []byte{
		0x05, 0x01, 0x09, 0x02, 0xA1, 0x01, 0x09, 0x01, 0xA1, 0x00, 0x05, 0x09, 0x19, 0x01, 0x29, 0x05,
		0x15, 0x00, 0x25, 0x01, 0x95, 0x05, 0x75, 0x01, 0x81, 0x02, 0x95, 0x01, 0x75, 0x03, 0x81, 0x01,
		0x05, 0x01, 0x09, 0x30, 0x09, 0x31, 0x09, 0x38, 0x15, 0x81, 0x25, 0x7F, 0x75, 0x08, 0x95, 0x03,
		0x81, 0x06, 0xC0, 0xC0,
	}
	switch kind {
	case DeviceKeyboard:
		return keyboard
	case DeviceMouse:
		return mouse
	case DeviceCombo:
		// Same standard keyboard/mouse collections, distinguished by report IDs.
		k := append([]byte{}, keyboard...)
		// Insert Report ID 1 immediately after application collection begins.
		k = append(k[:6], append([]byte{0x85, 0x01}, k[6:]...)...)
		m := append([]byte{}, mouse...)
		m = append(m[:6], append([]byte{0x85, 0x02}, m[6:]...)...)
		return append(k, m...)
	case DeviceGamepad:
		return []byte{
			0x05, 0x01, 0x09, 0x05, 0xA1, 0x01, 0x85, 0x01,
			0x05, 0x09, 0x19, 0x01, 0x29, 0x10, 0x15, 0x00, 0x25, 0x01, 0x75, 0x01, 0x95, 0x10, 0x81, 0x02,
			0x05, 0x01, 0x09, 0x39, 0x15, 0x00, 0x25, 0x07, 0x35, 0x00, 0x46, 0x3B, 0x01, 0x65, 0x14, 0x75, 0x04, 0x95, 0x01, 0x81, 0x42,
			0x75, 0x04, 0x95, 0x01, 0x81, 0x01,
			0x09, 0x30, 0x09, 0x31, 0x09, 0x33, 0x09, 0x34, 0x15, 0x81, 0x25, 0x7F, 0x75, 0x08, 0x95, 0x04, 0x81, 0x02,
			0xC0,
		}
	default:
		return nil
	}
}

func keyboardReport(mod byte, key byte, combo bool) []byte {
	r := []byte{mod, 0, key, 0, 0, 0, 0, 0}
	if combo {
		return append([]byte{1}, r...)
	}
	return r
}

func mouseReport(buttons byte, dx, dy, wheel int8, combo bool) []byte {
	r := []byte{buttons, byte(dx), byte(dy), byte(wheel)}
	if combo {
		return append([]byte{2}, r...)
	}
	return r
}

func gamepadReport(buttons uint16, hat byte, x, y, rx, ry int8) []byte {
	return []byte{1, byte(buttons), byte(buttons >> 8), hat & 7, byte(x), byte(y), byte(rx), byte(ry)}
}
