package main

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

func makeCIGParameters(cigID, cisID byte, maxSDU uint16) []byte {
	p := make([]byte, 24)
	p[0] = cigID
	p[1] = 0xFF // 255 us SDU interval, C -> P
	p[4] = 0xFF // 255 us SDU interval, P -> C
	p[7] = 2    // Worst case SCA
	p[8] = 0    // Sequential packing
	p[9] = 0    // Unframed
	binary.LittleEndian.PutUint16(p[10:12], 10)
	binary.LittleEndian.PutUint16(p[12:14], 10)
	p[14] = 1 // CIS count
	p[15] = cisID
	binary.LittleEndian.PutUint16(p[16:18], maxSDU)
	binary.LittleEndian.PutUint16(p[18:20], maxSDU)
	p[20], p[21], p[22], p[23] = 1, 1, 2, 2 // 1M PHY, RTN
	return p
}

func makeLECreateConnection(address [6]byte) []byte {
	p := make([]byte, 25)
	binary.LittleEndian.PutUint16(p[0:2], 0x0010)
	binary.LittleEndian.PutUint16(p[2:4], 0x0010)
	p[5] = 0 // Public peer address.
	copy(p[6:12], address[:])
	binary.LittleEndian.PutUint16(p[13:15], 0x0018)
	binary.LittleEndian.PutUint16(p[15:17], 0x0028)
	binary.LittleEndian.PutUint16(p[19:21], 0x01F4)
	return p
}

func enableLEMetaEventsForTest(h *HCIController) {
	h.mu.Lock()
	h.eventMask[7] |= 1 << 5   // Event code 0x3E, LE Meta Event.
	h.leEventMask[0] |= 1 << 0 // LE Connection Complete.
	h.leEventMask[0] |= 1 << 6 // LE Data Length Change (subevent 0x07).
	h.leEventMask[1] |= 1 << 3 // LE PHY Update Complete (subevent 0x0C).
	h.leEventMask[3] |= 1 << 0 // LE CIS Established (subevent 0x19).
	h.mu.Unlock()
}

func TestLECreateConnectionCompletesAndCancelIsOrdered(t *testing.T) {
	accessory := NewAccessory("12:34:56:78:9A:BC", "LE headset", 0)
	events := make(chan []byte, 8)
	h := NewHCIController("02:00:00:BA:00:11", "LE ISO", t.TempDir(), false, []Accessory{accessory},
		func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)
	h.SetIntelTestProfile(true)
	enableLEMetaEventsForTest(h)
	issueHCICmd(h, 0x200D, makeLECreateConnection(accessory.AddressLE))
	status := <-events
	if status[0] != 0x0F || status[2] != 0 || binary.LittleEndian.Uint16(status[4:6]) != 0x200D {
		t.Fatalf("LE Create Connection status = % X", status)
	}
	complete := <-events
	if complete[0] != 0x3E || complete[2] != 0x01 || complete[3] != 0 {
		t.Fatalf("LE Connection Complete = % X", complete)
	}
	handle := binary.LittleEndian.Uint16(complete[4:6])
	if handle == 0 || h.leConnections[handle] == nil {
		t.Fatalf("LE ACL handle 0x%04X not retained", handle)
	}

	issueHCICmd(h, 0x200D, makeLECreateConnection(accessory.AddressLE))
	status = <-events
	if status[2] != 0 {
		t.Fatalf("second pending LE Create Connection status = % X", status)
	}
	issueHCICmd(h, 0x200E, nil)
	cancelComplete := <-events
	if cancelComplete[0] != 0x0E || cancelComplete[5] != 0 {
		t.Fatalf("LE Create Connection Cancel complete = % X", cancelComplete)
	}
	cancelled := <-events
	if cancelled[0] != 0x3E || cancelled[2] != 0x01 || cancelled[3] != 0x02 {
		t.Fatalf("cancelled LE Connection Complete = % X", cancelled)
	}
	issueHCICmd(h, 0x200E, nil)
	noPending := <-events
	if noPending[0] != 0x0E || noPending[5] != 0x0C {
		t.Fatalf("LE Create Connection Cancel with no pending procedure = % X, want Command Disallowed", noPending)
	}
	time.Sleep(25 * time.Millisecond)
	if len(events) != 0 {
		t.Fatalf("cancelled connect worker emitted a duplicate event: % X", <-events)
	}
}

