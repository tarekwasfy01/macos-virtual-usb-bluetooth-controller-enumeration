package main

import "encoding/binary"

// leCIG is the controller-side configuration created by LE Set CIG Parameters.
// CIS handles are reserved by that command, but are not usable for ISO traffic
// until the synthetic LE ACL control-plane procedure establishes them. This
// models HCI state only; it is not a BLE Link Layer or radio connection.
type leCIG struct {
	id     byte
	params [15]byte
	cises  map[byte]*leCIS
}

type leCIS struct {
	id          byte
	handle      uint16
	aclHandle   uint16
	params      [9]byte
	established bool
	paths       map[byte]leISODataPath
}

type leCISRef struct {
	cigID byte
	cisID byte
}

type leISODataPath struct {
	id              byte
	codecID         [5]byte
	controllerDelay uint32
	configuration   []byte
}

// setCIGParameters implements the Core 5.2 LE Set CIG Parameters command.
// Returns status, CIG_ID, CIS_Count, and one reserved Connection_Handle per CIS.
func (h *HCIController) setCIGParameters(p []byte) []byte {
	if len(p) < 15 {
		return []byte{0x12, 0, 0}
	}
	cigID := p[0]
	count := int(p[14])
	if cigID > 0xEF || count == 0 || count > 31 || len(p) != 15+9*count {
		return []byte{0x12, cigID, 0}
	}
	sduCToP := uint32(p[1]) | uint32(p[2])<<8 | uint32(p[3])<<16
	sduPToC := uint32(p[4]) | uint32(p[5])<<8 | uint32(p[6])<<16
	if sduCToP < 0xFF || sduCToP > 0x0FFFFF || sduPToC < 0xFF || sduPToC > 0x0FFFFF ||
		p[7] > 7 || p[8] > 1 || p[9] > 1 {
		return []byte{0x12, cigID, 0}
	}
	latencyCToP := binary.LittleEndian.Uint16(p[10:12])
	latencyPToC := binary.LittleEndian.Uint16(p[12:14])
	if latencyCToP < 5 || latencyCToP > 0x0FA0 || latencyPToC < 5 || latencyPToC > 0x0FA0 {
		return []byte{0x12, cigID, 0}
	}

	candidate := &leCIG{id: cigID, cises: make(map[byte]*leCIS, count)}
	copy(candidate.params[:], p[:15])
	seen := make(map[byte]bool, count)
	for i := 0; i < count; i++ {
		entry := p[15+i*9 : 15+(i+1)*9]
		cisID := entry[0]
		maxSDUCToP := binary.LittleEndian.Uint16(entry[1:3])
		maxSDUPToC := binary.LittleEndian.Uint16(entry[3:5])
		phyCToP, phyPToC := entry[5], entry[6]
		if seen[cisID] || maxSDUCToP > 0x0FFF || maxSDUPToC > 0x0FFF || phyCToP == 0 || phyCToP&^byte(0x07) != 0 || phyPToC == 0 || phyPToC&^byte(0x07) != 0 || entry[7] > 0x0F || entry[8] > 0x0F {
			return []byte{0x12, cigID, 0}
		}
		seen[cisID] = true
		var params [9]byte
		copy(params[:], entry)
		candidate.cises[cisID] = &leCIS{id: cisID, params: params, paths: make(map[byte]leISODataPath)}
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if previous := h.leCIGs[cigID]; previous != nil {
		for _, cis := range previous.cises {
			if cis.established || len(cis.paths) != 0 {
				return []byte{0x0C, cigID, 0}
			}
		}
	}
	newHandles := count
	if previous := h.leCIGs[cigID]; previous != nil {
		for cisID := range candidate.cises {
			if previous.cises[cisID] != nil {
				newHandles--
			}
		}
	}
	if newHandles > 0x0E80-len(h.leCISByHandle) {
		return []byte{0x07, cigID, 0} // Memory Capacity Exceeded.
	}
	for cisID, cis := range candidate.cises {
		if previous := h.leCIGs[cigID]; previous != nil {
			if old := previous.cises[cisID]; old != nil {
				cis.handle = old.handle
			}
		}
		if cis.handle == 0 {
			cis.handle = h.allocateLEISOHandleLocked()
		}
		h.leCISByHandle[cis.handle] = leCISRef{cigID: cigID, cisID: cisID}
	}
	if previous := h.leCIGs[cigID]; previous != nil {
		for _, old := range previous.cises {
			if _, kept := candidate.cises[old.id]; !kept {
				delete(h.leCISByHandle, old.handle)
			}
		}
	}
	h.leCIGs[cigID] = candidate
	ret := []byte{0, cigID, byte(count)}
	for i := 0; i < count; i++ {
		cis := candidate.cises[p[15+i*9]]
		ret = append(ret, byte(cis.handle), byte(cis.handle>>8))
	}
	return ret
}

func (h *HCIController) allocateLEISOHandleLocked() uint16 {
	for attempts := 0; attempts < 0x0E80; attempts++ {
		handle := h.nextLEISOHandle
		h.nextLEISOHandle++
		if h.nextLEISOHandle > 0x0EFF {
			h.nextLEISOHandle = 0x0080
		}
		if _, exists := h.leCISByHandle[handle]; !exists {
			if _, aclExists := h.leConnections[handle]; aclExists {
				continue
			}
			return handle
		}
	}
	return 0
}

func (h *HCIController) removeCIG(cigID byte) []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	cig := h.leCIGs[cigID]
	if cig == nil {
		return []byte{0x02, cigID}
	}
	for _, cis := range cig.cises {
		if cis.established || len(cis.paths) != 0 {
			return []byte{0x0C, cigID}
		}
	}
	for _, cis := range cig.cises {
		delete(h.leCISByHandle, cis.handle)
	}
	delete(h.leCIGs, cigID)
	return []byte{0, cigID}
}

