package main

import (
	"crypto/aes"
	cryptorand "crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tarekwasfy01/macos-virtual-usb-bluetooth-controller-enumeration/src/sbcdecode"
)

type Accessory struct {
	Address              string
	AddressLE            [6]byte
	Name                 string
	Index                int
	CableIndex           int
	CaptureWindowSeconds int
	Class                [3]byte
	Kind                 DeviceKind
}

func NewAccessory(address, name string, index int) Accessory {
	return NewAccessoryTyped(address, name, index, DeviceAudioHeadset)
}

func NewAccessoryTyped(address, name string, index int, kind DeviceKind) Accessory {
	a, err := parseBDAddr(address)
	if err != nil {
		panic(err)
	}
	return Accessory{
		Address:   address,
		AddressLE: a,
		Name:      name,
		Index:     index,
		Class:     classForKind(kind),
		Kind:      kind,
	}
}

func classForKind(kind DeviceKind) [3]byte {
	// Class of Device is emitted least-significant byte first in HCI events.
	// 0x002540 = keyboard, 0x002580 = mouse, 0x0025C0 = combo.
	switch kind {
	case DeviceKeyboard:
		return [3]byte{0x40, 0x25, 0x00}
	case DeviceMouse:
		return [3]byte{0x80, 0x25, 0x00}
	case DeviceCombo:
		return [3]byte{0xC0, 0x25, 0x00}
	case DeviceGamepad:
		return [3]byte{0x08, 0x25, 0x00}
	default:
		return [3]byte{0x18, 0x04, 0x6C}
	}
}

func parseBDAddr(s string) ([6]byte, error) {
	var out [6]byte
	parts := strings.Split(s, ":")
	if len(parts) != 6 {
		return out, fmt.Errorf("invalid Bluetooth address %q", s)
	}
	var normal [6]byte
	for i, p := range parts {
		var v uint8
		if _, err := fmt.Sscanf(p, "%02X", &v); err != nil {
			if _, err2 := fmt.Sscanf(p, "%02x", &v); err2 != nil {
				return out, err
			}
		}
		normal[i] = v
	}
	for i := 0; i < 6; i++ {
		out[i] = normal[5-i]
	}
	return out, nil
}

func bdAddrStringLE(b []byte) string {
	if len(b) < 6 {
		return "00:00:00:00:00:00"
	}
	return fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X", b[5], b[4], b[3], b[2], b[1], b[0])
}

type ACLReassembly struct {
	Data     []byte
	Expected int
}

type HCIHostBufferSize struct {
	ACLDataPacketLength         uint16
	SynchronousDataPacketLength byte
	TotalNumACLDataPackets      uint16
	TotalNumSynchronousPackets  uint16
}

type BTConnection struct {
	Handle                 uint16
	Accessory              Accessory
	PacketTypeMask         uint16
	LinkPolicySettings     uint16
	L2                     *L2CAPPeer
	Reassembly             ACLReassembly
	Authenticated          bool
	pairingCompleting      bool
	Encrypted              bool
	SCOHandle              uint16
	LinkSupervisionTimeout uint16
	AutoFlushTimeout       uint16
	FailedContactCounter   uint16
	RSSI                   int8
	LinkQuality            byte
	scoCapture             *scoWAVCapture
	scoInputCapture        *scoWAVCapture
	scoInputDecoder        cvsdDecoder
	VoiceSetting           uint16
	hfpCodec               atomic.Uint32 // Last HFP codec acknowledged by the AG.
	scoFormat              scoAudioFormat
	scoSetupPending        bool
	msbcEncoder            *sbcdecode.Encoder
	msbcDecoder            sbcdecode.Decoder
	msbcInputDecoder       sbcdecode.Decoder
	cvsdEncoder            cvsdEncoder
	cvsdDecoder            cvsdDecoder
	audioBridge            SCOAudioBridge
}

// leACLConnection is the emulated LE ACL link used by the LE ISO control plane.
// It represents controller state only; it does not claim to implement the BLE
// Link Layer or radio scheduling.
type leACLConnection struct {
	handle            uint16
	accessory         Accessory
	role              byte
	interval          uint16
	latency           uint16
	supervision       uint16
	channelMap        [5]byte
	leFeatures        [8]byte
	txPHY             byte
	rxPHY             byte
	updating          bool
	txDataOctets      uint16
	txDataTime        uint16
	rxDataOctets      uint16
	rxDataTime        uint16
	dataLengthPending bool
	reassembly        ACLReassembly
	attMTU            uint16
	deviceName        []byte
	attPrepareWrites  []attPrepareWrite
}

type pendingLEConnection struct {
	peerAddress []byte
	peerType    byte
	interval    uint16
	latency     uint16
	supervision uint16
	cancelled   bool
}

type HCIController struct {
	captureWindowSeconds int
	scanMarker           sync.Once
	initMarkerMu         sync.Mutex
	initMarkerBits       byte
	initSeenCommands     map[uint16]bool

	mu                          sync.Mutex
	addr                        [6]byte
	name                        string
	output                      string
	verbose                     bool
	accessories                 []Accessory
	byAddress                   map[string]Accessory
	connections                 map[uint16]*BTConnection
	leConnections               map[uint16]*leACLConnection
	leHandleByAddress           map[string]uint16
	nextLEHandle                uint16
	pendingLEConnect            *pendingLEConnection
	handleByAddress             map[string]uint16
	pendingClassic              map[string]uint64
	classicSequence             uint64
	nextHandle                  uint16
	inquiryMode                 byte
	scanEnable                  byte
	authEnable                  byte
	encryptionMode              byte
	localClass                  [3]byte
	pageScanInterval            uint16
	pageScanWindow              uint16
	inquiryScanInterval         uint16
	inquiryScanWindow           uint16
	inquiryScanType             byte
	connectionAcceptTimeout     uint16
	pageTimeout                 uint16
	controllerToHostFlowControl byte
	hostBufferSize              HCIHostBufferSize
	currentIACLAP               [][3]byte
	extendedInquiryFEC          byte
	extendedInquiryData         [240]byte
	voiceSetting                uint16
	numBroadcast                byte
	scoFlowControlEnabled       byte
	pageScanType                byte
	afhMode                     byte
	erroneousDataReporting      byte
	defaultLinkPolicySettings   uint16
	leRandomAddress             [6]byte
	leScanParameters            [7]byte
	leScanEnabled               bool
	leScanDuplicateFiltering    bool
	leHostChannelClassification [5]byte
	leHostFeatures              [64]byte
	leExtendedScanParameters    []byte
	leExtendedScanEnabled       bool
	leDefaultSubrate            [10]byte
	leSuggestedDataLength       [4]byte
	leDefaultPhys               [3]byte
	leAdvertisingRandomAddress  map[byte][6]byte
	leAdvertisingParameters     map[byte][25]byte
	leAdvertisingData           map[byte][]byte
	leAdvertisingEnabled        map[byte]bool
	leCIGs                      map[byte]*leCIG
	leCISByHandle               map[uint16]leCISRef
	nextLEISOHandle             uint16
	simplePairingMode           byte
	leHostSupport               byte
	simultaneousLE              byte
	secureConnections           byte
	eventMask                   [8]byte
	eventMaskPage2              [8]byte
	leEventMask                 [8]byte
	emitEvent                   func([]byte)
	emitACL                     func([]byte)
	emitSCO                     func([]byte)
	handleISOData               func([]byte)
	audioBridgeFactory          func() (SCOAudioBridge, error)
	audioOutputFactory          func() (AudioPCMOutput, error)
	cablePCM                    map[int]*cablePCM
	cableRouter                 *cableRouter
	scoAlt                      byte
	scoPacketCount              uint64
	lastSCOPacket               []byte
	scoTestTone                 bool
	scoInputTestTone            bool
	toneSample                  uint64
	localName                   [248]byte
	broadcomTest                bool
	csrTest                     bool
	broadcomPCMParams           [5]byte
	intelTest                   bool
	internalNameVSC             bool
	intelEventMask              [8]byte
	clockEpoch                  time.Time
	afChannelMap                [10]byte
}

func NewHCIController(address, name, output string, verbose bool, accessories []Accessory, emitEvent, emitACL, emitSCO func([]byte)) *HCIController {
	a, err := parseBDAddr(address)
	if err != nil {
		panic(err)
	}
	h := &HCIController{
		addr: a, name: name, output: output, verbose: verbose,
		accessories: append([]Accessory(nil), accessories...),
		byAddress:   make(map[string]Accessory), connections: make(map[uint16]*BTConnection),
		handleByAddress: make(map[string]uint16), pendingClassic: make(map[string]uint64), nextHandle: 0x000B,
		leConnections: make(map[uint16]*leACLConnection), leHandleByAddress: make(map[string]uint16), nextLEHandle: 0x0200,
		inquiryMode: 2, authEnable: 1, voiceSetting: 0x0060, numBroadcast: 1,
		pageScanInterval: 0x0800, pageScanWindow: 0x0012,
		inquiryScanInterval: 0x1000, inquiryScanWindow: 0x0012, inquiryScanType: 0,
		connectionAcceptTimeout: 0x1FA0, pageTimeout: 0x2000,
		currentIACLAP: [][3]byte{{0x33, 0x8B, 0x9E}},
		afhMode:       1, simplePairingMode: 1, leHostSupport: 1, simultaneousLE: 1,
		secureConnections: 1, emitEvent: emitEvent, emitACL: emitACL, emitSCO: emitSCO,
		eventMask: defaultHCIEventMask(), leEventMask: defaultLEEventMask(),
		leAdvertisingRandomAddress: make(map[byte][6]byte),
		leAdvertisingParameters:    make(map[byte][25]byte),
		leAdvertisingData:          make(map[byte][]byte),
		leAdvertisingEnabled:       make(map[byte]bool),
		leCIGs:                     make(map[byte]*leCIG),
		leCISByHandle:              make(map[uint16]leCISRef),
		nextLEISOHandle:            0x0080,
		clockEpoch:                 time.Now(),
		afChannelMap:               [10]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x7F},
	}
	copy(h.localName[:], []byte(name))
	for _, x := range accessories {
		h.byAddress[x.Address] = x
	}
	return h
}

func (h *HCIController) SetAccessories(accessories []Accessory) {
	h.mu.Lock()
	h.accessories = append([]Accessory(nil), accessories...)
	h.byAddress = make(map[string]Accessory, len(accessories))
	for _, a := range accessories {
		h.byAddress[a.Address] = a
	}
	h.mu.Unlock()
}

func (h *HCIController) DeviceStatus(index int) (connected, authenticated bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.connections {
		if c.Accessory.Index == index {
			return true, c.Authenticated
		}
	}
	return false, false
}

func (h *HCIController) SendHIDReport(index int, report []byte) error {
	h.mu.Lock()
	var c *BTConnection
	for _, x := range h.connections {
		if x.Accessory.Index == index {
			c = x
			break
		}
	}
	h.mu.Unlock()
	if c == nil || c.L2 == nil {
		return fmt.Errorf("device is not connected")
	}
	return c.L2.SendHIDInput(report)
}

func (h *HCIController) Reset() {
	h.mu.Lock()
	var bridges []SCOAudioBridge
	var peers []*L2CAPPeer
	for _, connection := range h.connections {
		h.closeSCOWAVLocked(connection)
		h.closeSCOInputWAVLocked(connection)
		if connection.L2 != nil {
			peers = append(peers, connection.L2)
			connection.L2 = nil
		}
		if connection.audioBridge != nil {
			bridges = append(bridges, connection.audioBridge)
			connection.audioBridge = nil
		}
	}
	h.connections = make(map[uint16]*BTConnection)
	h.leConnections = make(map[uint16]*leACLConnection)
	h.leHandleByAddress = make(map[string]uint16)
	h.nextLEHandle = 0x0200
	h.pendingLEConnect = nil
	h.handleByAddress = make(map[string]uint16)
	h.pendingClassic = make(map[string]uint64)
	h.nextHandle = 0x000B
	h.inquiryMode = 2
	h.pageScanInterval = 0x0800
	h.pageScanWindow = 0x0012
	h.inquiryScanInterval = 0x1000
	h.inquiryScanWindow = 0x0012
	h.inquiryScanType = 0
	h.connectionAcceptTimeout = 0x1FA0
	h.pageTimeout = 0x2000
	h.defaultLinkPolicySettings = 0
	h.controllerToHostFlowControl = 0
	h.hostBufferSize = HCIHostBufferSize{}
	h.currentIACLAP = [][3]byte{{0x33, 0x8B, 0x9E}}
	h.extendedInquiryFEC = 0
	h.extendedInquiryData = [240]byte{}
	h.scanEnable = 0
	h.authEnable = 1
	h.encryptionMode = 0
	h.voiceSetting = 0x0060
	h.numBroadcast = 1
	h.scoFlowControlEnabled = 0
	h.pageScanType = 0
	h.afhMode = 1
	h.erroneousDataReporting = 0
	h.simplePairingMode = 1
	h.leHostSupport = 1
	h.simultaneousLE = 1
	h.secureConnections = 1
	h.scoAlt = 0
	h.eventMask = defaultHCIEventMask()
	h.eventMaskPage2 = [8]byte{}
	h.leEventMask = defaultLEEventMask()
	h.intelEventMask = [8]byte{}
	h.leRandomAddress = [6]byte{}
	h.leScanParameters = [7]byte{}
	h.leScanEnabled = false
	h.leScanDuplicateFiltering = false
	h.leHostChannelClassification = [5]byte{}
	h.leHostFeatures = [64]byte{}
	h.leExtendedScanParameters = nil
	h.leExtendedScanEnabled = false
	h.leDefaultSubrate = [10]byte{}
	h.leSuggestedDataLength = [4]byte{}
	h.leDefaultPhys = [3]byte{}
	h.leAdvertisingRandomAddress = make(map[byte][6]byte)
	h.leAdvertisingParameters = make(map[byte][25]byte)
	h.leAdvertisingData = make(map[byte][]byte)
	h.leAdvertisingEnabled = make(map[byte]bool)
	h.leCIGs = make(map[byte]*leCIG)
	h.leCISByHandle = make(map[uint16]leCISRef)
	h.nextLEISOHandle = 0x0080
	h.mu.Unlock()
	for _, bridge := range bridges {
		_ = bridge.Close()
	}
	for _, peer := range peers {
		peer.Close()
	}
}

func (h *HCIController) SetSCOAlt(alt byte) { h.mu.Lock(); h.scoAlt = alt; h.mu.Unlock() }

// HasActiveSCO reports whether a synchronous audio link is currently alive.
// It is used by the experimental bulk transport to keep the selected USB
// alternate alive while macOS finishes creating its endpoint pipes.
func (h *HCIController) HasActiveSCO() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.connections {
		if c.SCOHandle != 0 {
			return true
		}
	}
	return false
}

// SetISODataHandler connects structurally valid HCI ISO packets to an LE ISO
// data plane. The current accessory emulator does not configure CIS/BIS links;
// without a handler, valid packets are logged and dropped rather than rejected
// as malformed USB/IP traffic.
func (h *HCIController) SetISODataHandler(handler func([]byte)) {
	h.mu.Lock()
	h.handleISOData = handler
	h.mu.Unlock()
}

func (h *HCIController) HandleISO(packet []byte) {
	if !validHCIPacket(0x05, packet) {
		h.verbosef("ISO DATA DROP invalid packet length=%d packet=% X", len(packet), packet)
		return
	}
	h.mu.Lock()
	handler := h.handleISOData
	h.mu.Unlock()
	if handler == nil {
		h.verbosef("ISO DATA DROP valid HCI ISO packet received but no LE ISO data plane is configured; handle=0x%03X length=%d", binary.LittleEndian.Uint16(packet[:2])&0x0FFF, binary.LittleEndian.Uint16(packet[2:4])&0x3FFF)
		return
	}
	handler(append([]byte(nil), packet...))
}

func (h *HCIController) SetBroadcomTestProfile(enabled bool) {
	h.mu.Lock()
	h.broadcomTest = enabled
	h.mu.Unlock()
}