func TestLECISRequiresLEACLThenEstablishesAgainstConfiguredCIG(t *testing.T) {
	accessory := NewAccessory("12:34:56:78:9A:BC", "LE headset", 0)
	events := make(chan []byte, 8)
	h := NewHCIController("02:00:00:BA:00:11", "LE ISO", t.TempDir(), false, []Accessory{accessory},
		func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)
	h.SetIntelTestProfile(true)
	enableLEMetaEventsForTest(h)
	issueHCICmd(h, 0x2062, makeCIGParameters(3, 7, 40))
	configured := <-events
	cisHandle := binary.LittleEndian.Uint16(configured[8:10])
	createCIS := func(aclHandle uint16) []byte {
		p := []byte{1, byte(cisHandle), byte(cisHandle >> 8), byte(aclHandle), byte(aclHandle >> 8)}
		return p
	}
	issueHCICmd(h, 0x2064, createCIS(0x0200))
	missingACL := <-events
	if missingACL[0] != 0x0F || missingACL[2] != 0x02 {
		t.Fatalf("Create CIS without LE ACL = % X, want Unknown Connection Identifier", missingACL)
	}

	issueHCICmd(h, 0x200D, makeLECreateConnection(accessory.AddressLE))
	<-events // Command Status
	connection := <-events
	aclHandle := binary.LittleEndian.Uint16(connection[4:6])
	issueHCICmd(h, 0x2064, createCIS(aclHandle))
	createStatus := <-events
	if createStatus[0] != 0x0F || createStatus[2] != 0 {
		t.Fatalf("Create CIS with LE ACL = % X", createStatus)
	}
	established := <-events
	if established[0] != 0x3E || established[2] != 0x19 || established[3] != 0 || binary.LittleEndian.Uint16(established[4:6]) != cisHandle {
		t.Fatalf("LE CIS Established = % X", established)
	}
	if !h.leCIGs[3].cises[7].established || h.leCIGs[3].cises[7].aclHandle != aclHandle {
		t.Fatal("CIS established event was not reflected in controller state")
	}
	setup := make([]byte, 13)
	binary.LittleEndian.PutUint16(setup[:2], cisHandle)
	setup[2], setup[3] = 0, 0
	issueHCICmd(h, 0x206E, setup)
	if setupStatus := <-events; setupStatus[5] != 0 {
		t.Fatalf("Setup ISO Data Path on established CIS = % X", setupStatus)
	}
	issueHCICmd(h, 0x0406, []byte{byte(aclHandle), byte(aclHandle >> 8), 0x13})
	if disconnectStatus := <-events; disconnectStatus[0] != 0x0F || disconnectStatus[2] != 0 {
		t.Fatalf("Disconnect LE ACL = % X", disconnectStatus)
	}
	if disconnected := <-events; disconnected[0] != 0x05 || disconnected[2] != 0 {
		t.Fatalf("Disconnection Complete for LE ACL = % X", disconnected)
	}
	if h.leConnections[aclHandle] != nil || h.leCIGs[3].cises[7].established || len(h.leCIGs[3].cises[7].paths) != 0 {
		t.Fatal("LE disconnect did not clear link, CIS, and ISO data-path state")
	}
}

func TestLECreateConnectionRejectsInvalidParametersWithoutPendingState(t *testing.T) {
	h := NewHCIController("02:00:00:BA:00:11", "LE ISO", t.TempDir(), false, nil, func([]byte) {}, nil, nil)
	h.SetIntelTestProfile(true)
	p := makeLECreateConnection([6]byte{1, 2, 3, 4, 5, 6})
	p[2] = 0 // scan window below the minimum
	issueHCICmd(h, 0x200D, p)
	if h.pendingLEConnect != nil {
		t.Fatal("invalid LE Create Connection left pending state")
	}
}

