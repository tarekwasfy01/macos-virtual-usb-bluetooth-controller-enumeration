//go:build windows

package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	wmCreate  = 0x0001
	wmDestroy = 0x0002
	wmClose   = 0x0010
	wmCommand = 0x0111
	wmTimer   = 0x0113
	wmSetFont = 0x0030

	wsOverlappedWindow = 0x00CF0000
	wsChild            = 0x40000000
	wsVisible          = 0x10000000
	wsTabStop          = 0x00010000
	wsBorder           = 0x00800000
	wsVScroll          = 0x00200000

	esAutoHScroll = 0x0080
	esMultiLine   = 0x0004
	esAutoVScroll = 0x0040
	esReadOnly    = 0x0800

	lbsNotify       = 0x0001
	cbsDropdownList = 0x0003
	bsAutoCheckbox  = 0x0003

	lbAddString    = 0x0180
	lbResetContent = 0x0184
	lbSetCurSel    = 0x0186
	lbGetCurSel    = 0x0188
	cbAddString    = 0x0143
	cbGetCurSel    = 0x0147
	cbSetCurSel    = 0x014E
	bmGetCheck     = 0x00F0
	bmSetCheck     = 0x00F1
	bstChecked     = 1

	emSetSel     = 0x00B1
	emReplaceSel = 0x00C2

	swShow = 5

	mbOK           = 0x00000000
	mbIconError    = 0x00000010
	mbIconInfo     = 0x00000040
	mbYesNo        = 0x00000004
	mbIconQuestion = 0x00000020
	idYes          = 6

	idDeviceList = 100
	idNameEdit   = 101
	idAddrEdit   = 102
	idTypeCombo  = 103
	idEnabled    = 104
	idStatus     = 105

	idAdd           = 110
	idSave          = 111
	idRemove        = 112
	idStart         = 113
	idStop          = 114
	idAttach        = 115
	idBTSettings    = 116
	idOpenFolder    = 117
	idInstallDriver = 118
	idDriverLicense = 119

	idTextEdit   = 120
	idSendText   = 121
	idMouseLeft  = 122
	idMouseRight = 123
	idMouseUp    = 124
	idMouseDown  = 125
	idMouseClick = 126
	idGamepadA   = 127
	idNeutral    = 128

	idLogEdit = 140
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")

	procRegisterClassExW     = user32.NewProc("RegisterClassExW")
	procCreateWindowExW      = user32.NewProc("CreateWindowExW")
	procDefWindowProcW       = user32.NewProc("DefWindowProcW")
	procShowWindow           = user32.NewProc("ShowWindow")
	procUpdateWindow         = user32.NewProc("UpdateWindow")
	procGetMessageW          = user32.NewProc("GetMessageW")
	procTranslateMessage     = user32.NewProc("TranslateMessage")
	procDispatchMessageW     = user32.NewProc("DispatchMessageW")
	procPostQuitMessage      = user32.NewProc("PostQuitMessage")
	procDestroyWindow        = user32.NewProc("DestroyWindow")
	procSendMessageW         = user32.NewProc("SendMessageW")
	procSetWindowTextW       = user32.NewProc("SetWindowTextW")
	procGetWindowTextW       = user32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW = user32.NewProc("GetWindowTextLengthW")
	procMessageBoxW          = user32.NewProc("MessageBoxW")
	procLoadCursorW          = user32.NewProc("LoadCursorW")
	procSetTimer             = user32.NewProc("SetTimer")
	procKillTimer            = user32.NewProc("KillTimer")
	procEnableWindow         = user32.NewProc("EnableWindow")

	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	procGetStockObject   = gdi32.NewProc("GetStockObject")
)

type wndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type point struct{ X, Y int32 }
type msg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	Private uint32
}

type guiApp struct {
	hwnd uintptr
	font uintptr

	deviceList uintptr
	nameEdit   uintptr
	addrEdit   uintptr
	typeCombo  uintptr
	enabledBox uintptr
	statusText uintptr
	logEdit    uintptr
	textEdit   uintptr

	cfg     AppConfig
	listen  string
	output  string
	verbose bool
	server  *USBIPServer

	async chan string
	logCh chan string
	mu    sync.Mutex
}

