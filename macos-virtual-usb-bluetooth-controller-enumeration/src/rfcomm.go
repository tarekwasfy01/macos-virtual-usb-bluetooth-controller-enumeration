package main

import (
	"bytes"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tarekwasfy01/macos-virtual-usb-bluetooth-controller-enumeration/src/sbcdecode"
)

type RFCOMMState struct {
	mu                       sync.Mutex
	conn                     *BTConnection
	verbose                  bool
	send                     func(ch *L2CAPChannel, data []byte)
	channel                  *L2CAPChannel
	dlciOpen                 bool
	stage                    int
	agFeatures               uint32
	hfFeatures               uint32
	codecNegotiation         bool
	availableCodecs          map[byte]bool
	selectedCodec            byte
	waitingCodecConfirmation bool
	slcEstablished           bool
	// indicators records unsolicited AG indicator updates.  In particular,
	// call=1 (indicator 2) is the host's observable trigger for opening the
	// SCO link.  Keeping this state makes a successful RFCOMM exchange
	// distinguishable from a SCO transport that was never requested.
	indicators     map[int]int
	audioRequested bool
	rxBuffer       []byte
	dlcs           map[byte]*rfcommDLCState
}

type rfcommDLCState struct {
	creditFlow bool
	txCredits  int
	rxCredits  int
	pendingAT  []string
}

func NewRFCOMMState(conn *BTConnection, verbose bool, send func(ch *L2CAPChannel, data []byte)) *RFCOMMState {
	return &RFCOMMState{conn: conn, verbose: verbose, send: send, dlcs: make(map[byte]*rfcommDLCState), indicators: make(map[int]int), availableCodecs: map[byte]bool{1: true}}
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
	// This endpoint is the RFCOMM responder: UA/DM responses use C/R=1
	// when answering the initiator, while responder-originated UIH frames
	// (including MCC replies and AT data) use C/R=0.
	cr := byte(0)
	if control&0xEF == 0x63 || control&0xEF == 0x0F {
		cr = 1
	}
	return rfcommFrameWithCR(dlci, control, info, cr)
}

func rfcommFrameWithCR(dlci byte, control byte, info []byte, cr byte) []byte {
	addr := (dlci << 2) | ((cr & 1) << 1) | 0x01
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

func rfcommCreditUIH(dlci byte, info []byte, credits byte) []byte {
	addr := (dlci << 2) | 0x01 // responder-originated UIH: C/R=0
	var header []byte
	if len(info) < 128 {
		header = []byte{addr, 0xFF, byte(len(info)<<1) | 1}
	} else {
		header = []byte{addr, 0xFF, byte(len(info) << 1), byte(len(info) >> 7)}
	}
	out := append([]byte(nil), header...)
	out = append(out, credits)
	out = append(out, info...)
	return append(out, rfcommFCS(header[:2]))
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
		infoStart := li
		creditField := false
		if control&0xEF == 0xEF && dlci != 0 && control&0x10 != 0 && r.creditFlowEnabled(dlci) {
			creditField = true
			if li+length+2 > len(data) {
				return
			}
		}
		frameLen := li + length + 1
		if creditField {
			frameLen++
		}
		if frameLen > len(data) {
			return
		}
		var peerCredits byte
		if creditField {
			peerCredits = data[li]
			infoStart++
		}
		info := data[infoStart : infoStart+length]
		data = data[frameLen:]
		base := control & 0xEF
		r.logf("frame dlci=%d control=0x%02X len=%d", dlci, control, len(info))
		if creditField {
			r.addTXCredits(ch, dlci, int(peerCredits))
		}
		switch base {
		case 0x2F: // SABM
			// SABM's P bit is answered by UA's F bit. A peer that sets P=1
			// expects the matching final response (0x73, not bare 0x63).
			uaControl := byte(0x63)
			if control&0x10 != 0 {
				uaControl |= 0x10
			}
			if dlci != 0 && (dlci>>1 != 1 || !r.creditOrLegacyDLCExists(dlci)) {
				dmControl := byte(0x0F)
				if control&0x10 != 0 {
					dmControl |= 0x10
				}
				r.sendFrame(ch, dlci, dmControl, nil)
				continue
			}
			r.sendFrame(ch, dlci, uaControl, nil)
			if dlci != 0 {
				r.mu.Lock()
				r.dlciOpen = true
				r.channel = ch
				r.mu.Unlock()
				r.sendMSC(ch, dlci)
				go r.beginHFP(ch, dlci)
			}
		case 0x43: // DISC
			uaControl := byte(0x63)
			if control&0x10 != 0 {
				uaControl |= 0x10
			}
			r.sendFrame(ch, dlci, uaControl, nil)
		case 0xEF: // UIH
			if dlci == 0 {
				r.handleMCC(ch, info)
			} else {
				r.consumeRXCredit(ch, dlci, len(info))
				r.handleAT(ch, dlci, info)
			}
		}
	}
}

