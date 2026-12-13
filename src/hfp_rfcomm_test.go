package main

import (
	"bytes"
	"testing"
)

func TestHFPServiceLevelInitializationAdvertisesAndUsesSupportedFeatures(t *testing.T) {
	var sent [][]byte
	connection := &BTConnection{Accessory: Accessory{Name: "HFP test"}}
	rfcomm := NewRFCOMMState(connection, false, func(_ *L2CAPChannel, data []byte) {
		sent = append(sent, append([]byte(nil), data...))
	})
	channel := &L2CAPChannel{}
	rfcomm.beginHFP(channel, 1)
	if len(sent) != 1 || !bytes.Contains(sent[0], []byte("AT+BRSF=0\r")) {
		t.Fatalf("initial HF feature declaration = %q, want conservative BRSF=0", sent)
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
