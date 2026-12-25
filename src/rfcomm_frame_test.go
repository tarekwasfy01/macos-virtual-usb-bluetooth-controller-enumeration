package main

import (
	"bytes"
	"sync"
	"testing"
	"time"
)

func TestRFCOMMSABMWithPollGetsUAWithFinalBit(t *testing.T) {
	var sent [][]byte
	r := NewRFCOMMState(&BTConnection{Accessory: Accessory{Name: "test"}}, false,
		func(_ *L2CAPChannel, data []byte) { sent = append(sent, append([]byte(nil), data...)) })

	// Initiator SABM on DLCI 0 with P=1, followed by its FCS.
	r.Handle(&L2CAPChannel{}, []byte{0x03, 0x3F, 0x01, 0x1C})
	if len(sent) != 1 {
		t.Fatalf("got %d replies, want one UA", len(sent))
	}
	wantHeader := []byte{0x03, 0x73, 0x01}
	if !bytes.Equal(sent[0][:3], wantHeader) {
		t.Fatalf("UA header = % X, want % X", sent[0][:3], wantHeader)
	}
	if got, want := sent[0][3], rfcommFCS(wantHeader); got != want {
		t.Fatalf("UA FCS = 0x%02X, want 0x%02X", got, want)
	}
}

func TestRFCOMMResponderUIHUsesResponderAddressBit(t *testing.T) {
	frame := rfcommFrame(0, 0xEF, []byte{0x01, 0x01, 0x00})
	if frame[0] != 0x01 {
		t.Fatalf("responder UIH address = 0x%02X, want C/R=0 on DLCI 0", frame[0])
	}
	if got, want := frame[len(frame)-1], rfcommFCS(frame[:2]); got != want {
		t.Fatalf("UIH FCS = 0x%02X, want header FCS 0x%02X", got, want)
	}
}

func TestRFCOMMHFPControlAndCreditNegotiation(t *testing.T) {
	var mu sync.Mutex
	var sent [][]byte
	r := NewRFCOMMState(&BTConnection{Accessory: Accessory{Name: "test"}}, false,
		func(_ *L2CAPChannel, data []byte) {
			mu.Lock()
			sent = append(sent, append([]byte(nil), data...))
			mu.Unlock()
		})
	channel := &L2CAPChannel{}
	frames := func() [][]byte {
		mu.Lock()
		defer mu.Unlock()
		out := make([][]byte, len(sent))
		for i := range sent {
			out[i] = append([]byte(nil), sent[i]...)
		}
		return out
	}

	// Mac's PN command requests credit-based flow control, DLCI 3 (server
	// channel 1), MTU 122, and grants the responder seven transmit credits.
	pn := []byte{0x83, 0x11, 3, 0xF0, 7, 0, 122, 0, 0, 7}
	r.Handle(channel, rfcommFrameWithCR(0, 0xEF, pn, 1))
	got := frames()
	if len(got) != 1 || got[0][0] != 0x01 || got[0][1] != 0xEF {
		t.Fatalf("PN response frame = % X, want responder UIH on DLCI 0", got)
	}
	if got[0][3] != 0x81 || got[0][6] != 0xE0 || got[0][9] != 122 || got[0][12] != 7 {
		t.Fatalf("PN response info = % X, want response C/R=0, CL=0xE, MTU<=122, and 7 local credits", got[0][3:])
	}
	if !r.creditFlowEnabled(3) || r.dlcs[3].txCredits != 7 || r.dlcs[3].rxCredits != 7 {
		t.Fatalf("negotiated DLCI state = %+v, want credit flow and seven credits each way", r.dlcs[3])
	}

	// Once the peer establishes DLCI 3, the responder must answer the poll,
	// send its initial modem status, and then start the HF service-level link.
	r.Handle(channel, rfcommFrameWithCR(3, 0x3F, nil, 1))
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		got = frames()
		if len(got) >= 4 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(got) < 4 {
		t.Fatalf("HFP setup emitted %d frames, want PN, UA, MSC and AT+BRSF", len(got))
	}
	if got[1][0] != 0x0F || got[1][1] != 0x73 {
		t.Fatalf("DLCI UA = % X, want address 0x0F and F=1 control 0x73", got[1])
	}
	if got[2][0] != 0x01 || !bytes.Contains(got[2], []byte{0xE3, 0x05, 0x0F, 0x8D}) {
		t.Fatalf("initial responder MSC = % X, want responder MCC command C/R=1 and V.24 0x8D", got[2])
	}
	if got[3][0] != 0x0D || got[3][1] != 0xEF || !bytes.Contains(got[3], expectedHFPFeatureCommand()) {
		t.Fatalf("initial HF command = % X, want responder UIH on DLCI 3", got[3])
	}

	// An initiator-originated MSC command carries C/R=1; BlueZ responds with
	// C/R=0. This differs from the responder-originated MSC command above.
	r.Handle(channel, rfcommFrameWithCR(0, 0xEF, []byte{0xE3, 0x05, 0x0F, 0x8D}, 1))
	got = frames()
	if len(got) != 5 || got[4][3] != 0xE1 {
		t.Fatalf("MSC command response = % X, want MCC type 0xE1 with response C/R=0", got[len(got)-1])
	}
}

func TestRFCOMMDoesNotReplyToMCCResponse(t *testing.T) {
	var sent [][]byte
	r := NewRFCOMMState(&BTConnection{Accessory: Accessory{Name: "test"}}, false,
		func(_ *L2CAPChannel, data []byte) { sent = append(sent, append([]byte(nil), data...)) })
	// C/R=0 marks an MCC response. It must not be echoed as another response.
	r.Handle(&L2CAPChannel{}, rfcommFrameWithCR(0, 0xEF, []byte{0x81, 0x01}, 1))
	if len(sent) != 0 {
		t.Fatalf("sent %d frame(s) for an MCC response; want none", len(sent))
	}
}