func TestLEConnectionUpdateAndChannelMapCommands(t *testing.T) {
	accessory := NewAccessory("12:34:56:78:9a:bc", "LE headset", 0)
	events := make(chan []byte, 12)
	h := NewHCIController("02:00:00:BA:00:11", "LE ISO", t.TempDir(), false, []Accessory{accessory},
		func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)
	h.SetIntelTestProfile(true)
	enableLEMetaEventsForTest(h)
	issueHCICmd(h, 0x200D, makeLECreateConnection(accessory.AddressLE))
	<-events
	connected := <-events
	handle := binary.LittleEndian.Uint16(connected[4:6])

	issueHCICmd(h, 0x2015, []byte{byte(handle), byte(handle >> 8)})
	channelMap := <-events
	if channelMap[0] != 0x0E || channelMap[5] != 0 || !bytes.Equal(channelMap[8:13], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0x1F}) {
		t.Fatalf("LE Read Channel Map = % X", channelMap)
	}
	issueHCICmd(h, 0x2016, []byte{byte(handle), byte(handle >> 8)})
	featuresStatus := <-events
	if featuresStatus[0] != 0x0F || featuresStatus[2] != 0 {
		t.Fatalf("LE Read Remote Features command status = % X", featuresStatus)
	}
	features := <-events
	if features[0] != 0x3E || features[2] != 0x04 || features[3] != 0 || binary.LittleEndian.Uint16(features[4:6]) != handle || features[6] != 0x01 {
		t.Fatalf("LE Read Remote Features Complete = % X", features)
	}
	issueHCICmd(h, 0x2015, []byte{0xFF, 0x0F})
	unknownMap := <-events
	if unknownMap[5] != 0x02 {
		t.Fatalf("LE Read Channel Map for unknown handle = % X", unknownMap)
	}

	update := make([]byte, 14)
	binary.LittleEndian.PutUint16(update[:2], handle)
	binary.LittleEndian.PutUint16(update[2:4], 0x0020)
	binary.LittleEndian.PutUint16(update[4:6], 0x0040)
	binary.LittleEndian.PutUint16(update[8:10], 0x01F4)
	issueHCICmd(h, 0x2013, update)
	status := <-events
	if status[0] != 0x0F || status[2] != 0 || binary.LittleEndian.Uint16(status[4:6]) != 0x2013 {
		t.Fatalf("LE Connection Update command status = % X", status)
	}
	updated := <-events
	if updated[0] != 0x3E || updated[2] != 0x03 || updated[3] != 0 || binary.LittleEndian.Uint16(updated[4:6]) != handle || binary.LittleEndian.Uint16(updated[6:8]) != 0x0020 {
		t.Fatalf("LE Connection Update Complete = % X", updated)
	}
	if got := h.leConnections[handle].interval; got != 0x0020 {
		t.Fatalf("updated LE interval=0x%04X, want 0x0020", got)
	}

	update[2], update[3], update[4], update[5] = 0x41, 0, 0x40, 0
	issueHCICmd(h, 0x2013, update)
	if invalid := <-events; invalid[0] != 0x0F || invalid[2] != 0x12 {
		t.Fatalf("invalid LE Connection Update = % X", invalid)
	}

	issueHCICmd(h, 0x2014, []byte{0, 0, 0, 0, 0})
	if invalid := <-events; invalid[5] != 0x12 {
		t.Fatalf("empty host channel classification = % X", invalid)
	}
	issueHCICmd(h, 0x2014, []byte{0xFF, 0xFF, 0xFF, 0xFF, 0x1F})
	if valid := <-events; valid[5] != 0 {
		t.Fatalf("valid host channel classification = % X", valid)
	}
}