var activeGUI *guiApp

var kindChoices = []struct {
	Kind  DeviceKind
	Label string
}{
	{DeviceAudioHeadset, "Audio Headset (A2DP + Hands-Free)"},
	{DeviceAudioSpeaker, "Audio Speaker / Headphones (A2DP)"},
	{DeviceAudioHandsFree, "Hands-Free Audio (HFP)"},
	{DeviceKeyboard, "Keyboard"},
	{DeviceMouse, "Mouse"},
	{DeviceCombo, "Keyboard + Mouse"},
	{DeviceGamepad, "Gamepad"},
}

type logChannelWriter struct{ ch chan string }

func (w logChannelWriter) Write(p []byte) (int, error) {
	s := string(append([]byte(nil), p...))
	select {
	case w.ch <- s:
	default:
	}
	return len(p), nil
}

func wstr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func send(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	r, _, _ := procSendMessageW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func setText(hwnd uintptr, s string) { procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(wstr(s)))) }

func getText(hwnd uintptr) string {
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	buf := make([]uint16, int(n)+1)
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

func messageBox(hwnd uintptr, text, title string, flags uintptr) uintptr {
	r, _, _ := procMessageBoxW.Call(hwnd, uintptr(unsafe.Pointer(wstr(text))), uintptr(unsafe.Pointer(wstr(title))), flags)
	return r
}

func createControl(parent uintptr, class, text string, style uint32, x, y, w, h int32, id int) uintptr {
	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(wstr(class))),
		uintptr(unsafe.Pointer(wstr(text))),
		uintptr(style),
		uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		parent, uintptr(id), 0, 0,
	)
	if activeGUI != nil && activeGUI.font != 0 && hwnd != 0 {
		send(hwnd, wmSetFont, activeGUI.font, 1)
	}
	return hwnd
}

func runGUI(listen, output string, verbose bool) error {
	g := &guiApp{
		cfg: getCurrentConfig(), listen: listen, output: output, verbose: verbose,
		async: make(chan string, 64), logCh: make(chan string, 256),
	}
	activeGUI = g
	defer func() { activeGUI = nil }()

	hinst, _, _ := procGetModuleHandleW.Call(0)
	cursor, _, _ := procLoadCursorW.Call(0, 32512)
	font, _, _ := procGetStockObject.Call(17)
	g.font = font
	className := wstr("VirtualBluetoothDeviceStudioWindow")
	wc := wndClassEx{
		CbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		Style:         0x0003,
		LpfnWndProc:   syscall.NewCallback(guiWndProc),
		HInstance:     hinst,
		HCursor:       cursor,
		HbrBackground: 16,
		LpszClassName: className,
	}
	if r, _, e := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return fmt.Errorf("RegisterClassExW failed: %v", e)
	}

	hwnd, _, e := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(wstr("Virtual Bluetooth Device Studio 0.8.1"))),
		wsOverlappedWindow,
		uintptr(0x80000000), uintptr(0x80000000), 1040, 760,
		0, 0, hinst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW failed: %v", e)
	}
	g.hwnd = hwnd

	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds)
	logPath := filepath.Join(output, "VirtualBluetoothDeviceStudio.log")
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		defer f.Close()
		log.SetOutput(io.MultiWriter(f, logChannelWriter{g.logCh}))
	} else {
		log.SetOutput(logChannelWriter{g.logCh})
	}

	procShowWindow.Call(hwnd, swShow)
	procUpdateWindow.Call(hwnd)
	g.refreshDeviceList(1)
	g.startServer()
	procSetTimer.Call(hwnd, 1, 250, 0)

	var m msg
	for {
		r, _, err := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) == -1 {
			return fmt.Errorf("GetMessageW failed: %v", err)
		}
		if r == 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}

func guiWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	g := activeGUI
	switch message {
	case wmCreate:
		if g != nil {
			g.buildControls(hwnd)
		}
		return 0
	case wmCommand:
		if g != nil {
			id := int(wParam & 0xFFFF)
			notify := int((wParam >> 16) & 0xFFFF)
			g.handleCommand(id, notify)
		}
		return 0
	case wmTimer:
		if g != nil {
			g.onTimer()
		}
		return 0
	case wmClose:
		if g != nil && g.server != nil {
			_ = g.server.Stop()
		}
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		procKillTimer.Call(hwnd, 1)
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}

