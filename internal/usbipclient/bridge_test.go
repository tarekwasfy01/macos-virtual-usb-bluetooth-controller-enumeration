package usbipclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestPendingInterruptPollDoesNotBlockEP0HCICommand(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	report := planFixture()
	report.Device.BusID = "1-1"
	report.Device.Bus = 1
	report.Device.Number = 1
	session := newSession(client, report.Device)
	defer session.Close()
	bridge, err := NewDeviceBridge(session, report)
	if err != nil {
		t.Fatal(err)
	}
	bridge.mu.Lock()
	bridge.configured = true
	bridge.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	pollDone := make(chan error, 1)
	go func() {
		_, err := bridge.TransferDetailed(ctx, 0x83, nil, 16)
		pollDone <- err
	}()

	// Keep the event endpoint request outstanding, as bluetoothd does while it
	// waits for HCI events. EP0 must still be able to carry the command itself.
	poll, err := readTestPacket(peer)
	if err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(poll[12:16]) != 1 || binary.BigEndian.Uint32(poll[16:20]) != 3 {
		t.Fatalf("first request is not interrupt-IN endpoint 0x83: dir=%d ep=%d", binary.BigEndian.Uint32(poll[12:16]), binary.BigEndian.Uint32(poll[16:20]))
	}

	setup := [8]byte{0x21, 0x00, 0, 0, 0, 0, 3, 0}
	commandDone := make(chan error, 1)
	go func() {
		completion, err := bridge.ControlDetailed(ctx, setup, []byte{0x03, 0x0c, 0x00})
		if err == nil && completion.ActualLength != 3 {
			err = io.ErrShortWrite
		}
		commandDone <- err
	}()
	command, err := readTestPacket(peer)
	if err != nil {
		t.Fatalf("EP0 HCI command was blocked by the pending interrupt poll: %v", err)
	}
	if binary.BigEndian.Uint32(command[16:20]) != 0 || !bytes.Equal(command[40:48], setup[:]) {
		t.Fatalf("unexpected EP0 command packet: endpoint=%d setup=%x", binary.BigEndian.Uint32(command[16:20]), command[40:48])
	}
	commandPayload := make([]byte, 3)
	if _, err := io.ReadFull(peer, commandPayload); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(commandPayload, []byte{0x03, 0x0c, 0x00}) {
		t.Fatalf("HCI command payload=%x", commandPayload)
	}
	var commandReply [48]byte
	binary.BigEndian.PutUint32(commandReply[:4], retSubmit)
	copy(commandReply[4:8], command[4:8])
	binary.BigEndian.PutUint32(commandReply[24:28], 3)
	binary.BigEndian.PutUint32(commandReply[32:36], 0xffffffff)
	if _, err := peer.Write(commandReply[:]); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-commandDone:
		if err != nil {
			t.Fatalf("EP0 HCI command failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("EP0 HCI command did not complete while interrupt-IN remained pending")
	}

	if err := replyTestPacket(peer, poll, retSubmit, 0, []byte{0x0e, 0x04, 0x01, 0x03, 0x0c, 0x00}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-pollDone:
		if err != nil {
			t.Fatalf("interrupt-IN poll failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("interrupt-IN poll did not complete")
	}
}

func TestPendingBulkACLReadWaitsForData(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	report := planFixture()
	report.Device.BusID = "1-1"
	report.Device.Bus = 1
	report.Device.Number = 1
	session := newSession(client, report.Device)
	defer session.Close()
	bridge, err := NewDeviceBridge(session, report)
	if err != nil {
		t.Fatal(err)
	}
	bridge.mu.Lock()
	bridge.configured = true
	bridge.mu.Unlock()
	if !bridge.IsPendingIN(0x82) || bridge.IsPendingIN(0x02) {
		t.Fatal("active bulk-IN endpoint was not classified as a pending input")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		completion, err := bridge.TransferDetailed(ctx, 0x82, nil, 2048)
		if err == nil && (completion.ActualLength != 3 || !bytes.Equal(completion.Data, []byte{1, 0, 0})) {
			err = errors.New("bulk ACL read returned an unexpected completion")
		}
		done <- err
	}()
	request, err := readTestPacket(peer)
	if err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(request[12:16]) != 1 || binary.BigEndian.Uint32(request[16:20]) != 2 {
		t.Fatalf("not a bulk-IN endpoint 0x82 request: direction=%d endpoint=%d",
			binary.BigEndian.Uint32(request[12:16]), binary.BigEndian.Uint32(request[16:20]))
	}
	select {
	case err := <-done:
		t.Fatalf("idle bulk ACL read completed before data arrived: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := replyTestPacket(peer, request, retSubmit, 0, []byte{1, 0, 0}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("bulk ACL read did not complete when data arrived")
	}
}

func TestBridgeDoesNotActivateAfterFailedConfiguration(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	r := planFixture()
	r.Device.BusID = "1-1"
	session := newSession(client, r.Device)
	defer session.Close()
	bridge, err := NewDeviceBridge(session, r)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		packet, err := readTestPacket(peer)
		if err == nil {
			err = replyTestPacket(peer, packet, retSubmit, -32, nil)
		}
		done <- err
	}()
	// Any accidental forwarding of SET_ADDRESS would consume the STALL response
	// intended for SET_CONFIGURATION, making this assertion fail.
	if _, err = bridge.Control(ctx, [8]byte{0, 5, 12}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = bridge.Control(ctx, [8]byte{0, 9, 1}, nil); err == nil {
		t.Fatal("configuration STALL ignored")
	}
	if _, err = bridge.Transfer(ctx, 1, []byte{1}, 1); err == nil {
		t.Fatal("failed configuration activated endpoints")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestBridgeReportsConfigurationOnlyAfterSuccess(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	r := planFixture()
	r.Device.BusID = "1-1"
	session := newSession(client, r.Device)
	defer session.Close()
	bridge, err := NewDeviceBridge(session, r)
	if err != nil {
		t.Fatal(err)
	}
	if bridge.Configured() {
		t.Fatal("bridge reports configured before SET_CONFIGURATION")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		packet, err := readTestPacket(peer)
		if err == nil {
			err = replyTestPacket(peer, packet, retSubmit, 0, nil)
		}
		done <- err
	}()
	if _, err := bridge.Control(ctx, [8]byte{0, 9, 1}, nil); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !bridge.Configured() {
		t.Fatal("bridge did not report successful SET_CONFIGURATION")
	}
}

func FuzzDescriptorPlan(f *testing.F) {
	fixture := planFixture()
	f.Add(fixture.DeviceDescriptor, fixture.ConfigurationDescriptor)
	f.Add("", "")
	f.Fuzz(func(t *testing.T, device, config string) {
		// The USB wire limits configuration length to uint16; avoid allocating
		// arbitrarily large artificial strings beyond that input boundary.
		if len(device) > 36 || len(config) > 2*65535 {
			return
		}
		r := fixture
		r.DeviceDescriptor = device
		r.ConfigurationDescriptor = config
		_, _ = r.Plan() // Malformed input must return an error, never panic.
	})
}