func TestLEReadAndSetPHYTracksConnectionState(t *testing.T) {
	accessory := NewAccessory("12:34:56:78:9a:bc", "LE headset", 0)
	events := make(chan []byte, 12)
	h := NewHCIController("02:00:00:BA:00:11", "LE PHY", t.TempDir(), false, []Accessory{accessory},
		func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)
	h.SetIntelTestProfile(true)
	enableLEMetaEventsForTest(h)
	issueHCICmd(h, 0x200D, makeLECreateConnection(accessory.AddressLE))
	<-events // LE Create Connection Command Status.
	connected := <-events
	handle := binary.LittleEndian.Uint16(connected[4:6])

	issueHCICmd(h, 0x2030, []byte{byte(handle), byte(handle >> 8)})
	read := <-events
	if read[0] != 0x0E || read[1] != 8 || read[5] != 0 || binary.LittleEndian.Uint16(read[6:8]) != handle || read[8] != 1 || read[9] != 1 {
		t.Fatalf("initial LE Read PHY = % X", read)
	}

	set := []byte{byte(handle), byte(handle >> 8), 0, 0x02, 0x02, 0, 0}
	issueHCICmd(h, 0x2032, set)
	status := <-events
	if status[0] != 0x0F || status[2] != 0 || binary.LittleEndian.Uint16(status[4:6]) != 0x2032 {
		t.Fatalf("LE Set PHY Command Status = % X", status)
	}
	updated := <-events
	if updated[0] != 0x3E || updated[2] != 0x0C || updated[3] != 0 || binary.LittleEndian.Uint16(updated[4:6]) != handle || updated[6] != 2 || updated[7] != 2 {
		t.Fatalf("LE PHY Update Complete = % X", updated)
	}
	issueHCICmd(h, 0x2030, []byte{byte(handle), byte(handle >> 8)})
	read = <-events
	if read[8] != 2 || read[9] != 2 {
		t.Fatalf("LE Read PHY after update = % X", read)
	}
}

func TestLESetPHYRejectsUnsupportedAndInvalidRequests(t *testing.T) {
	accessory := NewAccessory("12:34:56:78:9a:bc", "LE headset", 0)
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "LE PHY", t.TempDir(), false, []Accessory{accessory},
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	h.SetIntelTestProfile(true)
	handle := uint16(0x0200)
	h.leConnections[handle] = &leACLConnection{handle: handle, accessory: accessory, txPHY: 1, rxPHY: 1}
	set := func(txMask, rxMask byte) []byte {
		return []byte{byte(handle), byte(handle >> 8), 0, txMask, rxMask, 0, 0}
	}
	for _, tc := range []struct {
		name string
		p    []byte
		want byte
	}{
		{"coded-phy-not-supported", set(0x04, 0x04), 0x11},
		{"zero-tx-preference", set(0, 0x01), 0x12},
		{"reserved-all-phys", func() []byte { p := set(0x01, 0x01); p[2] = 0x04; return p }(), 0x12},
		{"unknown-handle", []byte{0xFF, 0x0F, 0, 1, 1, 0, 0}, 0x02},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events = nil
			issueHCICmd(h, 0x2032, tc.p)
			if len(events) != 1 || events[0][0] != 0x0F || events[0][2] != tc.want {
				t.Fatalf("LE Set PHY response = % X, want status 0x%02X", events, tc.want)
			}
		})
	}
}

func TestLESetDataLengthCompletesAndReportsNegotiatedLimits(t *testing.T) {
	accessory := NewAccessory("12:34:56:78:9a:bc", "LE headset", 0)
	events := make(chan []byte, 8)
	h := NewHCIController("02:00:00:BA:00:11", "LE Data Length", t.TempDir(), false, []Accessory{accessory},
		func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)
	h.SetIntelTestProfile(true)
	enableLEMetaEventsForTest(h)
	issueHCICmd(h, 0x200D, makeLECreateConnection(accessory.AddressLE))
	<-events // Command Status.
	connected := <-events
	handle := binary.LittleEndian.Uint16(connected[4:6])

	params := make([]byte, 6)
	binary.LittleEndian.PutUint16(params[:2], handle)
	binary.LittleEndian.PutUint16(params[2:4], 0x00FB)
	binary.LittleEndian.PutUint16(params[4:6], 0x4290)
	issueHCICmd(h, 0x2022, params)
	complete := <-events
	if complete[0] != 0x0E || complete[1] != 6 || complete[5] != 0 || binary.LittleEndian.Uint16(complete[6:8]) != handle {
		t.Fatalf("LE Set Data Length Command Complete = % X", complete)
	}
	changed := <-events
	if changed[0] != 0x3E || changed[1] != 0x0B || changed[2] != 0x07 || binary.LittleEndian.Uint16(changed[3:5]) != handle {
		t.Fatalf("LE Data Length Change = % X", changed)
	}
	for off, want := range map[int]uint16{5: 0x00FB, 7: 0x0A90, 9: 0x00FB, 11: 0x0A90} {
		if got := binary.LittleEndian.Uint16(changed[off : off+2]); got != want {
			t.Fatalf("LE Data Length field at %d = 0x%04X, want 0x%04X; event=% X", off, got, want, changed)
		}
	}
	connection := h.leConnections[handle]
	if connection.txDataOctets != 0x00FB || connection.txDataTime != 0x0A90 || !bytes.Equal(changed[5:13], []byte{0xFB, 0, 0x90, 0x0A, 0xFB, 0, 0x90, 0x0A}) {
		t.Fatalf("negotiated LE data length state/event mismatch: state=%+v event=% X", connection, changed)
	}
}