// SetCSRTestProfile changes only the manufacturer field in Read Local Version
// Information for the local CSR identity experiment. It does not emulate CSR
// vendor commands or firmware behavior.
func (h *HCIController) SetCSRTestProfile(enabled bool) {
	h.mu.Lock()
	h.csrTest = enabled
	h.mu.Unlock()
}

// SetIntelTestProfile enables local-only Intel interoperability responses.
// Controller information and startup replies now match the captured built-in
// HCI exchange. The separate Intel Read Version TLV remains synthetic, and
// firmware download and real radio behavior are not emulated.
func (h *HCIController) SetIntelTestProfile(enabled bool) {
	h.mu.Lock()
	h.intelTest = enabled
	h.mu.Unlock()
}

// SetInternalNameVSCProfile enables the local Broadcom-VSC compatibility path
// selected by Apple's exact "Bluetooth USB Host Controller" USB product name.
// It only changes replies to FC79/FCFE/FCE9; it does not change the Intel HCI
// identity, standard-command replies, USB descriptors, or attach sequence.
// FC79 has a structurally valid seven-byte Broadcom response fixture. The
// internal-name diagnostic profile uses the parser-derived FCFE mode=02
// candidate that advanced the local macOS matrix, not a hardware-captured
// Broadcom response. VCOM_BROADCOM_FCFE_RET_HEX can override it for experiments.
func (h *HCIController) SetInternalNameVSCProfile(enabled bool) {
	h.mu.Lock()
	h.internalNameVSC = enabled
	h.mu.Unlock()
}

func (h *HCIController) SetSCOTestTone(enabled bool) {
	h.mu.Lock()
	h.scoTestTone = enabled
	h.mu.Unlock()
}

// SetSCOInputTestTone emits a deterministic 440 Hz signal on the controller's
// SCO IN path, which macOS consumes as the Bluetooth headset microphone.
// It is disabled by default; it is a measurement fixture, not a real mic feed.
func (h *HCIController) SetSCOInputTestTone(enabled bool) {
	h.mu.Lock()
	h.scoInputTestTone = enabled
	h.mu.Unlock()
}

func (h *HCIController) SetSCOAudioBridgeFactory(factory func() (SCOAudioBridge, error)) {
	h.mu.Lock()
	h.audioBridgeFactory = factory
	h.mu.Unlock()
}

func (h *HCIController) SetA2DPAudioOutputFactory(factory func() (AudioPCMOutput, error)) {
	h.mu.Lock()
	h.audioOutputFactory = factory
	h.mu.Unlock()
}

func event(code byte, params ...byte) []byte {
	b := []byte{code, byte(len(params))}
	return append(b, params...)
}

func defaultHCIEventMask() [8]byte {
	// Bluetooth Core specifies event codes 1 through 45 enabled after reset.
	return [8]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x1F, 0, 0}
}

func defaultLEEventMask() [8]byte {
	// The five original LE Meta subevents are enabled by default.
	return [8]byte{0x1F, 0, 0, 0, 0, 0, 0, 0}
}

func eventMaskHas(mask [8]byte, bit uint16) bool {
	return bit < 64 && mask[bit/8]&(1<<(bit%8)) != 0
}

func validInquiryScanActivity(interval, window uint16) bool {
	return interval >= 0x0012 && interval <= 0x1000 && interval&1 == 0 &&
		window >= 0x0011 && window <= interval
}

func connectionAcceptTimeoutStatus(timeout uint16) byte {
	if timeout == 0 || timeout > 0xB540 {
		return 0x12 // Outside the parameter's legal range.
	}
	if timeout < 0x00A0 {
		return 0x11 // Legal value, but outside this controller's supported range.
	}
	return 0
}

func pageTimeoutStatus(timeout uint16) byte {
	if timeout == 0 {
		return 0x12
	}
	if timeout < 0x0016 {
		return 0x11
	}
	return 0
}

func linkSupervisionTimeoutStatus(timeout uint16) byte {
	if timeout != 0 && timeout < 0x0190 {
		return 0x11 // This controller supports zero/infinite or the mandatory range.
	}
	return 0
}

func autoFlushTimeoutStatus(timeout uint16) byte {
	if timeout > 0x07FF {
		return 0x12
	}
	if timeout == 1 {
		return 0x11 // This controller's mandatory supported range starts at 2.
	}
	return 0
}

func (h *HCIController) emitControllerEvent(code byte, params ...byte) {
	// Command Complete, Command Status and Number Of Completed Packets are
	// not masked. Dropping 0x13 stalls host ACL flow control after its buffers fill.
	if code == 0x0E || code == 0x0F || code == 0x13 {
		h.emitEvent(event(code, params...))
		return
	}
	h.mu.Lock()
	classicMask := h.eventMask
	page2Mask := h.eventMaskPage2
	leMask := h.leEventMask
	h.mu.Unlock()
	if code == 0 {
		return
	}
	// Events 0x40..0x7F use the extension mask (Page 2); the first eight
	// positions are reserved/previously used and remain disabled unless a
	// specification-defined event occupies that bit. Event codes 0x48..0x59
	// map directly to Page-2 bits 8..25.
	if code >= 0x40 {
		if code > 0x7F || !eventMaskHas(page2Mask, uint16(code-0x40)) {
			return
		}
	} else if !eventMaskHas(classicMask, uint16(code-1)) {
		return
	}
	if code == 0x3E && (len(params) == 0 || params[0] == 0 || !eventMaskHas(leMask, uint16(params[0]-1))) {
		return
	}
	h.emitEvent(event(code, params...))
}

func (h *HCIController) commandComplete(op uint16, ret ...byte) {
	if h.verbose && op == 0x1002 && len(ret) >= 65 {
		// Expose only the focused support bits relevant to observed macOS init;
		// do not dump other controller data into routine logs.
		bitmap := ret[1:65] // ret[0] is the HCI status byte.
		h.verbosef("HCI SUPPORTED COMMANDS TX set_event_mask=%t set_event_mask_page2=%t le_set_event_mask=%t write_simple_pairing_mode=%t write_le_host_support=%t le_read_maximum_data_length=%t le_read_buffer_size_v2=%t read_erroneous_data_reporting=%t write_erroneous_data_reporting=%t",
			bitmap[5]&0x40 != 0, bitmap[22]&0x04 != 0, bitmap[25]&0x01 != 0,
			bitmap[17]&0x40 != 0, bitmap[24]&0x40 != 0,
			bitmap[35]&0x08 != 0, bitmap[41]&0x20 != 0,
			bitmap[18]&0x04 != 0, bitmap[18]&0x08 != 0)
	}
	credits := byte(1)
	if h.intelTest {
		switch op {
		case 0x0C03, 0x0C18, 0x0C1C, 0x0C1E, 0x0C43, 0x0C45, 0x0C47, 0x2039, 0x2042:
			// These commands were observed returning two command credits on the
			// built-in 8087:0032 controller, including LE Set Extended Scan Enable
			// (0x2042). Other responses in that capture advertised one; this is
			// profile-specific, not a global default.
			credits = 2
		}
	}
	p := []byte{credits, byte(op), byte(op >> 8)}
	p = append(p, ret...)
	h.emitEvent(event(0x0E, p...))
	// Scanning is optional during controller initialization. Track successful
	// HCI initialization separately so the GUI does not wait for an LE scan
	// that the host may never request. This is transport evidence only.
	if h.captureWindowSeconds > 0 && len(ret) > 0 && ret[0] == 0 {
		h.initMarkerMu.Lock()
		defer h.initMarkerMu.Unlock()
		path := filepath.Join(h.output, "controller-hci-ready")
		switch op {
		case 0x0C03:
			h.initMarkerBits = 1
			_ = os.Remove(path)
		case 0x1001:
			if len(ret) >= 9 {
				h.initMarkerBits |= 2
			}
		case 0x1009:
			if len(ret) >= 7 {
				h.initMarkerBits |= 4
			}
		}
		if h.initMarkerBits == 7 {
			if os.WriteFile(path, []byte("reset,version,address\n"), 0600) == nil {
				h.initMarkerBits = 15
			}
		}
	}
}

func (h *HCIController) commandStatus(op uint16, status byte) {
	h.emitEvent(event(0x0F, status, 1, byte(op), byte(op>>8)))
}

// supportedCommandBitmap returns the legacy 64-octet HCI Supported_Commands
// bitmap. Bits are indexed by the Bluetooth Core Specification Vol 4, Part E,
// Section 6.27 (not by opcode). Keep this deliberately conservative: a set bit
// promises that the controller implements the command and its prerequisites.
func supportedCommandBitmap() [64]byte {
	var supported [64]byte
	for _, bit := range [][2]byte{
		{0, 6},  // HCI_Change_Connection_Packet_Type
		{4, 7},  // HCI_Role_Discovery
		{5, 1},  // HCI_Read_Link_Policy_Settings
		{5, 2},  // HCI_Write_Link_Policy_Settings
		{5, 6},  // HCI_Set_Event_Mask (mandatory Controller & Baseband command)
		{5, 7},  // HCI_Reset
		{7, 1},  // HCI_Read_Local_Name
		{14, 3}, // HCI_Read_Local_Version_Information
		{14, 5}, // HCI_Read_Local_Supported_Features
		{14, 6}, // HCI_Read_Local_Extended_Features
		{14, 7}, // HCI_Read_Buffer_Size
		{15, 1}, // HCI_Read_BD_ADDR
		{18, 2}, // HCI_Read_Default_Erroneous_Data_Reporting
		{18, 3}, // HCI_Write_Default_Erroneous_Data_Reporting
		{17, 6}, // HCI_Write_Simple_Pairing_Mode (implemented below)
		{22, 2}, // HCI_Set_Event_Mask_Page_2 (implemented below)
		{25, 0}, // HCI_LE_Set_Event_Mask (implemented below)
		{25, 1}, // HCI_LE_Read_Buffer_Size [v1]
		{25, 2}, // HCI_LE_Read_Local_Supported_Features_Page_0
		{28, 3}, // HCI_LE_Read_Supported_States (mandatory LE Controller command)
		{26, 6}, // HCI_LE_Read_Filter_Accept_List_Size (captured on built-in Intel)
		{24, 6}, // HCI_Write_LE_Host_Support (0x0C6D; captured on built-in Intel)
	} {
		supported[bit[0]] |= 1 << bit[1]
	}
	return supported
}

// hciCommandParameterLength lists fixed parameter sizes for the discovery and
// controller-configuration commands implemented below. Reject malformed
// commands before they can partially mutate controller state.
func hciCommandParameterLength(op uint16) (int, bool) {
	switch op {
	case 0x0C03, // Reset
		0x1001, // Read Local Version Information
		0x1002, // Read Local Supported Commands
		0x1003, // Read Local Supported Features
		0x1005, // Read Buffer Size
		0x1009, // Read BD_ADDR
		0x0C14, // Read Local Name
		0x080E, // Read Default Link Policy Settings
		0x0C19, // Read Scan Enable
		0x0C15, // Read Connection Accept Timeout
		0x0C17, // Read Page Timeout
		0x0C1F, // Read Authentication Enable
		0x0C21, // Read Encryption Mode
		0x0C23, // Read Class of Device
		0x0C25, // Read Voice Setting
		0x0C38, // Read Number of Supported IAC
		0x0C39, // Read Current IAC LAP
		0x0C42, // Read Inquiry Scan Type
		0x0C44, // Read Inquiry Mode
		0x0C46, // Read Page Scan Type
		0x0C48, // Read AFH Channel Assessment Mode
		0x0C51, // Read Extended Inquiry Response
		0x0C55, // Read Simple Pairing Mode
		0x0C58, // Read Inquiry Response Transmit Power Level
		0x0C5A, // Read Default Erroneous Data Reporting
		0x0C6C, // Read LE Host Support
		0x0C79, // Read Secure Connections Host Support
		0x2002, // LE Read Buffer Size
		0x2003, // LE Read Local Supported Features
		0x200F, // LE Read Filter Accept List Size
		0x201C, // LE Read Supported States
		0x202F, // LE Read Maximum Data Length
		0x203A, // LE Read Maximum Advertising Data Length
		0x2060: // LE Read Buffer Size V2
		return 0, true
	case 0x2065: // LE Remove CIG
		return 1, true
	case 0x040F: // Change Connection Packet Type
		return 4, true
	case 0x200D: // LE Create Connection
		return 25, true
	case 0x206F: // LE Remove ISO Data Path
		return 3, true
	case 0x2013: // LE Connection Update
		return 14, true
	case 0x2014: // LE Set Host Channel Classification
		return 5, true
	case 0x2015: // LE Read Channel Map
		return 2, true
	case 0x2016: // LE Read Remote Features Page 0
		return 2, true
	case 0x2017: // LE Encrypt
		return 32, true
	case 0x2030: // LE Read PHY
		return 2, true
	case 0x2032: // LE Set PHY
		return 7, true
	case 0x2022: // LE Set Data Length
		return 6, true
	case 0x200B: // LE Set Scan Parameters
		return 7, true
	case 0x200C: // LE Set Scan Enable
		return 2, true
	case 0x200E, // LE Create Connection Cancel
		0x2018: // LE Rand
		return 0, true
	case 0x1004: // Read Local Extended Features
		return 1, true
	case 0x0C01, // Set Event Mask
		0x0C63, // Set Event Mask Page 2
		0x2001: // LE Set Event Mask
		return 8, true
	case 0x0C13: // Write Local Name
		return 248, true
	case 0x0C16, // Write Connection Accept Timeout
		0x0C18, // Write Page Timeout
		0x0809, // Role Discovery
		0x080C, // Read Link Policy Settings
		0x080F: // Write Default Link Policy Settings
		return 2, true
	case 0x080D: // Write Link Policy Settings
		return 4, true
	case 0x0C31: // Set Controller To Host Flow Control
		return 1, true
	case 0x0C33: // Host Buffer Size
		return 7, true
	case 0x0C36: // Read Link Supervision Timeout
		return 2, true
	case 0x0C37: // Write Link Supervision Timeout
		return 4, true
	case 0x0C27: // Read Automatic Flush Timeout
		return 2, true
	case 0x0C28: // Write Automatic Flush Timeout
		return 4, true
	case 0x1401, // Read Failed Contact Counter
		0x1402, // Reset Failed Contact Counter
		0x1403, // Read Link Quality
		0x1405, // Read RSSI
		0x1406: // Read AFH Channel Map
		return 2, true
	case 0x1407: // Read Clock
		return 3, true
	case 0x0C1A, // Write Scan Enable
		0x0C20, // Write Authentication Enable
		0x0C22, // Write Encryption Mode
		0x0C2A, // Write Number of Broadcast Retransmissions
		0x0C2F, // Write SCO Flow Control Enable
		0x0C43, // Write Inquiry Scan Type
		0x0C45, // Write Inquiry Mode
		0x0C47, // Write Page Scan Type
		0x0C49, // Write AFH Channel Assessment Mode
		0x0C5B, // Write Default Erroneous Data Reporting
		0x0C56, // Write Simple Pairing Mode
		0x0C7A: // Write Secure Connections Host Support
		return 1, true
	case 0x0C24: // Write Class of Device
		return 3, true
	case 0x0C26: // Write Voice Setting
		return 2, true
	case 0x2031: // LE Set Default PHY
		return 3, true
	case 0x2024: // LE Write Suggested Default Data Length
		return 4, true
	case 0xFD3C: // Intel vendor LE event-mask command
		return 8, true
	case 0x0C6D: // Write LE Host Support
		return 2, true
	case 0x2074: // LE Set Host Feature
		return 2, true
	case 0x207D: // LE Set Default Subrate
		return 10, true
	case 0x2005: // LE Set Random Address
		return 6, true
	case 0x2035: // LE Set Advertising Set Random Address
		return 7, true
	case 0x2036: // LE Set Extended Advertising Parameters
		return 25, true
	case 0x2042: // LE Set Extended Scan Enable
		return 6, true
	case 0x0C1C, 0x0C1E: // Write Page/Inquiry Scan Activity
		return 4, true
	case 0x0C52: // Write Extended Inquiry Response
		return 241, true
	default:
		return 0, false
	}
}