func (g *guiApp) buildControls(hwnd uintptr) {
	label := func(text string, x, y, w, h int32) uintptr {
		return createControl(hwnd, "STATIC", text, wsChild|wsVisible, x, y, w, h, 0)
	}
	button := func(text string, x, y, w, h int32, id int) uintptr {
		return createControl(hwnd, "BUTTON", text, wsChild|wsVisible|wsTabStop, x, y, w, h, id)
	}

	label("Virtual Bluetooth devices", 18, 14, 300, 22)
	g.deviceList = createControl(hwnd, "LISTBOX", "", wsChild|wsVisible|wsBorder|wsVScroll|lbsNotify|wsTabStop, 18, 38, 500, 250, idDeviceList)
	button("Add", 18, 298, 90, 30, idAdd)
	button("Save", 116, 298, 90, 30, idSave)
	button("Remove", 214, 298, 90, 30, idRemove)

	label("Device name", 540, 38, 160, 20)
	g.nameEdit = createControl(hwnd, "EDIT", "", wsChild|wsVisible|wsBorder|wsTabStop|esAutoHScroll, 540, 60, 465, 26, idNameEdit)
	label("Bluetooth address", 540, 96, 160, 20)
	g.addrEdit = createControl(hwnd, "EDIT", "", wsChild|wsVisible|wsBorder|wsTabStop|esAutoHScroll, 540, 118, 220, 26, idAddrEdit)
	label("Device type", 540, 154, 160, 20)
	g.typeCombo = createControl(hwnd, "COMBOBOX", "", wsChild|wsVisible|wsBorder|wsTabStop|cbsDropdownList, 540, 176, 465, 220, idTypeCombo)
	for _, c := range kindChoices {
		send(g.typeCombo, cbAddString, 0, uintptr(unsafe.Pointer(wstr(c.Label))))
	}
	g.enabledBox = createControl(hwnd, "BUTTON", "Enabled / discoverable", wsChild|wsVisible|wsTabStop|bsAutoCheckbox, 540, 212, 220, 28, idEnabled)
	label("Selected device status:", 540, 248, 180, 20)
	g.statusText = label("Not connected", 720, 248, 285, 20)

	label("Radio", 18, 347, 100, 22)
	button("Start server", 18, 372, 110, 32, idStart)
	button("Stop server", 136, 372, 110, 32, idStop)
	button("Install Driver", 254, 372, 130, 32, idInstallDriver)
	button("Attach USB radio", 392, 372, 130, 32, idAttach)
	button("Bluetooth Settings", 530, 372, 145, 32, idBTSettings)
	button("Open audio/log folder", 683, 372, 165, 32, idOpenFolder)
	button("Driver License", 856, 372, 149, 32, idDriverLicense)
	label("Pair the enabled virtual devices in Windows Bluetooth Settings after attaching radio 1-1.", 18, 412, 800, 22)

	label("HID test input", 18, 448, 150, 22)
	g.textEdit = createControl(hwnd, "EDIT", "Hello from Virtual Bluetooth", wsChild|wsVisible|wsBorder|wsTabStop|esAutoHScroll, 18, 472, 315, 27, idTextEdit)
	button("Send text", 341, 472, 95, 28, idSendText)
	button("Mouse Left", 446, 472, 95, 28, idMouseLeft)
	button("Right", 549, 472, 75, 28, idMouseRight)
	button("Up", 632, 472, 65, 28, idMouseUp)
	button("Down", 705, 472, 70, 28, idMouseDown)
	button("Click", 783, 472, 70, 28, idMouseClick)
	button("Gamepad A", 861, 472, 90, 28, idGamepadA)
	button("Neutral", 959, 472, 46, 28, idNeutral)
	label("Audio: Headset advertises A2DP stereo plus HFP hands-free (speaker/mic). Speaker is A2DP-only; Hands-Free is HFP-only.", 18, 506, 980, 22)

	label("Log", 18, 538, 100, 22)
	g.logEdit = createControl(hwnd, "EDIT", "", wsChild|wsVisible|wsBorder|wsVScroll|esMultiLine|esAutoVScroll|esReadOnly, 18, 562, 987, 145, idLogEdit)
}

