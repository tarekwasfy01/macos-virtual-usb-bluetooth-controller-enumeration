// SPDX-License-Identifier: BSD-2-Clause
// Cases derived from usbip-win2 drivers/libdrv/usbd_helper.cpp,
// commit 77a781eaedc7f6b6cb171a92d378dee408ad7408.
// Copyright (c) 2022-2026 Vadym Hrynchyshyn <vadimgrn@gmail.com>
// Copyright (c) 2026 Tarek Wasfy (Go adaptation).
package usbipclient

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestUSBWin2StatusClassification(t *testing.T) {
	for _, tc := range []struct {
		status int32
		class  USBStatusClass
	}{{0, USBStatusSuccess}, {32, USBStatusStall}, {110, USBStatusTimeout}, {62, USBStatusTimeout}, {19, USBStatusOffline}, {108, USBStatusOffline}, {113, USBStatusOffline}, {71, USBStatusProtocol}, {84, USBStatusProtocol}, {75, USBStatusOverrun}, {70, USBStatusOverrun}, {12, USBStatusResources}, {28, USBStatusResources}, {22, USBStatusArgument}, {2, USBStatusCanceled}, {104, USBStatusCanceled}, {121, USBStatusShortTransfer}, {-2147483648, USBStatusTransaction}} {
		for _, status := range []int32{tc.status, -tc.status} {
			if got := ClassifyUSBStatus(status); got != tc.class {
				t.Fatalf("status %d: %d, want %d", status, got, tc.class)
			}
		}
	}
}
func TestTypedUSBErrorPreservesPartialCompletion(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	session := newSession(client, Device{Bus: 1, Number: 1})
	defer session.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		packet, err := readTestPacket(peer)
		if err == nil {
			err = replyTestPacket(peer, packet, retSubmit, -32, []byte{1, 2})
		}
		done <- err
	}()
	result, err := session.TransferDetailed(ctx, 1, true, [8]byte{}, nil, 4)
	var usbError *USBTransferError
	if !errors.As(err, &usbError) || usbError.Status != -32 || result.ActualLength != 2 || len(result.Data) != 2 {
		t.Fatalf("partial USB error lost: %+v %v", result, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
