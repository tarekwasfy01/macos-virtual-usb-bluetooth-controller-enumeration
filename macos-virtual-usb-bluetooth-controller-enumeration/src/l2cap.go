package main

import (
	"encoding/binary"
	"fmt"
	"log"
	"sync"
)

const (
	l2capCIDSignaling = 0x0001
	psmSDP            = 0x0001
	psmRFCOMM         = 0x0003
	psmAVDTP          = 0x0019
)

type L2CAPChannel struct {
	PSM                uint16
	HostCID            uint16
	RemoteCID          uint16
	LocalConfigured    bool
	RemoteConfigured   bool
	localConfigOptions []byte
	localConfigRetries int
	localConfigID      byte
	Ready              bool
	Kind               string
	AVDTPRole          string
}

type L2CAPPeer struct {
	mu               sync.Mutex
	conn             *BTConnection
	output           string
	verbose          bool
	send             func(cid uint16, data []byte)
	nextCID          uint16
	channelsByRemote map[uint16]*L2CAPChannel
	channelsByHost   map[uint16]*L2CAPChannel
	nextSigID        byte
	avdtp            *AVDTPState
	rfcomm           *RFCOMMState
	hid              *HIDPState
}

func NewL2CAPPeer(conn *BTConnection, output string, verbose bool, send func(cid uint16, data []byte), audioOutputFactory func() (AudioPCMOutput, error)) *L2CAPPeer {
	p := &L2CAPPeer{conn: conn, output: output, verbose: verbose, send: send, nextCID: 0x0040, channelsByRemote: make(map[uint16]*L2CAPChannel), channelsByHost: make(map[uint16]*L2CAPChannel), nextSigID: 0x40}
	p.avdtp = NewAVDTPState(conn, output, verbose, func(ch *L2CAPChannel, data []byte) { p.send(ch.HostCID, data) }, audioOutputFactory)
	p.rfcomm = NewRFCOMMState(conn, verbose, func(ch *L2CAPChannel, data []byte) { p.send(ch.HostCID, data) })
	p.hid = NewHIDPState(conn, verbose, func(ch *L2CAPChannel, data []byte) { p.send(ch.HostCID, data) })
	return p
}

func (p *L2CAPPeer) logf(format string, args ...any) {
	if p.verbose {
		log.Printf("L2CAP[%s] "+format, append([]any{p.conn.Accessory.Name}, args...)...)
	}
}

func (p *L2CAPPeer) Handle(cid uint16, data []byte) {
	if cid == l2capCIDSignaling {
		p.handleSignaling(data)
		return
	}
	p.mu.Lock()
	ch := p.channelsByRemote[cid]
	ready := ch != nil && ch.Ready
	p.mu.Unlock()
	if ch == nil {
		p.logf("data for unknown CID 0x%04X", cid)
		return
	}
	if !ready {
		p.logf("discarding data for channel=%s CID=0x%04X before both directions are configured", ch.Kind, cid)
		return
	}
	switch ch.PSM {
	case psmSDP:
		if resp := handleSDP(data, p.conn.Accessory); len(resp) > 0 {
			p.send(ch.HostCID, resp)
		}
	case psmAVDTP:
		p.avdtp.Handle(ch, data)
	case psmRFCOMM:
		p.rfcomm.Handle(ch, data)
	case psmHIDControl, psmHIDInterrupt:
		p.hid.Handle(ch, data)
	}
}

func (p *L2CAPPeer) SendHIDInput(report []byte) error {
	if p.hid == nil {
		return fmt.Errorf("HID profile is not available")
	}
	return p.hid.SendInput(report)
}

func (p *L2CAPPeer) Close() {
	p.mu.Lock()
	p.channelsByRemote = make(map[uint16]*L2CAPChannel)
	p.channelsByHost = make(map[uint16]*L2CAPChannel)
	p.mu.Unlock()
	p.avdtp.Close()
}

func (p *L2CAPPeer) nextID() byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextSigID++
	if p.nextSigID == 0 {
		p.nextSigID = 1
	}
	return p.nextSigID
}

func sigPacket(code, id byte, payload []byte) []byte {
	b := make([]byte, 4+len(payload))
	b[0] = code
	b[1] = id
	binary.LittleEndian.PutUint16(b[2:4], uint16(len(payload)))
	copy(b[4:], payload)
	return b
}

func mergeL2CAPConfigOptions(previous, proposed []byte) ([]byte, bool) {
	order := make([]byte, 0)
	options := make(map[byte][]byte)
	for _, list := range [][]byte{previous, proposed} {
		for i := 0; i < len(list); {
			if i+2 > len(list) {
				return nil, false
			}
			typ, size := list[i], int(list[i+1])
			end := i + 2 + size
			if end > len(list) {
				return nil, false
			}
			option := append([]byte(nil), list[i:end]...)
			if _, ok := options[typ]; !ok {
				order = append(order, typ)
			}
			options[typ] = option
			i = end
		}
	}
	var merged []byte
	for _, typ := range order {
		merged = append(merged, options[typ]...)
	}
	return merged, true
}

