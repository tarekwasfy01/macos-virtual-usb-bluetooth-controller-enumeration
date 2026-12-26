//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	spdrpHardwareID   = 0x00000001
	difRegisterDevice = 0x00000019
	dicdGenerateID    = 0x00000001
	installFlagForce  = 0x00000001
)

type winGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type spDevInfoData struct {
	CbSize    uint32
	ClassGuid winGUID
	DevInst   uint32
	Reserved  uintptr
}

var (
	setupapiDLL = syscall.NewLazyDLL("setupapi.dll")
	newdevDLL   = syscall.NewLazyDLL("newdev.dll")

	procSetupDiGetINFClassW                = setupapiDLL.NewProc("SetupDiGetINFClassW")
	procSetupDiCreateDeviceInfoList        = setupapiDLL.NewProc("SetupDiCreateDeviceInfoList")
	procSetupDiCreateDeviceInfoW           = setupapiDLL.NewProc("SetupDiCreateDeviceInfoW")
	procSetupDiSetDeviceRegistryPropertyW  = setupapiDLL.NewProc("SetupDiSetDeviceRegistryPropertyW")
	procSetupDiCallClassInstaller          = setupapiDLL.NewProc("SetupDiCallClassInstaller")
	procSetupDiDestroyDeviceInfoList       = setupapiDLL.NewProc("SetupDiDestroyDeviceInfoList")
	procUpdateDriverForPlugAndPlayDevicesW = newdevDLL.NewProc("UpdateDriverForPlugAndPlayDevicesW")
)

func pnpUtilPath() string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(root, "System32", "pnputil.exe")
}

func runPnPUtil(args ...string) (string, error) {
	cmd := exec.Command(pnpUtilPath(), args...)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		// Windows installer convention: 3010 means success with reboot required,
		// and 1641 means success with restart initiated. Treat both as success.
		if ee, ok := err.(*exec.ExitError); ok {
			code := ee.ExitCode()
			if code == 3010 || code == 1641 {
				return text, nil
			}
		}
		if text == "" {
			return text, fmt.Errorf("pnputil %s: %w", strings.Join(args, " "), err)
		}
		return text, fmt.Errorf("pnputil %s: %w\n%s", strings.Join(args, " "), err, text)
	}
	return text, nil
}

func usbipRootDeviceExists() bool {
	out, err := runPnPUtil("/enum-devices", "/deviceid", `ROOT\USBIP_WIN2\UDE`)
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToUpper(out), `ROOT\USBIP_WIN2\UDE`)
}

func getInfClass(infPath string) (winGUID, string, error) {
	var guid winGUID
	classBuf := make([]uint16, 256)
	var required uint32
	inf, err := syscall.UTF16PtrFromString(infPath)
	if err != nil {
		return guid, "", err
	}
	r, _, callErr := procSetupDiGetINFClassW.Call(
		uintptr(unsafe.Pointer(inf)),
		uintptr(unsafe.Pointer(&guid)),
		uintptr(unsafe.Pointer(&classBuf[0])),
		uintptr(len(classBuf)),
		uintptr(unsafe.Pointer(&required)),
	)
	if r == 0 {
		return guid, "", fmt.Errorf("SetupDiGetINFClassW failed: %v", callErr)
	}
	return guid, syscall.UTF16ToString(classBuf), nil
}

func createRootUSBIPDevice(udeInf string) error {
	guid, className, err := getInfClass(udeInf)
	if err != nil {
		return err
	}

	h, _, callErr := procSetupDiCreateDeviceInfoList.Call(uintptr(unsafe.Pointer(&guid)), 0)
	if h == ^uintptr(0) || h == 0 {
		return fmt.Errorf("SetupDiCreateDeviceInfoList failed: %v", callErr)
	}
	defer procSetupDiDestroyDeviceInfoList.Call(h)

	classNameW, _ := syscall.UTF16PtrFromString(className)
	var devInfo spDevInfoData
	devInfo.CbSize = uint32(unsafe.Sizeof(devInfo))
	r, _, callErr := procSetupDiCreateDeviceInfoW.Call(
		h,
		uintptr(unsafe.Pointer(classNameW)),
		uintptr(unsafe.Pointer(&guid)),
		0,
		0,
		dicdGenerateID,
		uintptr(unsafe.Pointer(&devInfo)),
	)
	if r == 0 {
		return fmt.Errorf("SetupDiCreateDeviceInfoW failed: %v", callErr)
	}

	// MULTI_SZ = hardware ID + two terminating NUL characters.
	hwid := syscall.StringToUTF16(`ROOT\USBIP_WIN2\UDE`)
	hwid = append(hwid, 0)
	r, _, callErr = procSetupDiSetDeviceRegistryPropertyW.Call(
		h,
		uintptr(unsafe.Pointer(&devInfo)),
		spdrpHardwareID,
		uintptr(unsafe.Pointer(&hwid[0])),
		uintptr(len(hwid)*2),
	)
	if r == 0 {
		return fmt.Errorf("SetupDiSetDeviceRegistryPropertyW(SPDRP_HARDWAREID) failed: %v", callErr)
	}

	r, _, callErr = procSetupDiCallClassInstaller.Call(
		difRegisterDevice,
		h,
		uintptr(unsafe.Pointer(&devInfo)),
	)
	if r == 0 {
		return fmt.Errorf("SetupDiCallClassInstaller(DIF_REGISTERDEVICE) failed: %v", callErr)
	}
	return nil
}