func (g *guiApp) handleCommand(id, notify int) {
	switch id {
	case idDeviceList:
		if notify == 1 {
			g.loadSelection()
		}
	case idAdd:
		g.addDevice()
	case idSave:
		g.saveSelected()
	case idRemove:
		g.removeSelected()
	case idStart:
		g.startServer()
	case idStop:
		g.stopServer()
	case idInstallDriver:
		g.installDriver()
	case idDriverLicense:
		g.showDriverLicense()
	case idAttach:
		g.attach()
	case idBTSettings:
		openBluetoothSettings()
	case idOpenFolder:
		_ = exec.Command("explorer.exe", g.output).Start()
	case idSendText:
		g.sendText()
	case idMouseLeft:
		g.sendMouse(-24, 0, 0)
	case idMouseRight:
		g.sendMouse(24, 0, 0)
	case idMouseUp:
		g.sendMouse(0, -24, 0)
	case idMouseDown:
		g.sendMouse(0, 24, 0)
	case idMouseClick:
		g.sendMouse(0, 0, 1)
	case idGamepadA:
		g.sendGamepadA()
	case idNeutral:
		g.sendNeutral()
	}
}

func (g *guiApp) showDriverLicense() {
	messageBox(
		g.hwnd,
		"usbip-win2\r\n\r\n"+usbipWin2License,
		"usbip-win2 - BSD 2-Clause License",
		mbOK|mbIconInfo,
	)
}

func (g *guiApp) installDriver() {
	answer := messageBox(
		g.hwnd,
		"This installs the signed usbip-win2 UDE and USB hub filter drivers embedded in this app.\r\n\r\nWindows may briefly restart USB 3 hubs during installation. USB keyboards, mice, audio devices or storage can disconnect for a few seconds.\r\n\r\nContinue?",
		"Install USB/IP Driver",
		mbYesNo|mbIconQuestion,
	)
	if answer != idYes {
		return
	}

	g.asyncStatus("Preparing embedded usbip-win2 driver package...")
	go func() {
		root, err := extractEmbeddedDrivers()
		if err != nil {
			g.asyncStatus("Driver install failed: " + err.Error())
			messageBox(g.hwnd, err.Error(), "Driver installation failed", mbOK|mbIconError)
			return
		}
		defer os.RemoveAll(root)

		resultPath := filepath.Join(root, "driver_install_result.txt")
		g.asyncStatus("Requesting administrator rights for driver installation...")
		err = runElevatedDriverInstaller(root, resultPath)
		result, _ := os.ReadFile(resultPath)
		if len(result) > 0 {
			g.asyncStatus(strings.TrimSpace(string(result)))
		}
		if err != nil {
			g.asyncStatus("Driver install failed: " + err.Error())
			messageBox(g.hwnd, "The driver installation did not complete.\r\n\r\n"+err.Error(), "Driver installation failed", mbOK|mbIconError)
			return
		}

		msg := "The usbip-win2 driver package was installed successfully."
		if strings.Contains(strings.ToUpper(string(result)), "REBOOT=TRUE") {
			msg += "\r\n\r\nWindows reported that a reboot may be required."
		}
		if findUSBIPExe() == "" {
			msg += "\r\n\r\nNote: the supplied driver ZIP contains only the drivers. The 'Attach USB radio' button still needs usbip.exe to be installed or available in PATH."
		}
		messageBox(g.hwnd, msg, "Driver installed", mbOK|mbIconInfo)
	}()
}

func (g *guiApp) asyncStatus(s string) {
	select {
	case g.async <- s:
	default:
	}
}

func (g *guiApp) onTimer() {
	for {
		select {
		case s := <-g.async:
			g.appendLog(s + "\r\n")
		default:
			goto doneAsync
		}
	}

doneAsync:
	for i := 0; i < 32; i++ {
		select {
		case s := <-g.logCh:
			g.appendLog(strings.ReplaceAll(s, "\n", "\r\n"))
		default:
			i = 32
		}
	}
	g.refreshSelectedStatus()
}

