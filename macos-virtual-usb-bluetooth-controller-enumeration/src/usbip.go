package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	usbipVersion = 0x0111

	opReqImport  = 0x8003
	opRepImport  = 0x0003
	opReqDevlist = 0x8005
	opRepDevlist = 0x0005

	usbipCmdSubmit = 0x00000001
	usbipCmdUnlink = 0x00000002
	usbipRetSubmit = 0x00000003
	usbipRetUnlink = 0x00000004

	usbipDirOut = 0
	usbipDirIn  = 1
)

type usbDeviceInfo struct {
	Path              string
	BusID             string
	BusNum            uint32
	DevNum            uint32
	Speed             uint32
	VendorID          uint16
	ProductID         uint16
	BCDDevice         uint16
	DeviceClass       byte
	DeviceSubClass    byte
	DeviceProtocol    byte
	Configuration     byte
	NumConfigurations byte
	NumInterfaces     byte
}

func putCString(dst []byte, s string) {
	copy(dst, []byte(s))
}

func (d usbDeviceInfo) marshal() []byte {
	b := make([]byte, 312)
	putCString(b[0:256], d.Path)
	putCString(b[256:288], d.BusID)
	binary.BigEndian.PutUint32(b[288:292], d.BusNum)
	binary.BigEndian.PutUint32(b[292:296], d.DevNum)
	binary.BigEndian.PutUint32(b[296:300], d.Speed)
	binary.BigEndian.PutUint16(b[300:302], d.VendorID)
	binary.BigEndian.PutUint16(b[302:304], d.ProductID)
	binary.BigEndian.PutUint16(b[304:306], d.BCDDevice)
	b[306] = d.DeviceClass
	b[307] = d.DeviceSubClass
	b[308] = d.DeviceProtocol
	b[309] = d.Configuration
	b[310] = d.NumConfigurations
	b[311] = d.NumInterfaces
	return b
}

type usbipBasic struct {
	Command   uint32
	SeqNum    uint32
	DevID     uint32
	Direction uint32
	Endpoint  uint32
}

func usbEndpointAddress(basic usbipBasic) byte {
	address := byte(basic.Endpoint)
	if basic.Direction == usbipDirIn {
		address |= 0x80
	}
	return address
}

func readBasic(r io.Reader) (usbipBasic, error) {
	var b [20]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return usbipBasic{}, err
	}
	return usbipBasic{
		Command:   binary.BigEndian.Uint32(b[0:4]),
		SeqNum:    binary.BigEndian.Uint32(b[4:8]),
		DevID:     binary.BigEndian.Uint32(b[8:12]),
		Direction: binary.BigEndian.Uint32(b[12:16]),
		Endpoint:  binary.BigEndian.Uint32(b[16:20]),
	}, nil
}

func marshalBasic(h usbipBasic) []byte {
	b := make([]byte, 20)
	binary.BigEndian.PutUint32(b[0:4], h.Command)
	binary.BigEndian.PutUint32(b[4:8], h.SeqNum)
	binary.BigEndian.PutUint32(b[8:12], h.DevID)
	binary.BigEndian.PutUint32(b[12:16], h.Direction)
	binary.BigEndian.PutUint32(b[16:20], h.Endpoint)
	return b
}

type submitRequest struct {
	Basic                usbipBasic
	TransferFlags        uint32
	TransferBufferLength uint32
	StartFrame           uint32
	NumberOfPackets      uint32
	Interval             uint32
	Setup                [8]byte
	Payload              []byte
	IsoDescriptors       []byte
}

func readSubmit(r io.Reader, basic usbipBasic) (*submitRequest, error) {
	if basic.Direction > usbipDirIn {
		return nil, fmt.Errorf("invalid USB/IP transfer direction %d", basic.Direction)
	}
	if basic.Endpoint > 15 {
		return nil, fmt.Errorf("invalid USB endpoint number %d", basic.Endpoint)
	}
	var x [28]byte
	if _, err := io.ReadFull(r, x[:]); err != nil {
		return nil, err
	}
	req := &submitRequest{Basic: basic}
	req.TransferFlags = binary.BigEndian.Uint32(x[0:4])
	req.TransferBufferLength = binary.BigEndian.Uint32(x[4:8])
	req.StartFrame = binary.BigEndian.Uint32(x[8:12])
	req.NumberOfPackets = binary.BigEndian.Uint32(x[12:16])
	req.Interval = binary.BigEndian.Uint32(x[16:20])
	copy(req.Setup[:], x[20:28])
	if req.TransferBufferLength > 1<<20 {
		return nil, fmt.Errorf("USB/IP transfer length %d exceeds 1 MiB limit", req.TransferBufferLength)
	}
	if req.NumberOfPackets != 0xffffffff && req.NumberOfPackets > 1<<16 {
		return nil, fmt.Errorf("USB/IP isochronous packet count %d exceeds limit", req.NumberOfPackets)
	}

	if basic.Direction == usbipDirOut && req.TransferBufferLength > 0 {
		req.Payload = make([]byte, req.TransferBufferLength)
		if _, err := io.ReadFull(r, req.Payload); err != nil {
			return nil, err
		}
	}
	if req.NumberOfPackets == 0xffffffff {
		// USB/IP uses this sentinel for transfers without isochronous packets.
		req.NumberOfPackets = 0
	}
	if req.NumberOfPackets > 0 {
		// Linux USB/IP uses 16 bytes per isochronous packet descriptor.
		n := int(req.NumberOfPackets) * 16
		req.IsoDescriptors = make([]byte, n)
		if _, err := io.ReadFull(r, req.IsoDescriptors); err != nil {
			return nil, err
		}
	}
	if err := validateIsoFrameDescriptors(req); err != nil {
		return nil, err
	}
	return req, nil
}

func validateIsoFrameDescriptors(req *submitRequest) error {
	if req.NumberOfPackets == 0 {
		if len(req.IsoDescriptors) != 0 {
			return fmt.Errorf("USB/IP non-isochronous transfer has %d isochronous descriptor bytes", len(req.IsoDescriptors))
		}
		return nil
	}
	if req.NumberOfPackets > 1<<16 {
		return fmt.Errorf("USB/IP isochronous packet count %d exceeds limit", req.NumberOfPackets)
	}
	wantDescriptorBytes := int(req.NumberOfPackets) * 16
	if len(req.IsoDescriptors) != wantDescriptorBytes {
		return fmt.Errorf("USB/IP isochronous descriptor size %d, want %d", len(req.IsoDescriptors), wantDescriptorBytes)
	}
	bufferLength := uint64(req.TransferBufferLength)
	var previousEnd uint64
	var requestedBytes uint64
	for i := uint32(0); i < req.NumberOfPackets; i++ {
		descriptor := req.IsoDescriptors[int(i)*16 : int(i+1)*16]
		offset := uint64(binary.BigEndian.Uint32(descriptor[0:4]))
		length := uint64(binary.BigEndian.Uint32(descriptor[4:8]))
		end := offset + length
		if end > bufferLength || end < offset {
			return fmt.Errorf("USB/IP isochronous packet %d range [%d,%d) exceeds transfer buffer %d", i, offset, end, bufferLength)
		}
		if i > 0 && offset < previousEnd {
			return fmt.Errorf("USB/IP isochronous packet %d overlaps or precedes the previous packet", i)
		}
		previousEnd = end
		requestedBytes += length
		if requestedBytes > bufferLength {
			return fmt.Errorf("USB/IP isochronous packet lengths exceed transfer buffer %d", bufferLength)
		}
	}
	return nil
}

