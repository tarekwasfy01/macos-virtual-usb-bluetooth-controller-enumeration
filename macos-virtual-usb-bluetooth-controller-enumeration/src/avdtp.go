package main

import (
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/tarekwasfy01/macos-virtual-usb-bluetooth-controller-enumeration/src/sbcdecode"
)

type AVDTPState struct {
	mu                 sync.Mutex
	conn               *BTConnection
	output             string
	verbose            bool
	send               func(ch *L2CAPChannel, data []byte)
	configured         bool
	opened             bool
	streaming          bool
	signaling          *L2CAPChannel
	media              *L2CAPChannel
	capture            *os.File
	pcmCapture         *os.File
	pcmCaptureRate     int
	pcmCaptureChannels int
	pcmCaptureBytes    uint32
	bytes              uint64
	mediaPackets       uint64
	decodedFrames      uint64
	mediaDecodeErrors  uint64
	audioOutputFactory func() (AudioPCMOutput, error)
	audioOutput        AudioPCMOutput
	decoder            *sbcdecode.Decoder
	codecConfig        []byte
	fragment           []byte
	fragmenting        bool
}

func NewAVDTPState(conn *BTConnection, output string, verbose bool, send func(ch *L2CAPChannel, data []byte), audioOutputFactory func() (AudioPCMOutput, error)) *AVDTPState {
	return &AVDTPState{conn: conn, output: output, verbose: verbose, send: send, audioOutputFactory: audioOutputFactory, decoder: sbcdecode.New()}
}

// Close tears down resources owned by this A2DP stream when its HCI link is
// disconnected or the USB device is reset.
func (a *AVDTPState) Close() {
	a.mu.Lock()
	a.streaming = false
	a.opened = false
	a.configured = false
	a.signaling = nil
	a.media = nil
	a.fragment = nil
	a.fragmenting = false
	output := a.audioOutput
	a.audioOutput = nil
	a.mu.Unlock()
	if closer, ok := output.(interface{ Close() error }); ok {
		_ = closer.Close()
	}
	a.closeCapture()
}

func (a *AVDTPState) logf(f string, args ...any) {
	if a.verbose {
		log.Printf("AVDTP[%s] "+f, append([]any{a.conn.Accessory.Name}, args...)...)
	}
}

func (a *AVDTPState) Handle(ch *L2CAPChannel, data []byte) {
	a.mu.Lock()
	if a.signaling == nil {
		a.signaling = ch
		ch.AVDTPRole = "signaling"
	} else if ch != a.signaling && ch.AVDTPRole == "" {
		a.media = ch
		ch.AVDTPRole = "media"
	}
	role := ch.AVDTPRole
	a.mu.Unlock()
	if role == "media" {
		a.handleMedia(data)
		return
	}
	if len(data) < 2 {
		return
	}
	hdr := data[0]
	label := hdr >> 4
	packetType := (hdr >> 2) & 3
	msgType := hdr & 3
	if packetType != 0 {
		return
	}
	sig := data[1] & 0x3F
	payload := data[2:]
	if msgType != 0 {
		return
	}
	a.logf("command signal=0x%02X len=%d", sig, len(payload))
	if a.conn.Accessory.CableIndex > 0 {
		log.Printf("Cable AVDTP[%s] signal=0x%02X", a.conn.Accessory.Name, sig)
	}
	accept := func(body []byte) { out := []byte{label<<4 | 2, sig}; out = append(out, body...); a.send(ch, out) }
	reject := func(err byte) { a.send(ch, []byte{label<<4 | 3, sig, err}) }
	switch sig {
	case 0x01: // Discover
		// SEID 1, not in use, audio, sink.
		accept([]byte{0x04, 0x08})
	case 0x02, 0x0C: // Get Capabilities / Get All Capabilities
		// Media Transport + Media Codec(SBC).
		caps := []byte{
			0x01, 0x00,
			0x07, 0x06, 0x00, 0x00,
			0x3F, 0xFF, 0x02, 0x35,
		}
		accept(caps)
	case 0x03: // Set Configuration
		config, err := parseSBCConfiguration(payload)
		if err != nil {
			reject(0x11)
			return
		}
		a.mu.Lock()
		a.configured = true
		a.codecConfig = config
		a.mu.Unlock()
		accept(nil)
	case 0x04: // Get Configuration
		a.mu.Lock()
		config := append([]byte(nil), a.codecConfig...)
		a.mu.Unlock()
		if len(config) == 6 {
			accept(append([]byte{0x01, 0x00, 0x07, 0x06}, config...))
		} else {
			accept(nil)
		}
	case 0x05: // Reconfigure
		config, err := parseSBCReconfiguration(payload)
		if err != nil {
			reject(0x29)
			return
		}
		a.mu.Lock()
		a.codecConfig = config
		a.mu.Unlock()
		accept(nil)
	case 0x06: // Open
		a.mu.Lock()
		a.opened = true
		a.mu.Unlock()
		accept(nil)
	case 0x07: // Start
		a.mu.Lock()
		if !a.configured || !a.opened {
			a.mu.Unlock()
			reject(0x31)
			return
		}
		a.streaming = true
		a.mu.Unlock()
		a.openCapture()
		a.startAudioOutput()
		accept(nil)
	case 0x08: // Close
		a.mu.Lock()
		a.opened = false
		a.streaming = false
		output := a.audioOutput
		a.audioOutput = nil
		a.mu.Unlock()
		if closer, ok := output.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
		a.closeCapture()
		accept(nil)
	case 0x09: // Suspend
		a.mu.Lock()
		if a.conn.Accessory.CableIndex > 0 {
			log.Printf("Cable AVDTP[%s] suspended media_packets=%d bytes=%d", a.conn.Accessory.Name, a.mediaPackets, a.bytes)
		}
		a.streaming = false
		output := a.audioOutput
		a.audioOutput = nil
		a.mu.Unlock()
		if closer, ok := output.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
		accept(nil)
	case 0x0A: // Abort
		a.mu.Lock()
		a.opened = false
		a.streaming = false
		a.configured = false
		output := a.audioOutput
		a.audioOutput = nil
		a.mu.Unlock()
		if closer, ok := output.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
		a.closeCapture()
		accept(nil)
	case 0x0B: // Security Control
		accept(payload)
	case 0x0D: // Delay Report
		accept(nil)
	default:
		reject(0x19)
	}
}