func (r *RFCOMMState) creditOrLegacyDLCExists(dlci byte) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.dlcs[dlci]
	return ok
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
		return
	}
	body := append([]byte(nil), info[li:li+n]...)
	// MCC commands have C/R=1 when received from the initiating Mac. Replies
	// have C/R=0; replying to those would produce an infinite echo exchange.
	if typ&0x02 == 0 {
		r.logf("received MCC response type=0x%02X len=%d", typ&0xFC, len(body))
		return
	}
	// An incoming command from the initiating Mac has C/R=1; the responder's
	// corresponding MCC response uses C/R=0. Responder-originated MSC after
	// DLC setup is a separate command and is encoded by sendMSC below.
	responseType := typ &^ 0x02
	switch typ & 0xFC {
	case 0x80: // PN
		if len(body) >= 8 {
			dlci := body[0] & 0x3F
			requestedFlow := body[1] & 0xF0
			frameType := body[1] & 0x0F
			if frameType != 0 {
				frameType = 0
			}
			requestMTU := int(body[4]) | int(body[5])<<8
			responseMTU := requestMTU
			if responseMTU == 0 || responseMTU > 127 {
				responseMTU = 127
			}
			localCredits := byte(0)
			peerCredits := 0
			body[1] = frameType // RFCOMM uses UIH frame type 0.
			if frameType == 0 && requestedFlow == 0xF0 {
				// The PN requester offered credit flow control (CL=0xF). The
				// responder confirms it with CL=0xE and grants up to seven
				// initial frames to each direction.
				localCredits = 7
				peerCredits = int(body[7] & 0x07)
				body[1] = 0xE0 | frameType
			}
			body[2] &= 0x3F
			body[3] = 0 // RFCOMM acknowledgement timer is fixed at zero.
			body[4], body[5] = byte(responseMTU), byte(responseMTU>>8)
			body[6] = 0 // RFCOMM retransmission count is fixed at zero.
			body[7] = localCredits
			r.mu.Lock()
			if r.dlcs == nil {
				r.dlcs = make(map[byte]*rfcommDLCState)
			}
			r.dlcs[dlci] = &rfcommDLCState{creditFlow: localCredits != 0, txCredits: peerCredits, rxCredits: int(localCredits)}
			r.mu.Unlock()
			r.logf("PN negotiated dlci=%d creditFlow=%t txCredits=%d rxCredits=%d mtu=%d", dlci, localCredits != 0, peerCredits, localCredits, responseMTU)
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

func (r *RFCOMMState) creditFlowEnabled(dlci byte) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.dlcs[dlci]
	return state != nil && state.creditFlow
}

func (r *RFCOMMState) addTXCredits(ch *L2CAPChannel, dlci byte, credits int) {
	r.mu.Lock()
	state := r.dlcs[dlci]
	if state == nil || !state.creditFlow {
		r.mu.Unlock()
		return
	}
	state.txCredits += credits
	queued := append([]string(nil), state.pendingAT...)
	state.pendingAT = nil
	r.mu.Unlock()
	r.logf("received %d RFCOMM credits on dlci=%d", credits, dlci)
	for _, command := range queued {
		r.sendAT(ch, dlci, command)
	}
}

func (r *RFCOMMState) consumeRXCredit(ch *L2CAPChannel, dlci byte, dataLength int) {
	if dataLength == 0 {
		return
	}
	r.mu.Lock()
	state := r.dlcs[dlci]
	if state == nil || !state.creditFlow {
		r.mu.Unlock()
		return
	}
	if state.rxCredits > 0 {
		state.rxCredits--
	}
	grant := byte(0)
	if state.rxCredits <= 2 {
		grant = 7
		state.rxCredits += int(grant)
	}
	r.mu.Unlock()
	if grant != 0 {
		r.logf("granting %d RFCOMM credits on dlci=%d", grant, dlci)
		r.send(ch, rfcommCreditUIH(dlci, nil, grant))
	}
}

func (r *RFCOMMState) sendMSC(ch *L2CAPChannel, dlci byte) {
	// RFCOMM's responder sends its initial modem status after accepting the
	// DLC, mirroring the Linux/BlueZ server sequence.
	mscBody := []byte{(dlci << 2) | 0x03, 0x8D}
	// BlueZ's accepted-DLC path sends this responder-originated MSC with C/R=1.
	mcc := []byte{0xE3, byte(len(mscBody)<<1) | 1}
	mcc = append(mcc, mscBody...)
	r.sendFrame(ch, 0, 0xEF, mcc)
}

func (r *RFCOMMState) beginHFP(ch *L2CAPChannel, dlci byte) {
	time.Sleep(80 * time.Millisecond)
	r.mu.Lock()
	if sbcdecode.MSBCAvailable {
		r.hfFeatures = 1 << 7
	}
	features := r.hfFeatures
	r.mu.Unlock()
	r.sendAT(ch, dlci, "AT+BRSF="+strconv.FormatUint(uint64(features), 10)+"\r")
}
func (r *RFCOMMState) sendAT(ch *L2CAPChannel, dlci byte, s string) {
	r.logf("TX %q", strings.TrimSpace(s))
	info := []byte(s)
	r.mu.Lock()
	state := r.dlcs[dlci]
	if state != nil && state.creditFlow {
		if state.txCredits <= 0 {
			state.pendingAT = append(state.pendingAT, s)
			r.mu.Unlock()
			r.logf("queued HFP command; waiting for RFCOMM credits on dlci=%d", dlci)
			return
		}
		state.txCredits--
		grant := byte(0)
		if state.rxCredits <= 2 {
			grant = 7
			state.rxCredits += int(grant)
		}
		r.mu.Unlock()
		if grant != 0 {
			r.send(ch, rfcommCreditUIH(dlci, info, grant))
			return
		}
	} else {
		r.mu.Unlock()
	}
	r.sendFrame(ch, dlci, 0xEF, info)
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
	if strings.HasPrefix(upper, "+CIEV:") {
		// +CIEV is an unsolicited Audio Gateway indicator update.  The
		// standard indicator order advertised by our CIND response is:
		// service=1, call=2, callsetup=3, battchg=4, signal=5,
		// roam=6, callheld=7.  The call indicator is the useful boundary
		// for correlating RFCOMM with the later HCI SCO command.
		fields := strings.Split(strings.TrimSpace(line[len("+CIEV:"):]), ",")
		if len(fields) == 2 {
			index, indexErr := strconv.Atoi(strings.TrimSpace(fields[0]))
			value, valueErr := strconv.Atoi(strings.TrimSpace(fields[1]))
			if indexErr == nil && valueErr == nil {
				r.mu.Lock()
				if r.indicators == nil {
					r.indicators = make(map[int]int)
				}
				r.indicators[index] = value
				if index == 2 && value == 1 {
					r.audioRequested = true
				}
				audioRequested := r.audioRequested
				r.mu.Unlock()
				r.logf("HFP AG indicator index=%d value=%d audioRequested=%t", index, value, audioRequested)
			}
		}
		return
	}
	if strings.HasPrefix(upper, "+BCS:") {
		value := strings.TrimSpace(line[len("+BCS:"):])
		codec, err := strconv.ParseUint(value, 10, 8)
		r.mu.Lock()
		valid := err == nil && r.slcEstablished && !r.waitingCodecConfirmation &&
			r.codecNegotiation && r.availableCodecs[byte(codec)]
		if valid {
			r.selectedCodec = byte(codec)
			r.waitingCodecConfirmation = true
		}
		r.mu.Unlock()
		if valid {
			r.sendAT(ch, dlci, "AT+BCS="+strconv.FormatUint(codec, 10)+"\r")
		} else {
			r.sendAT(ch, dlci, "ERROR\r")
		}
		return
	}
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
		r.codecNegotiation = r.hfFeatures&(1<<7) != 0 && r.agFeatures&(1<<9) != 0
		r.mu.Unlock()
		return
	}
	rejected := upper == "ERROR" || strings.HasPrefix(upper, "+CME ERROR")
	if upper != "OK" && !rejected {
		return
	}
	r.mu.Lock()
	if r.waitingCodecConfirmation {
		codec := r.selectedCodec
		r.waitingCodecConfirmation = false
		if !rejected {
			r.conn.hfpCodec.Store(uint32(codec))
		}
		r.mu.Unlock()
		r.logf("HFP codec confirmation codec=%d accepted=%t", codec, !rejected)
		return
	}
	if rejected {
		r.stage = 6
		r.mu.Unlock()
		r.logf("AG rejected HFP service-level setup")
		return
	}
	if r.stage >= 4 && (!r.codecNegotiation || r.stage >= 5) {
		r.mu.Unlock()
		return
	}
	stage := r.stage
	r.stage++
	r.mu.Unlock()
	switch stage {
	case 0:
		r.mu.Lock()
		negotiate := r.codecNegotiation
		r.mu.Unlock()
		if negotiate {
			r.mu.Lock()
			r.availableCodecs = map[byte]bool{1: true, 2: true}
			r.mu.Unlock()
			r.sendAT(ch, dlci, "AT+BAC=1,2\r")
		} else {
			r.sendAT(ch, dlci, "AT+CIND=?\r")
		}
	case 1:
		r.mu.Lock()
		negotiate := r.codecNegotiation
		r.mu.Unlock()
		if negotiate {
			r.sendAT(ch, dlci, "AT+CIND=?\r")
		} else {
			r.sendAT(ch, dlci, "AT+CIND?\r")
		}
	case 2:
		r.mu.Lock()
		negotiate := r.codecNegotiation
		r.mu.Unlock()
		if negotiate {
			r.sendAT(ch, dlci, "AT+CIND?\r")
		} else {
			r.sendAT(ch, dlci, "AT+CMER=3,0,0,1\r")
		}
	case 3:
		r.mu.Lock()
		negotiate := r.codecNegotiation
		r.mu.Unlock()
		if negotiate {
			r.sendAT(ch, dlci, "AT+CMER=3,0,0,1\r")
			break
		}
		r.mu.Lock()
		r.slcEstablished = true
		r.mu.Unlock()
		r.logf("HFP service-level connection established (CVSD fallback)")
		if r.conn.Accessory.CableIndex > 0 {
			log.Printf("Cable HFP[%s] service-level connection established", r.conn.Accessory.Name)
		}
	case 4:
		r.mu.Lock()
		r.slcEstablished = true
		r.mu.Unlock()
		r.logf("HFP service-level connection established (codec negotiation available; CVSD selected until AG selects a codec)")
		if r.conn.Accessory.CableIndex > 0 {
			log.Printf("Cable HFP[%s] service-level connection established", r.conn.Accessory.Name)
		}
	}
}
