// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
package usbipclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

const maxPending = 256

var ErrSessionClosed = errors.New("USB/IP session closed")

type TransferCompletion struct {
	Data         []byte
	ActualLength uint32
	IsoPackets   []IsoPacket
}

// IsoPacket describes one USB/IP isochronous frame within a transfer buffer.
// Status is the USB/IP/Linux errno for that frame; a packet can fail while the
// enclosing URB itself succeeds.
type IsoPacket struct {
	Offset       uint32
	Length       uint32
	ActualLength uint32
	Status       int32
}

type transferResult struct {
	completion TransferCompletion
	err        error
}
type pendingTransfer struct {
	in         bool
	endpoint   uint32
	direction  uint32
	length     uint32
	isoPackets []IsoPacket
	result     chan transferResult
	unlink     bool
	target     uint32
}

// Session dispatches out-of-order USB replies by sequence number. One reader
// owns the wire stream; one writer at a time emits complete packets.
// Device is immutable after import; callers must not change it during use.
type Session struct {
	conn       net.Conn
	Device     Device
	mu         sync.Mutex
	pending    map[uint32]*pendingTransfer
	sequence   uint32
	err        error
	done       chan struct{}
	readerDone chan struct{}
	writer     chan struct{}
}

func newSession(c net.Conn, d Device) *Session {
	_ = c.SetDeadline(time.Time{})
	s := &Session{conn: c, Device: d, pending: make(map[uint32]*pendingTransfer), done: make(chan struct{}), readerDone: make(chan struct{}), writer: make(chan struct{}, 1)}
	go s.readLoop()
	return s
}
func (s *Session) fail(err error) {
	s.mu.Lock()
	if s.err != nil {
		s.mu.Unlock()
		return
	}
	s.err = err
	for seq, p := range s.pending {
		if p.result != nil {
			p.result <- transferResult{err: err}
		}
		delete(s.pending, seq)
	}
	close(s.done)
	s.mu.Unlock()
	_ = s.conn.Close()
}
func (s *Session) Close() error { s.fail(ErrSessionClosed); <-s.readerDone; return nil }
func (s *Session) allocate(p *pendingTransfer) (uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return 0, s.err
	}
	if len(s.pending) >= maxPending {
		return 0, fmt.Errorf("USB/IP pending request limit reached")
	}
	// Never reuse an identifier within a session, including after cancellation.
	if s.sequence == ^uint32(0) {
		return 0, fmt.Errorf("USB/IP sequence space exhausted; reconnect")
	}
	s.sequence++
	s.pending[s.sequence] = p
	return s.sequence, nil
}
func (s *Session) write(ctx context.Context, header []byte, payload []byte) error {
	select {
	case s.writer <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done:
		return s.sessionError()
	}
	defer func() { <-s.writer }()
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline := time.Now().Add(5 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = s.conn.SetWriteDeadline(deadline)
	_, err := io.Copy(s.conn, io.MultiReader(bytes.NewReader(header), bytes.NewReader(payload)))
	if err != nil {
		s.fail(err)
	}
	return err
}
func (s *Session) sessionError() error { s.mu.Lock(); defer s.mu.Unlock(); return s.err }

// Transfer may run concurrently with other transfers. A canceled request sends
// UNLINK while other requests continue. USB error status fails only that request;
// malformed replies and broken transports fail the session and all waiters.
func (s *Session) Transfer(ctx context.Context, endpoint uint32, in bool, setup [8]byte, out []byte, length uint32) ([]byte, error) {
	completion, err := s.TransferDetailed(ctx, endpoint, in, setup, out, length)
	if err == nil && !in && completion.ActualLength != length {
		err = io.ErrShortWrite
	}
	return completion.Data, err
}

// TransferDetailed preserves the server's actual byte count, including short
// OUT completions. Consumers of native queues need this for completion lengths.
func (s *Session) TransferDetailed(ctx context.Context, endpoint uint32, in bool, setup [8]byte, out []byte, length uint32) (TransferCompletion, error) {
	return s.TransferDetailedWithInterval(ctx, endpoint, in, setup, out, length, 0)
}

// TransferDetailedWithInterval includes the USB/IP service interval for a
// periodic interrupt endpoint. Bulk and control callers should use
// TransferDetailed, which sends interval zero.
func (s *Session) TransferDetailedWithInterval(ctx context.Context, endpoint uint32, in bool, setup [8]byte, out []byte, length, interval uint32) (TransferCompletion, error) {
	return s.transferDetailedWithInterval(ctx, endpoint, in, setup, out, length, interval, true)
}

// TransferInterruptINPending forwards an interrupt-IN poll without imposing a
// client-side timeout. USB/IP has no per-URB timeout field: an IN URB is meant
// to remain pending until the device has data or the host unlinks it. The
// caller's context still cancels it during endpoint pause/teardown.
func (s *Session) TransferInterruptINPending(ctx context.Context, endpoint uint32, length, interval uint32) (TransferCompletion, error) {
	return s.transferDetailedWithInterval(ctx, endpoint, true, [8]byte{}, nil, length, interval, false)
}

// TransferBulkINPending forwards a bulk-IN read without imposing a client-side
// timeout. A USB/IP IN URB remains pending until the device has data or the
// host explicitly unlinks it; expiring an idle HCI ACL read turns an ordinary
// quiet link into an I/O error in the host Bluetooth transport.
func (s *Session) TransferBulkINPending(ctx context.Context, endpoint uint32, length uint32) (TransferCompletion, error) {
	return s.transferDetailedWithInterval(ctx, endpoint, true, [8]byte{}, nil, length, 0, false)
}

func (s *Session) transferDetailedWithInterval(ctx context.Context, endpoint uint32, in bool, setup [8]byte, out []byte, length, interval uint32, bounded bool) (TransferCompletion, error) {
	if endpoint > 15 || length > maxTransfer || (!in && uint32(len(out)) != length) || (in && len(out) != 0) {
		return TransferCompletion{}, fmt.Errorf("invalid transfer")
	}
	if bounded {
		// Bound ordinary control/bulk/interrupt-OUT calls even without a deadline.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return TransferCompletion{}, err
	}
	direction := uint32(0)
	if in {
		direction = 1
	}
	p := &pendingTransfer{in: in, endpoint: endpoint, direction: direction, length: length, result: make(chan transferResult, 1)}
	seq, err := s.allocate(p)
	if err != nil {
		return TransferCompletion{}, err
	}
	packet := (submitPacket{Header: basicHeader{cmdSubmit, seq, s.Device.Bus<<16 | s.Device.Number, direction, endpoint}, Length: length, Packets: 0xffffffff, Interval: interval, Setup: setup}).encode()
	if err = s.write(ctx, packet[:], out); err != nil {
		s.mu.Lock()
		delete(s.pending, seq)
		s.mu.Unlock()
		return TransferCompletion{}, err
	}
	select {
	case result := <-p.result:
		return result.completion, result.err
	case <-ctx.Done():
		// Reader may already have completed it; prefer that completion if available.
		select {
		case result := <-p.result:
			return result.completion, result.err
		default:
		}
		go s.cancelTransfer(seq, p, endpoint, direction)
		return TransferCompletion{}, ctx.Err()
	}
}

// IsochronousTransferDetailed sends one USB/IP isochronous URB. Packet offsets
// and lengths are validated before any bytes are written to the network. For
// IN requests, length is the receive-buffer capacity and out must be empty; for
// OUT requests, out must contain exactly length bytes.
func (s *Session) IsochronousTransferDetailed(ctx context.Context, endpoint uint32, in bool,
	out []byte, length, startFrame, interval uint32, packets []IsoPacket) (TransferCompletion, error) {
	return s.isochronousTransfer(ctx, endpoint, in, out, length, startFrame, interval, 0, packets)
}

func (s *Session) isochronousTransfer(ctx context.Context, endpoint uint32, in bool,
	out []byte, length, startFrame, interval, flags uint32, packets []IsoPacket) (TransferCompletion, error) {
	if endpoint == 0 || endpoint > 15 || length > maxTransfer || len(packets) == 0 || len(packets) > 4096 ||
		(!in && uint32(len(out)) != length) || (in && len(out) != 0) {
		return TransferCompletion{}, fmt.Errorf("invalid isochronous transfer")
	}
	var end uint32
	var total uint64
	for i, packet := range packets {
		packetEnd := uint64(packet.Offset) + uint64(packet.Length)
		if packet.Length == 0 || packet.ActualLength != 0 || packet.Status != 0 || packetEnd > uint64(length) {
			return TransferCompletion{}, fmt.Errorf("invalid isochronous packet %d", i)
		}
		if i > 0 && packet.Offset < end {
			return TransferCompletion{}, fmt.Errorf("overlapping or unsorted isochronous packets")
		}
		end = uint32(packetEnd)
		total += uint64(packet.Length)
	}
	if total > uint64(length) {
		return TransferCompletion{}, fmt.Errorf("isochronous packet lengths exceed transfer buffer")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return TransferCompletion{}, err
	}
	packetCopy := append([]IsoPacket(nil), packets...)
	direction := uint32(0)
	if in {
		direction = 1
	}
	p := &pendingTransfer{in: in, endpoint: endpoint, direction: direction, length: length, isoPackets: packetCopy, result: make(chan transferResult, 1)}
	seq, err := s.allocate(p)
	if err != nil {
		return TransferCompletion{}, err
	}
	header := (submitPacket{Header: basicHeader{cmdSubmit, seq, s.Device.Bus<<16 | s.Device.Number, direction, endpoint},
		Flags: flags, Length: length, StartFrame: startFrame, Packets: uint32(len(packetCopy)), Interval: interval}).encode()
	packetHeaders := encodeIsoPackets(packetCopy)
	payload := out
	if len(packetHeaders) != 0 {
		payload = make([]byte, 0, len(out)+len(packetHeaders))
		payload = append(payload, out...)
		payload = append(payload, packetHeaders...)
	}
	if err = s.write(ctx, header[:], payload); err != nil {
		s.mu.Lock()
		delete(s.pending, seq)
		s.mu.Unlock()
		return TransferCompletion{}, err
	}
	select {
	case result := <-p.result:
		return result.completion, result.err
	case <-ctx.Done():
		select {
		case result := <-p.result:
			return result.completion, result.err
		default:
		}
		go s.cancelTransfer(seq, p, endpoint, direction)
		return TransferCompletion{}, ctx.Err()
	}
}
func (s *Session) cancelTransfer(target uint32, original *pendingTransfer, endpoint, direction uint32) {
	s.mu.Lock()
	active := s.pending[target] == original
	s.mu.Unlock()
	if !active {
		return
	}
	p := &pendingTransfer{unlink: true, target: target, endpoint: endpoint, direction: direction}
	seq, err := s.allocate(p)
	if err != nil {
		s.fail(fmt.Errorf("cannot cancel USB transfer: %w", err))
		return
	}
	packet := unlinkPacket(basicHeader{cmdUnlink, seq, s.Device.Bus<<16 | s.Device.Number, direction, endpoint}, target)
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if err = s.write(ctx, packet[:], nil); err != nil {
		s.fail(err)
		return
	}
	// A peer that ignores both completion and UNLINK must not leak requests.
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-s.done:
		return
	case <-timer.C:
	}
	s.mu.Lock()
	stillOriginal := s.pending[target] == original
	stillUnlink := s.pending[seq] == p
	s.mu.Unlock()
	if stillOriginal || stillUnlink {
		s.fail(fmt.Errorf("USB/IP peer did not finish cancellation"))
	}
}
func (s *Session) readLoop() {
	defer close(s.readerDone)
	for {
		var reply [48]byte
		if _, err := io.ReadFull(s.conn, reply[:]); err != nil {
			s.fail(err)
			return
		}
		var basic [20]byte
		copy(basic[:], reply[:20])
		h := decodeBasic(basic)
		s.mu.Lock()
		p := s.pending[h.Sequence]
		s.mu.Unlock()
		if p == nil {
			s.fail(fmt.Errorf("USB/IP reply for unknown sequence %d", h.Sequence))
			return
		}
		// Linux zeroes these unused reply fields. Some userspace servers echo the
		// request identity instead, so accept either canonical form while rejecting
		// arbitrary or cross-request values.
		deviceID := s.Device.Bus<<16 | s.Device.Number
		zeroFields := h.DeviceID == 0 && h.Direction == 0 && h.Endpoint == 0
		echoedFields := h.DeviceID == deviceID && h.Direction == p.direction && h.Endpoint == p.endpoint
		if !zeroFields && !echoedFields {
			s.fail(fmt.Errorf("USB/IP reply has invalid reserved header fields"))
			return
		}
		status := int32(binary.BigEndian.Uint32(reply[20:24]))
		if p.unlink {
			if h.Command != retUnlink {
				s.fail(fmt.Errorf("invalid RET_UNLINK header"))
				return
			}
			// USB/IP status is a Linux errno. A successful unlink is reported as
			// -ECONNRESET; -ENOENT means the original completion already won. A
			// few userspace peers use zero for success. Other values are malformed
			// for RET_UNLINK and must not leave the target pending until timeout.
			if status != -104 && status != -2 && status != 0 {
				s.fail(fmt.Errorf("invalid RET_UNLINK status %d", status))
				return
			}
			s.mu.Lock()
			delete(s.pending, h.Sequence)
			// Linux reports -ECONNRESET for a successfully canceled URB. Also accept
			// zero, used by some userspace implementations. Negative ENOENT means the
			// original completion won the race and must still be consumed.
			if status == -104 || status == 0 {
				delete(s.pending, p.target)
			}
			s.mu.Unlock()
			continue
		}
		actual := binary.BigEndian.Uint32(reply[24:28])
		packetCount := binary.BigEndian.Uint32(reply[32:36])
		if h.Command != retSubmit || actual > p.length ||
			(len(p.isoPackets) != 0 && packetCount != uint32(len(p.isoPackets))) ||
			(len(p.isoPackets) == 0 && packetCount != 0 && packetCount != 0xffffffff) {
			s.fail(fmt.Errorf("invalid USB/IP transfer response"))
			return
		}
		var data []byte
		if p.in {
			data = make([]byte, actual)
			if _, err := io.ReadFull(s.conn, data); err != nil {
				s.fail(err)
				return
			}
		}
		var isoPackets []IsoPacket
		if len(p.isoPackets) != 0 {
			isoPackets = make([]IsoPacket, len(p.isoPackets))
			var actualSum uint64
			for i := range isoPackets {
				var fields [16]byte
				if _, err := io.ReadFull(s.conn, fields[:]); err != nil {
					s.fail(err)
					return
				}
				isoPackets[i] = IsoPacket{
					Offset: binary.BigEndian.Uint32(fields[0:4]), Length: binary.BigEndian.Uint32(fields[4:8]),
					ActualLength: binary.BigEndian.Uint32(fields[8:12]), Status: int32(binary.BigEndian.Uint32(fields[12:16])),
				}
				requested := p.isoPackets[i]
				if isoPackets[i].Offset != requested.Offset || isoPackets[i].Length != requested.Length || isoPackets[i].ActualLength > requested.Length {
					s.fail(fmt.Errorf("invalid USB/IP isochronous packet response %d", i))
					return
				}
				actualSum += uint64(isoPackets[i].ActualLength)
			}
			if actualSum != uint64(actual) {
				s.fail(fmt.Errorf("isochronous actual length does not match packet completions"))
				return
			}
		}
		var transferErr error
		if status != 0 {
			transferErr = &USBTransferError{Status: status}
		}
		s.mu.Lock()
		// Close may already have resolved this request; never send twice.
		if s.pending[h.Sequence] == p {
			delete(s.pending, h.Sequence)
			p.result <- transferResult{completion: TransferCompletion{Data: data, ActualLength: actual, IsoPackets: isoPackets}, err: transferErr}
		}
		s.mu.Unlock()
	}
}