func TestLESetDataLengthRejectsInvalidOrUnknownConnection(t *testing.T) {
	h := NewHCIController("02:00:00:BA:00:11", "LE Data Length", t.TempDir(), false, nil,
		func([]byte) {}, nil, nil)
	h.SetIntelTestProfile(true)
	for _, tc := range []struct {
		name string
		p    []byte
		want byte
	}{
		{"unknown-handle", []byte{0x00, 0x02, 0x1B, 0x00, 0x48, 0x01}, 0x02},
		{"octets-too-small", []byte{0x00, 0x02, 0x1A, 0x00, 0x48, 0x01}, 0x12},
		{"time-too-small", []byte{0x00, 0x02, 0x1B, 0x00, 0x47, 0x01}, 0x12},
		{"reserved-handle-bits", []byte{0x00, 0xF2, 0x1B, 0x00, 0x48, 0x01}, 0x12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []byte
			h.emitEvent = func(p []byte) { got = append([]byte(nil), p...) }
			issueHCICmd(h, 0x2022, tc.p)
			if len(got) == 0 || got[0] != 0x0E || got[5] != tc.want {
				t.Fatalf("LE Set Data Length response=% X, want status 0x%02X", got, tc.want)
			}
		})
	}
}

func TestLEEncryptUsesAES128AndLERandReturnsEightBytes(t *testing.T) {
	events := make(chan []byte, 4)
	h := NewHCIController("02:00:00:BA:00:11", "LE Crypto", t.TempDir(), false, nil,
		func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)
	h.SetIntelTestProfile(true)
	key := []byte{0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F}
	plaintext := []byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF}
	want := []byte{0x69, 0xC4, 0xE0, 0xD8, 0x6A, 0x7B, 0x04, 0x30, 0xD8, 0xCD, 0xB7, 0x80, 0x70, 0xB4, 0xC5, 0x5A}
	params := append(append([]byte(nil), key...), plaintext...)
	issueHCICmd(h, 0x2017, params)
	encrypted := <-events
	if encrypted[0] != 0x0E || encrypted[5] != 0 || !bytes.Equal(encrypted[6:], want) {
		t.Fatalf("LE Encrypt response=% X, want ciphertext % X", encrypted, want)
	}
	issueHCICmd(h, 0x2018, nil)
	random := <-events
	if random[0] != 0x0E || random[1] != 12 || random[5] != 0 || len(random[6:]) != 8 {
		t.Fatalf("LE Rand response=% X, want eight random bytes", random)
	}
}

func TestLEScanReportsConfiguredAccessoriesAsSyntheticAdvertisements(t *testing.T) {
	accessory := NewAccessory("12:34:56:78:9A:BC", "Test Headset", 0)
	events := make(chan []byte, 8)
	h := NewHCIController("02:00:00:BA:00:11", "LE Scan", t.TempDir(), false, []Accessory{accessory},
		func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)
	h.SetIntelTestProfile(true)
	enableLEMetaEventsForTest(h)
	params := []byte{0, 0x10, 0, 0x10, 0, 0, 0}
	issueHCICmd(h, 0x200B, params)
	if response := <-events; response[0] != 0x0E || response[5] != 0 {
		t.Fatalf("LE Set Scan Parameters response = % X", response)
	}
	issueHCICmd(h, 0x200C, []byte{1, 1})
	if response := <-events; response[0] != 0x0E || response[5] != 0 {
		t.Fatalf("LE Set Scan Enable response = % X", response)
	}
	report := <-events
	if report[0] != 0x3E || report[2] != 0x02 || report[3] != 1 || report[4] != 0 || report[5] != 0 {
		t.Fatalf("LE Advertising Report header = % X", report)
	}
	if !bytes.Equal(report[6:12], accessory.AddressLE[:]) || report[12] != 17 || report[len(report)-1] != 0xD8 {
		t.Fatalf("LE Advertising Report fields = % X", report)
	}
	if !bytes.Contains(report[13:len(report)-1], []byte("Test Headset")) {
		t.Fatalf("LE Advertising Report omitted local name: % X", report)
	}
	issueHCICmd(h, 0x200C, []byte{0, 0})
	if response := <-events; response[0] != 0x0E || response[5] != 0 || h.leScanEnabled {
		t.Fatalf("LE Set Scan Disable response/state = % X / %t", response, h.leScanEnabled)
	}
}

