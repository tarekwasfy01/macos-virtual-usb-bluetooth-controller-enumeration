package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// runSCOUSBIPSmoke exercises the server over a real localhost TCP USB/IP
// connection. It deliberately does not create IOUSBHostControllerInterface,
// so it can validate the USB/IP audio bytes without the restricted HCI
// entitlement. The generated WAV is the exact PCM payload received by the
// client after HCI Bulk Serialization framing is removed.
func runSCOUSBIPSmoke(output string, play, captureMic, micTestTone bool, micHelper string) error {
	if play && runtime.GOOS != "darwin" {
		return errors.New("--sco-play is only available on macOS")
	}
	server := NewUSBIPServer("127.0.0.1:0", filepath.Join(output, "usbip-server"), false)
	accessory := NewAccessory("02:00:00:CA:00:21", "USB/IP Audio Smoke Test", 1)
	server.SetAccessories([]Accessory{accessory})
	server.SetSCOTestTone(true)
	done := make(chan error, 1)
	go func() { done <- server.Run() }()
	serverDone := false
	defer func() {
		_ = server.Stop()
		if !serverDone {
			<-done
		}
	}()

	deadline := time.Now().Add(2 * time.Second)
	var address net.Addr
	for time.Now().Before(deadline) {
		if server.Running() {
			server.mu.Lock()
			if server.listener != nil {
				address = server.listener.Addr()
			}
			server.mu.Unlock()
			if address != nil {
				break
			}
		}
		select {
		case err := <-done:
			serverDone = true
			return fmt.Errorf("start local USB/IP server: %w", err)
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}
	if address == nil {
		return errors.New("local USB/IP server did not start listening")
	}
	if err := runSCOUSBIPClient(address.String(), "1-1", accessory.Address, output, play, !captureMic && !micTestTone, captureMic, micTestTone, micHelper); err != nil {
		return err
	}
	if micTestTone || !captureMic {
		path := filepath.Join(output, "usbip-server", "Cable-1", scoWAVName)
		wav, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read server-side SCO uplink recording: %w", err)
		}
		if len(wav) < 44 || !bytes.Equal(wav[:4], []byte("RIFF")) || !bytes.Equal(wav[8:12], []byte("WAVE")) || (len(wav)-44)%2 != 0 {
			return fmt.Errorf("server-side SCO uplink WAV has an invalid PCM header or sample payload")
		}
		samples := make([]int16, (len(wav)-44)/2)
		for i := range samples {
			samples[i] = int16(binary.LittleEndian.Uint16(wav[44+i*2 : 46+i*2]))
		}
		frequency := measureSCOPitch(samples)
		if len(samples) < 1_000 || frequency < 350 || frequency > 530 {
			return fmt.Errorf("server-side converted SCO test signal failed validation: %d samples, %.1f Hz", len(samples), frequency)
		}
		fmt.Printf("Server-side SCO PCM PASS: %d samples at %.1f Hz\n", len(samples), frequency)
	}
	return nil
}