func (g *guiApp) appendLog(s string) {
	if g.logEdit == 0 || s == "" {
		return
	}
	n, _, _ := procGetWindowTextLengthW.Call(g.logEdit)
	send(g.logEdit, emSetSel, n, n)
	send(g.logEdit, emReplaceSel, 0, uintptr(unsafe.Pointer(wstr(s))))
}

func (g *guiApp) selectedIndex() int {
	i := int(send(g.deviceList, lbGetCurSel, 0, 0))
	if i < 0 || i >= len(g.cfg.Devices) || i == 0xFFFFFFFF {
		return -1
	}
	return i
}

func (g *guiApp) refreshDeviceList(selectID int) {
	send(g.deviceList, lbResetContent, 0, 0)
	selectIndex := -1
	for i, d := range g.cfg.Devices {
		mark := " "
		if d.Enabled {
			mark = "x"
		}
		line := fmt.Sprintf("[%s] %-34s  %-20s  %s", mark, d.Name, shortKind(d.Kind), d.Address)
		send(g.deviceList, lbAddString, 0, uintptr(unsafe.Pointer(wstr(line))))
		if d.ID == selectID {
			selectIndex = i
		}
	}
	if len(g.cfg.Devices) > 0 {
		if selectIndex < 0 {
			selectIndex = 0
		}
		send(g.deviceList, lbSetCurSel, uintptr(selectIndex), 0)
		g.loadSelection()
	}
}

func shortKind(k DeviceKind) string {
	switch k {
	case DeviceAudioHeadset:
		return "Audio Headset"
	case DeviceAudioSpeaker:
		return "Audio Speaker"
	case DeviceAudioHandsFree:
		return "Hands-Free Audio"
	case DeviceKeyboard:
		return "Keyboard"
	case DeviceMouse:
		return "Mouse"
	case DeviceCombo:
		return "Keyboard+Mouse"
	case DeviceGamepad:
		return "Gamepad"
	default:
		return string(k)
	}
}

func (g *guiApp) loadSelection() {
	i := g.selectedIndex()
	if i < 0 {
		return
	}
	d := g.cfg.Devices[i]
	setText(g.nameEdit, d.Name)
	setText(g.addrEdit, d.Address)
	for n, c := range kindChoices {
		if c.Kind == d.Kind {
			send(g.typeCombo, cbSetCurSel, uintptr(n), 0)
			break
		}
	}
	check := uintptr(0)
	if d.Enabled {
		check = bstChecked
	}
	send(g.enabledBox, bmSetCheck, check, 0)
	g.refreshSelectedStatus()
}

func (g *guiApp) refreshSelectedStatus() {
	i := g.selectedIndex()
	if i < 0 || g.statusText == 0 {
		return
	}
	d := g.cfg.Devices[i]
	status := "Waiting for Bluetooth connection"
	if !d.Enabled {
		status = "Disabled"
	}
	if g.server == nil || !g.server.Running() {
		status = "USB/IP server stopped"
	} else if d.Enabled {
		connected, authenticated := g.server.DeviceStatus(d.ID)
		if connected && authenticated {
			status = "Connected + authenticated"
		} else if connected {
			status = "Connected"
		}
	}
	setText(g.statusText, status)
}

func (g *guiApp) addDevice() {
	maxID := 0
	for _, d := range g.cfg.Devices {
		if d.ID > maxID {
			maxID = d.ID
		}
	}
	id := maxID + 1
	d := DeviceConfig{ID: id, Enabled: true, Name: fmt.Sprintf("Virtual Bluetooth Device %d", id), Address: autoAddress(id), Kind: DeviceAudioHeadset}
	g.cfg.Devices = append(g.cfg.Devices, d)
	if err := saveConfig(g.cfg); err != nil {
		messageBox(g.hwnd, err.Error(), "Save failed", mbOK|mbIconError)
		return
	}
	g.cfg = getCurrentConfig()
	g.applyAccessories()
	g.refreshDeviceList(id)
}