func parseSBCConfiguration(payload []byte) ([]byte, error) {
	if len(payload) < 2 {
		return nil, fmt.Errorf("Set Configuration has no SEIDs")
	}
	return parseSBCServiceCapabilities(payload, 2)
}

func parseSBCReconfiguration(payload []byte) ([]byte, error) {
	if len(payload) < 1 {
		return nil, fmt.Errorf("Reconfigure has no ACP SEID")
	}
	return parseSBCServiceCapabilities(payload, 1)
}

func parseSBCServiceCapabilities(payload []byte, offset int) ([]byte, error) {
	for i := offset; i+2 <= len(payload); {
		typ, size := payload[i]&0x3f, int(payload[i+1])
		i += 2
		if i+size > len(payload) {
			return nil, fmt.Errorf("truncated AVDTP capability")
		}
		capability := payload[i : i+size]
		if typ == 7 {
			if size != 6 || capability[0] != 0 || capability[1] != 0 {
				return nil, fmt.Errorf("unsupported AVDTP codec configuration")
			}
			if !oneBit(capability[2]&0xf0) || !oneBit(capability[2]&0x0f) ||
				!oneBit(capability[3]&0xf0) || !oneBit(capability[3]&0x0c) ||
				!oneBit(capability[3]&0x03) || capability[4] < 2 || capability[5] < capability[4] || capability[5] > 0x35 {
				return nil, fmt.Errorf("invalid SBC sampling/channel/bitpool selection")
			}
			return append([]byte(nil), capability...), nil
		}
		i += size
	}
	return nil, fmt.Errorf("Set Configuration did not include SBC codec capability")
}

func oneBit(v byte) bool { return v != 0 && v&(v-1) == 0 }

func (a *AVDTPState) startAudioOutput() {
	a.mu.Lock()
	factory := a.audioOutputFactory
	active := a.audioOutput != nil
	name := a.conn.Accessory.Name
	a.mu.Unlock()
	if active {
		return
	}
	if factory == nil {
		log.Printf("AVDTP[%s] A2DP stream has no configured PCM output", name)
		return
	}
	out, err := factory()
	if err == nil {
		err = out.Start()
	}
	if err != nil {
		log.Printf("AVDTP[%s] Core Audio A2DP playback unavailable: %v", name, err)
		if out != nil {
			if closer, ok := out.(interface{ Close() error }); ok {
				_ = closer.Close()
			}
		}
		return
	}
	a.mu.Lock()
	if a.streaming && a.audioOutput == nil {
		a.audioOutput = out
		out = nil
	}
	a.mu.Unlock()
	if out != nil {
		if closer, ok := out.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
	}
}