func validHCIPacket(packetType byte, packet []byte) bool {
	switch packetType {
	case 0x01: // HCI Command: opcode (2), parameter length (1), parameters.
		return len(packet) >= 3 && len(packet) == 3+int(packet[2])
	case 0x02: // HCI ACL Data: handle/flags (2), data length (2), data.
		return len(packet) >= 4 && len(packet) == 4+int(binary.LittleEndian.Uint16(packet[2:4]))
	case 0x03: // HCI SCO Data: handle/flags (2), data length (1), data.
		return len(packet) >= 3 && len(packet) == 3+int(packet[2])
	case 0x05: // HCI ISO Data: handle/PB/TS (2), length/reserved (2), data.
		if len(packet) < 4 {
			return false
		}
		length := binary.LittleEndian.Uint16(packet[2:4])
		return length&0xC000 == 0 && len(packet) == 4+int(length&0x3FFF)
	default:
		return false
	}
}

type unlinkRequest struct {
	Basic     usbipBasic
	UnlinkSeq uint32
}

func readUnlink(r io.Reader, basic usbipBasic) (*unlinkRequest, error) {
	var x [28]byte
	if _, err := io.ReadFull(r, x[:]); err != nil {
		return nil, err
	}
	return &unlinkRequest{Basic: basic, UnlinkSeq: binary.BigEndian.Uint32(x[0:4])}, nil
}

type pendingIN struct {
	req     *submitRequest
	session *usbSession
}

type virtualUSBDevice struct {
	info                         usbDeviceInfo
	identity                     USBIdentityProfile
	broadcomReference            bool
	csrReference                 bool
	intelReference               bool
	broadcomStandardClass        bool
	broadcomMinimalHCI           bool
	controllerName               string
	serial                       string
	product                      uint16
	speed                        uint32
	eventPacketSize              uint16
	intelEventPacketSizeExplicit bool
	advertiseIdleSCO             bool
	includeIAD                   bool
	omitBulkSerializationAlt     bool
	bulkOnlyExperiment           bool
	holdSCOAlternateExperiment   bool
	bulkOnlySCOWarningOnce       sync.Once
	spoofSCOAsBulk               bool
	verbose                      bool
	hci                          *HCIController
	mu                           sync.Mutex
	scoWireMu                    sync.Mutex
	scoInputRemainder            []byte
	scoOutputBuffer              []byte
	scoIsoInRequests             uint64
	scoIsoOutRequests            uint64
	scoBulkInPackets             uint64
	bulkSCOINDelivered           bool
	scoBulkOutPackets            uint64
	imported                     bool
	configuration                byte
	remoteWakeEnabled            bool
	altSetting                   map[byte]byte
	haltedEndpoints              map[byte]bool
	bulkSerialized               bool
	queues                       map[uint32][][]byte
	deferredISOPackets           [][]byte
	audioQueueDrops              uint64
	isoQueueDrops                uint64
	isoInOnce                    sync.Once
	isoOutOnce                   sync.Once
	pending                      map[uint32][]*pendingIN
	pendingBySeq                 map[uint32]*pendingIN
}

func newVirtualUSBDevice(busid string, devnum uint32, product uint16, name, addr, output string, verbose bool, accessories []Accessory) *virtualUSBDevice {
	return newVirtualUSBDeviceWithSpeed(busid, devnum, product, name, addr, output, verbose, accessories, 3)
}

func newVirtualUSBDeviceWithSpeed(busid string, devnum uint32, product uint16, name, addr, output string, verbose bool, accessories []Accessory, speed uint32) *virtualUSBDevice {
	return newVirtualUSBDeviceWithProfile(busid, devnum, product, name, addr, output, verbose, accessories, speed, genericUSBIdentity(product))
}

func newVirtualUSBDeviceWithProfile(busid string, devnum uint32, product uint16, name, addr, output string, verbose bool, accessories []Accessory, speed uint32, identity USBIdentityProfile) *virtualUSBDevice {
	speed = normalizeBluetoothUSBSpeed(speed)
	d := &virtualUSBDevice{
		info: usbDeviceInfo{
			Path:              "/sys/devices/platform/vbtaudio/" + busid,
			BusID:             busid,
			BusNum:            1,
			DevNum:            devnum,
			Speed:             speed,
			VendorID:          identity.VendorID,
			ProductID:         identity.ProductID,
			BCDDevice:         identity.BCDDevice,
			DeviceClass:       identity.DeviceClass,
			DeviceSubClass:    identity.DeviceSubClass,
			DeviceProtocol:    identity.DeviceProtocol,
			Configuration:     0,
			NumConfigurations: 1,
			NumInterfaces:     2,
		},
		identity:          identity,
		broadcomReference: identity.VendorID == 0x0A5C && identity.ProductID == 0x21E8,
		controllerName:    name,
		serial:            fmt.Sprintf("VBTA-%04X-%s", identity.ProductID, strings.ReplaceAll(busid, "-", "")),
		product:           identity.ProductID,
		speed:             speed,
		eventPacketSize:   16,
		advertiseIdleSCO:  true,
		verbose:           verbose,
		altSetting:        map[byte]byte{0: 0, 1: 0},
		haltedEndpoints:   make(map[byte]bool),
		queues:            map[uint32][][]byte{1: {}, 2: {}, 3: {}},
		pending:           map[uint32][]*pendingIN{1: {}, 2: {}, 3: {}},
		pendingBySeq:      make(map[uint32]*pendingIN),
	}
	d.hci = NewHCIController(addr, name, output, verbose, accessories,
		func(p []byte) { d.enqueueHCI(0x04, p) },
		func(p []byte) { d.enqueueHCI(0x02, p) },
		func(p []byte) { d.enqueueHCI(0x03, p) },
	)
	if identity.VendorID == 0x0A5C && identity.ProductID == 0x21E8 {
		d.hci.SetBroadcomTestProfile(true)
	}
	return d
}

func (d *virtualUSBDevice) isBulkSerialized() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.bulkSerialized
}

func (d *virtualUSBDevice) configurationDescriptor() []byte {
	var config []byte
	switch {
	case d.csrReference:
		config = csr8510ReferenceConfiguration()
	case d.intelReference:
		intelEventPacketSize := uint16(64)
		if d.intelEventPacketSizeExplicit {
			intelEventPacketSize = d.eventPacketSize
		}
		if d.omitBulkSerializationAlt {
			config = intel80870032ReferenceConfigurationWithEventPacketSize(intelEventPacketSize)
		} else {
			config = intel80870032ReferenceConfigurationWithBulkSerializationAltAndEventPacketSize(intelEventPacketSize)
		}
		if !d.advertiseIdleSCO {
			config = withoutIntelIdleSCOEndpoints(config)
		}
	case d.broadcomReference:
		if d.broadcomMinimalHCI {
			config = broadcomMinimalHCIConfiguration(d.eventPacketSize)
		} else if d.broadcomStandardClass {
			config = broadcomBCM20702SpecConfigurationWithClass(0xE0, true)
		} else {
			config = broadcomBCM20702ReferenceConfiguration()
		}
	default:
		config = configurationDescriptorWithOptionsAndEventPacketSize(
			d.speed, d.advertiseIdleSCO, d.includeIAD,
			d.eventPacketSize, !d.omitBulkSerializationAlt,
		)
	}
	if d.intelReference && d.speed == 3 && os.Getenv("VCOM_USBIP_HIGH_SPEED_EXPERIMENT") == "1" {
		config = highSpeedBluetoothConfiguration(withoutIntelIdleSCOEndpoints(config))
	}
	if d.spoofSCOAsBulk {
		return diagnosticSCOAsBulkForSpeed(config, d.speed)
	}
	if d.bulkOnlyExperiment {
		return withoutSCOStreamingAlternates(config)
	}
	return config
}

// diagnosticSCOAsBulk changes only active SCO interface-1 alternate-setting
// endpoint descriptors to Bulk. This is intentionally an invalid Bluetooth
// transport profile used to test whether UserHCI exposes ordinary pipes when
// isochronous pipe creation fails; it cannot carry spec-compliant SCO audio.
func diagnosticSCOAsBulk(config []byte) []byte {
	return diagnosticSCOAsBulkForSpeed(config, 2)
}