// intelObservedControllerData holds fields actually logged by bluetoothd when
// the built-in 8087:0032 controller was reclaimed on the iMac20,1. These are
// capture-derived values, unlike the generic placeholder features below.
// Keep unknown fields out of this profile until we have their wire responses.
var intelObservedCommandBitmap = [64]byte{
	0xBF, 0xFF, 0xFB, 0x03, 0xCC, 0xFF, 0x0F, 0xFF,
	0xBF, 0xFF, 0xFC, 0x1F, 0xF2, 0x0F, 0xE8, 0xFE,
	0x3F, 0xF7, 0x8F, 0xFF, 0x1C, 0x00, 0x04, 0x00,
	0x61, 0xF7, 0xFF, 0xFF, 0x7F, 0xB8, 0x00, 0x00,
	0xFE, 0xFF, 0xFF, 0xFF, 0xFF, 0xE3, 0x80, 0x07,
	0x00, 0xE8, 0x1F, 0xF8, 0xFF, 0xFF, 0x03, 0x00,
}

var intelObservedLEFeatures = [8]byte{0xFF, 0x59, 0x01, 0x38, 0xAE, 0, 0, 0}
var intelObservedExtendedFeaturesPage2 = [8]byte{0x20, 0x0B, 0, 0, 0, 0, 0, 0}
var intelObservedLocalVersion = [8]byte{0x0C, 0x97, 0x35, 0x0C, 0x02, 0, 0x97, 0x35}
var intelObservedLocalFeatures = [8]byte{0xBF, 0xFE, 0x0F, 0xFE, 0xDB, 0xFF, 0x7B, 0x87}
var intelObservedBufferSize = [7]byte{0xFD, 0x03, 0x60, 0x04, 0, 0x06, 0}
var intelObservedLEBufferSizeV2 = [6]byte{0xFB, 0, 0x03, 0xF8, 0, 0x08}
var intelObservedLEMaximumDataLength = [8]byte{0xFB, 0, 0x90, 0x0A, 0xFB, 0, 0x90, 0x0A}
var intelObservedLESupportedStates = [8]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x03, 0, 0}

// Use a synthetic locally administered address in the Intel response fixture.
// Never publish or reuse the test Mac controller's physical BD_ADDR.
var intelReportedAdapterAddress = [6]byte{0x01, 0x00, 0x00, 0x00, 0x00, 0x02}

func (h *HCIController) verbosef(format string, args ...any) {
	if h.verbose {
		log.Printf("HCI "+format, args...)
	}
}