func (a *AVDTPState) openCapture() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.capture != nil || a.conn.Accessory.CaptureWindowSeconds > 0 {
		return
	}
	dir := accessoryAudioDir(a.output, a.conn.Accessory)
	_ = os.MkdirAll(dir, 0o755)
	f, err := os.OpenFile(filepath.Join(dir, "a2dp-media.rtp-sbc"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err == nil {
		a.capture = f
	}
}
func (a *AVDTPState) closeCapture() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closeDecodedCapture()
	if a.capture != nil {
		_ = a.capture.Close()
		a.capture = nil
	}
}

func (a *AVDTPState) writeDecodedCapture(rate, channels int, samples []int16) {
	if rate <= 0 || (channels != 1 && channels != 2) || len(samples) == 0 || len(samples)%channels != 0 {
		return
	}
	if a.pcmCapture != nil && (a.pcmCaptureRate != rate || a.pcmCaptureChannels != channels) {
		a.closeDecodedCapture()
	}
	if a.pcmCapture == nil {
		dir := accessoryAudioDir(a.output, a.conn.Accessory)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			a.logf("cannot create decoded PCM capture directory: %v", err)
			return
		}
		path := filepath.Join(dir, fmt.Sprintf("a2dp-decoded-%dHz-%dch.wav", rate, channels))
		f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			a.logf("cannot create decoded PCM capture: %v", err)
			return
		}
		a.pcmCapture = f
		a.pcmCaptureRate, a.pcmCaptureChannels, a.pcmCaptureBytes = rate, channels, 0
		if _, err = f.Write(decodedWAVHeader(rate, channels, 0)); err != nil {
			a.logf("cannot initialize decoded PCM WAV: %v", err)
			a.closeDecodedCapture()
			return
		}
	}
	pcm := make([]byte, len(samples)*2)
	for i, sample := range samples {
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(sample))
	}
	if seconds := a.conn.Accessory.CaptureWindowSeconds; seconds > 0 {
		limit := uint32(rate * channels * 2 * seconds)
		if uint32(len(pcm)) > limit {
			pcm = pcm[len(pcm)-int(limit):]
		}
		if a.pcmCaptureBytes+uint32(len(pcm)) > limit {
			if err := a.pcmCapture.Truncate(44); err != nil {
				return
			}
			if _, err := a.pcmCapture.Seek(44, 0); err != nil {
				return
			}
			a.pcmCaptureBytes = 0
			_, _ = a.pcmCapture.WriteAt(decodedWAVHeader(rate, channels, 0), 0)
		}
	}
	previousBytes := a.pcmCaptureBytes
	n, err := a.pcmCapture.Write(pcm)
	a.pcmCaptureBytes += uint32(n)
	if err != nil {
		a.logf("decoded PCM capture write failed: %v", err)
	}
	// Keep an active capture readable by ordinary WAV tools while streaming.
	if previousBytes/65536 != a.pcmCaptureBytes/65536 {
		if _, err := a.pcmCapture.WriteAt(decodedWAVHeader(rate, channels, a.pcmCaptureBytes), 0); err != nil {
			a.logf("cannot update decoded PCM WAV header: %v", err)
		}
	}
}