func diagnosticSCOAsBulkForSpeed(config []byte, speed uint32) []byte {
	out := append([]byte(nil), config...)
	packet := uint16(64)
	if normalizeBluetoothUSBSpeed(speed) == 3 {
		packet = 512
	}
	var iface, alt byte
	for offset := 0; offset+2 <= len(out); {
		length := int(out[offset])
		if length < 2 || offset+length > len(out) {
			return config
		}
		switch out[offset+1] {
		case 4: // INTERFACE
			if length < 9 {
				return config
			}
			iface, alt = out[offset+2], out[offset+3]
		case 5: // ENDPOINT
			if length < 7 {
				return config
			}
			if iface == 1 && alt > 0 && out[offset+3]&0x03 == 1 {
				out[offset+3] = (out[offset+3] & 0xFC) | 0x02
				// SCO packet sizes (9..63) are not legal Bulk sizes at
				// either speed. Advertise the legal packet size for the link.
				binary.LittleEndian.PutUint16(out[offset+4:offset+6], packet)
				out[offset+6] = 0
			}
		}
		offset += length
	}
	return out
}

func interfaceAlternateExists(config []byte, targetInterface, targetAlternate byte) bool {
	for offset := 0; offset+2 <= len(config); {
		length := int(config[offset])
		if length < 2 || offset+length > len(config) {
			return false
		}
		if config[offset+1] == 4 && length >= 9 &&
			config[offset+2] == targetInterface && config[offset+3] == targetAlternate {
			return true
		}
		offset += length
	}
	return false
}

func endpointAttributesForAlternate(config []byte, targetInterface, targetAlternate, address byte) (byte, bool) {
	var currentInterface, currentAlternate byte
	for offset := 0; offset+2 <= len(config); {
		length := int(config[offset])
		if length < 2 || offset+length > len(config) {
			return 0, false
		}
		switch config[offset+1] {
		case 4:
			if length < 9 {
				return 0, false
			}
			currentInterface, currentAlternate = config[offset+2], config[offset+3]
		case 5:
			if length >= 7 && currentInterface == targetInterface &&
				currentAlternate == targetAlternate && config[offset+2] == address {
				return config[offset+3], true
			}
		}
		offset += length
	}
	return 0, false
}

func (d *virtualUSBDevice) activeEndpointAttributesLocked(address byte) (byte, bool) {
	config := d.configurationDescriptor()
	if len(config) < 9 {
		return 0, false
	}
	for iface := byte(0); iface < config[4]; iface++ {
		attributes, found := endpointAttributesForAlternate(config, iface, d.altSetting[iface], address)
		if found {
			return attributes, true
		}
	}
	return 0, false
}

func (d *virtualUSBDevice) activeEndpointExistsLocked(address byte) (byte, bool) {
	config := d.configurationDescriptor()
	if len(config) < 9 || d.configuration == 0 {
		return 0, false
	}
	for iface := byte(0); iface < config[4]; iface++ {
		attributes, found := endpointAttributesForAlternate(config, iface, d.altSetting[iface], address)
		if found {
			return attributes, true
		}
	}
	return 0, false
}

func (d *virtualUSBDevice) reset() {
	d.resetSCOWire()
	d.mu.Lock()
	if d.scoBulkInPackets != 0 || d.scoBulkOutPackets != 0 {
		log.Printf("HFP bulk SCO summary queued_in=%d received_out=%d", d.scoBulkInPackets, d.scoBulkOutPackets)
	}
	d.scoBulkInPackets, d.scoBulkOutPackets = 0, 0
	d.bulkSCOINDelivered = false
	d.configuration = 0
	d.info.Configuration = 0
	d.remoteWakeEnabled = false
	d.bulkSerialized = false
	d.altSetting = map[byte]byte{0: 0, 1: 0}
	d.haltedEndpoints = make(map[byte]bool)
	d.queues = map[uint32][][]byte{1: {}, 2: {}, 3: {}}
	d.deferredISOPackets = nil
	d.mu.Unlock()
	d.hci.Reset()
}

// The native USB host can deliver one isochronous service opportunity per
// USB/IP request. HCI SCO packets can span several such opportunities.
func (d *virtualUSBDevice) resetSCOWire() {
	d.scoWireMu.Lock()
	d.scoInputRemainder = nil
	d.scoOutputBuffer = nil
	d.scoWireMu.Unlock()
}

func (d *virtualUSBDevice) receiveSCOFragment(data []byte) {
	d.scoWireMu.Lock()
	defer d.scoWireMu.Unlock()
	d.scoOutputBuffer = append(d.scoOutputBuffer, data...)
	for len(d.scoOutputBuffer) >= 3 {
		size := 3 + int(d.scoOutputBuffer[2])
		if len(d.scoOutputBuffer) < size {
			break
		}
		packet := append([]byte(nil), d.scoOutputBuffer[:size]...)
		d.scoOutputBuffer = d.scoOutputBuffer[size:]
		d.hci.HandleSCO(packet)
	}
	if len(d.scoOutputBuffer) == 0 {
		d.scoOutputBuffer = nil
	}
}

func (d *virtualUSBDevice) makeSCOFragment(req *submitRequest) ([]byte, []byte) {
	d.scoWireMu.Lock()
	defer d.scoWireMu.Unlock()
	capacity := isoRequestCapacity(req)
	if capacity == 0 {
		return make([]byte, int(req.TransferBufferLength)), completedIsoFrameDescriptors(req)
	}
	if len(d.scoInputRemainder) == 0 {
		packet := d.popQueue(3)
		if len(packet) == 0 {
			d.hci.mu.Lock()
			testTone := d.hci.scoInputTestTone
			d.hci.mu.Unlock()
			if testTone {
				full := &submitRequest{TransferBufferLength: 63, NumberOfPackets: 1}
				payload, frames := d.hci.MakeSCOInput(full, nil)
				actual := binary.BigEndian.Uint32(frames[8:12])
				d.scoInputRemainder = payload[:actual]
			}
		} else {
			// Record and validate the complete HCI packet once, before distributing
			// its bytes over successive native service opportunities.
			full := &submitRequest{TransferBufferLength: uint32(len(packet)), NumberOfPackets: 1}
			payload, _ := d.hci.MakeSCOInput(full, packet)
			d.scoInputRemainder = payload
		}
	}
	payload := make([]byte, int(req.TransferBufferLength))
	desc := make([]byte, int(req.NumberOfPackets)*16)
	for i, slot := range requestedIsoFrameSlots(req) {
		n := len(d.scoInputRemainder)
		if n > slot.length {
			n = slot.length
		}
		copy(payload[slot.offset:slot.offset+n], d.scoInputRemainder[:n])
		d.scoInputRemainder = d.scoInputRemainder[n:]
		binary.BigEndian.PutUint32(desc[i*16:], uint32(slot.offset))
		binary.BigEndian.PutUint32(desc[i*16+4:], uint32(slot.length))
		binary.BigEndian.PutUint32(desc[i*16+8:], uint32(n))
	}
	return payload, desc
}