func (g *guiApp) saveSelected() {
	i := g.selectedIndex()
	if i < 0 {
		return
	}
	name := strings.TrimSpace(getText(g.nameEdit))
	addr := strings.ToUpper(strings.TrimSpace(getText(g.addrEdit)))
	if name == "" {
		messageBox(g.hwnd, "Enter a device name.", "Virtual Bluetooth Device Studio", mbOK|mbIconInfo)
		return
	}
	if _, err := parseBDAddr(addr); err != nil {
		messageBox(g.hwnd, "Bluetooth address must look like 02:00:00:CA:00:21.", "Invalid address", mbOK|mbIconError)
		return
	}
	ki := int(send(g.typeCombo, cbGetCurSel, 0, 0))
	if ki < 0 || ki >= len(kindChoices) {
		ki = 0
	}
	d := &g.cfg.Devices[i]
	d.Name = name
	d.Address = addr
	d.Kind = kindChoices[ki].Kind
	d.Enabled = send(g.enabledBox, bmGetCheck, 0, 0) == bstChecked
	id := d.ID
	if err := saveConfig(g.cfg); err != nil {
		messageBox(g.hwnd, err.Error(), "Save failed", mbOK|mbIconError)
		return
	}
	g.cfg = getCurrentConfig()
	g.applyAccessories()
	g.refreshDeviceList(id)
	log.Printf("Configuration saved: %s (%s)", name, shortKind(d.Kind))
}

func (g *guiApp) removeSelected() {
	i := g.selectedIndex()
	if i < 0 {
		return
	}
	d := g.cfg.Devices[i]
	if messageBox(g.hwnd, "Remove \""+d.Name+"\"?", "Remove virtual device", mbYesNo|mbIconQuestion) != idYes {
		return
	}
	g.cfg.Devices = append(g.cfg.Devices[:i], g.cfg.Devices[i+1:]...)
	if len(g.cfg.Devices) == 0 {
		g.cfg.Devices = defaultConfig().Devices[:1]
	}
	if err := saveConfig(g.cfg); err != nil {
		messageBox(g.hwnd, err.Error(), "Save failed", mbOK|mbIconError)
		return
	}
	g.cfg = getCurrentConfig()
	g.applyAccessories()
	g.refreshDeviceList(0)
}

func (g *guiApp) applyAccessories() {
	if g.server != nil {
		g.server.SetAccessories(enabledAccessories(g.cfg))
	}
}

func (g *guiApp) startServer() {
	if g.server != nil && g.server.Running() {
		g.asyncStatus("Server is already running.")
		return
	}
	server := NewUSBIPServer(g.listen, g.output, g.verbose)
	g.server = server
	go func() {
		if err := server.Run(); err != nil {
			g.asyncStatus("USB/IP server stopped: " + err.Error())
		} else {
			g.asyncStatus("USB/IP server stopped.")
		}
	}()
	g.asyncStatus("Starting USB/IP server on " + g.listen + " ...")
}

func (g *guiApp) stopServer() {
	if g.server == nil {
		return
	}
	if err := g.server.Stop(); err != nil {
		g.asyncStatus("Stop failed: " + err.Error())
	} else {
		g.asyncStatus("USB/IP server stop requested.")
	}
}

func (g *guiApp) attach() {
	if g.server == nil {
		g.startServer()
	}
	go func() {
		time.Sleep(350 * time.Millisecond)
		g.asyncStatus("Requesting usbip-win2 attach for virtual Bluetooth radio 1-1 ...")
		if err := attachRadio("1-1", true); err != nil {
			g.asyncStatus("Attach failed: " + err.Error())
			return
		}
		g.asyncStatus("Virtual Bluetooth USB radio 1-1 attached. Pair devices in Windows Bluetooth Settings.")
	}()
}

func (g *guiApp) selectedDevice() (DeviceConfig, bool) {
	i := g.selectedIndex()
	if i < 0 {
		return DeviceConfig{}, false
	}
	return g.cfg.Devices[i], true
}

func (g *guiApp) sendReport(d DeviceConfig, report []byte) bool {
	if g.server == nil || !g.server.Running() {
		messageBox(g.hwnd, "Start the USB/IP server first.", "HID test", mbOK|mbIconInfo)
		return false
	}
	if err := g.server.SendHIDReport(d.ID, report); err != nil {
		messageBox(g.hwnd, err.Error()+"\n\nPair and connect the selected virtual device first.", "HID test", mbOK|mbIconError)
		return false
	}
	return true
}