func (h *HCIController) HandleCommand(packet []byte) {
	if len(packet) < 3 {
		h.verbosef("COMMAND DROP short command packet length=%d packet=% X", len(packet), packet)
		return
	}
	op := binary.LittleEndian.Uint16(packet[0:2])
	n := int(packet[2])
	if n != len(packet)-3 {
		h.verbosef("COMMAND DROP opcode=0x%04X declared=%d actual=%d", op, n, len(packet)-3)
		// The HCI packet itself is truncated or has trailing bytes. It is not a
		// well-formed command, so do not synthesize a response for it.
		return
	}
	p := packet[3 : 3+n]
	if h.captureWindowSeconds > 0 {
		// Record only opcode numbers, never command payloads or addresses.
		h.initMarkerMu.Lock()
		if h.initSeenCommands == nil {
			h.initSeenCommands = make(map[uint16]bool)
		}
		if !h.initSeenCommands[op] {
			h.initSeenCommands[op] = true
			path := filepath.Join(h.output, "hci-progress.json")
			data := []byte(fmt.Sprintf("{\"distinct_opcodes\":%d,\"last_new_opcode\":\"0x%04X\"}\n", len(h.initSeenCommands), op))
			if os.WriteFile(path+".tmp", data, 0600) == nil {
				_ = os.Rename(path+".tmp", path)
			}
		}
		h.initMarkerMu.Unlock()
	}
	h.verbosef("COMMAND RX opcode=0x%04X len=%d packet=% X", op, len(p), packet)
	if want, known := hciCommandParameterLength(op); known && n != want {
		h.verbosef("COMMAND REJECT opcode=0x%04X parameterLength=%d want=%d", op, n, want)
		h.commandComplete(op, 0x12) // Invalid HCI Command Parameters
		return
	}

	switch op {
	case 0x0C03: // Reset
		h.Reset()
		h.commandComplete(op, 0)
	case 0x1001: // Read Local Version Information
		if h.intelTest {
			h.commandComplete(op, append([]byte{0}, intelObservedLocalVersion[:]...)...)
			break
		}
		manufacturer := byte(0x0F) // Broadcom in the generic test controller.
		if h.csrTest {
			manufacturer = 0x0A // CSR, local identity probe only.
		}
		h.commandComplete(op, 0, 0x0C, 0x00, 0x07, 0x0C, manufacturer, 0x00, 0x00, 0x07)
	case 0xFC05: // Intel Read Version (TLV form, parameter 0xFF)
		if !h.intelTest {
			h.commandComplete(op, 0x01)
		} else if len(p) != 1 || p[0] != 0xFF {
			h.commandComplete(op, 0x12)
		} else {
			// Linux btintel's TLV parser requires a valid CNVI_BT platform and
			// hardware variant. This synthetic TyP tuple only tests whether the
			// host advances past the version query; it is not a claim about the
			// actual 8087:0032 silicon or its firmware.
			version := []byte{
				0x12, 0x04, 0x00, 0x37, 0x17, 0x00, // CNVI_BT: platform 0x37, TyP variant 0x17
				0x1C, 0x01, 0x03, // image type: operational firmware
				0x16, 0x02, 0x01, 0x00, // device revision
				0x1D, 0x02, 0x01, 0x00, // timestamp
				0x1E, 0x01, 0x00, // build type
				0x1F, 0x04, 0x01, 0x00, 0x00, 0x00, // build number
				0x28, 0x01, 0x00, // secure boot
				0x29, 0x01, 0x00, // key from header
				0x2A, 0x01, 0x00, // OTP lock
				0x2B, 0x01, 0x00, // API lock
				0x2C, 0x01, 0x00, // debug lock
				0x2E, 0x01, 0x00, // Limited CCE (TLV 0x2E); value remains synthetic
				0x2F, 0x01, 0x00, // SBE type (TLV 0x2F); value remains synthetic
			}
			h.commandComplete(op, append([]byte{0}, version...)...)
		}
	case 0xFC52: // Intel Set Event Mask (8-byte vendor-event mask)
		if !h.intelTest {
			h.commandComplete(op, 0x01)
		} else if len(p) != len(h.intelEventMask) {
			h.commandComplete(op, 0x12) // Invalid HCI Command Parameters
		} else {
			h.mu.Lock()
			copy(h.intelEventMask[:], p)
			h.mu.Unlock()
			h.commandComplete(op, 0)
		}
	case 0xFC01: // Broadcom Write BD_ADDR (Linux btbcm)
		if !h.broadcomTest {
			h.commandComplete(op, 0x01)
		} else if len(p) != 6 {
			h.commandComplete(op, 0x12)
		} else {
			copy(h.addr[:], p)
			h.commandComplete(op, 0)
		}
	case 0xFC1C: // Broadcom Write PCM Interface Parameters (Linux btbcm)
		if !h.broadcomTest {
			h.commandComplete(op, 0x01)
		} else if len(p) != len(h.broadcomPCMParams) {
			h.commandComplete(op, 0x12)
		} else {
			copy(h.broadcomPCMParams[:], p)
			h.commandComplete(op, 0)
		}
	case 0xFC1D: // Broadcom Read PCM Interface Parameters (Linux btbcm)
		if !h.broadcomTest {
			h.commandComplete(op, 0x01)
		} else if len(p) != 0 {
			h.commandComplete(op, 0x12)
		} else {
			h.commandComplete(op, 0, h.broadcomPCMParams[0], h.broadcomPCMParams[1], h.broadcomPCMParams[2], h.broadcomPCMParams[3], h.broadcomPCMParams[4])
		}
	case 0xFC5A: // Broadcom Read USB Product (Linux btbcm)
		if !h.broadcomTest {
			h.commandComplete(op, 0x01)
		} else {
			h.commandComplete(op, 0, 0x02, 0x07, 0x00, 0x00)
		}
	case 0xFC6E: // Broadcom Read Controller Features (Linux btbcm)
		if !h.broadcomTest {
			h.commandComplete(op, 0x01)
		} else {
			// Linux btbcm reports the BCM20702A1 feature byte as 0x07 for this
			// family. Remaining bytes are reserved/unknown in this test profile.
			h.commandComplete(op, 0, 0x07, 0, 0, 0, 0, 0, 0, 0)
		}
	case 0xFC79: // Broadcom Read Verbose Config Info (Linux btbcm)
		if h.intelTest && !h.internalNameVSC {
			// The captured built-in Intel startup never issues this Broadcom VSC.
			// Do not fabricate a successful Broadcom-shaped payload for the Intel
			// test profile: Apple's UHE-mode callback asserts on undersized FCFE
			// response layouts. A standards-shaped Unknown HCI Command response
			// keeps this unobserved command explicit and avoids claiming support.
			h.commandComplete(op, 0x01)
			break
		}
		if raw := strings.NewReplacer(" ", "", ":", "", ",", "").Replace(os.Getenv("VCOM_BROADCOM_FC79_RET_HEX")); raw != "" {
			// Lab-only override for testing a response captured from a different
			// Broadcom chipset. The bytes are the complete HCI Command Complete
			// return-parameter list, beginning with status. Do not treat it as an
			// Intel response or as the default BCM20702 fixture.
			ret, err := hex.DecodeString(raw)
			if err != nil {
				h.verbosef("FC79 response override rejected value=%q: %v", raw, err)
				h.commandComplete(op, 0x12)
			} else {
				h.verbosef("FC79 response override returnParameters=% X", ret)
				h.commandComplete(op, ret...)
			}
			break
		}
		// The generic HCI profile advertises Broadcom (manufacturer 0x000F) in
		// Read Local Version Information. Linux requires seven FC79 return
		// parameters (status plus six vendor bytes) and reads the chip ID from the
		// first vendor byte. The other fields are opaque here; 63 is a reported
		// BCM20702A1 chip ID, not a captured response from this Mac. Use the
		// override above for a chipset-specific comparison.
		h.commandComplete(op, 0, 63, 0x00, 0x00, 0x00, 0x00, 0x00)
	case 0xFCFE: // Broadcom Read Local Firmware Info
		if h.intelTest && !h.internalNameVSC {
			// FCFE is absent from the captured built-in Intel attach exchange.
			// Returning synthetic success here has hit Apple's UHE-mode parser
			// assertion (hciapi.c:1825) on the tested macOS build. Report it as an
			// unsupported command in the Intel-only profile instead.
			h.commandComplete(op, 0x01)
		} else if len(p) != 1 {
			h.commandComplete(op, 0x12)
		} else if p[0] != 0x04 {
			h.commandComplete(op, 0x01)
		} else if raw := strings.NewReplacer(" ", "", ":", "", ",", "").Replace(os.Getenv("VCOM_BROADCOM_FCFE_RET_HEX")); raw != "" {
			// Lab-only override for response-format experiments. Bytes are the
			// complete HCI Command Complete return-parameter list, beginning with
			// status. On this host build, 00 04 00 02 is a parser-derived
			// userspace success candidate (selector 04, ignored middle byte, mode
			// byte 02), not a hardware capture. The Kext has a separate typed
			// FCFE result parser whose input offsets are not reconciled with this
			// callback. Keep overrides profile-scoped and local to this test path.
			// The actual event remains visible in the USB/IP trace.
			ret, err := hex.DecodeString(raw)
			if err != nil {
				h.verbosef("FCFE response override rejected value=%q: %v", raw, err)
				h.commandComplete(op, 0x12)
			} else {
				h.verbosef("FCFE response override returnParameters=% X", ret)
				h.commandComplete(op, ret...)
			}
		} else if h.internalNameVSC {
			// This exact-name local test path reached Read Local Version in the
			// FCFE response matrix only with mode byte 0x02. Keep that parser-progress
			// candidate here, narrowly scoped; it is not a captured Broadcom reply.
			// The ignored middle byte remains the tested placeholder 0x00.
			h.verbosef("FCFE internal-name test candidate returnParameters=00 04 00 02 (not hardware-captured)")
			h.commandComplete(op, 0x00, 0x04, 0x00, 0x02)
		} else {
			// Without the internal-name experiment, do not claim support for this
			// Apple-only UHE query on a generic/Broadcom test profile.
			h.commandComplete(op, 0x01)
		}
	case 0xFCE2: // Broadcom controller scheduling/ACL priority (Apple audio path)
		// Apple sends this vendor command immediately after opening an HFP SCO
		// link.  Public Broadcom traces show it is an acknowledged command with a
		// fixed, ten-byte return-parameter block (status plus nine bytes), rather
		// than an Unknown HCI Command.  The first four-byte form selects the
		// controller's audio scheduling mode; the remaining fields are opaque to
		// the host transport.  Accept the command and preserve the exact response
		// shape so bluetoothd can continue to the SCO transport setup.
		h.verbosef("FCE2 Apple/Broadcom audio scheduling command params=% X", p)
		h.commandComplete(op, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00)
	case 0xFC57: // Broadcom Set ACL Priority (used for active audio links)
		// macOS issues this after the SCO link is created.  The command carries
		// the ACL handle followed by a priority byte.  Linux's Broadcom driver
		// and Apple PacketLogger traces both show a plain successful completion.
		if len(p) != 3 {
			h.commandComplete(op, 0x12)
		} else {
			h.verbosef("FC57 ACL priority handle=0x%02X%02X priority=0x%02X", p[1], p[0], p[2])
			h.commandComplete(op, 0x00)
		}
	case 0xFCE9: // Broadcom LE Meta vendor command
		// The exact internal product-name path enters Apple's Broadcom LE-meta
		// setup even when this test controller is using the Intel reference HCI
		// profile. Public PacketLogger-derived traces provide byte-level replies
		// for these three subcommands. Keep them behind the narrow internal-name
		// experiment; they are not part of the captured Intel controller profile.
		if !h.internalNameVSC || len(p) == 0 {
			h.commandComplete(op, 0x01)
			break
		}
		switch p[0] {
		case 0x01: // BD_VSC_LE_META_ENA_FEATURES
			if len(p) != 5 {
				h.commandComplete(op, 0x12)
				break
			}
			// Published trace: 01 E9 FC 00 01 (status=success, subcommand=01).
			h.commandComplete(op, 0x00, 0x01)
		case 0x1E: // BD_VSC_LE_META_RESET_ADV_MATCHING_RULES
			if len(p) != 1 {
				h.commandComplete(op, 0x12)
				break
			}
			// Published trace returns the two default thresholds as 0x64/0x64.
			h.commandComplete(op, 0x00, 0x1E, 0x64, 0x64)
		case 0x32: // BD_VSC_LE_META_ADD_ADV_MATCHING_RULE
			if len(p) != 54 {
				h.commandComplete(op, 0x12)
				break
			}
			// The published trace explicitly reports Unsupported Feature or
			// Parameter Value (0x11), followed by the subcommand byte. Returning
			// this observed status allows macOS's optional matching-rule path to
			// handle an unsupported controller feature without status=701.
			h.commandComplete(op, 0x11, 0x32)
		default:
			h.commandComplete(op, 0x01)
		}
	case 0x1002: // Read Local Supported Commands
		commands := supportedCommandBitmap()
		if h.intelTest {
			commands = intelObservedCommandBitmap
		}
		h.commandComplete(op, append([]byte{0}, commands[:]...)...)
	case 0x1003: // Read Local Supported Features
		// BR/EDR, encryption, role switch, sniff, SCO/eSCO, AFH, EDR,
		// extended features, simple pairing, inquiry RSSI/EIR.
		if h.intelTest {
			h.commandComplete(op, append([]byte{0}, intelObservedLocalFeatures[:]...)...)
		} else {
			h.commandComplete(op, 0, 0xFF, 0xFF, 0x8F, 0xFE, 0xDB, 0xFF, 0x7B, 0x87)
		}
	case 0x1004: // Read Local Extended Features
		page := p[0]
		switch page {
		case 0:
			// Extended feature page 0 must match Read Local Supported Features.
			features := [8]byte{0xFF, 0xFF, 0x8F, 0xFE, 0xDB, 0xFF, 0x7B, 0x87}
			if h.intelTest {
				features = intelObservedLocalFeatures
			}
			h.commandComplete(op, append([]byte{0, 0, 2}, features[:]...)...)
		case 1:
			h.commandComplete(op, 0, 1, 2, 0x1F, 0, 0, 0, 0, 0, 0, 0)
		case 2:
			if h.intelTest {
				params := append([]byte{0, 2, 2}, intelObservedExtendedFeaturesPage2[:]...)
				h.commandComplete(op, params...)
			} else {
				h.commandComplete(op, 0, page, 2, 0, 0, 0, 0, 0, 0, 0, 0)
			}
		default:
			h.commandComplete(op, 0x12)
		}
	case 0x1005: // Read Buffer Size
		if h.intelTest {
			h.commandComplete(op, append([]byte{0}, intelObservedBufferSize[:]...)...)
		} else {
			h.commandComplete(op, 0, 0xFD, 0x03, 0x40, 0x10, 0x00, 0x08, 0x00)
		}
	case 0x1009: // Read BD_ADDR
		address := h.addr[:]
		if h.intelTest {
			// The Intel response profile reports a synthetic address; it is not
			// the physical controller's address.
			address = intelReportedAdapterAddress[:]
		}
		h.commandComplete(op, append([]byte{0}, address...)...)
	case 0x100A: // Read Data Block Size
		h.commandComplete(op, 0, 0xFD, 0x03, 0xFD, 0x03, 0x10, 0x00)
	case 0x0C01: // Set Event Mask
		// Use the mask supplied by the host. A live 8087:0032 capture sent
		// FF FF FF FF FF FF FF 3F, while the inspected bluetoothd image contains
		// a static 1F initializer on one SetEventMask path. Keep both observations
		// as diagnostics; do not replace the runtime request with a guessed value.
		h.mu.Lock()
		copy(h.eventMask[:], p)
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x0C63: // Set Event Mask Page 2
		// The built-in Intel capture sent 00 00 00 02 00 00 00 00 and received
		// a successful Command Complete. As above, retain whatever mask the
		// actual host provides rather than hardcoding a host-side initializer.
		h.mu.Lock()
		copy(h.eventMaskPage2[:], p)
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x0C05, 0x0C2D, 0x0C5D, 0x0C60, 0x0C7B, 0x0C7C, 0x0C7D:
		// These commands used to return success without implementing their
		// filter, OOB, power, or codec result/state. Do not claim support.
		h.commandComplete(op, 0x01)
	case 0x0C13: // Write Local Name
		copy(h.localName[:], p)
		h.commandComplete(op, 0)
	case 0x0C14: // Read Local Name
		h.commandComplete(op, append([]byte{0}, h.localName[:]...)...)
	case 0x0C15: // Read Connection Accept Timeout
		h.commandComplete(op, 0, byte(h.connectionAcceptTimeout), byte(h.connectionAcceptTimeout>>8))
	case 0x0C16: // Write Connection Accept Timeout
		timeout := binary.LittleEndian.Uint16(p)
		if status := connectionAcceptTimeoutStatus(timeout); status != 0 {
			h.commandComplete(op, status)
			break
		}
		h.connectionAcceptTimeout = timeout
		h.commandComplete(op, 0)
	case 0x0C17: // Read Page Timeout
		h.commandComplete(op, 0, byte(h.pageTimeout), byte(h.pageTimeout>>8))
	case 0x0C18: // Write Page Timeout
		timeout := binary.LittleEndian.Uint16(p)
		if status := pageTimeoutStatus(timeout); status != 0 {
			h.commandComplete(op, status)
			break
		}
		h.pageTimeout = timeout
		h.commandComplete(op, 0)
	case 0x0C31: // Set Controller To Host Flow Control
		if p[0] > 3 {
			h.commandComplete(op, 0x12)
			break
		}
		h.mu.Lock()
		hasConnections := len(h.connections) != 0
		h.mu.Unlock()
		if hasConnections {
			h.commandComplete(op, 0x0C) // Command Disallowed while links exist.
			break
		}
		h.controllerToHostFlowControl = p[0]
		h.commandComplete(op, 0)
	case 0x0C33: // Host Buffer Size
		aclLength := binary.LittleEndian.Uint16(p[:2])
		synchronousLength := p[2]
		aclPackets := binary.LittleEndian.Uint16(p[3:5])
		synchronousPackets := binary.LittleEndian.Uint16(p[5:7])
		if aclLength == 0 || synchronousLength == 0 || aclPackets == 0 {
			h.commandComplete(op, 0x12)
			break
		}
		h.hostBufferSize = HCIHostBufferSize{
			ACLDataPacketLength: aclLength, SynchronousDataPacketLength: synchronousLength,
			TotalNumACLDataPackets: aclPackets, TotalNumSynchronousPackets: synchronousPackets,
		}
		h.commandComplete(op, 0)
	case 0x0C35: // Host Number Of Completed Packets (no event on success)
		if len(p) < 1 || len(p) != 1+int(p[0])*4 {
			h.commandComplete(op, 0x12)
			break
		}
		for i := 0; i < int(p[0]); i++ {
			handle := binary.LittleEndian.Uint16(p[1+i*4 : 3+i*4])
			if handle&0xF000 != 0 || handle > 0x0EFF {
				h.commandComplete(op, 0x12)
				return
			}
		}
		// Valid packets are accounted without Command Complete by the HCI spec.
	case 0x0C27: // Read Automatic Flush Timeout
		handleRaw := binary.LittleEndian.Uint16(p[:2])
		handle := handleRaw & 0x0FFF
		if handleRaw&0xF000 != 0 || handle > 0x0EFF {
			h.commandComplete(op, 0x12, byte(handle), byte(handle>>8), 0, 0)
			break
		}
		h.mu.Lock()
		connection := h.connections[handle]
		timeout := uint16(0)
		if connection != nil {
			timeout = connection.AutoFlushTimeout
		}
		h.mu.Unlock()
		if connection == nil {
			h.commandComplete(op, 0x02, byte(handle), byte(handle>>8), 0, 0)
			break
		}
		h.commandComplete(op, 0, byte(handle), byte(handle>>8), byte(timeout), byte(timeout>>8))
	case 0x0C28: // Write Automatic Flush Timeout
		handleRaw := binary.LittleEndian.Uint16(p[:2])
		handle := handleRaw & 0x0FFF
		timeout := binary.LittleEndian.Uint16(p[2:4])
		if handleRaw&0xF000 != 0 || handle > 0x0EFF {
			h.commandComplete(op, 0x12, byte(handle), byte(handle>>8))
			break
		}
		if status := autoFlushTimeoutStatus(timeout); status != 0 {
			h.commandComplete(op, status, byte(handle), byte(handle>>8))
			break
		}
		h.mu.Lock()
		connection := h.connections[handle]
		if connection != nil {
			connection.AutoFlushTimeout = timeout
		}
		h.mu.Unlock()
		if connection == nil {
			h.commandComplete(op, 0x02, byte(handle), byte(handle>>8))
			break
		}
		h.commandComplete(op, 0, byte(handle), byte(handle>>8))
	case 0x0C36: // Read Link Supervision Timeout
		handleRaw := binary.LittleEndian.Uint16(p[:2])
		handle := handleRaw & 0x0FFF
		if handleRaw&0xF000 != 0 || handle > 0x0EFF {
			h.commandComplete(op, 0x12, byte(handle), byte(handle>>8), 0, 0)
			break
		}
		h.mu.Lock()
		connection := h.connections[handle]
		timeout := uint16(0)
		if connection != nil {
			timeout = connection.LinkSupervisionTimeout
		}
		h.mu.Unlock()
		if connection == nil {
			h.commandComplete(op, 0x02, byte(handle), byte(handle>>8), 0, 0)
			break
		}
		h.commandComplete(op, 0, byte(handle), byte(handle>>8), byte(timeout), byte(timeout>>8))
	case 0x0C37: // Write Link Supervision Timeout
		handleRaw := binary.LittleEndian.Uint16(p[:2])
		handle := handleRaw & 0x0FFF
		timeout := binary.LittleEndian.Uint16(p[2:4])
		if handleRaw&0xF000 != 0 || handle > 0x0EFF {
			h.commandComplete(op, 0x12, byte(handle), byte(handle>>8))
			break
		}
		if status := linkSupervisionTimeoutStatus(timeout); status != 0 {
			h.commandComplete(op, status, byte(handle), byte(handle>>8))
			break
		}
		h.mu.Lock()
		connection := h.connections[handle]
		if connection != nil {
			connection.LinkSupervisionTimeout = timeout
		}
		h.mu.Unlock()
		if connection == nil {
			h.commandComplete(op, 0x02, byte(handle), byte(handle>>8))
			break
		}
		h.commandComplete(op, 0, byte(handle), byte(handle>>8))
	case 0x0C19: // Read Scan Enable
		h.commandComplete(op, 0, h.scanEnable)
	case 0x0C1A: // Write Scan Enable
		if p[0]&^byte(0x03) != 0 {
			h.commandComplete(op, 0x12)
			break
		}
		h.scanEnable = p[0]
		h.commandComplete(op, 0)
	case 0x0C1B: // Read Page Scan Activity
		h.commandComplete(op, 0, byte(h.pageScanInterval), byte(h.pageScanInterval>>8), byte(h.pageScanWindow), byte(h.pageScanWindow>>8))
	case 0x0C1C: // Write Page Scan Activity
		interval := binary.LittleEndian.Uint16(p[:2])
		window := binary.LittleEndian.Uint16(p[2:4])
		if !validInquiryScanActivity(interval, window) {
			h.commandComplete(op, 0x12)
			break
		}
		h.pageScanInterval, h.pageScanWindow = interval, window
		h.commandComplete(op, 0)
	case 0x0C1D: // Read Inquiry Scan Activity
		h.commandComplete(op, 0, byte(h.inquiryScanInterval), byte(h.inquiryScanInterval>>8), byte(h.inquiryScanWindow), byte(h.inquiryScanWindow>>8))
	case 0x0C1E: // Write Inquiry Scan Activity
		interval := binary.LittleEndian.Uint16(p[:2])
		window := binary.LittleEndian.Uint16(p[2:4])
		if !validInquiryScanActivity(interval, window) {
			h.commandComplete(op, 0x12)
			break
		}
		h.inquiryScanInterval, h.inquiryScanWindow = interval, window
		h.commandComplete(op, 0)
	case 0x0C1F: // Read Authentication Enable
		h.commandComplete(op, 0, h.authEnable)
	case 0x0C20: // Write Authentication Enable
		if p[0] > 1 {
			h.commandComplete(op, 0x12)
			break
		}
		h.authEnable = p[0]
		h.commandComplete(op, 0)
	case 0x0C21: // Read Encryption Mode (legacy)
		h.commandComplete(op, 0, h.encryptionMode)
	case 0x0C22: // Write Encryption Mode (legacy)
		if p[0] > 1 {
			h.commandComplete(op, 0x12)
			break
		}
		h.encryptionMode = p[0]
		h.commandComplete(op, 0)
	case 0x0C23: // Read Class of Device
		h.commandComplete(op, 0, h.localClass[0], h.localClass[1], h.localClass[2])
	case 0x0C24: // Write Class of Device
		if len(p) >= 3 {
			copy(h.localClass[:], p[:3])
		}
		h.commandComplete(op, 0)
	case 0x0C25: // Read Voice Setting
		h.commandComplete(op, 0, byte(h.voiceSetting), byte(h.voiceSetting>>8))
	case 0x0C26: // Write Voice Setting
		if len(p) >= 2 {
			h.voiceSetting = binary.LittleEndian.Uint16(p[:2])
			h.verbosef("HCI Write Voice Setting value=0x%04x", h.voiceSetting)
		}
		h.commandComplete(op, 0)
	case 0x0C29: // Read Number of Broadcast Retransmissions
		h.commandComplete(op, 0, h.numBroadcast)
	case 0x0C2A: // Write Number of Broadcast Retransmissions
		if len(p) >= 1 {
			h.numBroadcast = p[0]
		}
		h.commandComplete(op, 0)
	case 0x0C2F: // Write SCO Flow Control Enable
		if p[0] > 1 {
			h.commandComplete(op, 0x12)
			break
		}
		h.mu.Lock()
		h.scoFlowControlEnabled = p[0]
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x0C38: // Read Number of Supported IAC
		h.commandComplete(op, 0, 1)
	case 0x0C39: // Read Current IAC LAP
		params := []byte{0, byte(len(h.currentIACLAP))}
		for _, lap := range h.currentIACLAP {
			params = append(params, lap[:]...)
		}
		h.commandComplete(op, params...)
	case 0x0C3A: // Write Current IAC LAP
		if len(p) < 1 || p[0] == 0 || p[0] > 0x40 || len(p) != 1+int(p[0])*3 {
			h.commandComplete(op, 0x12)
			break
		}
		laps := make([][3]byte, 0, 1)
		valid := true
		for i := 0; i < int(p[0]); i++ {
			var lap [3]byte
			copy(lap[:], p[1+i*3:4+i*3])
			value := uint32(lap[0]) | uint32(lap[1])<<8 | uint32(lap[2])<<16
			if value < 0x9E8B00 || value > 0x9E8B3F {
				valid = false
				break
			}
			if len(laps) == 0 { // This profile reports Num_Supported_IAC = 1.
				laps = append(laps, lap)
			}
		}
		if !valid {
			h.commandComplete(op, 0x12)
			break
		}
		h.currentIACLAP = laps
		h.commandComplete(op, 0)
	case 0x0C42: // Read Inquiry Scan Type
		h.commandComplete(op, 0, h.inquiryScanType)
	case 0x0C43: // Write Inquiry Scan Type
		if p[0] > 1 {
			h.commandComplete(op, 0x12)
			break
		}
		h.inquiryScanType = p[0]
		h.commandComplete(op, 0)
	case 0x0C44: // Read Inquiry Mode
		h.commandComplete(op, 0, h.inquiryMode)
	case 0x0C45: // Write Inquiry Mode
		if p[0] > 2 {
			h.commandComplete(op, 0x12)
			break
		}
		h.inquiryMode = p[0]
		h.commandComplete(op, 0)
	case 0x0C46: // Read Page Scan Type
		h.commandComplete(op, 0, h.pageScanType)
	case 0x0C47: // Write Page Scan Type
		if p[0] > 1 {
			h.commandComplete(op, 0x12)
			break
		}
		h.pageScanType = p[0]
		h.commandComplete(op, 0)
	case 0x0C48: // Read AFH Channel Assessment Mode
		h.commandComplete(op, 0, h.afhMode)
	case 0x0C49: // Write AFH Channel Assessment Mode
		if p[0] > 1 {
			h.commandComplete(op, 0x12)
			break
		}
		h.afhMode = p[0]
		h.commandComplete(op, 0)
	case 0x0C51: // Read Extended Inquiry Response
		h.commandComplete(op, append([]byte{0, h.extendedInquiryFEC}, h.extendedInquiryData[:]...)...)
	case 0x0C52: // Write Extended Inquiry Response
		if p[0] > 1 {
			h.commandComplete(op, 0x12)
			break
		}
		h.extendedInquiryFEC = p[0]
		copy(h.extendedInquiryData[:], p[1:])
		h.commandComplete(op, 0)
	case 0x0C55: // Read Simple Pairing Mode
		h.commandComplete(op, 0, h.simplePairingMode)
	case 0x0C56: // Write Simple Pairing Mode
		if p[0] > 1 {
			h.commandComplete(op, 0x12)
			break
		}
		h.simplePairingMode = p[0]
		h.commandComplete(op, 0)
	case 0x0C58: // Read Inquiry Response Transmit Power Level
		h.commandComplete(op, 0, 0xD8)
	case 0x0C5A: // Read Default Erroneous Data Reporting
		h.commandComplete(op, 0, h.erroneousDataReporting)
	case 0x0C5B: // Write Default Erroneous Data Reporting
		if p[0] > 1 {
			h.commandComplete(op, 0x12)
			break
		}
		h.erroneousDataReporting = p[0]
		h.commandComplete(op, 0)
	case 0x0C6C: // Read LE Host Support
		h.commandComplete(op, 0, h.leHostSupport, h.simultaneousLE)
	case 0x0C6D: // Write LE Host Support
		if p[0] > 1 || p[1] > 1 {
			h.commandComplete(op, 0x12)
			break
		}
		h.leHostSupport, h.simultaneousLE = p[0], p[1]
		h.commandComplete(op, 0)
	case 0x0C79: // Read Secure Connections Host Support
		h.commandComplete(op, 0, h.secureConnections)
	case 0x0C7A: // Write Secure Connections Host Support
		if p[0] > 1 {
			h.commandComplete(op, 0x12)
			break
		}
		h.secureConnections = p[0]
		h.commandComplete(op, 0)
	case 0x1401: // Read Failed Contact Counter
		raw := binary.LittleEndian.Uint16(p)
		handle := raw & 0x0FFF
		if raw&0xF000 != 0 || handle > 0x0EFF {
			h.commandComplete(op, 0x12, byte(handle), byte(handle>>8), 0, 0)
			break
		}
		h.mu.Lock()
		connection := h.connections[handle]
		counter := uint16(0)
		if connection != nil {
			counter = connection.FailedContactCounter
		}
		h.mu.Unlock()
		if connection == nil {
			h.commandComplete(op, 0x02, byte(handle), byte(handle>>8), 0, 0)
			break
		}
		h.commandComplete(op, 0, byte(handle), byte(handle>>8), byte(counter), byte(counter>>8))
	case 0x1402: // Reset Failed Contact Counter
		raw := binary.LittleEndian.Uint16(p)
		handle := raw & 0x0FFF
		if raw&0xF000 != 0 || handle > 0x0EFF {
			h.commandComplete(op, 0x12, byte(handle), byte(handle>>8))
			break
		}
		h.mu.Lock()
		connection := h.connections[handle]
		if connection != nil {
			connection.FailedContactCounter = 0
		}
		h.mu.Unlock()
		if connection == nil {
			h.commandComplete(op, 0x02, byte(handle), byte(handle>>8))
			break
		}
		h.commandComplete(op, 0, byte(handle), byte(handle>>8))
	case 0x1403: // Read Link Quality
		raw := binary.LittleEndian.Uint16(p)
		handle := raw & 0x0FFF
		if raw&0xF000 != 0 || handle > 0x0EFF {
			h.commandComplete(op, 0x12, byte(handle), byte(handle>>8), 0)
			break
		}
		h.mu.Lock()
		connection := h.connections[handle]
		quality := byte(0)
		if connection != nil {
			quality = connection.LinkQuality
		}
		h.mu.Unlock()
		if connection == nil {
			h.commandComplete(op, 0x02, byte(handle), byte(handle>>8), 0)
			break
		}
		h.commandComplete(op, 0, byte(handle), byte(handle>>8), quality)
	case 0x1405: // Read RSSI
		raw := binary.LittleEndian.Uint16(p)
		handle := raw & 0x0FFF
		if raw&0xF000 != 0 || handle > 0x0EFF {
			h.commandComplete(op, 0x12, byte(handle), byte(handle>>8), 0)
			break
		}
		h.mu.Lock()
		connection := h.connections[handle]
		rssi := int8(0)
		if connection != nil {
			rssi = connection.RSSI
		}
		h.mu.Unlock()
		if connection == nil {
			h.commandComplete(op, 0x02, byte(handle), byte(handle>>8), 0)
			break
		}
		h.commandComplete(op, 0, byte(handle), byte(handle>>8), byte(rssi))
	case 0x1406: // Read AFH Channel Map
		raw := binary.LittleEndian.Uint16(p)
		handle := raw & 0x0FFF
		if raw&0xF000 != 0 || handle > 0x0EFF {
			h.commandComplete(op, 0x12, byte(handle), byte(handle>>8), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
			break
		}
		h.mu.Lock()
		connection := h.connections[handle]
		channelMap := h.afChannelMap
		h.mu.Unlock()
		if connection == nil {
			h.commandComplete(op, 0x02, byte(handle), byte(handle>>8), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
			break
		}
		h.commandComplete(op, append([]byte{0, byte(handle), byte(handle >> 8), 1}, channelMap[:]...)...)
	case 0x1407: // Read Clock
		raw := binary.LittleEndian.Uint16(p[:2])
		handle := raw & 0x0FFF
		whichClock := p[2]
		if whichClock > 1 {
			h.commandComplete(op, 0x12, byte(handle), byte(handle>>8), 0, 0, 0, 0, 0, 0)
			break
		}
		if whichClock == 1 {
			if raw&0xF000 != 0 || handle > 0x0EFF {
				h.commandComplete(op, 0x12, byte(handle), byte(handle>>8), 0, 0, 0, 0, 0, 0)
				break
			}
			h.mu.Lock()
			connection := h.connections[handle]
			h.mu.Unlock()
			if connection == nil {
				h.commandComplete(op, 0x02, byte(handle), byte(handle>>8), 0, 0, 0, 0, 0, 0)
				break
			}
		}
		h.mu.Lock()
		clockEpoch := h.clockEpoch
		h.mu.Unlock()
		clock := uint32(time.Since(clockEpoch).Nanoseconds()/312500) & 0x0FFFFFFF
		returnedHandle := uint16(0)
		if whichClock == 1 {
			returnedHandle = handle
		}
		h.commandComplete(op, 0, byte(returnedHandle), byte(returnedHandle>>8), byte(clock), byte(clock>>8), byte(clock>>16), byte(clock>>24), 0, 0)
	case 0x0401: // Inquiry
		if len(p) != 5 {
			h.commandStatus(op, 0x12)
			break
		}
		h.commandStatus(op, 0)
		go h.sendInquiryResults()
	case 0x0402: // Inquiry Cancel
		h.commandComplete(op, 0)
	case 0x0405: // Create Connection
		if len(p) != 13 {
			h.commandStatus(op, 0x12) // Create Connection has exactly 13 parameter octets.
			break
		}
		addr := append([]byte(nil), p[:6]...)
		key := bdAddrStringLE(addr)
		h.mu.Lock()
		if h.connections[h.handleByAddress[key]] != nil {
			h.mu.Unlock()
			h.commandStatus(op, 0x0B) // Connection Already Exists.
			break
		}
		if _, pending := h.pendingClassic[key]; pending {
			h.mu.Unlock()
			h.commandStatus(op, 0x0C) // Connection creation already in progress.
			break
		}
		h.classicSequence++
		sequence := h.classicSequence
		h.pendingClassic[key] = sequence
		h.mu.Unlock()
		h.commandStatus(op, 0)
		go h.completeConnection(addr, sequence)
	case 0x0408: // Create Connection Cancel
		if len(p) != 6 {
			h.commandComplete(op, 0x12)
			break
		}
		key := bdAddrStringLE(p)
		h.mu.Lock()
		_, pending := h.pendingClassic[key]
		if pending {
			delete(h.pendingClassic, key)
		}
		h.mu.Unlock()
		status := byte(0x02) // Unknown Connection Identifier.
		if pending {
			status = 0
		}
		h.commandComplete(op, append([]byte{status}, p...)...)
		if pending {
			addr := append([]byte(nil), p...)
			go func() {
				time.Sleep(time.Millisecond)
				payload := append([]byte{0x02, 0, 0}, addr...)
				h.emitControllerEvent(0x03, append(payload, 1, 0)...)
			}()
		}
	case 0x040F: // Change Connection Packet Type
		handle := binary.LittleEndian.Uint16(p[:2]) & 0x0FFF
		packetType := binary.LittleEndian.Uint16(p[2:4])
		// For an ACL link, only the packet-type mask bits defined by the Core
		// spec are valid. The DM1 packet type remains available independently.
		if packetType & ^uint16(0xFF1E) != 0 {
			h.commandStatus(op, 0x12) // Invalid HCI Command Parameters
			break
		}
		h.mu.Lock()
		connection := h.connections[handle]
		if connection == nil {
			h.mu.Unlock()
			h.commandStatus(op, 0x02) // Unknown Connection Identifier
			break
		}
		connection.PacketTypeMask = packetType
		h.mu.Unlock()
		h.commandStatus(op, 0)
		go func() {
			time.Sleep(10 * time.Millisecond)
			h.emitControllerEvent(0x1D, 0, byte(handle), byte(handle>>8), byte(packetType), byte(packetType>>8))
		}()
	case 0x200B: // LE Set Scan Parameters
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		scanType := p[0]
		interval := binary.LittleEndian.Uint16(p[1:3])
		window := binary.LittleEndian.Uint16(p[3:5])
		ownType, filterPolicy := p[5], p[6]
		if scanType > 1 || interval < 0x0004 || interval > 0x4000 || window < 0x0004 || window > interval || ownType > 1 || filterPolicy != 0 {
			h.commandComplete(op, 0x12)
			break
		}
		h.mu.Lock()
		if ownType == 1 && h.leRandomAddress == [6]byte{} {
			h.mu.Unlock()
			h.commandComplete(op, 0x0C)
			break
		}
		copy(h.leScanParameters[:], p)
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x200C: // LE Set Scan Enable
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		if p[0] > 1 || p[1] > 1 {
			h.commandComplete(op, 0x12)
			break
		}
		h.mu.Lock()
		wasEnabled := h.leScanEnabled
		h.leScanEnabled = p[0] == 1
		h.leScanDuplicateFiltering = p[1] == 1
		h.mu.Unlock()
		h.commandComplete(op, 0)
		if p[0] == 1 && h.captureWindowSeconds > 0 {
			h.scanMarker.Do(func() {
				_ = os.WriteFile(filepath.Join(h.output, "controller-scanning"), []byte("ready\n"), 0600)
			})
		}
		if p[0] == 1 && !wasEnabled {
			go h.emitLEScanReports()
		}
	case 0x200D: // LE Create Connection
		if !h.intelTest {
			h.commandStatus(op, 0x01)
			break
		}
		status, pending := h.startLEConnection(p)
		h.commandStatus(op, status)
		if status == 0 {
			go h.completeLEConnection(pending)
		}
	case 0x2013: // LE Connection Update
		if !h.intelTest {
			h.commandStatus(op, 0x01)
			break
		}
		status, handle := h.startLEConnectionUpdate(p)
		h.commandStatus(op, status)
		if status == 0 {
			go h.completeLEConnectionUpdate(handle, p)
		}
	case 0x2014: // LE Set Host Channel Classification
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		if p[4]&0xE0 != 0 || p[0]|p[1]|p[2]|p[3]|p[4] == 0 {
			h.commandComplete(op, 0x12)
			break
		}
		h.mu.Lock()
		copy(h.leHostChannelClassification[:], p)
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x2015: // LE Read Channel Map
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		handle := handleFrom(p)
		h.mu.Lock()
		connection := h.leConnections[handle]
		if binary.LittleEndian.Uint16(p[:2])&0xF000 != 0 || handle > 0x0EFF || connection == nil {
			h.mu.Unlock()
			h.commandComplete(op, 0x02, p[0], p[1], 0, 0, 0, 0, 0)
			break
		}
		channelMap := connection.channelMap
		h.mu.Unlock()
		ret := append([]byte{0, byte(handle), byte(handle >> 8)}, channelMap[:]...)
		h.commandComplete(op, ret...)
	case 0x2016: // LE Read Remote Features Page 0
		if !h.intelTest {
			h.commandStatus(op, 0x01)
			break
		}
		handleField := binary.LittleEndian.Uint16(p[:2])
		handle := handleField & 0x0FFF
		h.mu.Lock()
		connection := h.leConnections[handle]
		if handleField&0xF000 != 0 || connection == nil {
			h.mu.Unlock()
			h.commandStatus(op, 0x02)
			break
		}
		features := connection.leFeatures
		h.mu.Unlock()
		h.commandStatus(op, 0)
		go func() {
			time.Sleep(5 * time.Millisecond)
			params := append([]byte{0x04, 0, byte(handle), byte(handle >> 8)}, features[:]...)
			h.emitControllerEvent(0x3E, params...)
		}()
	case 0x2017: // LE Encrypt
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		block, err := aes.NewCipher(p[:16])
		if err != nil {
			h.commandComplete(op, 0x12)
			break
		}
		var encrypted [aes.BlockSize]byte
		block.Encrypt(encrypted[:], p[16:32])
		ret := append([]byte{0}, encrypted[:]...)
		h.commandComplete(op, ret...)
	case 0x2018: // LE Rand
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		var random [8]byte
		if _, err := cryptorand.Read(random[:]); err != nil {
			h.commandComplete(op, 0x03) // Hardware Failure.
			break
		}
		ret := append([]byte{0}, random[:]...)
		h.commandComplete(op, ret...)
	case 0x2030: // LE Read PHY
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		handleField := binary.LittleEndian.Uint16(p[:2])
		handle := handleField & 0x0FFF
		h.mu.Lock()
		connection := h.leConnections[handle]
		if handleField&0xF000 != 0 || connection == nil {
			h.mu.Unlock()
			h.commandComplete(op, 0x02, p[0], p[1], 0, 0)
			break
		}
		txPHY, rxPHY := connection.txPHY, connection.rxPHY
		h.mu.Unlock()
		h.commandComplete(op, 0, byte(handle), byte(handle>>8), txPHY, rxPHY)
	case 0x2032: // LE Set PHY
		if !h.intelTest {
			h.commandStatus(op, 0x01)
			break
		}
		status, handle, txPHY, rxPHY := h.startLEPHYUpdate(p)
		h.commandStatus(op, status)
		if status == 0 {
			go h.completeLEPHYUpdate(handle, txPHY, rxPHY)
		}
	case 0x2022: // LE Set Data Length
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		status, handle, txOctets, txTime := h.startLEDataLengthUpdate(p)
		h.commandComplete(op, status, byte(handle), byte(handle>>8))
		if status == 0 {
			go h.completeLEDataLengthUpdate(handle, txOctets, txTime)
		}
	case 0x200E: // LE Create Connection Cancel
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		h.commandComplete(op, h.cancelLEConnection()...)
	case 0x0406: // Disconnect
		if len(p) != 3 {
			h.commandStatus(op, 0x12)
			break
		}
		h.commandStatus(op, 0)
		if len(p) >= 3 {
			handle := binary.LittleEndian.Uint16(p[:2]) & 0x0FFF
			reason := p[2]
			log.Printf("HCI Disconnect requested handle=0x%04X reason=0x%02X", handle, reason)
			go h.completeDisconnect(handle, reason)
		}
	case 0x0409: // Accept Connection Request
		if len(p) != 7 {
			h.commandStatus(op, 0x12)
			break
		}
		addr := append([]byte(nil), p[:6]...)
		key := bdAddrStringLE(addr)
		h.mu.Lock()
		h.classicSequence++
		sequence := h.classicSequence
		h.pendingClassic[key] = sequence
		h.mu.Unlock()
		h.commandStatus(op, 0)
		go h.completeConnection(addr, sequence)
	case 0x040A: // Reject Connection Request
		h.commandComplete(op, 0)
	case 0x0419: // Remote Name Request
		h.commandStatus(op, 0)
		if len(p) >= 6 {
			addr := append([]byte(nil), p[:6]...)
			go h.remoteNameComplete(addr)
		}
	case 0x041B: // Read Remote Supported Features
		h.commandStatus(op, 0)
		handle := handleFrom(p)
		go h.remoteFeatures(handle)
	case 0x041C: // Read Remote Extended Features
		h.commandStatus(op, 0)
		handle := handleFrom(p)
		page := byte(0)
		if len(p) > 2 {
			page = p[2]
		}
		go h.remoteExtendedFeatures(handle, page)
	case 0x041D: // Read Remote Version Information
		h.commandStatus(op, 0)
		handle := handleFrom(p)
		go h.remoteVersion(handle)
	case 0x0411: // Authentication Requested
		h.commandStatus(op, 0)
		handle := handleFrom(p)
		go h.startAuthentication(handle)
	case 0x040B: // Link Key Request Reply
		if len(p) >= 6 {
			h.commandComplete(op, append([]byte{0}, p[:6]...)...)
			go h.authCompleteByAddr(p[:6])
		} else {
			h.commandComplete(op, 1)
		}
	case 0x040C: // Link Key Request Negative Reply
		if len(p) >= 6 {
			h.commandComplete(op, append([]byte{0}, p[:6]...)...)
			go h.ioCapabilityRequest(p[:6])
		} else {
			h.commandComplete(op, 1)
		}
	case 0x042B: // IO Capability Request Reply
		if len(p) >= 6 {
			h.commandComplete(op, append([]byte{0}, p[:6]...)...)
			go h.userConfirmationRequest(p[:6])
		} else {
			h.commandComplete(op, 1)
		}
	case 0x0434: // IO Capability Request Negative Reply
		if len(p) >= 6 {
			h.commandComplete(op, append([]byte{0}, p[:6]...)...)
		} else {
			h.commandComplete(op, 1)
		}
	case 0x042C: // User Confirmation Request Reply
		if len(p) >= 6 {
			h.commandComplete(op, append([]byte{0}, p[:6]...)...)
			// Some hosts repeat the confirmation while the first completion
			// is still in flight. Emit the pairing events only once.
			addr := bdAddrStringLE(p[:6])
			h.mu.Lock()
			c := h.connections[h.handleByAddress[addr]]
			already := c == nil || c.pairingCompleting
			if !already {
				c.pairingCompleting = true
			}
			h.mu.Unlock()
			if !already {
				go h.finishSimplePairing(append([]byte(nil), p[:6]...))
			}
		} else {
			h.commandComplete(op, 1)
		}
	case 0x042D: // User Confirmation Request Negative Reply
		if len(p) >= 6 {
			h.commandComplete(op, append([]byte{0}, p[:6]...)...)
		} else {
			h.commandComplete(op, 1)
		}
	case 0x0413: // Set Connection Encryption
		h.commandStatus(op, 0)
		handle := handleFrom(p)
		go h.encryptionChanged(handle)
	case 0x0428: // Setup Synchronous Connection
		if len(p) != 17 {
			h.commandStatus(op, 0x12) // Invalid HCI Command Parameters.
			break
		}
		handle := handleFrom(p)
		voiceSetting := binary.LittleEndian.Uint16(p[12:14])
		packetType := binary.LittleEndian.Uint16(p[15:17])
		log.Printf("HFP HCI setup voice=0x%04x packetType=0x%04x txBandwidth=%d rxBandwidth=%d maxLatency=%d retransmission=%d",
			voiceSetting, packetType, binary.LittleEndian.Uint32(p[2:6]),
			binary.LittleEndian.Uint32(p[6:10]), binary.LittleEndian.Uint16(p[10:12]), p[14])
		if (voiceSetting != 0x0060 && voiceSetting != 0x0063) || packetType&0x0008 == 0 {
			h.commandStatus(op, 0x11)
			break
		}
		format := scoAudioPCM16
		if voiceSetting == 0x0063 {
			format = scoAudioMSBC
		}
		h.setupSCO(op, handle, format)
	case 0x043D: // Enhanced Setup Synchronous Connection
		// The enhanced form has 59 parameter octets. This implementation accepts
		// CVSD both over the air and as 8-bit CVSD-coded HCI transport data.
		if len(p) != 59 {
			h.commandStatus(op, 0x12)
			break
		}
		handle := handleFrom(p)
		packetType := binary.LittleEndian.Uint16(p[56:58])
		log.Printf("HFP HCI enhanced setup txAirCoding=0x%02x rxAirCoding=0x%02x txCoding=0x%02x rxCoding=0x%02x txPath=0x%02x rxPath=0x%02x packetType=0x%04x",
			p[10], p[15], p[32], p[37], p[50], p[51], packetType)
		if packetType&0x0008 == 0 || p[50] != 0 || p[51] != 0 {
			h.commandStatus(op, 0x11)
			break
		}
		switch {
		case p[10] == 2 && p[15] == 2 && p[32] == 2 && p[37] == 2 &&
			binary.LittleEndian.Uint16(p[42:44]) == 8 && binary.LittleEndian.Uint16(p[44:46]) == 8 &&
			p[52] == 0 && p[53] == 0:
			h.setupSCO(op, handle, scoAudioCVSD8)
		case (p[10] == 3 || p[10] == 5) && p[15] == p[10] &&
			(p[32] == 3 || p[32] == 5) && p[37] == p[32] &&
			(p[52] == 0 || p[52] == 60) && (p[53] == 0 || p[53] == 60):
			h.setupSCO(op, handle, scoAudioMSBC)
		default:
			h.commandStatus(op, 0x11)
		}
	case 0x0429, 0x043E: // Accept/Enhanced Accept Synchronous Connection
		h.commandStatus(op, 0x01) // No incoming SCO/eSCO request state is implemented.
	case 0x0809: // Role Discovery
		raw := binary.LittleEndian.Uint16(p)
		handle := raw & 0x0FFF
		if raw&0xF000 != 0 || handle > 0x0EFF {
			h.commandComplete(op, 0x12, byte(handle), byte(handle>>8), 0)
			break
		}
		h.mu.Lock()
		connection := h.connections[handle]
		h.mu.Unlock()
		if connection == nil {
			h.commandComplete(op, 0x02, byte(handle), byte(handle>>8), 0)
			break
		}
		// The observed headset connection was initiated by the local host with
		// HCI_Create_Connection, so the local controller's BR/EDR role is Central
		// (the legacy HCI name is Master, encoded as 0).
		h.commandComplete(op, 0, byte(handle), byte(handle>>8), 0)
	case 0x0801, 0x0803, 0x0805, 0x0807, 0x080B: // unsupported link-policy commands
		h.commandStatus(op, 0x01)
	case 0x080C: // Read Link Policy Settings
		rawHandle := binary.LittleEndian.Uint16(p)
		handle := rawHandle & 0x0FFF
		status := byte(0)
		settings := uint16(0)
		if rawHandle&0xF000 != 0 || handle > 0x0EFF {
			status = 0x12
		} else {
			h.mu.Lock()
			connection := h.connections[handle]
			if connection == nil {
				status = 0x02
			} else {
				settings = connection.LinkPolicySettings
			}
			h.mu.Unlock()
		}
		h.commandComplete(op, status, byte(handle), byte(handle>>8), byte(settings), byte(settings>>8))
	case 0x080D: // Write Link Policy Settings
		rawHandle := binary.LittleEndian.Uint16(p[:2])
		handle := rawHandle & 0x0FFF
		settings := binary.LittleEndian.Uint16(p[2:4])
		status := byte(0)
		if rawHandle&0xF000 != 0 || handle > 0x0EFF || settings&^uint16(0x0007) != 0 {
			status = 0x12 // Invalid HCI Command Parameters.
		} else {
			h.mu.Lock()
			connection := h.connections[handle]
			if connection == nil {
				status = 0x02 // Unknown Connection Identifier.
			} else {
				connection.LinkPolicySettings = settings
			}
			h.mu.Unlock()
		}
		// Core HCI return parameters include both Status and Connection_Handle.
		h.commandComplete(op, status, byte(handle), byte(handle>>8))
	case 0x080E: // Read Default Link Policy Settings
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		h.mu.Lock()
		settings := h.defaultLinkPolicySettings
		h.mu.Unlock()
		h.commandComplete(op, 0, byte(settings), byte(settings>>8))
	case 0x080F: // Write Default Link Policy Settings
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		h.mu.Lock()
		h.defaultLinkPolicySettings = binary.LittleEndian.Uint16(p)
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x0811: // Unsupported link-policy opcode for this profile
		h.commandComplete(op, 0x01)
	case 0x2001: // LE Set Event Mask
		h.mu.Lock()
		copy(h.leEventMask[:], p)
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x2002: // LE Read Buffer Size
		h.commandComplete(op, 0, 0xFB, 0x00, 0x08)
	case 0x2003: // LE Read Local Supported Features
		if h.intelTest {
			h.commandComplete(op, append([]byte{0}, intelObservedLEFeatures[:]...)...)
		} else {
			h.commandComplete(op, 0, 0x1F, 0, 0, 0, 0, 0, 0, 0)
		}
	case 0x2005: // LE Set Random Address
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		h.mu.Lock()
		copy(h.leRandomAddress[:], p)
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x200F: // LE Read Filter Accept List Size
		// The built-in 8087:0032 capture reports a 64-entry filter accept list.
		// The internal-name generic profile advertises this command, so answer it
		// consistently instead of failing before HCI initialization completes.
		h.commandComplete(op, 0, 0x40)
	case 0x201C: // LE Read Supported States
		// This is mandatory for an LE Controller and is also present in the
		// built-in Intel capture. Return the capture-backed eight-byte state
		// bitmap in both profiles so the generic profile does not advertise LE
		// support while rejecting the host's mandatory capability query.
		h.commandComplete(op, append([]byte{0}, intelObservedLESupportedStates[:]...)...)
	case 0x202F: // LE Read Maximum Data Length
		if h.intelTest {
			h.commandComplete(op, append([]byte{0}, intelObservedLEMaximumDataLength[:]...)...)
		} else {
			h.commandComplete(op, 0x01)
		}
	case 0x2024: // LE Write Suggested Default Data Length
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		octets := binary.LittleEndian.Uint16(p[:2])
		time := binary.LittleEndian.Uint16(p[2:4])
		if octets < 0x001B || octets > 0x00FB || time < 0x0148 || time > 0x0848 {
			h.commandComplete(op, 0x12)
			break
		}
		h.mu.Lock()
		copy(h.leSuggestedDataLength[:], p)
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x2035: // LE Set Advertising Set Random Address
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		var address [6]byte
		copy(address[:], p[1:])
		h.mu.Lock()
		h.leAdvertisingRandomAddress[p[0]] = address
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x2036: // LE Set Extended Advertising Parameters
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		var params [25]byte
		copy(params[:], p)
		h.mu.Lock()
		h.leAdvertisingParameters[p[0]] = params
		h.mu.Unlock()
		// The captured Intel controller reports selected Tx_Power = +7 dBm.
		h.commandComplete(op, 0, 0x07)
	case 0x2031: // LE Set Default PHY
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		if p[0]&^byte(0x03) != 0 || p[1]&^byte(0x07) != 0 || p[2]&^byte(0x07) != 0 || (p[0]&0x01 == 0 && p[1] == 0) || (p[0]&0x02 == 0 && p[2] == 0) {
			h.commandComplete(op, 0x12)
			break
		}
		h.mu.Lock()
		copy(h.leDefaultPhys[:], p)
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x2037: // LE Set Extended Advertising Data
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		if len(p) < 4 || p[0] == 0xFF || p[1] > 3 || p[2] > 1 || int(p[3]) != len(p)-4 || len(p)-4 > 0xA0 {
			h.commandComplete(op, 0x12)
			break
		}
		h.mu.Lock()
		h.leAdvertisingData[p[0]] = append([]byte(nil), p[4:]...)
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x2039: // LE Set Extended Advertising Enable
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		if len(p) < 2 || p[0] > 1 || len(p) != 2+4*int(p[1]) {
			h.commandComplete(op, 0x12)
			break
		}
		h.mu.Lock()
		for i := 0; i < int(p[1]); i++ {
			entry := p[2+i*4:]
			h.leAdvertisingEnabled[entry[0]] = p[0] == 1
		}
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x203A: // LE Read Maximum Advertising Data Length
		if h.intelTest {
			h.commandComplete(op, 0, 0xA0, 0)
		} else {
			h.commandComplete(op, 0x01)
		}
	case 0x2041: // LE Set Extended Scan Parameters
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		if len(p) < 3 || p[0] > 3 || p[1] > 1 || p[2] == 0 || p[2]&^byte(0x05) != 0 {
			h.commandComplete(op, 0x12)
			break
		}
		phyCount := 0
		for mask := p[2]; mask != 0; mask &= mask - 1 {
			phyCount++
		}
		if len(p) != 3+5*phyCount {
			h.commandComplete(op, 0x12)
			break
		}
		h.mu.Lock()
		h.leExtendedScanParameters = append([]byte(nil), p...)
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x2042: // LE Set Extended Scan Enable
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		if p[0] > 1 || p[1] > 3 {
			h.commandComplete(op, 0x12)
			break
		}
		h.mu.Lock()
		wasEnabled := h.leExtendedScanEnabled
		h.leExtendedScanEnabled = p[0] == 1
		h.mu.Unlock()
		h.commandComplete(op, 0)
		if p[0] == 1 && h.captureWindowSeconds > 0 {
			h.scanMarker.Do(func() {
				_ = os.WriteFile(filepath.Join(h.output, "controller-scanning"), []byte("ready\n"), 0600)
			})
		}
		if p[0] == 1 && !wasEnabled {
			go h.emitLEScanReports()
		}
	case 0x2060: // LE Read Buffer Size V2
		if h.intelTest {
			h.commandComplete(op, append([]byte{0}, intelObservedLEBufferSizeV2[:]...)...)
		} else {
			h.commandComplete(op, 0x01)
		}
	case 0x2062: // LE Set CIG Parameters
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		h.commandComplete(op, h.setCIGParameters(p)...)
	case 0x2064: // LE Create CIS
		if !h.intelTest {
			h.commandStatus(op, 0x01)
			break
		}
		if len(p) < 5 || p[0] == 0 || p[0] > 0x1F || len(p) != 1+4*int(p[0]) {
			h.commandStatus(op, 0x12)
			break
		}
		status := byte(0)
		h.mu.Lock()
		seenCIS := make(map[uint16]bool, p[0])
		for i := 0; i < int(p[0]); i++ {
			cisHandle := binary.LittleEndian.Uint16(p[1+i*4 : 3+i*4])
			aclHandle := binary.LittleEndian.Uint16(p[3+i*4 : 5+i*4])
			ref, configured := h.leCISByHandle[cisHandle]
			acl := h.leConnections[aclHandle]
			if !configured || aclHandle&0xF000 != 0 || aclHandle > 0x0EFF || acl == nil {
				status = 0x02
				break
			}
			cis := h.leCIGs[ref.cigID].cises[ref.cisID]
			if cis == nil || cis.established {
				status = 0x0C
				break
			}
			if seenCIS[cisHandle] {
				status = 0x12
				break
			}
			seenCIS[cisHandle] = true
		}
		h.mu.Unlock()
		h.commandStatus(op, status)
		if status == 0 {
			pairs := append([]byte(nil), p[1:]...)
			go h.completeLECIS(pairs)
		}
	case 0x2065: // LE Remove CIG
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		h.commandComplete(op, h.removeCIG(p[0])...)
	case 0x206E: // LE Setup ISO Data Path
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		h.commandComplete(op, h.setupISODataPath(p)...)
	case 0x206F: // LE Remove ISO Data Path
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		h.commandComplete(op, h.removeISODataPath(p)...)
	case 0x2074: // LE Set Host Feature
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		if p[0] >= 64 || p[1] > 1 {
			h.commandComplete(op, 0x12)
			break
		}
		h.mu.Lock()
		h.leHostFeatures[p[0]] = p[1]
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0x207D: // LE Set Default Subrate
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		h.mu.Lock()
		copy(h.leDefaultSubrate[:], p)
		h.mu.Unlock()
		h.commandComplete(op, 0)
	case 0xFD3C: // Intel vendor-specific command observed during startup
		if !h.intelTest {
			h.commandComplete(op, 0x01)
			break
		}
		// The captured Intel USB controller refuses this vendor command as
		// Command Disallowed; mirror the observed HCI Command Status exactly.
		h.commandStatus(op, 0x0C)
	case 0x2006, 0x2007, 0x2008, 0x2009, 0x200A, 0x2010, 0x2011, 0x2012, 0x2019, 0x201A, 0x201B, 0x201D, 0x201E, 0x201F, 0x2020, 0x2021:
		// These LE commands are not implemented by this classic profile; they
		// must not look successful while doing nothing.
		h.commandComplete(op, 0x01)
	default:
		// Return Unknown HCI Command instead of leaving Windows waiting.
		h.commandComplete(op, 0x01)
		h.verbosef("unknown command 0x%04X", op)
	}
}

func handleFrom(p []byte) uint16 {
	if len(p) < 2 {
		return 0
	}
	return binary.LittleEndian.Uint16(p[:2]) & 0x0FFF
}

func (h *HCIController) sendInquiryResults() {
	time.Sleep(70 * time.Millisecond)
	h.mu.Lock()
	mode := h.inquiryMode
	list := append([]Accessory(nil), h.accessories...)
	h.mu.Unlock()
	if mode >= 2 {
		for _, a := range list {
			eir := make([]byte, 240)
			pos := 0
			uuids16 := accessoryServiceUUIDs(a)
			if len(uuids16) > 0 {
				block := []byte{byte(1 + 2*len(uuids16)), 0x03}
				for _, u := range uuids16 {
					block = append(block, byte(u), byte(u>>8))
				}
				copy(eir[pos:], block)
				pos += len(block)
			}
			name := []byte(a.Name)
			if len(name) > 230 {
				name = name[:230]
			}
			eir[pos] = byte(len(name) + 1)
			eir[pos+1] = 0x09
			copy(eir[pos+2:], name)
			params := make([]byte, 0, 255)
			// HCI Extended Inquiry Result begins with Num_Responses.
			// Omitting this byte shifts every following field and causes Windows
			// to discard the complete discovery result.
			params = append(params, 1)
			params = append(params, a.AddressLE[:]...)
			params = append(params, 1, 0)
			params = append(params, a.Class[:]...)
			params = append(params, 0, 0)
			params = append(params, 0xD8)
			params = append(params, eir...)
			h.emitControllerEvent(0x2F, params...)
		}
	} else {
		p := []byte{byte(len(list))}
		for _, a := range list {
			p = append(p, a.AddressLE[:]...)
		}
		for range list {
			p = append(p, 1)
		}
		for range list {
			p = append(p, 0)
		}
		for _, a := range list {
			p = append(p, a.Class[:]...)
		}
		for range list {
			p = append(p, 0, 0)
		}
		for range list {
			p = append(p, 0xD8)
		}
		h.emitControllerEvent(0x22, p...)
	}
	time.Sleep(40 * time.Millisecond)
	h.emitControllerEvent(0x01, 0)
}

func (h *HCIController) accessoryByLE(addr []byte) (Accessory, bool) {
	s := bdAddrStringLE(addr)
	h.mu.Lock()
	defer h.mu.Unlock()
	a, ok := h.byAddress[s]
	return a, ok
}

func (h *HCIController) completeConnection(addr []byte, sequence uint64) {
	time.Sleep(60 * time.Millisecond)
	key := bdAddrStringLE(addr)
	h.mu.Lock()
	if h.pendingClassic[key] != sequence {
		h.mu.Unlock()
		return // Reset or cancellation superseded this request.
	}
	a, ok := h.byAddress[key] // h.mu is already held
	delete(h.pendingClassic, key)
	if !ok {
		h.mu.Unlock()
		p := []byte{0x04, 0, 0}
		p = append(p, addr...)
		p = append(p, 1, 0)
		h.emitControllerEvent(0x03, p...)
		return
	}
	handle := h.handleByAddress[a.Address]
	if handle == 0 {
		handle = h.nextHandle
		h.nextHandle++
		h.handleByAddress[a.Address] = handle
	}
	a.CaptureWindowSeconds = h.captureWindowSeconds
	c := &BTConnection{Handle: handle, Accessory: a, VoiceSetting: h.voiceSetting, LinkPolicySettings: h.defaultLinkPolicySettings, LinkSupervisionTimeout: 0x7D00, RSSI: -40, LinkQuality: 0xFF, scoFormat: scoAudioPCM16}
	audioOutputFactory := h.audioOutputFactory
	if a.CableIndex > 0 && a.Kind == DeviceAudioSpeaker {
		if router := h.cableRouter; router != nil {
			index := a.CableIndex
			audioOutputFactory = func() (AudioPCMOutput, error) { return &routedCableOutput{router: router, index: index}, nil }
		} else {
			cable := h.cablePCMLocked(a.CableIndex)
			audioOutputFactory = func() (AudioPCMOutput, error) { return &cablePCMOutput{cable: cable}, nil }
		}
	}
	c.L2 = NewL2CAPPeer(c, h.output, h.verbose, func(cid uint16, data []byte) { h.sendL2CAP(handle, cid, data) }, audioOutputFactory)
	h.connections[handle] = c
	h.mu.Unlock()
	p := []byte{0, byte(handle), byte(handle >> 8)}
	p = append(p, a.AddressLE[:]...)
	p = append(p, 1, 0)
	h.emitControllerEvent(0x03, p...)
	// Link supervision timeout changed notification is harmless and helps some stacks.
	h.emitControllerEvent(0x38, byte(handle), byte(handle>>8), 0x00, 0x7D)
}

func (h *HCIController) completeDisconnect(handle uint16, reason byte) {
	time.Sleep(25 * time.Millisecond)
	h.mu.Lock()
	for _, connection := range h.connections {
		if handle == 0 || connection.SCOHandle != handle {
			continue
		}
		connection.SCOHandle = 0
		bridge := connection.audioBridge
		connection.audioBridge = nil
		h.closeSCOWAVLocked(connection)
		h.closeSCOInputWAVLocked(connection)
		h.mu.Unlock()
		if bridge != nil {
			_ = bridge.Close()
		}
		h.emitControllerEvent(0x05, 0, byte(handle), byte(handle>>8), reason)
		return
	}
	var bridge SCOAudioBridge
	var peer *L2CAPPeer
	if c := h.connections[handle]; c != nil {
		delete(h.handleByAddress, c.Accessory.Address)
		h.closeSCOWAVLocked(c)
		h.closeSCOInputWAVLocked(c)
		bridge = c.audioBridge
		c.audioBridge = nil
		peer = c.L2
		c.L2 = nil
	}
	delete(h.connections, handle)
	if le := h.leConnections[handle]; le != nil {
		delete(h.leHandleByAddress, bdAddrStringLE(le.accessory.AddressLE[:]))
		delete(h.leConnections, handle)
		for _, cig := range h.leCIGs {
			for _, cis := range cig.cises {
				if cis.aclHandle == handle {
					cis.established = false
					cis.aclHandle = 0
					cis.paths = make(map[byte]leISODataPath)
				}
			}
		}
	}
	h.mu.Unlock()
	if bridge != nil {
		_ = bridge.Close()
	}
	if peer != nil {
		peer.Close()
	}
	h.emitControllerEvent(0x05, 0, byte(handle), byte(handle>>8), reason)
}

func (h *HCIController) remoteNameComplete(addr []byte) {
	time.Sleep(30 * time.Millisecond)
	a, ok := h.accessoryByLE(addr)
	p := []byte{0}
	if !ok {
		p[0] = 2
	}
	p = append(p, addr...)
	name := make([]byte, 248)
	if ok {
		copy(name, []byte(a.Name))
	}
	p = append(p, name...)
	h.emitControllerEvent(0x07, p...)
}

func (h *HCIController) remoteFeatures(handle uint16) {
	time.Sleep(20 * time.Millisecond)
	h.emitControllerEvent(0x0B, 0, byte(handle), byte(handle>>8), 0xFF, 0xFF, 0x8F, 0xFE, 0xDB, 0xFF, 0x7B, 0x87)
}
func (h *HCIController) remoteExtendedFeatures(handle uint16, page byte) {
	time.Sleep(20 * time.Millisecond)
	f := []byte{0, 0, 0, 0, 0, 0, 0, 0}
	if page == 1 {
		f = []byte{0x1F, 0, 0, 0, 0, 0, 0, 0}
	}
	p := []byte{0, byte(handle), byte(handle >> 8), page, 2}
	p = append(p, f...)
	h.emitControllerEvent(0x23, p...)
}
func (h *HCIController) remoteVersion(handle uint16) {
	time.Sleep(20 * time.Millisecond)
	h.emitControllerEvent(0x0C, 0, byte(handle), byte(handle>>8), 0x0C, 0x0F, 0, 0, 0x07)
}

func (h *HCIController) startAuthentication(handle uint16) {
	time.Sleep(20 * time.Millisecond)
	h.mu.Lock()
	c := h.connections[handle]
	h.mu.Unlock()
	if c == nil {
		return
	}
	h.emitControllerEvent(0x17, c.Accessory.AddressLE[:]...)
}
func (h *HCIController) ioCapabilityRequest(addr []byte) {
	time.Sleep(20 * time.Millisecond)
	h.emitControllerEvent(0x31, addr...)
}
func (h *HCIController) userConfirmationRequest(addr []byte) {
	time.Sleep(20 * time.Millisecond)
	// Report the emulated accessory as NoInputNoOutput, no OOB data, general
	// bonding without MITM. Windows then follows the Just Works path.
	capability := append([]byte(nil), addr...)
	capability = append(capability, 0x03, 0x00, 0x04)
	h.emitControllerEvent(0x32, capability...)
	time.Sleep(10 * time.Millisecond)
	p := append([]byte(nil), addr...)
	p = append(p, 0, 0, 0, 0)
	h.emitControllerEvent(0x33, p...)
}
func (h *HCIController) finishSimplePairing(addr []byte) {
	time.Sleep(20 * time.Millisecond)
	p := append([]byte{0}, addr...)
	h.emitControllerEvent(0x36, p...)
	key := make([]byte, 16)
	for i := range key {
		key[i] = byte(0xA0 + i)
	}
	q := append([]byte(nil), addr...)
	q = append(q, key...)
	q = append(q, 4)
	h.emitControllerEvent(0x18, q...)
	h.authCompleteByAddr(addr)
}
func (h *HCIController) authCompleteByAddr(addr []byte) {
	time.Sleep(20 * time.Millisecond)
	a, ok := h.accessoryByLE(addr)
	if !ok {
		return
	}
	h.mu.Lock()
	handle := h.handleByAddress[a.Address]
	if c := h.connections[handle]; c != nil {
		c.Authenticated = true
	}
	h.mu.Unlock()
	h.emitControllerEvent(0x06, 0, byte(handle), byte(handle>>8))
}
func (h *HCIController) encryptionChanged(handle uint16) {
	time.Sleep(15 * time.Millisecond)
	h.mu.Lock()
	if c := h.connections[handle]; c != nil {
		c.Encrypted = true
	}
	h.mu.Unlock()
	h.emitControllerEvent(0x08, 0, byte(handle), byte(handle>>8), 1)
}
func (h *HCIController) setupSCO(op, aclHandle uint16, format scoAudioFormat) {
	h.mu.Lock()
	c := h.connections[aclHandle]
	var status byte
	switch {
	case c == nil:
		status = 0x02
	case c.scoSetupPending || c.SCOHandle != 0:
		status = 0x0c
	case format == scoAudioMSBC && (!sbcdecode.MSBCAvailable || c.hfpCodec.Load() != 2):
		status = 0x11
	default:
		c.scoSetupPending = true
		c.scoFormat = format
		c.VoiceSetting = 0x0060
		if format == scoAudioMSBC {
			c.VoiceSetting = 0x0063
			c.msbcEncoder = sbcdecode.NewEncoder()
			c.msbcDecoder = sbcdecode.Decoder{}
			c.msbcInputDecoder = sbcdecode.Decoder{}
		}
	}
	h.mu.Unlock()
	h.commandStatus(op, status)
	if status == 0 {
		go h.syncConnectionCompleteFor(aclHandle, c)
	}
}

func (h *HCIController) syncConnectionComplete(aclHandle uint16) {
	h.syncConnectionCompleteFor(aclHandle, nil)
}

func (h *HCIController) syncConnectionCompleteFor(aclHandle uint16, expected *BTConnection) {
	time.Sleep(30 * time.Millisecond)
	h.mu.Lock()
	c := h.connections[aclHandle]
	if c == nil || (expected != nil && c != expected) || !c.scoSetupPending && expected != nil {
		h.mu.Unlock()
		return
	}
	sco := uint16(0x0040)
	format := scoAudioPCM16
	if c != nil {
		sco += uint16(c.Accessory.Index)
		c.SCOHandle = sco
		c.scoSetupPending = false
		format = c.scoFormat
	}
	h.mu.Unlock()
	if c == nil {
		return
	}
	if c.Accessory.CableIndex > 0 {
		log.Printf("Cable SCO[%s] established acl=0x%04X sco=0x%04X", c.Accessory.Name, aclHandle, sco)
	}
	p := make([]byte, 17)
	p[0], p[1], p[2] = 0, byte(sco), byte(sco>>8)
	copy(p[3:9], c.Accessory.AddressLE[:])
	// The event reports eSCO payload lengths over the air, independent of
	// the HCI PCM representation (30 16-bit samples per 3.75 ms).
	p[9], p[10], p[11], p[12], p[13], p[14], p[15], p[16] = 0x02, 6, 2, 30, 0, 30, 0, 0x02
	if format == scoAudioMSBC {
		// eSCO T2 timing with transparent air mode for mSBC.
		p[10], p[11], p[12], p[14], p[16] = 12, 6, 60, 60, 0x03
	}
	log.Printf("HCI Synchronous Connection Complete status=%02X handle=%04X link=%02X interval=%d retransmission=%d rxLength=%d txLength=%d airMode=%02X",
		p[0], sco, p[9], p[10], p[11], binary.LittleEndian.Uint16(p[12:14]), binary.LittleEndian.Uint16(p[14:16]), p[16])
	h.emitControllerEvent(0x2C, p...)
	h.mu.Lock()
	streamTestTone := h.scoTestTone
	factory := h.audioBridgeFactory
	var cableBridge SCOAudioBridge
	if c.Accessory.CableIndex > 0 && c.Accessory.Kind == DeviceAudioHandsFree {
		if h.cableRouter != nil {
			cableBridge = &routedCableBridge{router: h.cableRouter, index: c.Accessory.CableIndex}
		} else {
			cableBridge = &cableSCOBridge{cable: h.cablePCMLocked(c.Accessory.CableIndex)}
		}
	}
	h.mu.Unlock()
	if streamTestTone {
		go h.streamSCOTestTone(aclHandle, sco, format)
		return
	}
	bridge := cableBridge
	if bridge != nil {
		if err := bridge.Start(); err != nil {
			log.Printf("HFP cable audio bridge failed to start: %v", err)
			_ = bridge.Close()
			bridge = nil
		}
	} else if factory != nil {
		var err error
		bridge, err = factory()
		if err == nil {
			if process, ok := bridge.(*processSCOAudioBridge); ok {
				process.wideband = format == scoAudioMSBC
			}
			err = bridge.Start()
		}
		if err != nil {
			h.verbosef("Core Audio bridge failed to start: %v", err)
			if bridge != nil {
				_ = bridge.Close()
			}
			bridge = nil
		}
	}
	h.mu.Lock()
	if current := h.connections[aclHandle]; current != nil && current.SCOHandle == sco {
		current.audioBridge = bridge
	} else if bridge != nil {
		h.mu.Unlock()
		_ = bridge.Close()
		return
	}
	h.mu.Unlock()
	go h.streamSCOAudio(aclHandle, sco, bridge, format)
}

func (h *HCIController) hasACLConnection(handle uint16) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.connections[handle] != nil
}

// streamSCOTestTone emits one HCI synchronous packet per negotiated link
// interval, using the HCI data format negotiated for this connection.
func (h *HCIController) streamSCOTestTone(aclHandle, scoHandle uint16, format scoAudioFormat) {
	ticker := time.NewTicker(time.Second * time.Duration(format.frameSamples()) / time.Duration(format.pcmRate()))
	defer ticker.Stop()
	for range ticker.C {
		h.mu.Lock()
		c := h.connections[aclHandle]
		enabled := h.scoTestTone && c != nil && c.SCOHandle == scoHandle
		if !enabled {
			h.mu.Unlock()
			return
		}
		packet := h.makeSCOTestTonePacketLocked(scoHandle, c)
		emit := h.emitSCO
		h.mu.Unlock()
		if emit != nil {
			emit(packet)
		}
	}
}

func (h *HCIController) streamSCOAudio(aclHandle, scoHandle uint16, bridge SCOAudioBridge, format scoAudioFormat) {
	ticker := time.NewTicker(time.Second * time.Duration(format.frameSamples()) / time.Duration(format.pcmRate()))
	defer ticker.Stop()
	for range ticker.C {
		h.mu.Lock()
		c := h.connections[aclHandle]
		if c == nil || c.SCOHandle != scoHandle || c.audioBridge != bridge {
			h.mu.Unlock()
			return
		}
		if h.scoInputTestTone && c.Accessory.CableIndex > 0 {
			packet := h.makeSCOTestTonePacketLocked(scoHandle, c)
			emit := h.emitSCO
			h.mu.Unlock()
			if emit != nil {
				emit(packet)
			}
			continue
		}
		pcm := make([]int16, format.frameSamples())
		if bridge != nil {
			if frame := bridge.ReadPCMFrame(); len(frame) == 2*len(pcm) {
				for i := range pcm {
					pcm[i] = int16(binary.LittleEndian.Uint16(frame[i*2 : i*2+2]))
				}
			} else if format == scoAudioMSBC && c.Accessory.CableIndex > 0 {
				// Cable routing stores 8 kHz PCM. Read two 30-sample frames
				// and double each sample for one 16 kHz mSBC frame.
				second := bridge.ReadPCMFrame()
				for half, data := range [][]byte{frame, second} {
					for i := 0; i+1 < len(data) && i < scoPCMFrameBytes; i += 2 {
						sample := int16(binary.LittleEndian.Uint16(data[i:]))
						pcm[half*60+i], pcm[half*60+i+1] = sample, sample
					}
				}
			}
		}
		packet := h.makeSCOAudioPacketLocked(scoHandle, c, pcm)
		emit := h.emitSCO
		h.mu.Unlock()
		if emit != nil && packet != nil {
			emit(packet)
		}
	}
}

// makeSCOTestTonePacketLocked uses the established link's sample rate and frame size.
func (h *HCIController) makeSCOTestTonePacketLocked(handle uint16, connection *BTConnection) []byte {
	format := scoAudioPCM16
	if connection != nil {
		format = connection.scoFormat
	}
	pcm := make([]int16, format.frameSamples())
	for i := range pcm {
		phase := 2 * math.Pi * 440 * float64(h.toneSample) / float64(format.pcmRate())
		pcm[i] = int16(12000 * math.Sin(phase))
		h.toneSample++
	}
	return h.makeSCOAudioPacketLocked(handle, connection, pcm)
}

func (h *HCIController) makeSCOAudioPacketLocked(handle uint16, connection *BTConnection, pcm []int16) []byte {
	format := scoAudioPCM16
	if connection != nil {
		format = connection.scoFormat
	}
	if format == scoAudioMSBC {
		if connection.msbcEncoder == nil {
			return nil
		}
		payload, err := connection.msbcEncoder.EncodeH2MSBC(pcm)
		if err != nil {
			h.verbosef("SCO mSBC encode failed: %v", err)
			return nil
		}
		packet := []byte{byte(handle), byte(handle>>8) & 0x0f, byte(len(payload))}
		return append(packet, payload...)
	}
	count := len(pcm)
	if count > 30 {
		count = 30
	}
	packetSize := count * 2
	if format == scoAudioCVSD8 {
		packetSize = count
	}
	packet := make([]byte, 3+packetSize)
	binary.LittleEndian.PutUint16(packet[:2], handle&0x0fff)
	packet[2] = byte(packetSize)
	for i := 0; i < count; i++ {
		if format == scoAudioCVSD8 {
			for bit := 0; bit < 8; bit++ {
				if connection.cvsdEncoder.encodeBit(pcm[i]) {
					bitIndex := i*8 + bit
					packet[3+bitIndex/8] |= 1 << uint(bitIndex%8)
				}
			}
		} else {
			binary.LittleEndian.PutUint16(packet[3+i*2:5+i*2], uint16(pcm[i]))
		}
	}
	return packet
}

func (h *HCIController) MakeSCOTestTonePacket(handle uint16) []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	var connection *BTConnection
	for _, c := range h.connections {
		if c.SCOHandle == handle {
			connection = c
			break
		}
	}
	return h.makeSCOTestTonePacketLocked(handle, connection)
}

