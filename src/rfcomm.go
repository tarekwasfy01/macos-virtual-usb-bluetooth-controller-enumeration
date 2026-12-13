package main

import (
	"bytes"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"
)

type RFCOMMState struct {
	mu         sync.Mutex
	conn       *BTConnection
	verbose    bool
	send       func(ch *L2CAPChannel, data []byte)
	channel    *L2CAPChannel
	dlciOpen   bool
	stage      int
	agFeatures uint32
	rxBuffer   []byte
}

func NewRFCOMMState(conn *BTConnection, verbose bool, send func(ch *L2CAPChannel, data []byte)) *RFCOMMState {
	return &RFCOMMState{conn: conn, verbose: verbose, send: send}
}
func (r *RFCOMMState) logf(f string, args ...any) {
	if r.verbose {
		log.Printf("RFCOMM[%s] "+f, append([]any{r.conn.Accessory.Name}, args...)...)
	}
}
func (r *RFCOMMState) ChannelReady(ch *L2CAPChannel) {
	r.mu.Lock()
	if r.channel == nil {
		r.channel = ch
	}
	r.mu.Unlock()
}

func rfcommFCS(data []byte) byte {
	crc := byte(0xFF)
	for _, b := range data {
		crc ^= b
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0xE0
			} else {
				crc >>= 1
			}
		}
	}
	return 0xFF - crc
}

func rfcommFrame(dlci byte, control byte, info []byte) []byte {
	addr := (dlci << 2) | 0x03
	var h []byte
	if len(info) < 128 {
		h = []byte{addr, control, byte(len(info)<<1) | 1}
	} else {
		h = []byte{addr, control, byte(len(info) << 1), byte(len(info) >> 7)}
	}
	out := append([]byte(nil), h...)
	out = append(out, info...)
	fcsData := h
	if control&0xEF == 0xEF {
		fcsData = h[:2]
	}
	out = append(out, rfcommFCS(fcsData))
	return out
}

func (r *RFCOMMState) sendFrame(ch *L2CAPChannel, dlci, control byte, info []byte) {
	r.send(ch, rfcommFrame(dlci, control, info))
}

func (r *RFCOMMState) Handle(ch *L2CAPChannel, data []byte) {
	for len(data) >= 4 {
		addr, control := data[0], data[1]
		dlci := addr >> 2
		li := 2
		length := int(data[li] >> 1)
		ea := data[li] & 1
		li++
		if ea == 0 {
			if len(data) < 5 {
				return
			}
			length |= int(data[li]) << 7
			li++
		}
		if li+length >= len(data)+1 {
			return
		}
		if li+length > len(data) {
			return
		}
		info := data[li : li+length]
		frameLen := li + length + 1
		if frameLen > len(data) {
			return
		}
		data = data[frameLen:]
		base := control & 0xEF
		r.logf("frame dlci=%d control=0x%02X len=%d", dlci, control, len(info))
		switch base {
		case 0x2F: // SABM
			r.sendFrame(ch, dlci, 0x63, nil)
			if dlci != 0 {
				r.mu.Lock()
				r.dlciOpen = true
				r.channel = ch
				r.mu.Unlock()
				go r.beginHFP(ch, dlci)
			}
		case 0x43: // DISC
			r.sendFrame(ch, dlci, 0x63, nil)
		case 0xEF: // UIH
			if dlci == 0 {
				r.handleMCC(ch, info)
			} else {
				r.handleAT(ch, dlci, info)
			}
		}
	}
}

func (r *RFCOMMState) handleMCC(ch *L2CAPChannel, info []byte) {
	if len(info) < 2 {
		return
	}
	typ := info[0]
	li := 1
	n := int(info[li] >> 1)
	li++
	if info[1]&1 == 0 {
		if len(info) < 3 {
			return
		}
		n |= int(info[li]) << 7
		li++
	}
	if n > len(info)-li {
		n = len(info) - li
	}
	body := append([]byte(nil), info[li:li+n]...)
	responseType := typ &^ 0x02
	switch typ & 0xFC {
	case 0x80: // PN
		if len(body) >= 8 {
			body[1] = 0xF0
			body[4] = 0x7F
			body[5] = 0x00
		}
	case 0xE0: // MSC
		// echo modem status
	case 0x20: // RPN
	case 0x50: // RLS
	case 0x10: // TEST
	}
	m := []byte{responseType, byte(len(body)<<1) | 1}
	m = append(m, body...)
	r.sendFrame(ch, 0, 0xEF, m)
}

func (r *RFCOMMState) beginHFP(ch *L2CAPChannel, dlci byte) {
	time.Sleep(80 * time.Millisecond)
	// This endpoint implements the mandatory CVSD HFP path and advertises no
	// optional HF feature bits in its SDP record.
	r.sendAT(ch, dlci, "AT+BRSF=0\r")
}
func (r *RFCOMMState) sendAT(ch *L2CAPChannel, dlci byte, s string) {
	r.logf("TX %q", strings.TrimSpace(s))
	r.sendFrame(ch, dlci, 0xEF, []byte(s))
}

func (r *RFCOMMState) handleAT(ch *L2CAPChannel, dlci byte, info []byte) {
	fragment := bytes.ReplaceAll(info, []byte{0}, nil)
	r.mu.Lock()
	r.rxBuffer = append(r.rxBuffer, fragment...)
	if len(r.rxBuffer) > 4096 {
		r.rxBuffer = nil
		r.stage = 5
		r.mu.Unlock()
		r.logf("HFP response buffer exceeded 4096 bytes; aborting service-level setup")
		return
	}
	var lines []string
	for {
		index := bytes.IndexAny(r.rxBuffer, "\r\n")
		if index < 0 {
			break
		}
		line := strings.TrimSpace(string(r.rxBuffer[:index]))
		r.rxBuffer = r.rxBuffer[index+1:]
		for len(r.rxBuffer) > 0 && (r.rxBuffer[0] == '\r' || r.rxBuffer[0] == '\n') {
			r.rxBuffer = r.rxBuffer[1:]
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	r.mu.Unlock()
	for _, line := range lines {
		r.handleATLine(ch, dlci, line)
	}
}

func (r *RFCOMMState) handleATLine(ch *L2CAPChannel, dlci byte, line string) {
	r.logf("RX %q", line)
	upper := strings.ToUpper(line)
	if strings.HasPrefix(upper, "+BRSF:") {
		value := strings.TrimSpace(line[len("+BRSF:"):])
		features, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			r.mu.Lock()
			r.stage = 5
			r.mu.Unlock()
			r.logf("invalid +BRSF feature bitmap %q", value)
			return
		}
		r.mu.Lock()
		r.agFeatures = uint32(features)
		r.mu.Unlock()
		return
	}
	if upper == "ERROR" || strings.HasPrefix(upper, "+CME ERROR") {
		r.mu.Lock()
		r.stage = 5
		r.mu.Unlock()
		r.logf("AG rejected HFP service-level setup")
		return
	}
	if upper != "OK" {
		return
	}
	r.mu.Lock()
	stage := r.stage
	r.stage++
	r.mu.Unlock()
	switch stage {
	case 0:
		// Codec negotiation is not advertised, so continue with the mandatory
		// AG-indicator exchange instead of sending AT+BAC.
		r.sendAT(ch, dlci, "AT+CIND=?\r")
	case 1:
		r.sendAT(ch, dlci, "AT+CIND?\r")
	case 2:
		r.sendAT(ch, dlci, "AT+CMER=3,0,0,1\r")
	case 3:
		r.logf("HFP service-level connection established (mandatory CVSD profile)")
	}
}