func hidKeyForRune(r rune) (mod, key byte, ok bool) {
	if r >= 'a' && r <= 'z' {
		return 0, byte(0x04 + r - 'a'), true
	}
	if r >= 'A' && r <= 'Z' {
		return 0x02, byte(0x04 + r - 'A'), true
	}
	if r >= '1' && r <= '9' {
		return 0, byte(0x1E + r - '1'), true
	}
	if r == '0' {
		return 0, 0x27, true
	}
	switch r {
	case ' ':
		return 0, 0x2C, true
	case '\n':
		return 0, 0x28, true
	case '.':
		return 0, 0x37, true
	case ',':
		return 0, 0x36, true
	case '-':
		return 0, 0x2D, true
	case '_':
		return 0x02, 0x2D, true
	case '/':
		return 0, 0x38, true
	case ':':
		return 0x02, 0x33, true
	case '!':
		return 0x02, 0x1E, true
	}
	return 0, 0, false
}

func (g *guiApp) sendText() {
	d, ok := g.selectedDevice()
	if !ok {
		return
	}
	if d.Kind != DeviceKeyboard && d.Kind != DeviceCombo {
		messageBox(g.hwnd, "Select a Keyboard or Keyboard + Mouse device.", "Send text", mbOK|mbIconInfo)
		return
	}
	text := getText(g.textEdit)
	if text == "" {
		return
	}
	combo := d.Kind == DeviceCombo
	go func() {
		for _, r := range text {
			mod, key, ok := hidKeyForRune(r)
			if !ok {
				continue
			}
			if !g.sendReport(d, keyboardReport(mod, key, combo)) {
				return
			}
			time.Sleep(18 * time.Millisecond)
			if !g.sendReport(d, keyboardReport(0, 0, combo)) {
				return
			}
			time.Sleep(12 * time.Millisecond)
		}
	}()
}

func (g *guiApp) sendMouse(dx, dy int8, buttons byte) {
	d, ok := g.selectedDevice()
	if !ok {
		return
	}
	if d.Kind != DeviceMouse && d.Kind != DeviceCombo {
		messageBox(g.hwnd, "Select a Mouse or Keyboard + Mouse device.", "Mouse test", mbOK|mbIconInfo)
		return
	}
	combo := d.Kind == DeviceCombo
	go func() {
		if buttons != 0 {
			if !g.sendReport(d, mouseReport(buttons, 0, 0, 0, combo)) {
				return
			}
			time.Sleep(40 * time.Millisecond)
			_ = g.sendReport(d, mouseReport(0, 0, 0, 0, combo))
			return
		}
		_ = g.sendReport(d, mouseReport(0, dx, dy, 0, combo))
	}()
}

func (g *guiApp) sendGamepadA() {
	d, ok := g.selectedDevice()
	if !ok {
		return
	}
	if d.Kind != DeviceGamepad {
		messageBox(g.hwnd, "Select a Gamepad device.", "Gamepad test", mbOK|mbIconInfo)
		return
	}
	go func() {
		if !g.sendReport(d, gamepadReport(1, 0, 0, 0, 0, 0)) {
			return
		}
		time.Sleep(70 * time.Millisecond)
		_ = g.sendReport(d, gamepadReport(0, 0, 0, 0, 0, 0))
	}()
}

func (g *guiApp) sendNeutral() {
	d, ok := g.selectedDevice()
	if !ok {
		return
	}
	switch d.Kind {
	case DeviceKeyboard:
		_ = g.sendReport(d, keyboardReport(0, 0, false))
	case DeviceMouse:
		_ = g.sendReport(d, mouseReport(0, 0, 0, 0, false))
	case DeviceCombo:
		_ = g.sendReport(d, keyboardReport(0, 0, true))
		_ = g.sendReport(d, mouseReport(0, 0, 0, 0, true))
	case DeviceGamepad:
		_ = g.sendReport(d, gamepadReport(0, 0, 0, 0, 0, 0))
	default:
		messageBox(g.hwnd, "Neutral reports apply to HID devices, not audio profiles.", "Neutral", mbOK|mbIconInfo)
	}
}
