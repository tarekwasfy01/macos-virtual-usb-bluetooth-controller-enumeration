//go:build !darwin

package main

import "fmt"

func autoConnectBluetoothPeer(address, outputName string) error {
	_ = outputName
	return fmt.Errorf("native IOBluetooth connection for %s is only available on macOS", address)
}