func runSCOUSBIPClient(serverAddress, busID, peerAddress, output string, play, sendTestTone, captureMic, micTestTone bool, micHelper string) error {
	if play && runtime.GOOS != "darwin" {
		return errors.New("--sco-play is only available on macOS")
	}
	if captureMic && runtime.GOOS != "darwin" {
		return errors.New("--sco-capture-mic requires macOS CoreAudio")
	}
	if captureMic && micTestTone {
		return errors.New("choose either microphone capture or the helper test tone")
	}
	if (captureMic || micTestTone) && sendTestTone {
		return errors.New("choose either --sco-send-test-tone or a microphone stream")
	}
	peerLE, err := parseBDAddr(peerAddress)
	if err != nil {
		return fmt.Errorf("invalid SCO peer Bluetooth address: %w", err)
	}
	conn, err := net.DialTimeout("tcp", serverAddress, 3*time.Second)
	if err != nil {
		return fmt.Errorf("connect USB/IP server %s: %w", serverAddress, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	deviceID, err := importUSBIPDevice(conn, busID)
	if err != nil {
		return err
	}
	var sequence uint32
	transfer := func(endpoint, direction uint32, setup [8]byte, payload []byte, length uint32) ([]byte, error) {
		sequence++
		request := make([]byte, 48+len(payload))
		binary.BigEndian.PutUint32(request[0:4], usbipCmdSubmit)
		binary.BigEndian.PutUint32(request[4:8], sequence)
		binary.BigEndian.PutUint32(request[8:12], deviceID)
		binary.BigEndian.PutUint32(request[12:16], direction)
		binary.BigEndian.PutUint32(request[16:20], endpoint)
		binary.BigEndian.PutUint32(request[24:28], length)
		binary.BigEndian.PutUint32(request[32:36], 0xffffffff)
		copy(request[40:48], setup[:])
		copy(request[48:], payload)
		if err := writeAll(conn, request); err != nil {
			return nil, fmt.Errorf("write USB/IP SUBMIT %d: %w", sequence, err)
		}
		reply := make([]byte, 48)
		if _, err := io.ReadFull(conn, reply); err != nil {
			return nil, fmt.Errorf("read USB/IP RET_SUBMIT %d: %w", sequence, err)
		}
		if binary.BigEndian.Uint32(reply[0:4]) != usbipRetSubmit || binary.BigEndian.Uint32(reply[4:8]) != sequence {
			return nil, fmt.Errorf("unexpected USB/IP reply for sequence %d: % X", sequence, reply[:24])
		}
		status := int32(binary.BigEndian.Uint32(reply[20:24]))
		if status != 0 {
			return nil, fmt.Errorf("USB/IP SUBMIT %d returned status %d", sequence, status)
		}
		actual := binary.BigEndian.Uint32(reply[24:28])
		if actual > length && direction == usbipDirIn {
			return nil, fmt.Errorf("USB/IP SUBMIT %d returned %d bytes for %d-byte buffer", sequence, actual, length)
		}
		data := make([]byte, actual)
		if direction == usbipDirIn && actual > 0 {
			if _, err := io.ReadFull(conn, data); err != nil {
				return nil, fmt.Errorf("read USB/IP data for sequence %d: %w", sequence, err)
			}
		}
		return data, nil
	}

	setConfiguration := [8]byte{0x00, 0x09, 0x01, 0, 0, 0, 0, 0}
	if _, err := transfer(0, usbipDirOut, setConfiguration, nil, 0); err != nil {
		return fmt.Errorf("set USB configuration: %w", err)
	}
	setBulkSerialization := [8]byte{0x01, 0x0b, 0x01, 0, 0, 0, 0, 0}
	if _, err := transfer(0, usbipDirOut, setBulkSerialization, nil, 0); err != nil {
		return fmt.Errorf("select USB Bulk Serialization: %w", err)
	}

	sendHCI := func(packet []byte) error {
		framed := append([]byte{0x01}, packet...)
		if _, err := transfer(2, usbipDirOut, [8]byte{}, framed, uint32(len(framed))); err != nil {
			return fmt.Errorf("send HCI command: %w", err)
		}
		return nil
	}
	readHCI := func() ([]byte, error) {
		return transfer(2, usbipDirIn, [8]byte{}, nil, 512)
	}
	readEvent := func(eventCode byte, opcode uint16) ([]byte, error) {
		for i := 0; i < 12; i++ {
			packet, err := readHCI()
			if err != nil {
				return nil, err
			}
			if len(packet) < 3 || packet[0] != 0x04 || int(packet[2]) != len(packet)-3 {
				return nil, fmt.Errorf("invalid HCI event packet: % X", packet)
			}
			log.Printf("USB/IP audio smoke HCI event: % X", packet)
			if packet[1] != eventCode {
				continue
			}
			if eventCode == 0x0f {
				// Command Status fields are status, num command packets, opcode.
				if len(packet) < 7 || binary.LittleEndian.Uint16(packet[5:7]) != opcode {
					continue
				}
			}
			if eventCode == 0x0e {
				// Command Complete fields are num command packets, opcode, status.
				if len(packet) < 7 || binary.LittleEndian.Uint16(packet[4:6]) != opcode {
					continue
				}
			}
			return packet, nil
		}
		return nil, fmt.Errorf("HCI event 0x%02x for opcode 0x%04x was not received", eventCode, opcode)
	}

	if err := sendHCI([]byte{0x03, 0x0c, 0x00}); err != nil {
		return err
	}
	resetComplete, err := readEvent(0x0e, 0x0c03)
	if err != nil {
		return fmt.Errorf("HCI Reset: %w", err)
	}
	if len(resetComplete) < 7 || resetComplete[len(resetComplete)-1] != 0 {
		return fmt.Errorf("HCI Reset failed: completion=% X", resetComplete)
	}
	createConnection := []byte{0x05, 0x04, 13}
	createConnection = append(createConnection, peerLE[:]...)
	createConnection = append(createConnection, 0, 0, 0, 0, 0, 0, 0)
	if err := sendHCI(createConnection); err != nil {
		return err
	}
	status, err := readEvent(0x0f, 0x0405)
	if err != nil || len(status) < 5 || status[3] != 0 {
		return fmt.Errorf("HCI Create Connection was rejected: event=% X err=%v", status, err)
	}
	connectionComplete, err := readEvent(0x03, 0)
	if err != nil {
		return fmt.Errorf("HCI ACL connection: %w", err)
	}
	if len(connectionComplete) != 14 || connectionComplete[3] != 0 {
		return fmt.Errorf("HCI ACL connection returned an invalid completion event: % X", connectionComplete)
	}
	aclHandle := binary.LittleEndian.Uint16(connectionComplete[4:6]) & 0x0fff
	if aclHandle == 0 {
		return fmt.Errorf("HCI ACL connection returned invalid handle: % X", connectionComplete)
	}
	if err := runUSBIPHFPServiceLevelSmoke(transfer, readHCI, aclHandle); err != nil {
		return fmt.Errorf("HFP service-level setup over Bulk Serialization: %w", err)
	}
	fmt.Println("USB/IP HFP service-level PASS: RFCOMM and AT handshake completed over bulk")
	setupSync := []byte{0x28, 0x04, 17, 0x0b, 0x00,
		0x40, 0x1f, 0x00, 0x00, 0x40, 0x1f, 0x00, 0x00,
		12, 0x00, 0x60, 0x00, 0x02, 0x08, 0x00}
	binary.LittleEndian.PutUint16(setupSync[3:5], aclHandle)
	if err := sendHCI(setupSync); err != nil {
		return err
	}
	status, err = readEvent(0x0f, 0x0428)
	if err != nil {
		return fmt.Errorf("HCI Setup Synchronous Connection status: %w", err)
	}
	if len(status) < 5 || status[3] != 0 {
		return fmt.Errorf("HCI Setup Synchronous Connection was rejected: event=% X", status)
	}
	syncComplete, err := readEvent(0x2c, 0)
	if err != nil {
		return fmt.Errorf("HCI synchronous connection: %w", err)
	}
	if len(syncComplete) != 20 || syncComplete[3] != 0 {
		return fmt.Errorf("HCI synchronous connection returned an invalid completion event: % X", syncComplete)
	}
	readSCOPacket := func() ([]byte, error) {
		for i := 0; i < 32; i++ {
			packet, err := readHCI()
			if err != nil {
				return nil, err
			}
			if len(packet) == 0 {
				return nil, errors.New("empty HCI packet while waiting for SCO audio")
			}
			if packet[0] == 0x04 {
				if len(packet) < 3 || int(packet[2]) != len(packet)-3 {
					return nil, fmt.Errorf("malformed asynchronous HCI event during SCO receive: % X", packet)
				}
				log.Printf("USB/IP audio smoke skipped asynchronous HCI event during SCO receive: % X", packet)
				continue
			}
			if packet[0] != 0x03 {
				return nil, fmt.Errorf("unexpected HCI packet type 0x%02X while waiting for SCO audio: % X", packet[0], packet)
			}
			return packet, nil
		}
		return nil, errors.New("too many asynchronous HCI events while waiting for SCO audio")
	}

	const packetCount = 80
	samples := make([]int16, 0, packetCount*30)
	for i := 0; i < packetCount; i++ {
		packet, err := readSCOPacket()
		if err != nil {
			return fmt.Errorf("receive SCO audio packet %d/%d: %w", i+1, packetCount, err)
		}
		if len(packet) != 64 || packet[0] != 0x03 || int(packet[3]) != len(packet)-4 || packet[3] != 60 {
			return fmt.Errorf("SCO packet %d has invalid Bulk Serialization framing: % X", i+1, packet)
		}
		pcm, err := decodeSCOPCM(packet[4:], 0x0060)
		if err != nil || len(pcm) != 30 {
			return fmt.Errorf("SCO packet %d PCM decode failed: samples=%d err=%v", i+1, len(pcm), err)
		}
		samples = append(samples, pcm...)
	}
	frequency := measureSCOPitch(samples)
	if frequency < 350 || frequency > 530 {
		return fmt.Errorf("received PCM tone frequency %.1f Hz is outside the expected 350–530 Hz range", frequency)
	}
	capture, err := newSCOWAVCapture(output, 1)
	if err != nil {
		return fmt.Errorf("create SCO playback WAV: %w", err)
	}
	if err := capture.write(samples); err != nil {
		_ = capture.close()
		return fmt.Errorf("write SCO playback WAV: %w", err)
	}
	if err := capture.close(); err != nil {
		return fmt.Errorf("finish SCO playback WAV: %w", err)
	}
	wavPath := filepath.Join(output, "Cable-1", scoWAVName)
	fmt.Printf("USB/IP SCO audio PASS: 80 packets, %d PCM samples, %.1f Hz\nWAV: %s\n", len(samples), frequency, wavPath)
	if play {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		fmt.Println("Playing the received USB/IP audio with afplay…")
		if err := exec.CommandContext(ctx, "afplay", wavPath).Run(); err != nil {
			return fmt.Errorf("play captured audio with afplay: %w", err)
		}
		fmt.Println("Playback finished.")
	}
	if sendTestTone {
		handle := binary.LittleEndian.Uint16(syncComplete[4:6]) & 0x0fff
		for i := 0; i < packetCount; i++ {
			pcmPacket := makePCMSCOTestPacket(handle, i*30)
			framed := append([]byte{0x03}, pcmPacket...)
			if _, err := transfer(2, usbipDirOut, [8]byte{}, framed, uint32(len(framed))); err != nil {
				return fmt.Errorf("send outbound SCO PCM packet %d/%d: %w", i+1, packetCount, err)
			}
			if i == 0 {
				fmt.Println("Remote USB/IP server accepted the first outbound SCO PCM packet.")
			}
			time.Sleep(3750 * time.Microsecond)
		}
		fmt.Printf("USB/IP reverse SCO audio PASS: %d PCM packets sent to the radio\n", packetCount)
	}
	if captureMic || micTestTone {
		if runtime.GOOS != "darwin" {
			return errors.New("the SCO microphone helper requires macOS")
		}
		if micHelper == "" {
			micHelper = filepath.Join(".mac-toolchain", "SCO-Microphone-Capture.app", "Contents", "MacOS", "SCO-Microphone-Capture")
		}
		if _, err := os.Stat(micHelper); err != nil {
			return fmt.Errorf("microphone helper not found at %q; build it with tools/Build-SCO-Microphone-Capture.sh or pass --sco-mic-helper: %w", micHelper, err)
		}
		command := exec.Command(micHelper)
		if micTestTone {
			command.Args = append(command.Args, "--converter-tone")
		}
		pcmReader, err := command.StdoutPipe()
		if err != nil {
			return fmt.Errorf("open microphone helper output: %w", err)
		}
		command.Stderr = os.Stderr
		if err := command.Start(); err != nil {
			return fmt.Errorf("start microphone helper: %w", err)
		}
		defer func() {
			if command.Process != nil {
				_ = command.Process.Kill()
			}
			_ = command.Wait()
		}()
		fmt.Println("Streaming 8 kHz mono microphone PCM to the remote radio over USB/IP SCO…")
		handle := binary.LittleEndian.Uint16(syncComplete[4:6]) & 0x0fff
		nextPacket := time.Now()
		for i := 0; i < packetCount; i++ {
			pcm := make([]byte, 60)
			if _, err := io.ReadFull(pcmReader, pcm); err != nil {
				return fmt.Errorf("read microphone PCM packet %d/%d: %w", i+1, packetCount, err)
			}
			packet := make([]byte, 4+len(pcm))
			packet[0] = 0x03 // USB Bulk Serialization: synchronous HCI data.
			binary.LittleEndian.PutUint16(packet[1:3], handle)
			packet[3] = byte(len(pcm))
			copy(packet[4:], pcm)
			if _, err := transfer(2, usbipDirOut, [8]byte{}, packet, uint32(len(packet))); err != nil {
				return fmt.Errorf("send microphone SCO PCM packet %d/%d: %w", i+1, packetCount, err)
			}
			nextPacket = nextPacket.Add(3750 * time.Microsecond)
			if delay := time.Until(nextPacket); delay > 0 {
				time.Sleep(delay)
			}
		}
		if micTestTone {
			fmt.Printf("USB/IP microphone-path PASS: %d generated 440 Hz PCM packets sent\n", packetCount)
		} else {
			fmt.Printf("USB/IP microphone capture PASS: %d live PCM packets sent to the radio\n", packetCount)
		}
	}
	return nil
}

func runUSBIPHFPServiceLevelSmoke(
	transfer func(uint32, uint32, [8]byte, []byte, uint32) ([]byte, error),
	readHCI func() ([]byte, error),
	aclHandle uint16,
) error {
	sendACL := func(cid uint16, payload []byte) error {
		l2cap := make([]byte, 4+len(payload))
		binary.LittleEndian.PutUint16(l2cap[0:2], uint16(len(payload)))
		binary.LittleEndian.PutUint16(l2cap[2:4], cid)
		copy(l2cap[4:], payload)
		acl := make([]byte, 4+len(l2cap))
		binary.LittleEndian.PutUint16(acl[0:2], aclHandle|0x2000)
		binary.LittleEndian.PutUint16(acl[2:4], uint16(len(l2cap)))
		copy(acl[4:], l2cap)
		framed := append([]byte{0x02}, acl...)
		if _, err := transfer(2, usbipDirOut, [8]byte{}, framed, uint32(len(framed))); err != nil {
			return fmt.Errorf("send ACL/L2CAP CID 0x%04X: %w", cid, err)
		}
		return nil
	}
	readACL := func(cid uint16) ([]byte, error) {
		for i := 0; i < 32; i++ {
			packet, err := readHCI()
			if err != nil {
				return nil, err
			}
			if len(packet) < 9 || packet[0] != 0x02 {
				continue
			}
			l2cap := packet[5:]
			if binary.LittleEndian.Uint16(l2cap[2:4]) != cid {
				continue
			}
			length := int(binary.LittleEndian.Uint16(l2cap[:2]))
			if length > len(l2cap)-4 {
				return nil, fmt.Errorf("truncated L2CAP packet: % X", packet)
			}
			return append([]byte(nil), l2cap[4:4+length]...), nil
		}
		return nil, fmt.Errorf("timed out waiting for L2CAP CID 0x%04X", cid)
	}
	readContains := func(cid uint16, want []byte, stage string) error {
		for i := 0; i < 24; i++ {
			packet, err := readACL(cid)
			if err != nil {
				return fmt.Errorf("%s: %w", stage, err)
			}
			if bytes.Contains(packet, want) {
				return nil
			}
		}
		return fmt.Errorf("%s: expected bytes % X were not observed", stage, want)
	}
	const hostCID = 0x0041
	if err := sendACL(l2capCIDSignaling, sigPacket(0x02, 0x31, []byte{0x03, 0x00, 0x41, 0x00})); err != nil {
		return fmt.Errorf("open RFCOMM L2CAP channel: %w", err)
	}
	connectionResponse, err := readACL(l2capCIDSignaling)
	if err != nil {
		return fmt.Errorf("read RFCOMM L2CAP connection response: %w", err)
	}
	if len(connectionResponse) < 12 || connectionResponse[0] != 0x03 || binary.LittleEndian.Uint16(connectionResponse[6:8]) != hostCID || binary.LittleEndian.Uint16(connectionResponse[8:10]) != 0 || binary.LittleEndian.Uint16(connectionResponse[10:12]) != 0 {
		return fmt.Errorf("RFCOMM L2CAP connection rejected: % X", connectionResponse)
	}
	remoteCID := binary.LittleEndian.Uint16(connectionResponse[4:6])
	configRequest, err := readACL(l2capCIDSignaling)
	if err != nil {
		return fmt.Errorf("read RFCOMM L2CAP configuration request: %w", err)
	}
	if len(configRequest) < 8 || configRequest[0] != 0x04 || binary.LittleEndian.Uint16(configRequest[4:6]) != hostCID {
		return fmt.Errorf("invalid RFCOMM L2CAP configuration request: % X", configRequest)
	}
	response := make([]byte, 6)
	binary.LittleEndian.PutUint16(response[0:2], remoteCID)
	if err := sendACL(l2capCIDSignaling, sigPacket(0x05, configRequest[1], response)); err != nil {
		return fmt.Errorf("acknowledge RFCOMM L2CAP configuration: %w", err)
	}
	config := make([]byte, 4)
	binary.LittleEndian.PutUint16(config[0:2], remoteCID)
	if err := sendACL(l2capCIDSignaling, sigPacket(0x04, 0x32, config)); err != nil {
		return fmt.Errorf("configure RFCOMM L2CAP channel: %w", err)
	}
	configResponse, err := readACL(l2capCIDSignaling)
	if err != nil {
		return fmt.Errorf("read RFCOMM L2CAP configuration response: %w", err)
	}
	if len(configResponse) < 10 || configResponse[0] != 0x05 || binary.LittleEndian.Uint16(configResponse[4:6]) != hostCID || binary.LittleEndian.Uint16(configResponse[8:10]) != 0 {
		return fmt.Errorf("RFCOMM L2CAP configuration failed: % X", configResponse)
	}
	sendRFCOMM := func(frame []byte) error { return sendACL(remoteCID, frame) }
	if err := sendRFCOMM(rfcommFrameWithCR(0, 0x3f, nil, 1)); err != nil {
		return err
	}
	if err := readContains(hostCID, []byte{0x73}, "open RFCOMM control DLCI"); err != nil {
		return err
	}
	pn := []byte{0x83, 0x11, 3, 0xF0, 7, 0, 122, 0, 0, 7}
	if err := sendRFCOMM(rfcommFrameWithCR(0, 0xef, pn, 1)); err != nil {
		return err
	}
	if err := readContains(hostCID, []byte{0xef}, "negotiate RFCOMM credit parameters"); err != nil {
		return err
	}
	if err := sendRFCOMM(rfcommFrameWithCR(3, 0x3f, nil, 1)); err != nil {
		return err
	}
	if err := readContains(hostCID, []byte("AT+BRSF="), "receive HFP feature query"); err != nil {
		return err
	}
	for _, exchange := range []struct{ response, next string }{
		{"+BRSF: 0\r\nOK\r\n", "AT+CIND=?"},
		{"+CIND: (\"service\",(0,1)),(\"call\",(0,1)),(\"callsetup\",(0,3)),(\"battchg\",(0,5)),(\"signal\",(0,5)),(\"roam\",(0,1)),(\"callheld\",(0,2))\r\nOK\r\n", "AT+CIND?"},
		{"+CIND: 1,0,0,5,0,0,0\r\nOK\r\n", "AT+CMER=3,0,0,1"},
	} {
		if err := sendRFCOMM(rfcommFrameWithCR(3, 0xef, []byte(exchange.response), 1)); err != nil {
			return err
		}
		if err := readContains(hostCID, []byte(exchange.next), "wait for "+exchange.next+" after HFP response"); err != nil {
			return err
		}
	}
	return sendRFCOMM(rfcommFrameWithCR(3, 0xef, []byte("OK\r\n"), 1))
}

func importUSBIPDevice(conn net.Conn, busID string) (uint32, error) {
	request := make([]byte, 40)
	binary.BigEndian.PutUint16(request[0:2], usbipVersion)
	binary.BigEndian.PutUint16(request[2:4], opReqImport)
	copy(request[8:40], busID)
	if err := writeAll(conn, request); err != nil {
		return 0, fmt.Errorf("write USB/IP import request: %w", err)
	}
	reply := make([]byte, 8+312)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return 0, fmt.Errorf("read USB/IP import response: %w", err)
	}
	if binary.BigEndian.Uint16(reply[0:2]) != usbipVersion || binary.BigEndian.Uint16(reply[2:4]) != opRepImport {
		return 0, fmt.Errorf("unexpected USB/IP import response: % X", reply[:8])
	}
	if status := binary.BigEndian.Uint32(reply[4:8]); status != 0 {
		return 0, fmt.Errorf("USB/IP server rejected import of %s with status %d", busID, status)
	}
	if string(reply[8+256:8+256+len(busID)]) != busID {
		return 0, fmt.Errorf("USB/IP server imported unexpected bus ID %q", string(reply[8+256:8+288]))
	}
	busNum := binary.BigEndian.Uint32(reply[8+288 : 8+292])
	devNum := binary.BigEndian.Uint32(reply[8+292 : 8+296])
	if busNum == 0 || devNum == 0 {
		return 0, fmt.Errorf("USB/IP import returned invalid bus/device numbers %d/%d", busNum, devNum)
	}
	return busNum<<16 | devNum, nil
}

func measureSCOPitch(samples []int16) float64 {
	start := len(samples) / 6
	crossings := 0
	for i := start + 1; i < len(samples); i++ {
		if samples[i-1] <= 0 && samples[i] > 0 {
			crossings++
		}
	}
	if len(samples) <= start {
		return 0
	}
	return float64(crossings) / (float64(len(samples)-start) / float64(scoPCMRate))
}

func makePCMSCOTestPacket(handle uint16, firstSample int) []byte {
	const samplesPerPacket = 30
	packet := make([]byte, 3+samplesPerPacket*2)
	binary.LittleEndian.PutUint16(packet[:2], handle&0x0fff)
	packet[2] = samplesPerPacket * 2
	for i := 0; i < samplesPerPacket; i++ {
		phase := 2 * math.Pi * 440 * float64(firstSample+i) / float64(scoPCMRate)
		sample := int16(12000 * math.Sin(phase))
		binary.LittleEndian.PutUint16(packet[3+i*2:5+i*2], uint16(sample))
	}
	return packet
}