// enqueueHCI selects the active USB endpoint while holding the same lock used
// by SET_INTERFACE. This prevents a callback racing a transport-mode switch.
func (d *virtualUSBDevice) enqueueHCI(packetType byte, packet []byte) {
	if packetType == 0x04 && len(packet) >= 3 && packet[0] == 0x2C && packet[2] == 0 {
		go d.warnIfBulkOnlySCOTransportMissing()
	}
	d.mu.Lock()
	ep := uint32(2)
	mode := "legacy"
	if d.bulkSerialized {
		mode = "bulk-serialized"
		if packetType == 0x03 {
			d.scoBulkInPackets++
			if d.scoBulkInPackets == 1 {
				log.Printf("HFP bulk SCO IN first packet queued bytes=%d", len(packet))
			}
		}
		packet = append([]byte{packetType}, packet...)
	} else {
		switch packetType {
		case 0x04:
			ep = 1
		case 0x03:
			ep = 3
		case 0x05:
			// HCI-USB legacy mode has no LE ISO endpoint mapping. Keep ISO
			// packets until the host selects Bulk Serialization again.
			d.queueDeferredISOPacketLocked(packet)
			deferred := len(d.deferredISOPackets)
			d.mu.Unlock()
			if d.verbose {
				log.Printf("HCI TX type=0x05 route=deferred mode=legacy len=%d queued=%d packet=% X", len(packet), deferred, packet)
			}
			return
		}
	}
	endpointAddress := byte(ep) | 0x80
	d.enqueueLocked(ep, packet)
	d.mu.Unlock()
	if d.verbose {
		log.Printf("HCI TX type=0x%02X endpoint=0x%02X mode=%s len=%d packet=% X", packetType, endpointAddress, mode, len(packet), packet)
	}
}

func (d *virtualUSBDevice) warnIfBulkOnlySCOTransportMissing() {
	time.Sleep(time.Second)
	d.mu.Lock()
	bulkOnly := d.bulkOnlyExperiment
	bulkSelected := d.bulkSerialized
	d.mu.Unlock()
	if !bulkOnlySCOTransportUnavailable(bulkOnly, bulkSelected, d.hci.HasActiveSCO()) {
		return
	}
	d.bulkOnlySCOWarningOnce.Do(func() {
		d.mu.Lock()
		stillBulkOnly := d.bulkOnlyExperiment
		stillBulkSelected := d.bulkSerialized
		d.mu.Unlock()
		if bulkOnlySCOTransportUnavailable(stillBulkOnly, stillBulkSelected, d.hci.HasActiveSCO()) {
			log.Printf("HFP bulk-only blocked: SCO link is active, but host has not selected USB interface 0 alternate 1; no SCO audio transfers can reach the emulator")
		}
	})
}

func bulkOnlySCOTransportUnavailable(bulkOnly, bulkSelected, scoActive bool) bool {
	return bulkOnly && !bulkSelected && scoActive
}

func (d *virtualUSBDevice) setBulkSerialized(enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.setBulkSerializedLocked(enabled)
}

func (d *virtualUSBDevice) setBulkSerializedLocked(enabled bool) {
	if d.bulkSerialized == enabled {
		return
	}
	if enabled {
		legacyEvents := d.queues[1]
		legacyACL := d.queues[2]
		legacySCO := d.queues[3]
		d.queues[1], d.queues[2], d.queues[3] = nil, nil, nil
		for _, ep := range []uint32{1, 2, 3} {
			var packets [][]byte
			typ := byte(0x02)
			switch ep {
			case 1:
				packets, typ = legacyEvents, 0x04
			case 2:
				packets = legacyACL
			case 3:
				packets, typ = legacySCO, 0x03
			}
			for _, packet := range packets {
				d.queues[2] = append(d.queues[2], append([]byte{typ}, packet...))
			}
		}
		for _, packet := range d.deferredISOPackets {
			d.queues[2] = append(d.queues[2], append([]byte{0x05}, packet...))
		}
		d.deferredISOPackets = nil
		d.bulkSerialized = true
		return
	}
	// Retain already queued serialized packets and restore them to the
	// legacy event/ACL/SCO endpoints according to their indicator byte.
	serialized := d.queues[2]
	d.queues[2] = nil
	for _, packet := range serialized {
		if len(packet) == 0 {
			continue
		}
		ep := uint32(2)
		switch packet[0] {
		case 0x04:
			ep = 1
		case 0x03:
			ep = 3
		case 0x02:
			ep = 2
		case 0x05:
			d.queueDeferredISOPacketLocked(packet[1:])
			continue
		default:
			// Packets predating the mode switch are legacy ACL payloads.
			d.queues[2] = append(d.queues[2], packet)
			continue
		}
		d.queues[ep] = append(d.queues[ep], append([]byte(nil), packet[1:]...))
	}
	d.bulkSerialized = false
}

func (d *virtualUSBDevice) enqueueLocked(ep uint32, packet []byte) {
	if list := d.pending[ep]; len(list) > 0 {
		p := list[0]
		d.pending[ep] = list[1:]
		delete(d.pendingBySeq, p.req.Basic.SeqNum)
		cp := append([]byte(nil), packet...)
		go p.session.completeIN(p.req, cp)
		return
	}
	cp := append([]byte(nil), packet...)
	// Synchronous Bluetooth audio is real-time data. If a host stops polling,
	// keeping every old SCO frame would grow memory without bound and play stale
	// audio after it resumes. Retain only the newest 30 ms of SCO packets.
	isSCO := (ep == 3 && !d.bulkSerialized) ||
		(ep == 2 && d.bulkSerialized && len(packet) > 0 && packet[0] == 0x03)
	// Bulk serialization shares endpoint 2 with ACL and event packets.
	// Only evict SCO packets, preserving control traffic and its ordering.
	if isSCO {
		queue := d.queues[ep]
		count, oldest := 0, -1
		for i, queued := range queue {
			if ep == 3 && !d.bulkSerialized || len(queued) > 0 && queued[0] == 0x03 {
				if oldest < 0 {
					oldest = i
				}
				count++
			}
		}
		if count >= maxQueuedSCOPackets && oldest >= 0 {
			copy(queue[oldest:], queue[oldest+1:])
			d.queues[ep] = queue[:len(queue)-1]
			d.audioQueueDrops++
			if d.verbose && d.audioQueueDrops%100 == 1 {
				log.Printf("SCO audio queue dropping stale packets: dropped=%d retained=%d", d.audioQueueDrops, len(d.queues[ep]))
			}
		}
	}
	d.queues[ep] = append(d.queues[ep], cp)
}

const maxQueuedSCOPackets = 8
const maxQueuedISOPackets = 64

func (d *virtualUSBDevice) queueDeferredISOPacketLocked(packet []byte) {
	if len(d.deferredISOPackets) >= maxQueuedISOPackets {
		d.deferredISOPackets = d.deferredISOPackets[1:]
		d.isoQueueDrops++
	}
	d.deferredISOPackets = append(d.deferredISOPackets, append([]byte(nil), packet...))
}

func (d *virtualUSBDevice) popQueue(ep uint32) []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	q := d.queues[ep]
	if len(q) == 0 {
		return nil
	}
	p := q[0]
	d.queues[ep] = q[1:]
	return p
}

func (d *virtualUSBDevice) pushQueueFront(ep uint32, packet []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	cp := append([]byte(nil), packet...)
	d.queues[ep] = append([][]byte{cp}, d.queues[ep]...)
}

type isoFrameSlot struct {
	offset int
	length int
}

func requestedIsoFrameSlots(req *submitRequest) []isoFrameSlot {
	n := int(req.NumberOfPackets)
	if n <= 0 {
		return nil
	}
	total := int(req.TransferBufferLength)
	slots := make([]isoFrameSlot, n)
	for i := 0; i < n; i++ {
		offset := 0
		length := 0
		if len(req.IsoDescriptors) >= (i+1)*16 {
			offset = int(binary.BigEndian.Uint32(req.IsoDescriptors[i*16 : i*16+4]))
			length = int(binary.BigEndian.Uint32(req.IsoDescriptors[i*16+4 : i*16+8]))
		} else {
			offset = total * i / n
			end := total * (i + 1) / n
			length = end - offset
		}
		if offset < 0 || offset >= total {
			slots[i] = isoFrameSlot{offset: total, length: 0}
			continue
		}
		if length > total-offset {
			length = total - offset
		}
		if length < 0 {
			length = 0
		}
		slots[i] = isoFrameSlot{offset: offset, length: length}
	}
	return slots
}

func isoRequestCapacity(req *submitRequest) int {
	capacity := 0
	for _, slot := range requestedIsoFrameSlots(req) {
		capacity += slot.length
	}
	return capacity
}