func TestLEExtendedScanReportsConfiguredAccessories(t *testing.T) {
	accessory := NewAccessory("12:34:56:78:9A:BC", "Extended Headset", 0)
	events := make(chan []byte, 8)
	h := NewHCIController("02:00:00:BA:00:11", "LE Extended Scan", t.TempDir(), false, []Accessory{accessory},
		func(p []byte) { events <- append([]byte(nil), p...) }, nil, nil)
	h.SetIntelTestProfile(true)
	enableLEMetaEventsForTest(h)
	h.mu.Lock()
	h.leEventMask[1] |= 1 << 4 // LE Extended Advertising Report (subevent 0x0D).
	h.mu.Unlock()

	// Own_Address_Type=1, Filter_Policy=0, LE 1M PHY, interval/window 0x0060/0x0030.
	issueHCICmd(h, 0x2041, []byte{1, 0, 1, 0x60, 0, 0x30, 0, 0})
	if response := <-events; response[0] != 0x0E || response[5] != 0 {
		t.Fatalf("LE Set Extended Scan Parameters response = % X", response)
	}
	issueHCICmd(h, 0x2042, []byte{1, 1, 0, 0, 0, 0})
	if response := <-events; response[0] != 0x0E || response[5] != 0 {
		t.Fatalf("LE Set Extended Scan Enable response = % X", response)
	}

	report := <-events
	if report[0] != 0x3E || report[2] != 0x0D || report[3] != 1 {
		t.Fatalf("LE Extended Advertising Report header = % X", report)
	}
	if got := binary.LittleEndian.Uint16(report[4:6]); got != 0x0013 {
		t.Fatalf("extended report event properties=%04X, want connectable/scannable legacy report 0013", got)
	}
	if report[6] != 0 || !bytes.Equal(report[7:13], accessory.AddressLE[:]) || report[13] != 1 || report[14] != 0 {
		t.Fatalf("extended report peer/PHY fields = % X", report[6:15])
	}
	if report[15] != 0xFF || report[16] != 0x7F || report[17] != 0xD8 || report[20] != 0xFF {
		t.Fatalf("extended report SID/power/RSSI/direct-address fields = % X", report[15:21])
	}
	dataLength := int(report[27])
	if len(report) != 28+dataLength || !bytes.Contains(report[28:], []byte("Extended Headset")) {
		t.Fatalf("extended report data length/name invalid: len=%d dataLength=%d report=% X", len(report), dataLength, report)
	}
	issueHCICmd(h, 0x2042, []byte{0, 0, 0, 0, 0, 0})
	if response := <-events; response[0] != 0x0E || response[5] != 0 || h.leExtendedScanEnabled {
		t.Fatalf("LE Set Extended Scan Disable response/state = % X / %t", response, h.leExtendedScanEnabled)
	}
}

func issueHCICmd(h *HCIController, opcode uint16, params []byte) {
	packet := []byte{byte(opcode), byte(opcode >> 8), byte(len(params))}
	packet = append(packet, params...)
	h.HandleCommand(packet)
}