func updateUSBIPRootDriver(udeInf string) (bool, error) {
	hwid, _ := syscall.UTF16PtrFromString(`ROOT\USBIP_WIN2\UDE`)
	inf, _ := syscall.UTF16PtrFromString(udeInf)
	var reboot uint32
	r, _, callErr := procUpdateDriverForPlugAndPlayDevicesW.Call(
		0,
		uintptr(unsafe.Pointer(hwid)),
		uintptr(unsafe.Pointer(inf)),
		installFlagForce,
		uintptr(unsafe.Pointer(&reboot)),
	)
	if r == 0 {
		return false, fmt.Errorf("UpdateDriverForPlugAndPlayDevicesW failed: %v", callErr)
	}
	return reboot != 0, nil
}

func installUSBIPWin2Drivers(driverRoot string) (bool, string, error) {
	if driverRoot == "" {
		return false, "", errors.New("driver directory was not supplied")
	}
	absRoot, err := filepath.Abs(driverRoot)
	if err != nil {
		return false, "", err
	}
	udeInf := filepath.Join(absRoot, "ude", "usbip2_ude.inf")
	filterInf := filepath.Join(absRoot, "filter", "usbip2_filter.inf")
	for _, p := range []string{udeInf, filterInf} {
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			return false, "", fmt.Errorf("required driver file is missing: %s", p)
		}
	}

	var logLines []string
	appendOut := func(title, text string) {
		logLines = append(logLines, title)
		if strings.TrimSpace(text) != "" {
			logLines = append(logLines, strings.TrimSpace(text))
		}
	}

	// Stage both signed packages first. This mirrors the upstream installation
	// layout while keeping the operation self-contained.
	out, err := runPnPUtil("/add-driver", filterInf)
	appendOut("[1/5] Staging usbip2_filter", out)
	if err != nil {
		return false, strings.Join(logLines, "\r\n"), err
	}

	out, err = runPnPUtil("/add-driver", udeInf)
	appendOut("[2/5] Staging usbip2_ude", out)
	if err != nil {
		return false, strings.Join(logLines, "\r\n"), err
	}

	if !usbipRootDeviceExists() {
		appendOut("[3/5] Creating ROOT\\USBIP_WIN2\\UDE device", "")
		if err := createRootUSBIPDevice(udeInf); err != nil {
			return false, strings.Join(logLines, "\r\n"), err
		}
	} else {
		appendOut("[3/5] ROOT\\USBIP_WIN2\\UDE already exists", "")
	}

	reboot, err := updateUSBIPRootDriver(udeInf)
	appendOut("[4/5] Binding usbip2_ude to the virtual host controller", "")
	if err != nil {
		return reboot, strings.Join(logLines, "\r\n"), err
	}

	// /install applies the extension/filter package to matching USB 3 root hubs.
	// Windows can briefly restart USB hubs while this happens.
	out, err = runPnPUtil("/add-driver", filterInf, "/install")
	appendOut("[5/5] Installing usbip2_filter", out)
	if err != nil {
		return reboot, strings.Join(logLines, "\r\n"), err
	}

	if out, scanErr := runPnPUtil("/scan-devices"); scanErr == nil {
		appendOut("PnP rescan", out)
	}

	appendOut("Driver installation completed.", "")
	return reboot, strings.Join(logLines, "\r\n"), nil
}

func runElevatedDriverInstaller(driverRoot, resultPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	quotePS := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	args := []string{
		"--driver-install-worker",
		"--driver-root", driverRoot,
		"--driver-result", resultPath,
	}
	psArgs := make([]string, 0, len(args))
	for _, a := range args {
		psArgs = append(psArgs, quotePS(a))
	}
	script := fmt.Sprintf(
		`$p=%s; $a=@(%s); $x=Start-Process -FilePath $p -ArgumentList $a -Verb RunAs -Wait -PassThru; exit $x.ExitCode`,
		quotePS(exe), strings.Join(psArgs, ","),
	)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePowerShell(script))
	out, err := cmd.CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(out))
		if text != "" {
			return fmt.Errorf("elevated driver installer failed: %v (%s)", err, text)
		}
		return fmt.Errorf("elevated driver installer failed or UAC was cancelled: %w", err)
	}
	return nil
}