func completedIsoFrameDescriptors(req *submitRequest) []byte {
	slots := requestedIsoFrameSlots(req)
	desc := make([]byte, len(slots)*16)
	for i, slot := range slots {
		binary.BigEndian.PutUint32(desc[i*16:i*16+4], uint32(slot.offset))
		binary.BigEndian.PutUint32(desc[i*16+4:i*16+8], uint32(slot.length))
		binary.BigEndian.PutUint32(desc[i*16+8:i*16+12], uint32(slot.length))
		binary.BigEndian.PutUint32(desc[i*16+12:i*16+16], 0)
	}
	return desc
}

func gatherIsoFrameData(req *submitRequest) []byte {
	var data []byte
	for _, slot := range requestedIsoFrameSlots(req) {
		if slot.offset < len(req.Payload) {
			end := slot.offset + slot.length
			if end > len(req.Payload) {
				end = len(req.Payload)
			}
			data = append(data, req.Payload[slot.offset:end]...)
		}
	}
	return data
}

func (d *virtualUSBDevice) addPending(p *pendingIN) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pending[p.req.Basic.Endpoint] = append(d.pending[p.req.Basic.Endpoint], p)
	d.pendingBySeq[p.req.Basic.SeqNum] = p
}

func (d *virtualUSBDevice) unlink(seq uint32) *pendingIN {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.pendingBySeq[seq]
	if p == nil {
		return nil
	}
	delete(d.pendingBySeq, seq)
	ep := p.req.Basic.Endpoint
	list := d.pending[ep]
	for i, item := range list {
		if item == p {
			d.pending[ep] = append(list[:i], list[i+1:]...)
			break
		}
	}
	return p
}

type usbSession struct {
	conn    net.Conn
	r       *bufio.Reader
	device  *virtualUSBDevice
	writeMu sync.Mutex
	closed  bool
	verbose bool
}

func (s *usbSession) send(data []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	_, err := s.conn.Write(data)
	return err
}

func (s *usbSession) submitReply(req *submitRequest, status int32, payload, iso []byte, packets uint32) error {
	h := req.Basic
	h.Command = usbipRetSubmit
	out := marshalBasic(h)
	x := make([]byte, 28)
	binary.BigEndian.PutUint32(x[0:4], uint32(status))
	actualLength := uint32(len(payload))
	if status == 0 && req.NumberOfPackets > 0 {
		actualLength = 0
		for i := 0; i < int(req.NumberOfPackets) && len(iso) >= (i+1)*16; i++ {
			actualLength += binary.BigEndian.Uint32(iso[i*16+8 : i*16+12])
		}
	}
	if status == 0 && req.Basic.Direction == usbipDirOut && req.NumberOfPackets == 0 {
		actualLength = uint32(len(req.Payload))
	}
	if s.verbose {
		log.Printf("USB RET_SUBMIT seq=%d endpoint=0x%02X ep=%d dir=%d status=%d actual=%d requested=%d packets=%d data=% X",
			req.Basic.SeqNum, usbEndpointAddress(req.Basic), req.Basic.Endpoint, req.Basic.Direction, status, actualLength,
			req.TransferBufferLength, packets, payload)
	}
	binary.BigEndian.PutUint32(x[4:8], actualLength)
	binary.BigEndian.PutUint32(x[8:12], req.StartFrame)
	binary.BigEndian.PutUint32(x[12:16], packets)
	binary.BigEndian.PutUint32(x[16:20], 0)
	out = append(out, x...)
	out = append(out, payload...)
	out = append(out, iso...)
	return s.send(out)
}

func (s *usbSession) completeIN(req *submitRequest, packet []byte) {
	n := int(req.TransferBufferLength)
	if n < len(packet) {
		if req.Basic.Endpoint == 2 && s.device.isBulkSerialized() {
			// A serialized HCI packet belongs to one USB transfer. Splitting
			// it would leave the next transfer without its packet indicator.
			_ = s.submitReply(req, -75, packet[:n], nil, 0) // EOVERFLOW
			return
		}
		remainder := append([]byte(nil), packet[n:]...)
		packet = packet[:n]
		s.device.mu.Lock()
		s.device.queues[req.Basic.Endpoint] = append([][]byte{remainder}, s.device.queues[req.Basic.Endpoint]...)
		s.device.mu.Unlock()
	}
	err := s.submitReply(req, 0, packet, nil, 0)
	if err == nil && req.Basic.Endpoint == 2 && s.device.isBulkSerialized() && len(packet) > 0 && packet[0] == 0x03 {
		s.device.mu.Lock()
		if !s.device.bulkSCOINDelivered {
			s.device.bulkSCOINDelivered = true
			log.Printf("HFP bulk SCO IN first transfer completed bytes=%d", len(packet))
		}
		s.device.mu.Unlock()
	}
}

func (s *usbSession) unlinkReply(req *unlinkRequest, status int32) error {
	h := req.Basic
	h.Command = usbipRetUnlink
	out := marshalBasic(h)
	x := make([]byte, 28)
	binary.BigEndian.PutUint32(x[0:4], uint32(status))
	out = append(out, x...)
	return s.send(out)
}