func (h *HCIController) HandleACL(packet []byte) {
	h.verbosef("ACL RX len=%d packet=% X", len(packet), packet)
	if len(packet) < 4 {
		return
	}
	hf := binary.LittleEndian.Uint16(packet[:2])
	handle := hf & 0x0FFF
	pb := (hf >> 12) & 3
	n := int(binary.LittleEndian.Uint16(packet[2:4]))
	if n > len(packet)-4 {
		n = len(packet) - 4
	}
	data := packet[4 : 4+n]
	h.mu.Lock()
	c := h.connections[handle]
	le := h.leConnections[handle]
	if c == nil && le == nil {
		h.mu.Unlock()
		return
	}
	reassembly := (*ACLReassembly)(nil)
	if c != nil {
		reassembly = &c.Reassembly
	} else {
		reassembly = &le.reassembly
	}
	if pb == 1 {
		reassembly.Data = append(reassembly.Data, data...)
	} else {
		reassembly.Data = append(reassembly.Data[:0], data...)
		if len(data) >= 4 {
			reassembly.Expected = 4 + int(binary.LittleEndian.Uint16(data[:2]))
		} else {
			reassembly.Expected = 0
		}
	}
	ready := reassembly.Expected > 0 && len(reassembly.Data) >= reassembly.Expected
	var full []byte
	if ready {
		full = append([]byte(nil), reassembly.Data[:reassembly.Expected]...)
		*reassembly = ACLReassembly{}
	}
	h.mu.Unlock()
	h.completedPackets(handle, 1)
	if ready && len(full) >= 4 {
		l := int(binary.LittleEndian.Uint16(full[:2]))
		cid := binary.LittleEndian.Uint16(full[2:4])
		if l > len(full)-4 {
			l = len(full) - 4
		}
		payload := full[4 : 4+l]
		if c != nil {
			c.L2.Handle(cid, payload)
			return
		}
		if cid != l2capCIDATT {
			h.verbosef("LE ACL handle 0x%03X received unsupported fixed L2CAP CID 0x%04X", handle, cid)
			return
		}
		h.mu.Lock()
		le = h.leConnections[handle]
		var response []byte
		if le != nil {
			response, le.attMTU = handleATTRequest(payload, le.accessory, le.interval, le.latency, le.supervision, &le.deviceName, &le.attPrepareWrites, le.attMTU)
		}
		h.mu.Unlock()
		if len(response) > 0 {
			h.sendL2CAP(handle, l2capCIDATT, response)
		}
	}
}

