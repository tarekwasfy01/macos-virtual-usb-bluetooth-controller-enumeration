package main

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var packetLoggerHexTail = regexp.MustCompile(`((?:[0-9A-Fa-f]{2} ){2,}[0-9A-Fa-f]{2})\s*$`)

type capturedHCICommand struct {
	packet []byte
	index  int
}

func captureHCIWirePacket(line string) []byte {
	match := packetLoggerHexTail.FindStringSubmatch(line)
	if len(match) != 2 {
		return nil
	}
	fields := strings.Fields(match[1])
	packet := make([]byte, len(fields))
	for i, field := range fields {
		parsed, err := strconv.ParseUint(field, 16, 8)
		if err != nil {
			return nil
		}
		packet[i] = byte(parsed)
	}
	return packet
}

func commandOpcodeFromEvent(packet []byte) (uint16, bool) {
	if len(packet) >= 6 && packet[0] == 0x0E && int(packet[1]) == len(packet)-2 {
		return uint16(packet[3]) | uint16(packet[4])<<8, true
	}
	if len(packet) == 7 && packet[0] == 0x0F {
		return uint16(packet[4]) | uint16(packet[5])<<8, true
	}
	return 0, false
}

func sameHCIResponseIgnoringCredits(want, actual []byte) bool {
	if len(want) != len(actual) || len(want) < 3 || want[0] != actual[0] {
		return false
	}
	if want[0] != 0x0E && want[0] != 0x0F {
		return bytes.Equal(want, actual)
	}
	copyWant := append([]byte(nil), want...)
	copyActual := append([]byte(nil), actual...)
	if copyWant[0] == 0x0E {
		copyWant[2], copyActual[2] = 0, 0 // Num_HCI_Command_Packets is runtime credit state.
	} else {
		copyWant[2], copyActual[2] = 0, 0 // Command Status command-credit field.
	}
	return bytes.Equal(copyWant, copyActual)
}

func redactHCIEvent(opcode uint16, packet []byte) string {
	copyPacket := append([]byte(nil), packet...)
	if opcode == 0x1009 && len(copyPacket) >= 12 {
		for i := 6; i < 12; i++ {
			copyPacket[i] = 0
		}
		return fmt.Sprintf("% X (BD_ADDR redacted)", copyPacket)
	}
	return fmt.Sprintf("% X", copyPacket)
}

// TestReplayCapturedBuiltinHCIResponses compares the Intel profile's emitted
// events with one local PacketLogger capture. Set VCOM_HCI_CAPTURE to a
// PacketLogger text export to run it; otherwise it is skipped.
func TestReplayCapturedBuiltinHCIResponses(t *testing.T) {
	capturePath := os.Getenv("VCOM_HCI_CAPTURE")
	if capturePath == "" {
		t.Skip("set VCOM_HCI_CAPTURE to a local PacketLogger text export")
	}
	contents, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("read PacketLogger export: %v", err)
	}
	lines := strings.Split(string(contents), "\n")
	var simulated [][]byte
	h := NewHCIController("02:00:00:BA:00:11", "Intel replay", t.TempDir(), false, nil,
		func(packet []byte) { simulated = append(simulated, append([]byte(nil), packet...)) }, nil, nil)
	h.SetIntelTestProfile(true)

	pending := make(map[uint16][]capturedHCICommand)
	commandCount, matched, unmatchedResponses := 0, 0, 0
	creditMismatches := 0
	var mismatches []string
	for _, line := range lines {
		if strings.Contains(line, "HCI Command") {
			packet := captureHCIWirePacket(line)
			if len(packet) < 3 || int(packet[2]) != len(packet)-3 {
				continue
			}
			start := len(simulated)
			h.HandleCommand(packet)
			commandCount++
			for _, response := range simulated[start:] {
				responseOpcode, ok := commandOpcodeFromEvent(response)
				if ok {
					pending[responseOpcode] = append(pending[responseOpcode], capturedHCICommand{
						packet: response, index: commandCount,
					})
				}
			}
			continue
		}
		if !strings.Contains(line, "HCI Event") {
			continue
		}
		actual := captureHCIWirePacket(line)
		opcode, isCommandResponse := commandOpcodeFromEvent(actual)
		if !isCommandResponse {
			continue
		}
		queue := pending[opcode]
		if len(queue) == 0 {
			unmatchedResponses++
			continue
		}
		want := queue[0]
		pending[opcode] = queue[1:]
		matched++
		if !bytes.Equal(want.packet, actual) && sameHCIResponseIgnoringCredits(want.packet, actual) {
			creditMismatches++
			wantCredits, actualCredits := want.packet[2], actual[2]
			t.Logf("dynamic command credits differ: command#%d opcode=0x%04X simulated=%d captured=%d",
				want.index, opcode, wantCredits, actualCredits)
		} else if !bytes.Equal(want.packet, actual) {
			mismatches = append(mismatches, fmt.Sprintf(
				"command#%d opcode=0x%04X simulated=%s captured=%s",
				want.index, opcode, redactHCIEvent(opcode, want.packet), redactHCIEvent(opcode, actual)))
		}
	}

	t.Logf("PacketLogger replay: commands=%d matched_responses=%d unmatched_captured_responses=%d payload_mismatches=%d dynamic_credit_mismatches=%d",
		commandCount, matched, unmatchedResponses, len(mismatches), creditMismatches)
	for _, mismatch := range mismatches {
		t.Log(mismatch)
	}
	for opcode, queue := range pending {
		if len(queue) != 0 {
			t.Logf("unmatched simulated responses for opcode 0x%04X: %d", opcode, len(queue))
		}
	}
	if matched == 0 {
		t.Fatal("no captured Command Complete/Status events could be paired with emulator responses")
	}
	if len(mismatches) != 0 {
		t.Fatalf("Intel emulator response bytes differ from PacketLogger on %d command(s)", len(mismatches))
	}
}