func (s *usbSession) handleControl(req *submitRequest) error {
	if s.verbose {
		log.Printf("USB CONTROL seq=%d dir=%d setup=% X payload=% X", req.Basic.SeqNum, req.Basic.Direction, req.Setup, req.Payload)
	}
	bm := req.Setup[0]
	br := req.Setup[1]
	wValue := binary.LittleEndian.Uint16(req.Setup[2:4])
	wIndex := binary.LittleEndian.Uint16(req.Setup[4:6])
	wLength := binary.LittleEndian.Uint16(req.Setup[6:8])
	typ := bm & 0x60
	recipient := bm & 0x1f
	in := bm&0x80 != 0
	var payload []byte
	status := int32(0)
	if req.Basic.Direction > usbipDirIn ||
		(req.Basic.Direction == usbipDirIn) != in ||
		req.TransferBufferLength != uint32(wLength) ||
		(in && len(req.Payload) != 0) ||
		(!in && uint64(len(req.Payload)) != uint64(req.TransferBufferLength)) {
		return s.submitReply(req, -22, nil, nil, 0)
	}

	switch typ {
	case 0x00:
		switch {
		case br == 0x06 && in && recipient == 0: // GET_DESCRIPTOR (device recipient)
			descriptorType, descriptorIndex := byte(wValue>>8), byte(wValue)
			// Device, configuration, and BOS descriptors have no language ID or
			// descriptor-index selection in this emulator. String descriptors do.
			if (descriptorType == 0x01 || descriptorType == 0x02 || descriptorType == 0x0F) &&
				(descriptorIndex != 0 || wIndex != 0) {
				status = -32
			} else if wValue == 0x0200 {
				payload = s.device.configurationDescriptor()
			} else if wValue == 0x0F00 && s.device.intelReference {
				payload = intelReferenceBOSDescriptor()
			} else {
				payload = getUSBDescriptorForIdentity(s.device.identity, s.device.controllerName, s.device.serial, descriptorType, descriptorIndex, s.device.speed)
			}
			if status != 0 {
				break
			} else if payload == nil {
				status = -32
			} else if len(payload) > int(wLength) {
				payload = payload[:wLength]
			}
			if wValue == 0x0200 && status == 0 && len(payload) >= 9 {
				// Check the bytes actually returned, including short descriptor reads.
				log.Printf("USB configuration descriptor response requested=%d returned=%d total=%d bulk_alt_visible=%t",
					wLength, len(payload), binary.LittleEndian.Uint16(payload[2:4]), interfaceAlternateExists(payload, 0, 1))
			}
		case br == 0x09 && recipient == 0 && !in: // SET_CONFIGURATION
			if wIndex != 0 || wValue > 1 || wLength != 0 {
				status = -32
			} else {
				s.device.mu.Lock()
				oldConfiguration := s.device.configuration
				s.device.mu.Unlock()
				if s.verbose {
					log.Printf("USB SET_CONFIGURATION seq=%d old=%d requested=%d", req.Basic.SeqNum, oldConfiguration, wValue)
				}
				s.device.reset()
				s.device.mu.Lock()
				s.device.configuration = byte(wValue)
				s.device.info.Configuration = byte(wValue)
				s.device.mu.Unlock()
			}
		case br == 0x08 && recipient == 0 && in: // GET_CONFIGURATION
			if wValue != 0 || wIndex != 0 || wLength != 1 {
				status = -32
			} else {
				s.device.mu.Lock()
				payload = []byte{s.device.configuration}
				s.device.mu.Unlock()
			}
		case br == 0x0B && recipient == 1 && !in: // SET_INTERFACE
			s.device.mu.Lock()
			var iface, alt byte
			var oldAlt byte
			config := s.device.configurationDescriptor()
			invalid := wIndex > 0xFF || wValue > 0xFF || wLength != 0 || s.device.configuration == 0
			if !invalid {
				iface, alt = byte(wIndex), byte(wValue)
				oldAlt = s.device.altSetting[iface]
				invalid = !interfaceAlternateExists(config, iface, alt)
				if !invalid && s.device.holdSCOAlternateExperiment && iface == 1 && oldAlt != 0 && alt == 0 {
					invalid = true
					log.Printf("EXPERIMENT: rejecting SCO alternate reset oldAlt=%d requestedAlt=0", oldAlt)
				}
			}
			if iface == 0 && alt == 1 && s.device.omitBulkSerializationAlt {
				invalid = true
			}
			if iface == 0 && alt == 1 && s.device.altSetting[1] != 0 {
				invalid = true
			}
			if iface == 1 && s.device.bulkSerialized && alt != 0 {
				invalid = true
			}
			if invalid {
				status = -32
			} else {
				if iface == 1 && oldAlt == 0 && alt != 0 {
					s.device.scoIsoInRequests = 0
					s.device.scoIsoOutRequests = 0
				}
				if iface == 1 && oldAlt != 0 && alt == 0 {
					log.Printf("USB SCO alternate closed: iso_in_requests=%d iso_out_requests=%d", s.device.scoIsoInRequests, s.device.scoIsoOutRequests)
				}
				s.device.altSetting[iface] = alt
				s.device.haltedEndpoints = make(map[byte]bool)
				if iface == 0 {
					s.device.setBulkSerializedLocked(alt == 1)
				}
			}
			s.device.mu.Unlock()
			if s.verbose || iface == 1 || (iface == 0 && (alt != 0 || oldAlt != 0)) {
				log.Printf("USB SET_INTERFACE seq=%d interface=%d oldAlt=%d requestedAlt=%d status=%d bulkSerialized=%t", req.Basic.SeqNum, iface, oldAlt, alt, status, s.device.isBulkSerialized())
			}
			if status == 0 && iface == 1 {
				if oldAlt != alt {
					s.device.resetSCOWire()
				}
				s.device.hci.SetSCOAlt(alt)
			}
		case br == 0x0A && in && recipient == 1: // GET_INTERFACE
			s.device.mu.Lock()
			config := s.device.configurationDescriptor()
			if wValue != 0 || wIndex > 0xFF || wLength != 1 || s.device.configuration == 0 ||
				!interfaceAlternateExists(config, byte(wIndex), s.device.altSetting[byte(wIndex)]) {
				status = -32
			} else {
				payload = []byte{s.device.altSetting[byte(wIndex)]}
			}
			s.device.mu.Unlock()
		case br == 0x00 && in: // GET_STATUS
			if wValue != 0 || wLength != 2 {
				status = -32
				break
			}
			payload = []byte{0, 0}
			s.device.mu.Lock()
			config := s.device.configurationDescriptor()
			switch recipient {
			case 0: // Device: self-powered and remote-wakeup-enabled bits.
				if wIndex != 0 {
					status = -32
				} else {
					if len(config) > 7 && config[7]&0x40 != 0 {
						payload[0] |= 0x01
					}
					if s.device.remoteWakeEnabled {
						payload[0] |= 0x02
					}
				}
			case 1: // Interface status is reserved and must be zero.
				if wIndex > 0xFF || s.device.configuration == 0 ||
					!interfaceAlternateExists(config, byte(wIndex), s.device.altSetting[byte(wIndex)]) {
					status = -32
				}
			case 2: // Endpoint halt status.
				if wIndex > 0xFF {
					status = -32
				} else if byte(wIndex) != 0 {
					if _, ok := s.device.activeEndpointAttributesLocked(byte(wIndex)); !ok || s.device.configuration == 0 {
						status = -32
					} else if s.device.haltedEndpoints[byte(wIndex)] {
						payload[0] = 1
					}
				}
			default:
				status = -32
			}
			s.device.mu.Unlock()
		case br == 0x01 || br == 0x03: // CLEAR_FEATURE / SET_FEATURE
			if in || wLength != 0 {
				status = -32
				break
			}
			s.device.mu.Lock()
			config := s.device.configurationDescriptor()
			switch recipient {
			case 0: // DEVICE_REMOTE_WAKEUP
				if wValue != 1 || wIndex != 0 || len(config) <= 7 || config[7]&0x20 == 0 || s.device.configuration == 0 {
					status = -32
				} else {
					s.device.remoteWakeEnabled = br == 0x03
				}
			case 2: // ENDPOINT_HALT
				if wValue != 0 || wIndex > 0xFF || byte(wIndex) == 0 || s.device.configuration == 0 {
					status = -32
					break
				}
				attributes, ok := s.device.activeEndpointAttributesLocked(byte(wIndex))
				if !ok || attributes&0x03 == 0x01 { // Isochronous endpoints cannot be halted.
					status = -32
				} else if br == 0x03 {
					s.device.haltedEndpoints[byte(wIndex)] = true
				} else {
					delete(s.device.haltedEndpoints, byte(wIndex))
				}
			default:
				status = -32
			}
			s.device.mu.Unlock()
		case br == 0x05 && recipient == 0 && !in: // SET_ADDRESS is tracked by the virtual host controller.
			if wValue > 127 || wIndex != 0 || wLength != 0 {
				status = -32
			}
		default:
			status = -32
			if s.verbose {
				log.Printf("USB control unhandled bm=%02x req=%02x value=%04x index=%04x len=%d", bm, br, wValue, wIndex, wLength)
			}
		}
	case 0x20:
		// Bluetooth USB HCI commands use a class request to the HCI interface
		// on some hosts (bmRequestType 0x21) and a class request to the device
		// on others (0x20). This device exposes its HCI interface as interface 0.
		validRecipient := recipient == 0 || recipient == 1 && wIndex == 0
		if !validRecipient || br != 0 || wValue != 0 || wIndex != 0 {
			status = -32
		} else if s.device.isBulkSerialized() {
			status = -32
		} else if !in {
			if len(req.Payload) != int(wLength) {
				status = -22
				if s.verbose {
					log.Printf("HCI COMMAND REJECT seq=%d controlLength=%d payloadLength=%d", req.Basic.SeqNum, wLength, len(req.Payload))
				}
			} else {
				command := req.Payload
				if s.verbose {
					log.Printf("HCI COMMAND RX seq=%d length=%d packet=% X", req.Basic.SeqNum, len(command), command)
				}
				s.device.hci.HandleCommand(command)
			}
		} else {
			status = -32
		}
	default:
		status = -32
	}
	if s.verbose {
		s.device.mu.Lock()
		configuration := s.device.configuration
		bulkSerialized := s.device.bulkSerialized
		alt0, alt1 := s.device.altSetting[0], s.device.altSetting[1]
		s.device.mu.Unlock()
		log.Printf("USB CONTROL DONE seq=%d bmRequestType=0x%02x bRequest=0x%02x value=0x%04x index=0x%04x status=%d actual=%d requested=%d config=%d alt0=%d alt1=%d bulkSerialized=%t data=% X",
			req.Basic.SeqNum, bm, br, wValue, wIndex, status, len(payload), wLength, configuration, alt0, alt1, bulkSerialized, payload)
	}
	return s.submitReply(req, status, payload, nil, 0)
}