// markChannelReadyLocked transitions a channel to open only after both peers'
// configuration requests have completed. The caller must hold p.mu.
func (p *L2CAPPeer) markChannelReadyLocked(ch *L2CAPChannel) bool {
	if ch == nil || ch.Ready || !ch.LocalConfigured || !ch.RemoteConfigured {
		return false
	}
	ch.Ready = true
	return true
}

func (p *L2CAPPeer) handleSignaling(data []byte) {
	for len(data) >= 4 {
		code, id := data[0], data[1]
		n := int(binary.LittleEndian.Uint16(data[2:4]))
		if n > len(data)-4 {
			return
		}
		body := data[4 : 4+n]
		data = data[4+n:]
		p.logf("signal code=0x%02X id=%d len=%d", code, id, len(body))
		switch code {
		case 0x02: // Connection Request
			if len(body) < 4 {
				continue
			}
			psm := binary.LittleEndian.Uint16(body[:2])
			hostCID := binary.LittleEndian.Uint16(body[2:4])
			p.mu.Lock()
			remoteCID := p.nextCID
			p.nextCID++
			kind := fmt.Sprintf("PSM-%04X", psm)
			if psm == psmSDP {
				kind = "SDP"
			}
			if psm == psmAVDTP {
				kind = "AVDTP"
			}
			if psm == psmRFCOMM {
				kind = "RFCOMM"
			}
			if psm == psmHIDControl {
				kind = "HID-Control"
			}
			if psm == psmHIDInterrupt {
				kind = "HID-Interrupt"
			}
			ch := &L2CAPChannel{PSM: psm, HostCID: hostCID, RemoteCID: remoteCID, Kind: kind}
			p.channelsByRemote[remoteCID] = ch
			p.channelsByHost[hostCID] = ch
			p.mu.Unlock()
			result := uint16(0)
			if psm != psmSDP && psm != psmAVDTP && psm != psmRFCOMM && psm != psmHIDControl && psm != psmHIDInterrupt {
				result = 2
			}
			resp := make([]byte, 8)
			binary.LittleEndian.PutUint16(resp[0:2], remoteCID)
			binary.LittleEndian.PutUint16(resp[2:4], hostCID)
			binary.LittleEndian.PutUint16(resp[4:6], result)
			binary.LittleEndian.PutUint16(resp[6:8], 0)
			p.send(l2capCIDSignaling, sigPacket(0x03, id, resp))
			if result == 0 {
				// Configuration Request DCID is the endpoint on the receiving
				// device: the host's CID from its Connection Request. With no
				// options we use the standard default MTU rather than advertising
				// an arbitrary larger value.
				req := make([]byte, 4)
				binary.LittleEndian.PutUint16(req[0:2], hostCID)
				binary.LittleEndian.PutUint16(req[2:4], 0)
				configID := p.nextID()
				p.mu.Lock()
				ch.localConfigID = configID
				p.mu.Unlock()
				p.send(l2capCIDSignaling, sigPacket(0x04, configID, req))
			}
		case 0x03: // Connection Response to a connection we initiated
			// Prototype does not initiate dynamic L2CAP channels.
		case 0x04: // Configuration Request
			if len(body) < 4 {
				continue
			}
			remoteCID := binary.LittleEndian.Uint16(body[:2])
			flags := binary.LittleEndian.Uint16(body[2:4])
			p.mu.Lock()
			ch := p.channelsByRemote[remoteCID]
			responseSCID := uint16(0)
			if ch != nil {
				// SCID in a Configuration Response names the endpoint on the
				// device receiving that response. The host initiated this request,
				// so its own CID (HostCID), not our local CID, belongs here.
				responseSCID = ch.HostCID
			}
			p.mu.Unlock()
			if ch == nil {
				p.logf("configuration request for unknown local CID 0x%04X", remoteCID)
				reject := make([]byte, 6)
				binary.LittleEndian.PutUint16(reject[0:2], 2) // Invalid CID in request.
				binary.LittleEndian.PutUint16(reject[2:4], remoteCID)
				p.send(l2capCIDSignaling, sigPacket(0x01, id, reject))
				continue
			}
			resp := make([]byte, 6)
			binary.LittleEndian.PutUint16(resp[0:2], responseSCID)
			binary.LittleEndian.PutUint16(resp[2:4], flags&1)
			binary.LittleEndian.PutUint16(resp[4:6], 0)
			p.send(l2capCIDSignaling, sigPacket(0x05, id, resp))
			p.mu.Lock()
			if flags&1 == 0 {
				ch.RemoteConfigured = true
			}
			ready := p.markChannelReadyLocked(ch)
			isReady := ch.Ready
			p.mu.Unlock()
			p.logf("configuration request channel=%s hostCID=0x%04X localCID=0x%04X flags=0x%04X responseSCID=0x%04X ready=%t", ch.Kind, ch.HostCID, ch.RemoteCID, flags, responseSCID, isReady)
			if ready && ch.PSM == psmRFCOMM {
				p.rfcomm.ChannelReady(ch)
			}
			if ready && (ch.PSM == psmHIDControl || ch.PSM == psmHIDInterrupt) {
				p.hid.ChannelReady(ch)
			}
		case 0x05: // Configuration Response
			if len(body) < 6 {
				continue
			}
			localCID := binary.LittleEndian.Uint16(body[:2]) // SCID in Configuration Response.
			flags := binary.LittleEndian.Uint16(body[2:4])
			result := binary.LittleEndian.Uint16(body[4:6])
			p.mu.Lock()
			// The response SCID identifies our local endpoint, paired with the
			// host CID that was the DCID in our Configuration Request.
			ch := p.channelsByRemote[localCID]
			if ch != nil && id == ch.localConfigID && result == 0 && flags&1 == 0 {
				ch.LocalConfigured = true
			}
			var retryPayload []byte
			var retryID byte
			if ch != nil && id == ch.localConfigID && result == 1 && ch.localConfigRetries < 3 {
				if merged, ok := mergeL2CAPConfigOptions(ch.localConfigOptions, body[6:]); ok {
					ch.localConfigOptions = merged
					ch.localConfigRetries++
					req := make([]byte, 4+len(merged))
					binary.LittleEndian.PutUint16(req[0:2], ch.HostCID)
					binary.LittleEndian.PutUint16(req[2:4], 0)
					copy(req[4:], merged)
					retryPayload = req
					p.nextSigID++
					if p.nextSigID == 0 {
						p.nextSigID = 1
					}
					ch.localConfigID = p.nextSigID
					retryID = ch.localConfigID
				}
			}
			if ch != nil && id == ch.localConfigID && result == 0 && flags&1 != 0 {
				// A continuation response carries only part of the peer's option
				// list. Ask for the remainder with a null-option request.
				retryPayload = make([]byte, 4)
				binary.LittleEndian.PutUint16(retryPayload[0:2], ch.HostCID)
				p.nextSigID++
				if p.nextSigID == 0 {
					p.nextSigID = 1
				}
				ch.localConfigID = p.nextSigID
				retryID = ch.localConfigID
			}
			ready := p.markChannelReadyLocked(ch)
			localConfigured := ch != nil && ch.LocalConfigured
			p.mu.Unlock()
			if ch == nil {
				p.logf("configuration response for unknown local CID 0x%04X result=0x%04X", localCID, result)
			} else {
				p.logf("configuration response channel=%s localCID=0x%04X result=0x%04X localConfigured=%t", ch.Kind, localCID, result, localConfigured)
			}
			if len(retryPayload) > 0 {
				p.logf("retrying channel=%s configuration with proposed options=% X", ch.Kind, retryPayload[4:])
				p.send(l2capCIDSignaling, sigPacket(0x04, retryID, retryPayload))
			}
			if ready && ch.PSM == psmRFCOMM {
				p.rfcomm.ChannelReady(ch)
			}
			if ready && (ch.PSM == psmHIDControl || ch.PSM == psmHIDInterrupt) {
				p.hid.ChannelReady(ch)
			}
		case 0x06: // Disconnection Request
			if len(body) < 4 {
				continue
			}
			dcid := binary.LittleEndian.Uint16(body[:2])
			scid := binary.LittleEndian.Uint16(body[2:4])
			resp := make([]byte, 4)
			binary.LittleEndian.PutUint16(resp[:2], dcid)
			binary.LittleEndian.PutUint16(resp[2:4], scid)
			p.send(l2capCIDSignaling, sigPacket(0x07, id, resp))
			p.mu.Lock()
			if ch := p.channelsByRemote[dcid]; ch != nil {
				delete(p.channelsByRemote, dcid)
				delete(p.channelsByHost, ch.HostCID)
			}
			p.mu.Unlock()
		case 0x08: // Echo Request
			p.send(l2capCIDSignaling, sigPacket(0x09, id, body))
		case 0x0A: // Information Request
			if len(body) < 2 {
				continue
			}
			typ := binary.LittleEndian.Uint16(body[:2])
			var info []byte
			switch typ {
			case 1:
				info = []byte{0xF0, 0x03}
			case 2:
				info = []byte{0x80, 0, 0, 0}
			case 3:
				info = make([]byte, 8)
			}
			resp := make([]byte, 4+len(info))
			binary.LittleEndian.PutUint16(resp[:2], typ)
			binary.LittleEndian.PutUint16(resp[2:4], 0)
			copy(resp[4:], info)
			p.send(l2capCIDSignaling, sigPacket(0x0B, id, resp))
		default:
			reject := make([]byte, 2)
			binary.LittleEndian.PutUint16(reject, 0)
			p.send(l2capCIDSignaling, sigPacket(0x01, id, reject))
		}
	}
}