func (h *HCIController) completedPackets(handle, count uint16) {
	h.emitControllerEvent(0x13, 1, byte(handle), byte(handle>>8), byte(count), byte(count>>8))
}

func (h *HCIController) sendL2CAP(handle, cid uint16, data []byte) {
	l2 := make([]byte, 4+len(data))
	binary.LittleEndian.PutUint16(l2[0:2], uint16(len(data)))
	binary.LittleEndian.PutUint16(l2[2:4], cid)
	copy(l2[4:], data)
	const maxACL = 1000
	first := true
	for len(l2) > 0 {
		n := len(l2)
		if n > maxACL {
			n = maxACL
		}
		flags := uint16(1)
		if first {
			flags = 2
			first = false
		}
		out := make([]byte, 4+n)
		binary.LittleEndian.PutUint16(out[0:2], handle|(flags<<12))
		binary.LittleEndian.PutUint16(out[2:4], uint16(n))
		copy(out[4:], l2[:n])
		h.emitACL(out)
		l2 = l2[n:]
	}
}

func (h *HCIController) HandleSCO(packet []byte) {
	h.mu.Lock()
	h.scoPacketCount++
	h.lastSCOPacket = append(h.lastSCOPacket[:0], packet...)
	var bridge SCOAudioBridge
	var playback []int16
	var completedHandle uint16
	reportCompletion := false
	if validHCIPacket(0x03, packet) {
		handle := binary.LittleEndian.Uint16(packet[:2]) & 0x0fff
		for _, c := range h.connections {
			if c.SCOHandle != handle {
				continue
			}
			// The host enabled synchronous flow control with Write SCO Flow
			// Control Enable. Release its controller buffer credit once this
			// packet has been consumed, even if audio decoding fails.
			completedHandle, reportCompletion = handle, h.scoFlowControlEnabled == 1
			var pcm []int16
			var err error
			if c.scoFormat == scoAudioMSBC {
				frame, decodeErr := c.msbcDecoder.DecodeH2MSBC(packet[3:])
				if decodeErr != nil {
					h.verbosef("SCO mSBC decode failed: %v", decodeErr)
					break
				}
				pcm = frame.PCM
			} else if c.scoFormat == scoAudioCVSD8 {
				pcm = c.cvsdDecoder.decode(packet[3:])
			} else {
				pcm, err = decodeSCOPCM(packet[3:], c.VoiceSetting)
			}
			if err != nil {
				h.verbosef("SCO packet not captured: %v", err)
				break
			}
			playback = pcm
			bridge = c.audioBridge
			if h.output != "" {
				if c.scoCapture == nil {
					name := scoWAVName
					if c.Accessory.CableIndex > 0 {
						name = "Sent-SCO-PCM.wav"
					}
					capture, captureErr := newSCOWAVCaptureAtRateForAccessory(h.output, c.Accessory, name, c.scoFormat.pcmRate())
					if captureErr != nil {
						h.verbosef("SCO WAV capture could not start: %v", captureErr)
					} else {
						c.scoCapture = capture
					}
				}
				if c.scoCapture != nil {
					if captureErr := c.scoCapture.write(pcm); captureErr != nil {
						h.verbosef("SCO WAV capture write failed: %v", captureErr)
						h.closeSCOWAVLocked(c)
					}
				}
			}
			break
		}
	}
	h.mu.Unlock()
	if reportCompletion {
		h.completedPackets(completedHandle, 1)
	}
	if bridge != nil && playback != nil {
		bridge.WritePCMFrame(playback)
	}
	if h.verbose && len(packet) > 0 {
		h.verbosef("SCO OUT %d bytes", len(packet))
	}
}

