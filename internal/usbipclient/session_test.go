package usbipclient

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func readTestPacket(c net.Conn) ([48]byte, error) {
	var b [48]byte
	_, err := io.ReadFull(c, b[:])
	return b, err
}
func replyTestPacket(c net.Conn, request [48]byte, command uint32, status int32, data []byte) error {
	var b [48]byte
	binary.BigEndian.PutUint32(b[:4], command)
	copy(b[4:8], request[4:8])
	binary.BigEndian.PutUint32(b[20:24], uint32(status))
	if command == retSubmit {
		binary.BigEndian.PutUint32(b[24:28], uint32(len(data)))
		binary.BigEndian.PutUint32(b[32:36], 0xffffffff)
	}
	if _, err := c.Write(b[:]); err != nil {
		return err
	}
	if len(data) > 0 {
		_, err := c.Write(data)
		return err
	}
	return nil
}
func TestOutOfOrderTransfers(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	s := newSession(client, Device{Bus: 1, Number: 1})
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	serverDone := make(chan error, 1)
	go func() {
		a, err := readTestPacket(peer)
		if err != nil {
			serverDone <- err
			return
		}
		b, err := readTestPacket(peer)
		if err != nil {
			serverDone <- err
			return
		}
		// Reverse completions; route data by endpoint rather than call order.
		for _, p := range [][48]byte{b, a} {
			if err = replyTestPacket(peer, p, retSubmit, 0, []byte{byte(binary.BigEndian.Uint32(p[16:20]))}); err != nil {
				serverDone <- err
				return
			}
		}
		serverDone <- nil
	}()
	type result struct {
		ep   byte
		data []byte
		err  error
	}
	results := make(chan result, 2)
	for _, ep := range []byte{1, 2} {
		go func(ep byte) {
			b, e := s.Transfer(ctx, uint32(ep), true, [8]byte{}, nil, 1)
			results <- result{ep, b, e}
		}(ep)
	}
	for i := 0; i < 2; i++ {
		r := <-results
		if r.err != nil || len(r.data) != 1 || r.data[0] != r.ep {
			t.Fatalf("misrouted response: %+v", r)
		}
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}

func TestTransferSerializesPeriodicInterval(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	s := newSession(client, Device{Bus: 1, Number: 1})
	defer s.Close()
	done := make(chan error, 1)
	go func() {
		request, err := readTestPacket(peer)
		if err != nil {
			done <- err
			return
		}
		if got := binary.BigEndian.Uint32(request[36:40]); got != 8 {
			done <- errors.New("periodic interval was not serialized")
			return
		}
		done <- replyTestPacket(peer, request, retSubmit, 0, []byte{7})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result, err := s.TransferDetailedWithInterval(ctx, 1, true, [8]byte{}, nil, 1, 8)
	if err != nil || len(result.Data) != 1 || result.Data[0] != 7 {
		t.Fatalf("periodic transfer result=%+v err=%v", result, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestInterruptINPendingWaitsForEventOrCancellation(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	s := newSession(client, Device{Bus: 1, Number: 1})
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	transferCtx, cancelTransfer := context.WithCancel(ctx)
	defer cancelTransfer()
	serverDone := make(chan error, 1)
	requestRead := make(chan struct{})
	go func() {
		request, err := readTestPacket(peer)
		if err != nil {
			serverDone <- err
			return
		}
		close(requestRead)
		// An empty interrupt-IN poll remains outstanding until the host unlinks it.
		unlink, err := readTestPacket(peer)
		if err == nil {
			if got := binary.BigEndian.Uint32(unlink[:4]); got != cmdUnlink {
				err = errors.New("pending interrupt poll was not cancelled with CMD_UNLINK")
			} else {
				err = replyTestPacket(peer, unlink, retUnlink, -104, nil)
			}
		}
		_ = request
		serverDone <- err
	}()
	transferDone := make(chan error, 1)
	go func() {
		_, err := s.TransferInterruptINPending(transferCtx, 1, 16, 1)
		transferDone <- err
	}()
	select {
	case <-requestRead:
	case <-ctx.Done():
		t.Fatal("interrupt-IN USB/IP request was not sent")
	}
	select {
	case err := <-transferDone:
		t.Fatalf("empty interrupt-IN request completed without data or cancellation: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	cancelTransfer()
	if err := <-transferDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled interrupt poll returned %v", err)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}

func TestBulkINPendingWaitsForDataOrCancellation(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	s := newSession(client, Device{Bus: 1, Number: 1})
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	transferCtx, cancelTransfer := context.WithCancel(ctx)
	defer cancelTransfer()
	serverDone := make(chan error, 1)
	requestRead := make(chan struct{})
	go func() {
		request, err := readTestPacket(peer)
		if err != nil {
			serverDone <- err
			return
		}
		if got := binary.BigEndian.Uint32(request[12:16]); got != 1 {
			serverDone <- errors.New("bulk-IN request direction was not IN")
			return
		}
		if got := binary.BigEndian.Uint32(request[16:20]); got != 2 {
			serverDone <- errors.New("bulk-IN request endpoint was not 2")
			return
		}
		close(requestRead)
		// An idle HCI ACL bulk-IN URB stays outstanding until the host unlinks it.
		unlink, err := readTestPacket(peer)
		if err == nil {
			if got := binary.BigEndian.Uint32(unlink[:4]); got != cmdUnlink {
				err = errors.New("pending bulk-IN read was not cancelled with CMD_UNLINK")
			} else {
				err = replyTestPacket(peer, unlink, retUnlink, -104, nil)
			}
		}
		serverDone <- err
	}()
	transferDone := make(chan error, 1)
	go func() {
		_, err := s.TransferBulkINPending(transferCtx, 2, 2048)
		transferDone <- err
	}()
	select {
	case <-requestRead:
	case <-ctx.Done():
		t.Fatal("bulk-IN USB/IP request was not sent")
	}
	select {
	case err := <-transferDone:
		t.Fatalf("empty bulk-IN request completed without data or cancellation: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	cancelTransfer()
	if err := <-transferDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled bulk-IN read returned %v", err)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}

func TestRejectNonzeroReplyReservedFields(t *testing.T) {
	for _, tc := range []struct {
		name   string
		offset int
	}{
		{name: "device", offset: 8},
		{name: "direction", offset: 12},
		{name: "endpoint", offset: 16},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, peer := net.Pipe()
			defer peer.Close()
			s := newSession(client, Device{Bus: 1, Number: 1})
			defer s.Close()
			go func() {
				request, err := readTestPacket(peer)
				if err != nil {
					return
				}
				var reply [48]byte
				binary.BigEndian.PutUint32(reply[:4], retSubmit)
				copy(reply[4:8], request[4:8])
				binary.BigEndian.PutUint32(reply[tc.offset:tc.offset+4], 1)
				binary.BigEndian.PutUint32(reply[24:28], 1)
				binary.BigEndian.PutUint32(reply[32:36], 0xffffffff)
				_, _ = peer.Write(reply[:])
				_, _ = peer.Write([]byte{1})
			}()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if _, err := s.Transfer(ctx, 1, true, [8]byte{}, nil, 1); err == nil {
				t.Fatal("nonzero reply reserved field was accepted")
			}
		})
	}
}

func TestAcceptEchoedReplyIdentity(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	s := newSession(client, Device{Bus: 1, Number: 1})
	defer s.Close()
	done := make(chan error, 1)
	go func() {
		request, err := readTestPacket(peer)
		if err != nil {
			done <- err
			return
		}
		var reply [48]byte
		binary.BigEndian.PutUint32(reply[:4], retSubmit)
		copy(reply[4:8], request[4:8])
		copy(reply[8:20], request[8:20])
		binary.BigEndian.PutUint32(reply[24:28], 1)
		binary.BigEndian.PutUint32(reply[32:36], 0xffffffff)
		if _, err := peer.Write(reply[:]); err == nil {
			_, err = peer.Write([]byte{9})
		}
		done <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	data, err := s.Transfer(ctx, 2, true, [8]byte{}, nil, 1)
	if err != nil || len(data) != 1 || data[0] != 9 {
		t.Fatalf("echoed reply was rejected: data=%x err=%v", data, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestUnlinkKeepsSessionUsable(t *testing.T) {
	for _, completeFirst := range []bool{false, true} {
		name := "unlink-wins"
		if completeFirst {
			name = "completion-wins"
		}
		t.Run(name, func(t *testing.T) {
			client, peer := net.Pipe()
			defer peer.Close()
			s := newSession(client, Device{Bus: 1, Number: 1})
			defer s.Close()
			ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
			defer stop()
			transferCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			received := make(chan struct{})
			settled := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				original, err := readTestPacket(peer)
				if err != nil {
					done <- err
					return
				}
				close(received)
				unlink, err := readTestPacket(peer)
				if err != nil {
					done <- err
					return
				}
				if binary.BigEndian.Uint32(unlink[:4]) != cmdUnlink || binary.BigEndian.Uint32(unlink[20:24]) != binary.BigEndian.Uint32(original[4:8]) {
					done <- errors.New("bad UNLINK target")
					return
				}
				status := int32(-104)
				if completeFirst {
					if err = replyTestPacket(peer, original, retSubmit, 0, []byte{99}); err != nil {
						done <- err
						return
					}
					status = -2
				}
				if err = replyTestPacket(peer, unlink, retUnlink, status, nil); err != nil {
					done <- err
					return
				}
				close(settled)
				next, err := readTestPacket(peer)
				if err != nil {
					done <- err
					return
				}
				done <- replyTestPacket(peer, next, retSubmit, 0, []byte{42})
			}()
			canceled := make(chan error, 1)
			go func() { _, err := s.Transfer(transferCtx, 2, true, [8]byte{}, nil, 1); canceled <- err }()
			<-received
			cancel()
			if err := <-canceled; !errors.Is(err, context.Canceled) {
				t.Fatalf("cancel result: %v", err)
			}
			select {
			case <-settled:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			data, err := s.Transfer(ctx, 2, true, [8]byte{}, nil, 1)
			if err != nil || len(data) != 1 || data[0] != 42 {
				t.Fatalf("session unusable: %x %v", data, err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestUnlinkRejectsUnknownStatus(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	s := newSession(client, Device{Bus: 1, Number: 1})
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	transferCtx, cancelTransfer := context.WithCancel(ctx)
	defer cancelTransfer()
	requestStarted := make(chan struct{})
	serverDone := make(chan error, 1)
	go func() {
		_, err := readTestPacket(peer)
		if err != nil {
			serverDone <- err
			return
		}
		close(requestStarted)
		unlink, err := readTestPacket(peer)
		if err == nil {
			err = replyTestPacket(peer, unlink, retUnlink, -5, nil)
		}
		serverDone <- err
	}()
	transferDone := make(chan error, 1)
	go func() {
		_, err := s.Transfer(transferCtx, 2, true, [8]byte{}, nil, 1)
		transferDone <- err
	}()
	select {
	case <-requestStarted:
	case <-ctx.Done():
		t.Fatal("transfer request was not received")
	}
	cancelTransfer()
	if err := <-transferDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("transfer cancellation: %v", err)
	}
	select {
	case <-s.done:
	case <-ctx.Done():
		t.Fatal("session did not reject malformed RET_UNLINK")
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
	if err := s.sessionError(); err == nil || !strings.Contains(err.Error(), "invalid RET_UNLINK status") {
		t.Fatalf("unexpected session error: %v", err)
	}
}

func TestUSBErrorDoesNotCloseSession(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	s := newSession(client, Device{Bus: 1, Number: 1})
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		p, err := readTestPacket(peer)
		if err != nil {
			done <- err
			return
		}
		if err = replyTestPacket(peer, p, retSubmit, -32, nil); err != nil {
			done <- err
			return
		}
		p, err = readTestPacket(peer)
		if err != nil {
			done <- err
			return
		}
		done <- replyTestPacket(peer, p, retSubmit, 0, []byte{7})
	}()
	if _, err := s.Transfer(ctx, 2, true, [8]byte{}, nil, 1); err == nil {
		t.Fatal("missing STALL")
	}
	b, err := s.Transfer(ctx, 2, true, [8]byte{}, nil, 1)
	if err != nil || len(b) != 1 || b[0] != 7 {
		t.Fatalf("STALL closed session: %x %v", b, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestCloseReleasesPendingTransfers(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	s := newSession(client, Device{Bus: 1, Number: 1})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, err := s.Transfer(ctx, 2, true, [8]byte{}, nil, 1); results <- err }()
	}
	for i := 0; i < 2; i++ {
		if _, err := readTestPacket(peer); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := <-results; !errors.Is(err, ErrSessionClosed) {
			t.Fatalf("pending request not closed: %v", err)
		}
	}
	// Shutdown is idempotent and a closed session cannot acquire new work.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Transfer(ctx, 2, true, [8]byte{}, nil, 1); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("closed session reused: %v", err)
	}
}

func TestShortOUTCompletion(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	s := newSession(client, Device{Bus: 1, Number: 1})
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 2; i++ {
			packet, err := readTestPacket(peer)
			if err != nil {
				done <- err
				return
			}
			var out [3]byte
			if _, err = io.ReadFull(peer, out[:]); err != nil {
				done <- err
				return
			}
			if err = replyTestPacket(peer, packet, retSubmit, 0, nil); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	result, err := s.TransferDetailed(ctx, 1, false, [8]byte{}, []byte{1, 2, 3}, 3)
	if err != nil || result.ActualLength != 0 {
		t.Fatalf("short OUT length lost: %+v %v", result, err)
	}
	if _, err := s.Transfer(ctx, 1, false, [8]byte{}, []byte{1, 2, 3}, 3); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("short OUT reported success: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
