//go:build darwin && cgo

package machost

import (
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"bluetoothaudiocables/internal/usbipclient"
)

func TestNativeUSBStatusMapping(t *testing.T) {
	for _, tc := range []struct {
		err  error
		kind nativeCompletionKind
	}{
		{nil, nativeSuccess},
		{&usbipclient.USBTransferError{Status: -32}, nativeStall},
		{fmt.Errorf("wrapped: %w", &usbipclient.USBTransferError{Status: -110}), nativeTimeout},
		{&usbipclient.USBTransferError{Status: -19}, nativeOffline},
		{&usbipclient.USBTransferError{Status: -108}, nativeOffline},
		{&usbipclient.USBTransferError{Status: -71}, nativeProtocol},
		{&usbipclient.USBTransferError{Status: -84}, nativeProtocol},
		{&usbipclient.USBTransferError{Status: -75}, nativeOverrun},
		{&usbipclient.USBTransferError{Status: -12}, nativeResources},
		{&usbipclient.USBTransferError{Status: -22}, nativeArgument},
		{&usbipclient.USBTransferError{Status: -104}, nativeTransaction},
		{&usbipclient.USBTransferError{Status: -2}, nativeTransaction},
		{context.DeadlineExceeded, nativeTimeout}, {context.Canceled, nativeEndpointStopped},
		{io.EOF, nativeOffline}, {net.ErrClosed, nativeOffline},
	} {
		if got := classifyNativeCompletion(tc.err); got != tc.kind {
			t.Fatalf("%v: kind %d, want %d", tc.err, got, tc.kind)
		}
	}
}
