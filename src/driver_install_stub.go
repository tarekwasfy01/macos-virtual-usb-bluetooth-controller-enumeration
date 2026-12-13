//go:build !windows

package main

import "fmt"

func installUSBIPWin2Drivers(driverRoot string) (bool, string, error) {
	return false, "", fmt.Errorf("USB/IP driver installation is only available on Windows")
}

func runElevatedDriverInstaller(driverRoot, resultPath string) error {
	return fmt.Errorf("USB/IP driver installation is only available on Windows")
}
