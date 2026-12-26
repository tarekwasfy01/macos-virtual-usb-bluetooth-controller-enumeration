//go:build darwin && cgo

package machost

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"bluetoothaudiocables/internal/usbipclient"
)

type partialNativeBridge struct {
	result usbipclient.TransferCompletion
	err    error
}

func (b partialNativeBridge) ControlDetailed(context.Context, [8]byte, []byte) (usbipclient.TransferCompletion, error) {
	return b.result, b.err
}
func (b partialNativeBridge) TransferDetailed(context.Context, uint8, []byte, uint32) (usbipclient.TransferCompletion, error) {
	return b.result, b.err
}
func TestPartialUSBErrorReachesNativeCompletion(t *testing.T) {
	for _, endpoint := range []uint8{1, 0x81} {
		t.Run(map[uint8]string{1: "OUT", 0x81: "IN"}[endpoint], func(t *testing.T) {
			buffer, address := mappedNativeBuffer(t)
			copy(buffer, []byte{0xee, 0xee, 0xee, 0xee})
			source := &normalTestSource{message: NativeData(4, address), address: 100, ready: true}
			queue := &nativeNormalQueue{source: source, endpoint: endpoint}
			batch, err := queue.Capture()
			if err != nil {
				t.Fatal(err)
			}
			bridge := partialNativeBridge{result: usbipclient.TransferCompletion{ActualLength: 2}, err: &usbipclient.USBTransferError{Status: -32}}
			if endpoint&0x80 != 0 {
				bridge.result.Data = []byte{1, 2}
			}
			memory := &stagedNativeMemory{outbound: batch.Outbound, input: map[uint64][]byte{}}
			completions, err := ForwardNativeTransaction(context.Background(), bridge, endpoint, batch.Messages, memory)
			var usbError *usbipclient.USBTransferError
			if !errors.As(err, &usbError) || len(completions) != 1 || completions[0].Actual != 2 {
				t.Fatalf("partial result lost: %+v %v", completions, err)
			}
			lease := queue.lease
			if !queue.Commit(batch.Token, completions, memory.input, err) {
				t.Fatal("partial error commit rejected")
			}
			if source.actual != 2 || source.kind != nativeStall {
				t.Fatalf("native status/count wrong: %+v", source)
			}
			if endpoint&0x80 != 0 && !bytes.Equal(buffer[:4], []byte{1, 2, 0xee, 0xee}) {
				t.Fatal("partial IN data not copied correctly")
			}
			if err := lease.Write(address, []byte{1}); err == nil {
				t.Fatal("lease remains active after error completion")
			}
		})
	}
}
func TestTransportErrorDoesNotTrustPartialData(t *testing.T) {
	memory := &stagedNativeMemory{outbound: map[uint64][]byte{}, input: map[uint64][]byte{}}
	bridge := partialNativeBridge{result: usbipclient.TransferCompletion{Data: []byte{1}, ActualLength: 1}, err: io.ErrUnexpectedEOF}
	completions, err := ForwardNativeTransaction(context.Background(), bridge, 0x81, []NativeMessage{NativeData(4, 100)}, memory)
	if !errors.Is(err, io.ErrUnexpectedEOF) || len(completions) != 0 || len(memory.input) != 0 {
		t.Fatal("transport failure bytes treated as validated USB completion")
	}
}