func TestIntelLECIGConfigurationReservesAndReusesCISHandles(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "LE ISO", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	h.SetIntelTestProfile(true)
	issueHCICmd(h, 0x2062, makeCIGParameters(3, 7, 40))
	if len(events) != 1 || events[0][0] != 0x0E || events[0][5] != 0 {
		t.Fatalf("Set CIG Parameters response = % X, want successful Command Complete", events)
	}
	firstHandle := binary.LittleEndian.Uint16(events[0][8:10])
	if firstHandle == 0 || firstHandle > 0x0EFF {
		t.Fatalf("reserved CIS handle = 0x%04X, invalid", firstHandle)
	}
	events = nil
	issueHCICmd(h, 0x2062, makeCIGParameters(3, 7, 60))
	if len(events) != 1 || events[0][5] != 0 || binary.LittleEndian.Uint16(events[0][8:10]) != firstHandle {
		t.Fatalf("reconfigured CIG did not preserve CIS handle 0x%04X: % X", firstHandle, events)
	}
	events = nil
	issueHCICmd(h, 0x2065, []byte{3})
	if len(events) != 1 || events[0][5] != 0 || len(h.leCISByHandle) != 0 {
		t.Fatalf("Remove CIG did not clear reserved handles: event=% X handles=%v", events, h.leCISByHandle)
	}
}

func TestIntelLECIGRejectsInvalidConfigurationWithoutMutation(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "LE ISO", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	h.SetIntelTestProfile(true)
	p := makeCIGParameters(3, 7, 40)
	p[20] = 0 // PHY mask must not be empty
	issueHCICmd(h, 0x2062, p)
	if len(events) != 1 || events[0][5] != 0x12 || len(h.leCIGs) != 0 {
		t.Fatalf("invalid CIG config response/state = % X / %v", events, h.leCIGs)
	}
}

func TestLEISOCISAndISODataPathCommandState(t *testing.T) {
	var events [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "LE ISO", t.TempDir(), false, nil,
		func(p []byte) { events = append(events, append([]byte(nil), p...)) }, nil, nil)
	h.SetIntelTestProfile(true)
	issueHCICmd(h, 0x2062, makeCIGParameters(3, 7, 40))
	handle := binary.LittleEndian.Uint16(events[0][8:10])
	events = nil
	setup := make([]byte, 13)
	binary.LittleEndian.PutUint16(setup[:2], handle)
	setup[2], setup[3] = 0, 0 // Host-to-controller direction, HCI data path
	issueHCICmd(h, 0x206E, setup)
	if len(events) != 1 || events[0][5] != 0 {
		t.Fatalf("Setup ISO Data Path for reserved CIS configuration = % X, want success", events)
	}
	events = nil
	setup[3] = 1 // structurally valid vendor logical channel, but unconfigured here
	issueHCICmd(h, 0x206E, setup)
	if len(events) != 1 || events[0][5] != 0x0C {
		t.Fatalf("Setup unsupported vendor ISO path = % X, want Command Disallowed", events)
	}
	setup[3] = 0
	events = nil
	remove := []byte{byte(handle), byte(handle >> 8), 2} // output path is not yet configured
	issueHCICmd(h, 0x206F, remove)
	if len(events) != 1 || events[0][5] != 0x0C {
		t.Fatalf("Remove missing ISO Data Path = % X, want Command Disallowed", events)
	}
	events = nil
	create := []byte{1, byte(handle), byte(handle >> 8), 0x0B, 0}
	issueHCICmd(h, 0x2064, create)
	if len(events) != 1 || events[0][0] != 0x0F || events[0][2] != 0x02 {
		t.Fatalf("Create CIS without LE ACL link = % X, want Unknown Connection Identifier Command Status", events)
	}

	// The spec permits setting up the opposite ISO path against the reserved
	// CIS configuration handle before the Link Layer establishes the stream.
	for _, direction := range []byte{1} {
		events = nil
		setup[2] = direction
		setup[3] = 0
		issueHCICmd(h, 0x206E, setup)
		if len(events) != 1 || events[0][5] != 0 {
			t.Fatalf("Setup ISO Data Path direction %d = % X, want success", direction, events)
		}
	}
	events = nil
	issueHCICmd(h, 0x206F, []byte{byte(handle), byte(handle >> 8), 3}) // remove both paths
	if len(events) != 1 || events[0][5] != 0 || len(h.leCIGs[3].cises[7].paths) != 0 {
		t.Fatalf("Remove both ISO Data Paths = % X paths=%v, want success and empty state", events, h.leCIGs[3].cises[7].paths)
	}
}

