//go:build darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func autoConnectBluetoothPeer(address, outputName string) error {
	if address == "" {
		return fmt.Errorf("empty Bluetooth peer address")
	}
	helper, err := bluetoothConnectHelper()
	if err != nil {
		return err
	}
	if _, err := parseBDAddr(address); err != nil {
		return fmt.Errorf("invalid auto-connect peer address %q: %w", address, err)
	}
	// Give bluetoothd time to enumerate and initialize the imported virtual HCI
	// device before asking the native stack to open the peer link. A short retry
	// handles attach/startup ordering without changing the USB/HCI profile.
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		time.Sleep(4 * time.Second)
		args := make([]string, 0, 5)
		// A successful baseband+SDP connection can precede CoreAudio route
		// publication. Keep the link open and report that state instead of
		// retrying the complete connection/SDP sequence and tearing it down.
		args = append(args, "--allow-output-pending")
		if outputName != "" {
			args = append(args, "--select-output", outputName)
		}
		args = append(args, address)
		cmd := exec.Command(helper, args...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err == nil {
			return nil
		} else {
			lastErr = err
			fmt.Fprintf(os.Stderr, "Auto-connect attempt %d/3 failed: %v\n", attempt, err)
		}
	}
	return fmt.Errorf("native Bluetooth connect/SDP helper failed after 3 attempts: %w", lastErr)
}

func bluetoothConnectHelper() (string, error) {
	if executable, err := os.Executable(); err == nil {
		base := filepath.Dir(executable)
		for _, candidate := range []string{
			filepath.Join(base, "..", "Helpers", "Bluetooth-Connect"),
			filepath.Join(base, "..", "Resources", "Bluetooth-Connect"),
			filepath.Join(base, "..", "Resources", "tools", "Bluetooth-Connect"),
		} {
			if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
				return candidate, nil
			}
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		candidate := filepath.Join(cwd, "tools", ".build", "Bluetooth-Connect")
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return candidate, nil
		}
		candidate = filepath.Join(cwd, ".mac-toolchain", "Bluetooth-Connect")
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("Bluetooth-Connect helper not found; build it with tools/Build-Bluetooth-Connect.sh")
}
