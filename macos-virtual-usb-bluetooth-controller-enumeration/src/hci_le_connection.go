package main

import (
	"bytes"
	"encoding/binary"
	"time"
)

// startLEConnection validates and records the single pending LE Create
// Connection procedure supported by this virtual controller profile.
func (h *HCIController) startLEConnection(p []byte) (byte, *pendingLEConnection) {
	if len(p) != 25 {
		return 0x12, nil
	}
	scanInterval := binary.LittleEndian.Uint16(p[0:2])
	scanWindow := binary.LittleEndian.Uint16(p[2:4])
	filterPolicy, peerType, ownType := p[4], p[5], p[12]
	intervalMin := binary.LittleEndian.Uint16(p[13:15])
	intervalMax := binary.LittleEndian.Uint16(p[15:17])
	latency := binary.LittleEndian.Uint16(p[17:19])
	supervision := binary.LittleEndian.Uint16(p[19:21])
	minCE := binary.LittleEndian.Uint16(p[21:23])
	maxCE := binary.LittleEndian.Uint16(p[23:25])
	if scanInterval < 0x0004 || scanInterval > 0x4000 || scanWindow < 0x0004 || scanWindow > scanInterval ||
		filterPolicy > 1 || peerType > 1 || ownType > 1 || intervalMin < 0x0006 || intervalMax > 0x0C80 || intervalMin > intervalMax ||
		latency > 0x01F3 || supervision < 0x000A || supervision > 0x0C80 ||
		uint32(supervision)*4 <= uint32(1+latency)*uint32(intervalMax) || minCE > maxCE {
		return 0x12, nil
	}
	// This controller has no accept-list implementation; policy 1 cannot be
	// honored. The peer address is still matched exactly against known devices.
	if filterPolicy != 0 {
		return 0x11, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pendingLEConnect != nil {
		return 0x0C, nil
	}
	if ownType == 1 && h.leRandomAddress == [6]byte{} {
		return 0x0C, nil
	}
	pending := &pendingLEConnection{
		peerAddress: append([]byte(nil), p[6:12]...), peerType: peerType,
		interval: intervalMin, latency: latency, supervision: supervision,
	}
	h.pendingLEConnect = pending
	return 0, pending
}

func (h *HCIController) cancelLEConnection() []byte {
	h.mu.Lock()
	pending := h.pendingLEConnect
	if pending == nil {
		h.mu.Unlock()
		return []byte{0x0C}
	}
	pending.cancelled = true
	h.pendingLEConnect = nil
	h.mu.Unlock()
	// HCI requires the command-complete response before the failed connection
	// complete event. Emit asynchronously to preserve that ordering.
	go func() {
		time.Sleep(time.Millisecond)
		h.emitLEConnectionComplete(pending, 0x02, 0)
	}()
	return []byte{0}
}

func (h *HCIController) completeLEConnection(pending *pendingLEConnection) {
	time.Sleep(20 * time.Millisecond)
	h.mu.Lock()
	if h.pendingLEConnect != pending || pending.cancelled {
		h.mu.Unlock()
		return
	}
	h.pendingLEConnect = nil
	accessory, found := h.accessoryByLELocked(pending.peerAddress)
	if !found {
		h.mu.Unlock()
		h.emitLEConnectionComplete(pending, 0x3E, 0)
		return
	}
	addressKey := bdAddrStringLE(accessory.AddressLE[:])
	if handle := h.leHandleByAddress[addressKey]; handle != 0 {
		// A duplicate connection attempt completes with Connection Already
		// Exists, while the existing connection remains intact.
		h.mu.Unlock()
		h.emitLEConnectionComplete(pending, 0x0B, 0)
		return
	}
	handle := h.allocateLEACLHandleLocked()
	if handle == 0 {
		h.mu.Unlock()
		h.emitLEConnectionComplete(pending, 0x07, 0)
		return
	}
	conn := &leACLConnection{
		handle: handle, accessory: accessory, role: 0, interval: pending.interval,
		latency: pending.latency, supervision: pending.supervision,
		channelMap: [5]byte{0xFF, 0xFF, 0xFF, 0xFF, 0x1F},
		leFeatures: [8]byte{0x01},     // LE Encryption; only the implemented baseline feature.
		txPHY:      0x01, rxPHY: 0x01, // LE 1M PHY until a PHY Update procedure completes.
		txDataOctets: 0x001B, txDataTime: 0x0148,
		rxDataOctets: 0x001B, rxDataTime: 0x0148,
		attMTU:     23,
		deviceName: []byte(accessory.Name),
	}
	h.leConnections[handle] = conn
	h.leHandleByAddress[addressKey] = handle
	h.mu.Unlock()
	h.emitLEConnectionComplete(pending, 0, handle)
}

// startLEPHYUpdate validates the HCI LE Set PHY command and records a pending
// controller procedure. This emulator supports LE 1M and LE 2M PHY only; it
// rejects Coded PHY requests rather than claiming an unsupported radio mode.
func (h *HCIController) startLEPHYUpdate(p []byte) (byte, uint16, byte, byte) {
	if len(p) != 7 {
		return 0x12, 0, 0, 0
	}
	handleField := binary.LittleEndian.Uint16(p[:2])
	handle := handleField & 0x0FFF
	allPhys, txMask, rxMask := p[2], p[3], p[4]
	phyOptions := binary.LittleEndian.Uint16(p[5:7])
	if handleField&0xF000 != 0 || allPhys&^byte(0x03) != 0 || txMask&^byte(0x07) != 0 || rxMask&^byte(0x07) != 0 || phyOptions > 2 {
		return 0x12, handle, 0, 0
	}
	// When the host has not selected "no preference", at least one PHY must
	// be requested for each constrained direction.
	if (allPhys&0x01 == 0 && txMask == 0) || (allPhys&0x02 == 0 && rxMask == 0) {
		return 0x12, handle, 0, 0
	}
	choose := func(mask byte, unconstrained bool) (byte, bool) {
		if unconstrained {
			return 0x01, true
		}
		if mask&0x02 != 0 {
			return 0x02, true
		}
		if mask&0x01 != 0 {
			return 0x01, true
		}
		return 0, false // Coded PHY is not implemented by this virtual radio.
	}
	txPHY, txOK := choose(txMask, allPhys&0x01 != 0)
	rxPHY, rxOK := choose(rxMask, allPhys&0x02 != 0)
	if !txOK || !rxOK {
		return 0x11, handle, 0, 0 // Unsupported Feature or Parameter Value.
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	connection := h.leConnections[handle]
	if connection == nil {
		return 0x02, handle, 0, 0
	}
	if connection.updating || connection.dataLengthPending || h.leLinkHasEstablishedCISLocked(handle) {
		return 0x0C, handle, 0, 0
	}
	connection.updating = true
	return 0, handle, txPHY, rxPHY
}

func (h *HCIController) completeLEPHYUpdate(handle uint16, txPHY, rxPHY byte) {
	time.Sleep(10 * time.Millisecond)
	h.mu.Lock()
	connection := h.leConnections[handle]
	if connection == nil || !connection.updating {
		h.mu.Unlock()
		return
	}
	connection.updating = false
	connection.txPHY, connection.rxPHY = txPHY, rxPHY
	h.mu.Unlock()
	// LE PHY Update Complete: subevent, status, connection handle, TX PHY, RX PHY.
	h.emitControllerEvent(0x3E, 0x0C, 0, byte(handle), byte(handle>>8), txPHY, rxPHY)
}

func (h *HCIController) startLEDataLengthUpdate(p []byte) (byte, uint16, uint16, uint16) {
	if len(p) != 6 {
		return 0x12, 0, 0, 0
	}
	handleField := binary.LittleEndian.Uint16(p[:2])
	handle := handleField & 0x0FFF
	txOctets := binary.LittleEndian.Uint16(p[2:4])
	txTime := binary.LittleEndian.Uint16(p[4:6])
	if handleField&0xF000 != 0 || txOctets < 0x001B || txOctets > 0x00FB || txTime < 0x0148 || txTime > 0x4290 {
		return 0x12, handle, 0, 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	connection := h.leConnections[handle]
	if connection == nil {
		return 0x02, handle, 0, 0
	}
	if connection.dataLengthPending || connection.updating || h.leLinkHasEstablishedCISLocked(handle) {
		return 0x0C, handle, 0, 0
	}
	connection.dataLengthPending = true
	maxOctets := binary.LittleEndian.Uint16(intelObservedLEMaximumDataLength[0:2])
	maxTime := binary.LittleEndian.Uint16(intelObservedLEMaximumDataLength[2:4])
	if txOctets > maxOctets {
		txOctets = maxOctets
	}
	if txTime > maxTime {
		txTime = maxTime
	}
	return 0, handle, txOctets, txTime
}

func (h *HCIController) completeLEDataLengthUpdate(handle, txOctets, txTime uint16) {
	time.Sleep(10 * time.Millisecond)
	h.mu.Lock()
	connection := h.leConnections[handle]
	if connection == nil || !connection.dataLengthPending {
		h.mu.Unlock()
		return
	}
	connection.dataLengthPending = false
	connection.txDataOctets, connection.txDataTime = txOctets, txTime
	connection.rxDataOctets, connection.rxDataTime = txOctets, txTime
	rxOctets, rxTime := connection.rxDataOctets, connection.rxDataTime
	h.mu.Unlock()
	h.emitControllerEvent(0x3E, 0x07, byte(handle), byte(handle>>8),
		byte(txOctets), byte(txOctets>>8), byte(txTime), byte(txTime>>8),
		byte(rxOctets), byte(rxOctets>>8), byte(rxTime), byte(rxTime>>8))
}

func (h *HCIController) startLEConnectionUpdate(p []byte) (byte, uint16) {
	if len(p) != 14 {
		return 0x12, 0
	}
	handleField := binary.LittleEndian.Uint16(p[:2])
	handle := handleField & 0x0FFF
	intervalMin := binary.LittleEndian.Uint16(p[2:4])
	intervalMax := binary.LittleEndian.Uint16(p[4:6])
	latency := binary.LittleEndian.Uint16(p[6:8])
	supervision := binary.LittleEndian.Uint16(p[8:10])
	minCE := binary.LittleEndian.Uint16(p[10:12])
	maxCE := binary.LittleEndian.Uint16(p[12:14])
	if handleField&0xF000 != 0 || intervalMin < 0x0006 || intervalMax > 0x0C80 || intervalMin > intervalMax ||
		latency > 0x01F3 || supervision < 0x000A || supervision > 0x0C80 ||
		uint32(supervision)*4 <= uint32(1+latency)*uint32(intervalMax) || minCE > maxCE {
		return 0x12, handle
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	connection := h.leConnections[handle]
	if connection == nil {
		return 0x02, handle
	}
	if connection.updating || connection.dataLengthPending || h.leLinkHasEstablishedCISLocked(handle) {
		return 0x0C, handle
	}
	connection.updating = true
	return 0, handle
}

func (h *HCIController) leLinkHasEstablishedCISLocked(aclHandle uint16) bool {
	for _, cig := range h.leCIGs {
		for _, cis := range cig.cises {
			if cis.established && cis.aclHandle == aclHandle {
				return true
			}
		}
	}
	return false
}

func (h *HCIController) completeLEConnectionUpdate(handle uint16, p []byte) {
	time.Sleep(10 * time.Millisecond)
	h.mu.Lock()
	connection := h.leConnections[handle]
	if connection == nil || !connection.updating {
		h.mu.Unlock()
		return
	}
	connection.updating = false
	connection.interval = binary.LittleEndian.Uint16(p[2:4])
	connection.latency = binary.LittleEndian.Uint16(p[6:8])
	connection.supervision = binary.LittleEndian.Uint16(p[8:10])
	interval, latency, supervision := connection.interval, connection.latency, connection.supervision
	h.mu.Unlock()
	h.emitControllerEvent(0x3E, 0x03, 0, byte(handle), byte(handle>>8),
		byte(interval), byte(interval>>8), byte(latency), byte(latency>>8), byte(supervision), byte(supervision>>8))
}

func (h *HCIController) accessoryByLELocked(addr []byte) (Accessory, bool) {
	for _, accessory := range h.accessories {
		if bytes.Equal(accessory.AddressLE[:], addr) {
			return accessory, true
		}
	}
	return Accessory{}, false
}

func (h *HCIController) allocateLEACLHandleLocked() uint16 {
	for i := 0; i < 0x0D00; i++ {
		handle := h.nextLEHandle
		h.nextLEHandle++
		if h.nextLEHandle > 0x0EFF {
			h.nextLEHandle = 0x0200
		}
		if handle == 0 || handle > 0x0EFF {
			continue
		}
		if _, exists := h.leConnections[handle]; exists {
			continue
		}
		if _, exists := h.leCISByHandle[handle]; exists {
			continue
		}
		return handle
	}
	return 0
}

func (h *HCIController) emitLEConnectionComplete(pending *pendingLEConnection, status byte, handle uint16) {
	// LE Connection Complete v1: subevent, status, handle, role, peer type,
	// peer address, interval, latency, supervision timeout, clock accuracy.
	params := []byte{0x01, status, byte(handle), byte(handle >> 8), 0x00, pending.peerType}
	params = append(params, pending.peerAddress...)
	if status == 0 {
		params = append(params, byte(pending.interval), byte(pending.interval>>8), byte(pending.latency), byte(pending.latency>>8), byte(pending.supervision), byte(pending.supervision>>8), 0x00)
	} else {
		params = append(params, 0, 0, 0, 0, 0, 0, 0)
	}
	h.emitControllerEvent(0x3E, params...)
}

func (h *HCIController) emitLEScanReports() {
	h.mu.Lock()
	legacyScanning := h.leScanEnabled
	extendedScanning := h.leExtendedScanEnabled
	if !legacyScanning && !extendedScanning {
		h.mu.Unlock()
		return
	}
	accessories := append([]Accessory(nil), h.accessories...)
	h.mu.Unlock()
	for _, accessory := range accessories {
		// Report a connectable, general-discoverable synthetic advertisement.
		// Flags plus a complete local name fit within the legacy 31-byte data
		// limit, even for long configured accessory names.
		data := []byte{2, 0x01, 0x06}
		name := []byte(accessory.Name)
		if len(name) > 26 {
			name = name[:26]
		}
		if len(name) > 0 {
			data = append(data, byte(len(name)+1), 0x09)
			data = append(data, name...)
		}
		var params []byte
		if extendedScanning {
			// HCI_LE_Extended_Advertising_Report for a legacy, connectable and
			// scannable public-address advertisement. Event_Type=0x0013 sets the
			// Connectable, Scannable, and Use_legacy bit; Primary_PHY=LE 1M,
			// Secondary_PHY=none, SID/TxPower/PeriodicInterval are unavailable.
			params = []byte{0x0D, 0x01, 0x13, 0x00, 0x00}
			params = append(params, accessory.AddressLE[:]...)
			params = append(params, 0x01, 0x00, 0xFF, 0x7F, 0xD8, 0x00, 0x00, 0xFF)
			params = append(params, 0, 0, 0, 0, 0, 0) // no directed peer
			params = append(params, byte(len(data)))
			params = append(params, data...)
		} else {
			params = []byte{0x02, 0x01, 0x00, 0x00} // subevent, count, ADV_IND, public address
			params = append(params, accessory.AddressLE[:]...)
			params = append(params, byte(len(data)))
			params = append(params, data...)
			params = append(params, 0xD8) // RSSI -40 dBm.
		}
		h.mu.Lock()
		stillScanning := h.leScanEnabled || h.leExtendedScanEnabled
		h.mu.Unlock()
		if !stillScanning {
			return
		}
		h.emitControllerEvent(0x3E, params...)
	}
}

func (h *HCIController) completeLECIS(pairs []byte) {
	time.Sleep(10 * time.Millisecond)
	for i := 0; i+3 < len(pairs); i += 4 {
		cisHandle := binary.LittleEndian.Uint16(pairs[i : i+2])
		aclHandle := binary.LittleEndian.Uint16(pairs[i+2 : i+4])
		h.mu.Lock()
		ref, ok := h.leCISByHandle[cisHandle]
		acl := h.leConnections[aclHandle]
		var cis *leCIS
		var cig *leCIG
		if ok {
			cig = h.leCIGs[ref.cigID]
			if cig != nil {
				cis = cig.cises[ref.cisID]
			}
		}
		if acl == nil || cis == nil || cis.established {
			h.mu.Unlock()
			h.emitControllerEvent(0x3E, 0x19, 0x02, byte(cisHandle), byte(cisHandle>>8))
			continue
		}
		cis.established = true
		cis.aclHandle = aclHandle
		params := buildLECISEstablishedEvent(cig, cis)
		h.mu.Unlock()
		h.emitControllerEvent(0x3E, params...)
	}
}

func buildLECISEstablishedEvent(cig *leCIG, cis *leCIS) []byte {
	// This is a deterministic controller-side schedule for the virtual ISO
	// model. It does not represent an over-the-air LL_CIS_REQ/LL_CIS_RSP.
	latencyCP := uint32(binary.LittleEndian.Uint16(cig.params[10:12])) * 1000
	latencyPC := uint32(binary.LittleEndian.Uint16(cig.params[12:14])) * 1000
	isoInterval := uint16((maxU32(cigSDUInterval(cig, 0), cigSDUInterval(cig, 1)) + 1249) / 1250)
	if isoInterval < 4 {
		isoInterval = 4
	}
	if isoInterval > 0x0C80 {
		isoInterval = 0x0C80
	}
	phyCP := lePHYFromMask(cis.params[5])
	phyPC := lePHYFromMask(cis.params[6])
	maxSDUCP := binary.LittleEndian.Uint16(cis.params[1:3])
	maxSDUPC := binary.LittleEndian.Uint16(cis.params[3:5])
	bnCP, bnPC := byte(0), byte(0)
	if maxSDUCP != 0 {
		bnCP = 1
	}
	if maxSDUPC != 0 {
		bnPC = 1
	}
	// Success event v1, multi-octet delays/latencies are 24-bit little endian.
	params := []byte{0x19, 0, byte(cis.handle), byte(cis.handle >> 8)}
	params = append24(params, latencyCP)
	params = append24(params, latencyPC)
	params = append24(params, latencyCP)
	params = append24(params, latencyPC)
	params = append(params, phyCP, phyPC, 1, bnCP, bnPC, cis.params[7]+1, cis.params[8]+1)
	params = append(params, byte(maxSDUCP), byte(maxSDUCP>>8), byte(maxSDUPC), byte(maxSDUPC>>8), byte(isoInterval), byte(isoInterval>>8))
	return params
}

func cigSDUInterval(cig *leCIG, direction int) uint32 {
	offset := 1 + direction*3
	return uint32(cig.params[offset]) | uint32(cig.params[offset+1])<<8 | uint32(cig.params[offset+2])<<16
}

func append24(dst []byte, v uint32) []byte {
	return append(dst, byte(v), byte(v>>8), byte(v>>16))
}

func maxU32(a, b uint32) uint32 {
	if a > b {
		return a
	}
	return b
}

func lePHYFromMask(mask byte) byte {
	if mask&0x01 != 0 {
		return 0x01 // LE 1M PHY
	}
	if mask&0x02 != 0 {
		return 0x02 // LE 2M PHY
	}
	return 0x03 // LE Coded PHY
}