func TestValidHCIPacketAcceptsAndValidatesISOData(t *testing.T) {
	valid := []byte{0x01, 0x20, 0x03, 0x00, 0xA1, 0xB2, 0xC3}
	if !validHCIPacket(0x05, valid) {
		t.Fatal("well-formed HCI ISO packet rejected")
	}
	for name, packet := range map[string][]byte{
		"short header":    {0x01, 0x20, 0x00},
		"short payload":   {0x01, 0x20, 0x03, 0x00, 0xA1},
		"long payload":    {0x01, 0x20, 0x01, 0x00, 0xA1, 0xB2},
		"reserved length": {0x01, 0x20, 0x00, 0x40},
	} {
		t.Run(name, func(t *testing.T) {
			if validHCIPacket(0x05, packet) {
				t.Fatalf("malformed HCI ISO packet accepted: % X", packet)
			}
		})
	}
}

func TestHCIISOHandlerReceivesOwnedPacketCopy(t *testing.T) {
	packet := []byte{0x01, 0x20, 0x02, 0x00, 0xA1, 0xB2}
	var got []byte
	h := NewHCIController("02:00:00:BA:00:11", "ISO test", t.TempDir(), false, nil,
		func([]byte) {}, nil, nil)
	h.SetISODataHandler(func(p []byte) { got = p })
	h.HandleISO(packet)
	if !bytes.Equal(got, packet) {
		t.Fatalf("ISO handler got % X, want % X", got, packet)
	}
	got[4] = 0
	if packet[4] != 0xA1 {
		t.Fatal("ISO handler received a shared mutable packet buffer")
	}
}

func TestBulkSerializationPreservesISOQueueAcrossModeChanges(t *testing.T) {
	d := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:BA:00:11", t.TempDir(), false, nil)
	first := []byte{0x01, 0x20, 0x01, 0x00, 0xA1}
	second := []byte{0x02, 0x20, 0x01, 0x00, 0xB2}
	d.enqueueHCI(0x05, first)
	if len(d.deferredISOPackets) != 1 {
		t.Fatalf("deferred ISO count=%d, want 1", len(d.deferredISOPackets))
	}
	d.setBulkSerialized(true)
	if got := d.popQueue(2); !bytes.Equal(got, append([]byte{0x05}, first...)) {
		t.Fatalf("first bulk ISO packet=% X, want % X", got, append([]byte{0x05}, first...))
	}
	d.enqueueHCI(0x05, second)
	d.setBulkSerialized(false)
	if got := d.popQueue(2); got != nil {
		t.Fatalf("legacy mode exposed a serialized ISO packet on ACL bulk: % X", got)
	}
	if len(d.deferredISOPackets) != 1 || !bytes.Equal(d.deferredISOPackets[0], second) {
		t.Fatalf("deferred ISO after legacy switch=% X, want % X", d.deferredISOPackets, [][]byte{second})
	}
	d.setBulkSerialized(true)
	if got := d.popQueue(2); !bytes.Equal(got, append([]byte{0x05}, second...)) {
		t.Fatalf("restored bulk ISO packet=% X, want % X", got, append([]byte{0x05}, second...))
	}
}

func TestDeferredISOQueueIsBoundedAndResetClearsIt(t *testing.T) {
	d := newVirtualUSBDevice("1-1", 1, usbProductA, "test", "02:00:00:BA:00:11", t.TempDir(), false, nil)
	for i := 0; i < maxQueuedISOPackets+3; i++ {
		packet := []byte{byte(i), 0x20, 0x01, 0x00, byte(i)}
		d.enqueueHCI(0x05, packet)
	}
	if got := len(d.deferredISOPackets); got != maxQueuedISOPackets {
		t.Fatalf("deferred ISO queue length=%d, want cap %d", got, maxQueuedISOPackets)
	}
	if d.isoQueueDrops != 3 {
		t.Fatalf("deferred ISO drops=%d, want 3", d.isoQueueDrops)
	}
	d.reset()
	if len(d.deferredISOPackets) != 0 {
		t.Fatalf("reset retained %d deferred ISO packets", len(d.deferredISOPackets))
	}
}