func (h *HCIController) setupISODataPath(p []byte) []byte {
	if len(p) < 13 || int(p[12]) != len(p)-13 {
		return []byte{0x12, 0, 0}
	}
	handle := binary.LittleEndian.Uint16(p[:2])
	direction, pathID := p[2], p[3]
	delay := uint32(p[9]) | uint32(p[10])<<8 | uint32(p[11])<<16
	if handle&0xF000 != 0 || handle > 0x0EFF || direction > 1 || pathID == 0xFF || delay > 0x3D0900 {
		return []byte{0x12, byte(handle), byte(handle >> 8)}
	}
	if pathID != 0 {
		// Only the HCI data path is configured; vendor-specific logical
		// channels are valid IDs but have no backing transport in this emulator.
		return []byte{0x0C, byte(handle), byte(handle >> 8)}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	ref, ok := h.leCISByHandle[handle]
	if !ok {
		return []byte{0x02, byte(handle), byte(handle >> 8)}
	}
	cis := h.leCIGs[ref.cigID].cises[ref.cisID]
	if cis == nil {
		return []byte{0x02, byte(handle), byte(handle >> 8)}
	}
	maxSDUOffset := 1 + int(direction)*2
	if binary.LittleEndian.Uint16(cis.params[maxSDUOffset:maxSDUOffset+2]) == 0 {
		return []byte{0x0C, byte(handle), byte(handle >> 8)}
	}
	if _, exists := cis.paths[direction]; exists {
		return []byte{0x0C, byte(handle), byte(handle >> 8)}
	}
	var codecID [5]byte
	copy(codecID[:], p[4:9])
	cis.paths[direction] = leISODataPath{id: pathID, codecID: codecID, controllerDelay: delay, configuration: append([]byte(nil), p[13:]...)}
	return []byte{0, byte(handle), byte(handle >> 8)}
}

func (h *HCIController) removeISODataPath(p []byte) []byte {
	if len(p) != 3 || p[2] == 0 || p[2]&^byte(0x03) != 0 {
		return []byte{0x12, 0, 0}
	}
	handle := binary.LittleEndian.Uint16(p[:2])
	if handle&0xF000 != 0 || handle > 0x0EFF {
		return []byte{0x12, byte(handle), byte(handle >> 8)}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	ref, ok := h.leCISByHandle[handle]
	if !ok {
		return []byte{0x02, byte(handle), byte(handle >> 8)}
	}
	cis := h.leCIGs[ref.cigID].cises[ref.cisID]
	if cis == nil {
		return []byte{0x02, byte(handle), byte(handle >> 8)}
	}
	for direction := byte(0); direction <= 1; direction++ {
		if p[2]&(1<<direction) != 0 {
			if _, exists := cis.paths[direction]; !exists {
				return []byte{0x0C, byte(handle), byte(handle >> 8)}
			}
		}
	}
	for direction := byte(0); direction <= 1; direction++ {
		if p[2]&(1<<direction) != 0 {
			delete(cis.paths, direction)
		}
	}
	return []byte{0, byte(handle), byte(handle >> 8)}
}