func (h *HCIController) closeSCOWAVLocked(c *BTConnection) {
	if c == nil || c.scoCapture == nil {
		return
	}
	if err := c.scoCapture.close(); err != nil {
		h.verbosef("SCO WAV capture close failed: %v", err)
	}
	c.scoCapture = nil
}

func (h *HCIController) closeSCOInputWAVLocked(c *BTConnection) {
	if c == nil || c.scoInputCapture == nil {
		return
	}
	if err := c.scoInputCapture.close(); err != nil {
		h.verbosef("SCO input WAV capture close failed: %v", err)
	}
	c.scoInputCapture = nil
}

func (h *HCIController) MakeSCOInput(req *submitRequest, packet []byte) ([]byte, []byte) {
	total := int(req.TransferBufferLength)
	payload := make([]byte, total)
	slots := requestedIsoFrameSlots(req)
	capacity := 0
	for _, slot := range slots {
		capacity += slot.length
	}
	h.mu.Lock()
	var sco uint16 = 0x0041
	var connection *BTConnection
	if validHCIPacket(0x03, packet) {
		// Several headset links may be active at once. The queued packet's
		// handle identifies its owner; map iteration does not.
		sco = binary.LittleEndian.Uint16(packet[:2]) & 0x0fff
		for _, c := range h.connections {
			if c.SCOHandle == sco && sco != 0 {
				connection = c
				break
			}
		}
	} else {
		// The diagnostic tone and idle packets need a deterministic handle.
		for _, c := range h.connections {
			if c.SCOHandle != 0 && (connection == nil || c.SCOHandle < sco) {
				sco, connection = c.SCOHandle, c
			}
		}
	}
	wideband := connection != nil && connection.scoFormat == scoAudioMSBC
	if !validHCIPacket(0x03, packet) && h.scoInputTestTone && capacity >= 3 && !wideband {
		const samplesPerPacket = 30
		pcm := make([]int16, samplesPerPacket)
		for i := range pcm {
			phase := 2 * math.Pi * 440 * float64(h.toneSample) / 8000
			pcm[i] = int16(8192 * math.Sin(phase))
			h.toneSample++
		}
		packet = h.makeSCOAudioPacketLocked(sco, connection, pcm)
	}
	if !validHCIPacket(0x03, packet) {
		packet = nil
	}
	if len(packet) > capacity {
		packet = nil
	}
	if validHCIPacket(0x03, packet) && connection != nil && connection.Accessory.CableIndex > 0 && h.output != "" {
		var pcm []int16
		var decodeErr error
		if connection.scoFormat == scoAudioMSBC {
			frame, err := connection.msbcInputDecoder.DecodeH2MSBC(packet[3:])
			decodeErr = err
			if err == nil {
				pcm = frame.PCM
			}
		} else if connection.scoFormat == scoAudioCVSD8 {
			pcm = connection.scoInputDecoder.decode(packet[3:])
		} else {
			pcm, decodeErr = decodeSCOPCM(packet[3:], connection.VoiceSetting)
		}
		if decodeErr == nil && len(pcm) > 0 {
			if connection.scoInputCapture == nil {
				capture, err := newSCOWAVCaptureAtRateForAccessory(h.output, connection.Accessory, "Received-SCO-PCM.wav", connection.scoFormat.pcmRate())
				if err == nil {
					connection.scoInputCapture = capture
				} else {
					h.verbosef("SCO input WAV capture could not start: %v", err)
				}
			}
			if connection.scoInputCapture != nil {
				if err := connection.scoInputCapture.write(pcm); err != nil {
					h.verbosef("SCO input WAV capture write failed: %v", err)
					h.closeSCOInputWAVLocked(connection)
				}
			}
		}
	}
	h.mu.Unlock()
	if len(packet) == 0 && capacity >= 3 && !wideband {
		dataLength := capacity - 3
		if dataLength > 255 {
			dataLength = 255
		}
		dataLength &^= 1 // HCI Voice Setting 0x0060 carries 16-bit PCM samples.
		packet = make([]byte, 3+dataLength)
		binary.LittleEndian.PutUint16(packet[:2], sco&0x0fff)
		packet[2] = byte(dataLength)
	}
	// An HCI synchronous packet, including its 3-byte header, belongs to one
	// USB transfer. Split its bytes across that transfer's isochronous frames;
	// do not invent a fresh HCI header for every USB frame.
	desc := make([]byte, int(req.NumberOfPackets)*16)
	consumed := 0
	for i, slot := range slots {
		actual := len(packet) - consumed
		if actual < 0 {
			actual = 0
		}
		if actual > slot.length {
			actual = slot.length
		}
		if actual > 0 && slot.offset+actual <= len(payload) {
			copy(payload[slot.offset:slot.offset+actual], packet[consumed:consumed+actual])
			consumed += actual
		}
		binary.BigEndian.PutUint32(desc[i*16:i*16+4], uint32(slot.offset))
		binary.BigEndian.PutUint32(desc[i*16+4:i*16+8], uint32(slot.length))
		binary.BigEndian.PutUint32(desc[i*16+8:i*16+12], uint32(actual))
		binary.BigEndian.PutUint32(desc[i*16+12:i*16+16], 0)
	}
	return payload, desc
}

func (h *HCIController) mediaFile(a Accessory, suffix string) (*os.File, error) {
	dir := accessoryAudioDir(h.output, a)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, suffix), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
}
