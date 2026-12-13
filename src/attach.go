package main

import (
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
)

func encodePowerShell(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		b[i*2] = byte(v)
		b[i*2+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func findUSBIPExe() string {
	candidates := []string{
		`C:\Program Files\USBip\usbip.exe`,
		`C:\Program Files (x86)\USBip\usbip.exe`,
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("usbip.exe"); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	return ""
}

func openBluetoothSettings() {
	if runtime.GOOS == "windows" {
		_ = exec.Command("cmd.exe", "/c", "start", "", "ms-settings:bluetooth").Start()
	}
}

func attachRadio(busid string, openSettings bool) error {
	if runtime.GOOS != "windows" {
		return fmt.Errorf("USB/IP attach is only available on Windows")
	}
	usbip := findUSBIPExe()
	if usbip == "" {
		return fmt.Errorf("usbip.exe was not found; install usbip-win2 first")
	}
	if busid == "" {
		busid = "1-1"
	}
	escaped := strings.ReplaceAll(usbip, "'", "''")
	escapedBus := strings.ReplaceAll(busid, "'", "''")
	script := fmt.Sprintf(`$p='%s'; $a=@('attach','-r','127.0.0.1','-b','%s'); $x=Start-Process -FilePath $p -ArgumentList $a -Verb RunAs -Wait -PassThru; exit $x.ExitCode`, escaped, escapedBus)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePowerShell(script))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("usbip attach failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	log.Printf("Virtual Bluetooth radio %s attached through usbip-win2", busid)
	if openSettings {
		time.Sleep(700 * time.Millisecond)
		openBluetoothSettings()
	}
	return nil
}

func scheduleAutoAttach(enabled bool) {
	if !enabled || runtime.GOOS != "windows" {
		return
	}
	go func() {
		time.Sleep(1200 * time.Millisecond)
		if err := attachRadio("1-1", true); err != nil {
			log.Printf("automatic attach: %v", err)
			openBluetoothSettings()
		}
	}()
}
