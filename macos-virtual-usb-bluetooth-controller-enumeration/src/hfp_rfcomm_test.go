package main

import (
	"bytes"
	"strconv"
	"testing"

	"github.com/tarekwasfy01/macos-virtual-usb-bluetooth-controller-enumeration/src/sbcdecode"
)

func expectedHFPFeatureCommand() []byte {
	if sbcdecode.MSBCAvailable {
		return []byte("AT+BRSF=128\r")
	}
	return []byte("AT+BRSF=0\r")
}

func TestHFPServiceLevelInitializationAdvertisesAndUsesSupportedFeatures(t *testing.T) {
	var sent [][]byte
	connection := &BTConnection{Accessory: Accessory{Name: "HFP test"}}
	rfcomm := NewRFCOMMState(connection, false, func(_ *L2CAPChannel, data []byte) {
		sent = append(sent, append([]byte(nil), data...))
	})
	channel := &L2CAPChannel{}
	rfcomm.beginHFP(channel, 1)
	if len(sent) != 1 || !bytes.Contains(sent[0], expectedHFPFeatureCommand()) {
		t.Fatalf("initial HF feature declaration = %q, want %q", sent, expectedHFPFeatureCommand())
	}

	// Split the AG's feature response across RFCOMM frames to exercise buffering.
	rfcomm.handleAT(channel, 1, []byte("+BRSF: 1024\r\nO"))
	if len(sent) != 1 {
		t.Fatal("partial OK response advanced the HFP state machine")
	}
	rfcomm.handleAT(channel, 1, []byte("K\r\n"))
	wantCommands := []string{"AT+CIND=?\r"}
	if len(sent) != 2 || !bytes.Contains(sent[1], []byte(wantCommands[0])) {
		t.Fatalf("after BRSF response sent %q, want %q", sent, wantCommands[0])
	}

	rfcomm.handleAT(channel, 1, []byte("+CIND: (\"service\",(0,1)),(\"call\",(0,1))\r\nOK\r\n"))
	if len(sent) != 3 || !bytes.Contains(sent[2], []byte("AT+CIND?\r")) {
		t.Fatalf("after CIND test sent %q, want AT+CIND?", sent)
	}
	rfcomm.handleAT(channel, 1, []byte("+CIND: 1,0\r\nOK\r\n"))
	if len(sent) != 4 || !bytes.Contains(sent[3], []byte("AT+CMER=3,0,0,1\r")) {
		t.Fatalf("after CIND read sent %q, want AT+CMER", sent)
	}
	rfcomm.handleAT(channel, 1, []byte("OK\r\n"))
	if rfcomm.stage != 4 || len(sent) != 4 {
		t.Fatalf("CMER completion left stage=%d and sent %d commands; want completed stage 4", rfcomm.stage, len(sent))
	}
	for _, command := range [][]byte{
		[]byte("AT+BAC="), []byte("AT+CHLD="), []byte("AT+BIND="),
	} {
		for _, frame := range sent {
			if bytes.Contains(frame, command) {
				t.Fatalf("advertised unsupported optional HFP command %q", command)
			}
		}
	}
}

func TestHFPCodecNegotiationIsConditionalOnAGFeatureBit(t *testing.T) {
	for _, tc := range []struct {
		name string
		ag   uint32
		want string
	}{
		{"AG without codec negotiation", 0, "AT+CIND=?\r"},
		{"AG with codec negotiation", 1 << 9, "AT+BAC=1,2\r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent [][]byte
			r := NewRFCOMMState(&BTConnection{Accessory: Accessory{Name: tc.name}}, false, func(_ *L2CAPChannel, b []byte) { sent = append(sent, append([]byte(nil), b...)) })
			r.hfFeatures = 1 << 7
			ch := &L2CAPChannel{}
			r.stage = 0
			r.handleATLine(ch, 1, "+BRSF: "+strconv.FormatUint(uint64(tc.ag), 10))
			r.handleATLine(ch, 1, "OK")
			if len(sent) != 1 || !bytes.Contains(sent[0], []byte(tc.want)) {
				t.Fatalf("next command=%q want %q", sent, tc.want)
			}
		})
	}
}

func TestHFPBCSConfirmsOnlyAdvertisedCodecs(t *testing.T) {
	var sent [][]byte
	r := NewRFCOMMState(&BTConnection{Accessory: Accessory{Name: "codec test"}}, false, func(_ *L2CAPChannel, b []byte) { sent = append(sent, append([]byte(nil), b...)) })
	r.codecNegotiation = true
	r.availableCodecs = map[byte]bool{1: true, 2: true}
	r.slcEstablished = true
	ch := &L2CAPChannel{}
	r.handleATLine(ch, 1, "+BCS: 2")
	if r.selectedCodec != 2 || !r.waitingCodecConfirmation || len(sent) != 1 || !bytes.Contains(sent[0], []byte("AT+BCS=2\r")) {
		t.Fatalf("mSBC selection state=%d waiting=%t command=%q", r.selectedCodec, r.waitingCodecConfirmation, sent)
	}
	r.handleATLine(ch, 1, "+BCS: 3")
	if len(sent) != 2 || !bytes.Contains(sent[1], []byte("ERROR\r")) {
		t.Fatalf("unsupported codec response=%q", sent[1:])
	}
}

func TestHFPAGCallIndicatorMarksAudioRequest(t *testing.T) {
	rfcomm := NewRFCOMMState(&BTConnection{Accessory: Accessory{Name: "HFP indicator test"}}, false, func(_ *L2CAPChannel, _ []byte) {})
	rfcomm.handleATLine(&L2CAPChannel{}, 1, "+CIEV: 2,1")
	if !rfcomm.audioRequested {
		t.Fatal("call indicator did not mark the HFP audio request")
	}
	if got := rfcomm.indicators[2]; got != 1 {
		t.Fatalf("call indicator value=%d, want 1", got)
	}
}