func (s *usbSession) handleSubmit(req *submitRequest) error {
	if s.verbose {
		log.Printf("USB SUBMIT seq=%d endpoint=0x%02X ep=%d dir=%d len=%d packets=%d flags=0x%08X", req.Basic.SeqNum, usbEndpointAddress(req.Basic), req.Basic.Endpoint, req.Basic.Direction, req.TransferBufferLength, req.NumberOfPackets, req.TransferFlags)
	}
	ep := req.Basic.Endpoint
	if ep == 3 && req.NumberOfPackets > 0 {
		if req.Basic.Direction == usbipDirIn {
			s.device.isoInOnce.Do(func() {
				log.Printf("USB SCO first isochronous IN request packets=%d bytes=%d", req.NumberOfPackets, req.TransferBufferLength)
			})
		} else {
			s.device.isoOutOnce.Do(func() {
				log.Printf("USB SCO first isochronous OUT request packets=%d bytes=%d", req.NumberOfPackets, req.TransferBufferLength)
			})
		}
	}
	if req.Basic.Direction > usbipDirIn {
		return s.submitReply(req, -32, nil, nil, 0)
	}
	if ep == 0 {
		if req.NumberOfPackets != 0 {
			return s.submitReply(req, -22, nil, nil, 0)
		}
		return s.handleControl(req)
	}
	if req.Basic.Direction == usbipDirOut && uint64(len(req.Payload)) != uint64(req.TransferBufferLength) {
		return s.submitReply(req, -22, nil, nil, 0)
	}
	if ep > 15 {
		return s.submitReply(req, -32, nil, nil, 0)
	}
	endpointAddress := byte(ep)
	if req.Basic.Direction == usbipDirIn {
		endpointAddress |= 0x80
	}
	s.device.mu.Lock()
	attributes, endpointActive := s.device.activeEndpointExistsLocked(endpointAddress)
	endpointHalted := ep <= 0x7F && s.device.haltedEndpoints[endpointAddress]
	s.device.mu.Unlock()
	if !endpointActive || endpointHalted {
		return s.submitReply(req, -32, nil, nil, 0)
	}
	isochronous := attributes&0x03 == 0x01
	if isochronous != (req.NumberOfPackets > 0) {
		return s.submitReply(req, -22, nil, nil, 0)
	}
	if err := validateIsoFrameDescriptors(req); err != nil {
		if s.verbose {
			log.Printf("USB/IP invalid isochronous frame list seq=%d endpoint=0x%02X: %v", req.Basic.SeqNum, usbEndpointAddress(req.Basic), err)
		}
		return s.submitReply(req, -22, nil, nil, 0)
	}
	if req.Basic.Direction == usbipDirOut {
		if ep == 2 && s.device.isBulkSerialized() {
			if len(req.Payload) < 2 {
				if s.verbose {
					log.Printf("HCI BULK SERIALIZED RX seq=%d invalid short packet length=%d", req.Basic.SeqNum, len(req.Payload))
				}
				return s.submitReply(req, -22, nil, nil, 0)
			}
			packet := req.Payload[1:]
			if !validHCIPacket(req.Payload[0], packet) {
				if s.verbose {
					log.Printf("HCI BULK SERIALIZED RX seq=%d invalid frame type=0x%02x length=%d packet=% X", req.Basic.SeqNum, req.Payload[0], len(packet), packet)
				}
				return s.submitReply(req, -22, nil, nil, 0)
			}
			if s.verbose {
				log.Printf("HCI BULK SERIALIZED RX seq=%d type=0x%02x length=%d packet=% X", req.Basic.SeqNum, req.Payload[0], len(packet), packet)
			}
			switch req.Payload[0] {
			case 0x01:
				s.device.hci.HandleCommand(packet)
			case 0x02:
				s.device.hci.HandleACL(packet)
			case 0x03:
				s.device.mu.Lock()
				s.device.scoBulkOutPackets++
				if s.device.scoBulkOutPackets == 1 {
					log.Printf("HFP bulk SCO OUT first packet bytes=%d", len(packet))
				}
				s.device.mu.Unlock()
				s.device.hci.HandleSCO(packet)
			case 0x05:
				s.device.hci.HandleISO(packet)
			default:
				return s.submitReply(req, -22, nil, nil, 0)
			}
			return s.submitReply(req, 0, nil, nil, 0)
		}
		switch ep {
		case 2:
			if s.verbose {
				log.Printf("HCI ACL RX seq=%d length=%d packet=% X", req.Basic.SeqNum, len(req.Payload), req.Payload)
			}
			s.device.hci.HandleACL(req.Payload)
		case 3:
			if req.NumberOfPackets > 0 && !s.device.isBulkSerialized() {
				s.device.mu.Lock()
				s.device.scoIsoOutRequests++
				s.device.mu.Unlock()
				s.device.receiveSCOFragment(gatherIsoFrameData(req))
				return s.submitReply(req, 0, nil, completedIsoFrameDescriptors(req), req.NumberOfPackets)
			}
			if s.verbose {
				log.Printf("HCI SCO RX seq=%d length=%d packet=% X", req.Basic.SeqNum, len(req.Payload), req.Payload)
			}
			s.device.hci.HandleSCO(req.Payload)
		default:
			if s.verbose {
				log.Printf("USB OUT rejected seq=%d endpoint=%d payload=% X", req.Basic.SeqNum, ep, req.Payload)
			}
		}
		return s.submitReply(req, 0, nil, nil, 0)
	}

	if ep == 3 && req.NumberOfPackets > 0 && !s.device.isBulkSerialized() {
		s.device.mu.Lock()
		s.device.scoIsoInRequests++
		s.device.mu.Unlock()
		payload, desc := s.device.makeSCOFragment(req)
		return s.submitReply(req, 0, payload, desc, req.NumberOfPackets)
	}
	if packet := s.device.popQueue(ep); packet != nil {
		s.completeIN(req, packet)
		return nil
	}
	s.device.addPending(&pendingIN{req: req, session: s})
	return nil
}