func decodedWAVHeader(rate, channels int, dataBytes uint32) []byte {
	blockAlign := uint16(channels * 2)
	byteRate := uint32(rate) * uint32(blockAlign)
	header := make([]byte, 44)
	copy(header[0:4], "RIFF")
	binary.LittleEndian.PutUint32(header[4:8], 36+dataBytes)
	copy(header[8:12], "WAVE")
	copy(header[12:16], "fmt ")
	binary.LittleEndian.PutUint32(header[16:20], 16)
	binary.LittleEndian.PutUint16(header[20:22], 1)
	binary.LittleEndian.PutUint16(header[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(header[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(header[28:32], byteRate)
	binary.LittleEndian.PutUint16(header[32:34], blockAlign)
	binary.LittleEndian.PutUint16(header[34:36], 16)
	copy(header[36:40], "data")
	binary.LittleEndian.PutUint32(header[40:44], dataBytes)
	return header
}

func (a *AVDTPState) closeDecodedCapture() {
	if a.pcmCapture == nil {
		return
	}
	header := decodedWAVHeader(a.pcmCaptureRate, a.pcmCaptureChannels, a.pcmCaptureBytes)
	if _, err := a.pcmCapture.WriteAt(header, 0); err != nil {
		a.logf("cannot finalize decoded PCM WAV: %v", err)
	}
	if err := a.pcmCapture.Close(); err != nil {
		a.logf("cannot close decoded PCM WAV: %v", err)
	}
	a.pcmCapture = nil
	a.pcmCaptureRate, a.pcmCaptureChannels, a.pcmCaptureBytes = 0, 0, 0
}
func (a *AVDTPState) handleMedia(data []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.streaming {
		return
	}
	if a.bytes == 0 && a.conn.Accessory.CableIndex > 0 {
		log.Printf("Cable AVDTP[%s] first media packet bytes=%d", a.conn.Accessory.Name, len(data))
	}
	a.bytes += uint64(len(data))
	a.mediaPackets++
	if a.conn.Accessory.CableIndex > 0 && a.mediaPackets%100 == 0 {
		log.Printf("Cable AVDTP[%s] media packets=%d bytes=%d", a.conn.Accessory.Name, a.mediaPackets, a.bytes)
	}
	if a.capture != nil {
		var l [4]byte
		binary.LittleEndian.PutUint32(l[:], uint32(len(data)))
		_, _ = a.capture.Write(l[:])
		_, _ = a.capture.Write(data)
	}
	payload, ok := rtpSBCPayload(data)
	if !ok || len(payload) < 1 {
		a.mediaDecodeErrors++
		if a.conn.Accessory.CableIndex > 0 && a.mediaDecodeErrors <= 5 {
			log.Printf("Cable A2DP[%s] invalid RTP packet=%d length=%d header=% X", a.conn.Accessory.Name, a.mediaPackets, len(data), data[:min(len(data), 16)])
		}
		return
	}
	packetHeader := payload[0]
	fragmented := packetHeader&0x80 != 0
	if fragmented {
		start, end := packetHeader&0x40 != 0, packetHeader&0x20 != 0
		if start {
			a.fragment = append(a.fragment[:0], payload[1:]...)
			a.fragmenting = true
		} else if a.fragmenting {
			a.fragment = append(a.fragment, payload[1:]...)
		} else {
			return
		}
		if len(a.fragment) > 4096 {
			a.logf("dropping oversized fragmented SBC payload")
			a.fragment = a.fragment[:0]
			a.fragmenting = false
			return
		}
		if !end {
			return
		}
		a.fragmenting = false
		payload = append([]byte(nil), a.fragment...)
		a.fragment = a.fragment[:0]
	} else {
		a.fragment = a.fragment[:0]
		a.fragmenting = false
		payload = payload[1:]
	}
	frameCount := int(packetHeader & 0x0f)
	if fragmented {
		frameCount = 1
	}
	for frame := 0; frame < frameCount && len(payload) >= 4; frame++ {
		decoded, err := a.decoder.Decode(payload)
		if err != nil {
			a.mediaDecodeErrors++
			if a.conn.Accessory.CableIndex > 0 && a.mediaDecodeErrors <= 5 {
				log.Printf("Cable A2DP[%s] SBC decode failed packet=%d frame=%d remaining=%d header=% X error=%v", a.conn.Accessory.Name, a.mediaPackets, frame, len(payload), payload[:min(len(payload), 12)], err)
			} else {
				a.logf("SBC frame decode failed: %v", err)
			}
			return
		}
		a.decodedFrames++
		if a.audioOutput != nil {
			a.audioOutput.WritePCM(decoded.PCM, decoded.Rate, decoded.Channels)
		}
		a.writeDecodedCapture(decoded.Rate, decoded.Channels, decoded.PCM)
		payload = payload[decoded.Bytes:]
	}
}

func rtpSBCPayload(packet []byte) ([]byte, bool) {
	if len(packet) < 13 || packet[0]>>6 != 2 {
		return nil, false
	}
	cc := int(packet[0] & 0x0f)
	offset := 12 + cc*4
	if len(packet) < offset+1 {
		return nil, false
	}
	if packet[0]&0x10 != 0 {
		if len(packet) < offset+4 {
			return nil, false
		}
		words := int(binary.BigEndian.Uint16(packet[offset+2 : offset+4]))
		offset += 4 + words*4
	}
	end := len(packet)
	if packet[0]&0x20 != 0 {
		padding := int(packet[len(packet)-1])
		if padding == 0 || padding > end-offset {
			return nil, false
		}
		end -= padding
	}
	if offset >= end {
		return nil, false
	}
	return packet[offset:end], true
}
