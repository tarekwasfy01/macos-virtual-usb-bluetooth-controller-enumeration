package usbipclient

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
)

func TestRejectMalformedTransferReply(t *testing.T) {
	for _, kind := range []string{"sequence", "length", "isochronous", "truncated"} {
		t.Run(kind, func(t *testing.T) {
			client, peer := net.Pipe()
			defer peer.Close()
			s := newSession(client, Device{Bus: 1, Number: 1})
			defer s.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer peer.Close()
				var request [48]byte
				if _, err := io.ReadFull(peer, request[:]); err != nil {
					return
				}
				var reply [48]byte
				binary.BigEndian.PutUint32(reply[:4], 3)
				binary.BigEndian.PutUint32(reply[4:8], 1)
				binary.BigEndian.PutUint32(reply[32:36], 0xffffffff)
				switch kind {
				case "sequence":
					binary.BigEndian.PutUint32(reply[4:8], 2)
				case "length":
					binary.BigEndian.PutUint32(reply[24:28], 17)
				case "isochronous":
					binary.BigEndian.PutUint32(reply[32:36], 1)
				case "truncated":
					peer.Write(reply[:20])
					return
				}
				peer.Write(reply[:])
			}()
			if _, err := s.Transfer(context.Background(), 2, true, [8]byte{}, nil, 16); err == nil {
				t.Fatal("accepted malformed response")
			}
			<-done
		})
	}
}