func (s *usbSession) run() error {
	defer func() {
		s.closed = true
		s.conn.Close()
		// Keep the device marked imported while its USB/HCI state is being
		// torn down. Otherwise a new IMPORT can race this reset and lose its
		// first requests to the old session's cleanup.
		s.device.reset()
		s.device.mu.Lock()
		s.device.imported = false
		for seq, p := range s.device.pendingBySeq {
			if p.session == s {
				delete(s.device.pendingBySeq, seq)
			}
		}
		for ep, list := range s.device.pending {
			kept := list[:0]
			for _, p := range list {
				if p.session != s {
					kept = append(kept, p)
				}
			}
			s.device.pending[ep] = kept
		}
		s.device.mu.Unlock()
	}()

	for {
		basic, err := readBasic(s.r)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		switch basic.Command {
		case usbipCmdSubmit:
			req, err := readSubmit(s.r, basic)
			if err != nil {
				return err
			}
			if err := s.handleSubmit(req); err != nil {
				return err
			}
		case usbipCmdUnlink:
			req, err := readUnlink(s.r, basic)
			if err != nil {
				return err
			}
			pending := s.device.unlink(req.UnlinkSeq)
			if pending != nil {
				_ = pending.session.submitReply(pending.req, -104, nil, nil, 0)
				if err := s.unlinkReply(req, 0); err != nil {
					return err
				}
			} else {
				if err := s.unlinkReply(req, -2); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("unknown USB/IP command 0x%08x", basic.Command)
		}
	}
}

type USBIPServer struct {
	listen   string
	output   string
	verbose  bool
	devices  map[string]*virtualUSBDevice
	onImport func(busid string)
	mu       sync.Mutex
	listener net.Listener
}

func NewUSBIPServer(listen, output string, verbose bool) *USBIPServer {
	return NewUSBIPServerWithSpeed(listen, output, verbose, 3)
}

func NewUSBIPServerWithSpeed(listen, output string, verbose bool, speed uint32) *USBIPServer {
	return NewUSBIPServerWithIdentity(listen, output, verbose, speed, false)
}

func NewUSBIPServerWithIdentity(listen, output string, verbose bool, speed uint32, broadcomTest bool) *USBIPServer {
	accessories := enabledAccessories(getCurrentConfig())
	identityA, identityB := genericUSBIdentity(usbProductA), genericUSBIdentity(usbProductB)
	nameA, nameB := "Virtual Bluetooth Device Radio A", "Virtual Bluetooth Device Radio B"
	if broadcomTest {
		identityA, identityB = broadcomBCM20702TestIdentity(), broadcomBCM20702TestIdentity()
		identityB.ProductID = identityA.ProductID
		nameA, nameB = "Broadcom BCM20702A0 Test Radio A", "Broadcom BCM20702A0 Test Radio B"
	}
	newDevice := func(busid string, devnum uint32, product uint16, name, addr string, identity USBIdentityProfile) *virtualUSBDevice {
		device := newVirtualUSBDeviceWithProfile(busid, devnum, product, name, addr, output, verbose, accessories, speed, identity)
		if identity.VendorID == 0x0A5C && identity.ProductID == 0x21E8 {
			device.info.NumInterfaces = 4
		}
		return device
	}
	devices := map[string]*virtualUSBDevice{
		"1-1": newDevice("1-1", 1, usbProductA, nameA, "02:00:00:BA:00:11", identityA),
		"1-2": newDevice("1-2", 2, usbProductB, nameB, "02:00:00:BA:00:12", identityB),
	}
	return &USBIPServer{listen: listen, output: output, verbose: verbose, devices: devices}
}

func (s *USBIPServer) SetAccessories(accessories []Accessory) {
	for _, d := range s.devices {
		d.hci.SetAccessories(accessories)
	}
}

// SetOnImport installs an optional callback invoked after a USB/IP device has
// been imported and reset. It is intended for host-side automation such as
// starting a native Bluetooth SDP query; it does not alter USB/HCI descriptors.
func (s *USBIPServer) SetOnImport(callback func(busid string)) {
	s.onImport = callback
}

// SetCableCaptureWindow limits diagnostic audio files for the GUI preview.
func (s *USBIPServer) SetCableCaptureWindow(seconds int) {
	for _, d := range s.devices {
		d.hci.captureWindowSeconds = seconds
	}
}

func (s *USBIPServer) SetSCOTestTone(enabled bool) {
	for _, d := range s.devices {
		d.hci.SetSCOTestTone(enabled)
	}
}

func (s *USBIPServer) SetSCOInputTestTone(enabled bool) {
	for _, d := range s.devices {
		d.hci.SetSCOInputTestTone(enabled)
	}
}

func (s *USBIPServer) SetSCOAudioBridgeFactory(factory func() (SCOAudioBridge, error)) {
	for _, d := range s.devices {
		d.hci.SetSCOAudioBridgeFactory(factory)
	}
}

func (s *USBIPServer) SetA2DPAudioOutputFactory(factory func() (AudioPCMOutput, error)) {
	for _, d := range s.devices {
		d.hci.SetA2DPAudioOutputFactory(factory)
	}
}

func (s *USBIPServer) SendHIDReport(index int, report []byte) error {
	if d := s.devices["1-1"]; d != nil {
		return d.hci.SendHIDReport(index, report)
	}
	return fmt.Errorf("radio 1-1 is not available")
}

func (s *USBIPServer) DeviceStatus(index int) (bool, bool) {
	if d := s.devices["1-1"]; d != nil {
		return d.hci.DeviceStatus(index)
	}
	return false, false
}

func (s *USBIPServer) Run() error {
	ln, err := net.Listen("tcp", s.listen)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.listener = ln
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.listener == ln {
			s.listener = nil
		}
		s.mu.Unlock()
	}()
	log.Printf("USB/IP 1.1.1 listening on %s", ln.Addr().String())
	log.Printf("Exportable devices: 1-1 and 1-2")
	log.Printf("Attach 1-1 and pair the enabled virtual accessories in Windows Bluetooth Settings.")
	for {
		c, err := ln.Accept()
		if err != nil {
			s.mu.Lock()
			stopped := s.listener == nil
			s.mu.Unlock()
			if stopped {
				return nil
			}
			return err
		}
		go s.handleConn(c)
	}
}

func (s *USBIPServer) Stop() error {
	s.mu.Lock()
	ln := s.listener
	s.listener = nil
	s.mu.Unlock()
	if ln != nil {
		return ln.Close()
	}
	return nil
}

func (s *USBIPServer) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listener != nil
}

func (s *USBIPServer) handleConn(c net.Conn) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("connection panic from %s: %v", c.RemoteAddr(), r)
			c.Close()
		}
	}()
	r := bufio.NewReader(c)
	var op [8]byte
	if _, err := io.ReadFull(r, op[:]); err != nil {
		c.Close()
		return
	}
	version := binary.BigEndian.Uint16(op[0:2])
	command := binary.BigEndian.Uint16(op[2:4])
	if version != usbipVersion && s.verbose {
		log.Printf("client %s requested USB/IP version 0x%04x", c.RemoteAddr(), version)
	}
	switch command {
	case opReqDevlist:
		out := make([]byte, 8)
		binary.BigEndian.PutUint16(out[0:2], usbipVersion)
		binary.BigEndian.PutUint16(out[2:4], opRepDevlist)
		binary.BigEndian.PutUint32(out[4:8], 0)
		count := make([]byte, 4)
		binary.BigEndian.PutUint32(count, uint32(len(s.devices)))
		out = append(out, count...)
		for _, id := range []string{"1-1", "1-2"} {
			d := s.devices[id]
			out = append(out, d.info.marshal()...)
			// Interface 0 and 1 class descriptors for the device list.
			out = append(out, 0xE0, 0x01, 0x01, 0)
			out = append(out, 0xE0, 0x01, 0x01, 0)
		}
		_, _ = c.Write(out)
		c.Close()
	case opReqImport:
		busidRaw := make([]byte, 32)
		if _, err := io.ReadFull(r, busidRaw); err != nil {
			c.Close()
			return
		}
		busid := strings.TrimRight(string(busidRaw), "\x00")
		d := s.devices[busid]
		status := uint32(0)
		if d == nil {
			status = 1
		}
		if d != nil {
			d.mu.Lock()
			if d.imported {
				status = 2
			} else {
				d.imported = true
			}
			d.mu.Unlock()
		}
		out := make([]byte, 8)
		binary.BigEndian.PutUint16(out[0:2], usbipVersion)
		binary.BigEndian.PutUint16(out[2:4], opRepImport)
		binary.BigEndian.PutUint32(out[4:8], status)
		if status == 0 {
			d.reset()
			out = append(out, d.info.marshal()...)
		}
		if _, err := c.Write(out); err != nil {
			c.Close()
			return
		}
		if status != 0 {
			c.Close()
			return
		}
		log.Printf("%s imported by %s", busid, c.RemoteAddr())
		if s.onImport != nil {
			go s.onImport(busid)
		}
		sess := &usbSession{conn: c, r: r, device: d, verbose: s.verbose}
		if err := sess.run(); err != nil && !errors.Is(err, io.EOF) {
			log.Printf("%s session ended: %v", busid, err)
		}
		log.Printf("%s detached", busid)
	default:
		c.Close()
	}
}
