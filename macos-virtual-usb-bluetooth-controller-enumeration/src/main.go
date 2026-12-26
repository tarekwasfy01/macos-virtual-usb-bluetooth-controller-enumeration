package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"time"
	"unicode/utf16"
)

const appVersion = "0.8.1"

const usbipWin2License = `BSD 2-Clause License

Copyright (c) 2021-2026, Vadym Hrynchyshyn <vadimgrn@gmail.com>

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:
1. Redistributions of source code must retain the above copyright notice, this
   list of conditions and the following disclaimer.
2. Redistributions in binary form must reproduce the above copyright notice,
   this list of conditions and the following disclaimer in the documentation
   and/or other materials provided with the distribution.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE
FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR
SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER
CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,
OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.`

func main() {
	var (
		listen                       = flag.String("listen", "0.0.0.0:3240", "USB/IP listen address")
		usbSpeed                     = flag.String("usb-speed", "high", "USB link speed for diagnostics: full or high")
		usbOmitIdleSCO               = flag.Bool("usb-omit-idle-sco-endpoints", false, "LOCAL DIAGNOSTIC ONLY: omit zero-bandwidth SCO endpoint descriptors from alternate setting 0")
		usbIAD                       = flag.Bool("usb-iad", false, "advertise a Bluetooth Interface Association Descriptor for composite-device matching tests")
		usbHCIEventPacket            = flag.Int("usb-hci-event-max-packet", 16, "LOCAL DIAGNOSTIC ONLY: HCI interrupt-IN packet size (16 or 64 bytes)")
		usbBCDUSB                    = flag.Int("usb-bcd-usb", -1, "LOCAL DIAGNOSTIC ONLY: override USB version in BCD (default profile value)")
		usbBCDDevice                 = flag.Int("usb-bcd-device", -1, "LOCAL DIAGNOSTIC ONLY: override device release in BCD (default profile value)")
		usbOmitStrings               = flag.Bool("usb-omit-device-strings", false, "LOCAL DIAGNOSTIC ONLY: set manufacturer/product/serial string indices to zero")
		usbOmitHCIAlt                = flag.Bool("usb-omit-hci-alt1", false, "LOCAL DIAGNOSTIC ONLY: omit optional interface-0 Bulk Serialization alternate setting")
		usbBulkOnly                  = flag.Bool("usb-experiment-bulk-only", false, "Experimental: remove SCO streaming alternates and offer Bulk Serialization")
		usbSCOAsBulk                 = flag.Bool("usb-diagnostic-sco-as-bulk", false, "LOCAL EXPERIMENT: describe active SCO endpoints as Bulk to test host audio pipes")
		usbHoldSCOAlt                = flag.Bool("usb-experiment-hold-sco-alt", false, "LOCAL EXPERIMENT: reject the host request to reset the active SCO alternate")
		usbLegacyProtocol            = flag.Bool("usb-legacy-device-protocol", false, "LOCAL DIAGNOSTIC ONLY: use the historical Bluetooth USB device protocol value 0x04")
		cableTapHelper               = flag.String("cable-tap-helper", "", "CoreAudio process-tap input helper executable (macOS 14.2+)")
		cableSpeakerHelper           = flag.String("cable-speaker-helper", "", "CoreAudio playback tap helper executable for direct PCM cable routing")
		cableCaptureWindow           = flag.Int("cable-monitor-window-seconds", 0, "limit diagnostic audio files to a short rolling window, 1–30 seconds; 0 preserves full captures")
		audioOnly                    = flag.Bool("audio-only", false, "LOCAL DIAGNOSTIC ONLY: expose configured audio accessories only; suppress keyboard, mouse, and gamepad advertisements")
		driverPCMSocket              = flag.String("driver-pcm-socket", "", "Private Unix datagram socket for driver PCM to HFP cable 1")
		cableRoutesFile              = flag.String("cable-routes-file", "", "JSON routing plan, monitored for live changes")
		audioCablePairs              = flag.Int("audio-cable-pairs", 0, "LOCAL DIAGNOSTIC ONLY: expose Cable N Input (A2DP output route) and Cable N Mic (HFP input route) peers")
		broadcomTestProfile          = flag.Bool("broadcom-bcm20702-test-profile", false, "LOCAL TEST ONLY: advertise a Broadcom BCM20702A0 USB identity and HCI vendor commands")
		csrUSBHCITestProfile         = flag.Bool("csr-usb-hci-test-profile", false, "LOCAL TEST ONLY: advertise CSR 0A12:0001 identity and report CSR manufacturer ID; no CSR firmware is emulated")
		broadcomStandardClass        = flag.Bool("broadcom-standard-device-class", false, "LOCAL TEST ONLY: use Bluetooth USB device class E0/01/01 with the Broadcom test VID/PID")
		broadcomMinimalHCI           = flag.Bool("broadcom-minimal-e0-hci", false, "LOCAL TEST ONLY: use a two-interface E0/01/01 Broadcom HCI/SCO descriptor without IAD, diagnostic, or DFU interfaces")
		intelUSBIdentityTest         = flag.Bool("intel-8087-0032-test-profile", false, "LOCAL TEST ONLY: clone this Mac's Intel USB identity; run only after capturing the physical controller and never ship")
		intelBulkAltTest             = flag.Bool("intel-usb-bulk-alt-test-profile", false, "LOCAL TEST ONLY: add optional USB HCI Bulk Serialization alternate to an Intel identity or descriptor clone")
		intelReferenceDescriptorTest = flag.Bool("intel-reference-descriptors-test-profile", false, "LOCAL TEST ONLY: use this Mac's captured Intel USB descriptors with the project's VID/PID to avoid IntelBluetoothFirmware VID/PID matching")
		internalBTProductNameTest    = flag.Bool("usb-internal-bt-product-name-test-profile", false, "LOCAL TEST ONLY: report the internal Bluetooth USB Host Controller product string on a generic or exact Intel-descriptor clone")
		usbTestProductName           = flag.String("usb-test-product-name", "", "LOCAL TEST ONLY: set a custom product string on an Intel descriptor test profile to compare bluetoothd internal/external classification")
		usbTestVendorID              = flag.Int("usb-test-vendor-id", -1, "LOCAL TEST ONLY: override vendor ID for Intel-descriptor or Broadcom profile experiments")
		usbTestProductID             = flag.Int("usb-test-product-id", -1, "LOCAL TEST ONLY: override product ID for Intel-descriptor or Broadcom profile experiments")
		intelHCIResponseTest         = flag.Bool("intel-hci-response-test-profile", false, "LOCAL TEST ONLY: use the capture-backed Intel HCI response profile with an Intel descriptor test profile")
		intelHCI16EventTest          = flag.Bool("intel-hci-16-event-test-profile", false, "LOCAL TEST ONLY: keep Intel descriptor topology but use a 16-byte interrupt-IN endpoint to diagnose host interrupt budgeting")
		scoTestTone                  = flag.Bool("sco-test-tone", false, "emit an opt-in 440 Hz, 16-bit PCM HCI tone over an active SCO link")
		scoInputTestTone             = flag.Bool("sco-input-test-tone", false, "LOCAL DIAGNOSTIC ONLY: emit an opt-in 440 Hz HCI SCO-IN signal for measuring the macOS Bluetooth microphone input")
		licenses                     = flag.Bool("licenses", false, "show embedded usbip-win2 license")
		selftest                     = flag.Bool("selftest", false, "run protocol self-test")
		scoUSBIPSmoke                = flag.Bool("sco-usbip-smoke", false, "run an entitlement-free USB/IP HFP service-level and bidirectional SCO PCM smoke test")
		scoUSBIPServer               = flag.String("sco-usbip-server", "", "connect the SCO smoke client to an existing USB/IP server (host:port)")
		scoUSBIPBusID                = flag.String("sco-usbip-busid", "1-1", "bus ID to import from --sco-usbip-server")
		scoPeerAddress               = flag.String("sco-peer-address", "02:00:00:CA:00:21", "Bluetooth peer address for the SCO smoke connection")
		scoSendTestTone              = flag.Bool("sco-send-test-tone", false, "send a 440 Hz PCM test stream back to the remote radio")
		scoCaptureMic                = flag.Bool("sco-capture-mic", false, "capture the macOS microphone and stream it to the remote radio as SCO PCM")
		scoMicTestTone               = flag.Bool("sco-mic-test-tone", false, "test the microphone-to-SCO pipe using a generated tone instead of microphone access")
		scoMicHelper                 = flag.String("sco-mic-helper", "", "path to SCO-Microphone-Capture.app executable (built by tools/Build-SCO-Microphone-Capture.sh)")
		scoAudioHelper               = flag.String("sco-audio-helper", "", "path to the bidirectional SCO-Audio-Bridge.app executable")
		scoPlay                      = flag.Bool("sco-play", false, "play the USB/IP SCO smoke-test WAV through the default macOS output")
		verbose                      = flag.Bool("verbose", false, "verbose protocol logging")
		ownerPID                     = flag.Int("owner-pid", 0, "stop this server when its launching process exits")
		autoAttach                   = flag.Bool("auto-attach", false, "attach radio 1-1 automatically (console mode)")
		autoConnect                  = flag.Bool("auto-connect", false, "after radio 1-1 is imported, connect to the configured virtual audio peer and query SDP (macOS only)")
		manualConnect                = flag.Bool("manual-connect", false, "disable config-file auto-connect for this run")
		autoConnectAddress           = flag.String("auto-connect-address", "", "override the BD_ADDR used by --auto-connect (default: configured audio accessory)")
		autoConnectOutputName        = flag.String("auto-connect-output-name", "", "after successful A2DP SDP discovery, select this Core Audio output (defaults to the configured audio accessory name)")
		output                       = flag.String("output", "", "directory for captured Bluetooth media and logs")
		console                      = flag.Bool("console", true, "run without the graphical user interface")
	)
	flag.Parse()

	if *licenses {
		fmt.Println("usbip-win2 license (embedded for binary redistribution):")
		fmt.Println()
		fmt.Println(usbipWin2License)
		return
	}

	if *selftest {
		if err := runSelfTest(); err != nil {
			log.Fatalf("SELFTEST FAILED: %v", err)
		}
		fmt.Println("SELFTEST PASSED")
		return
	}

	if *output == "" {
		base, err := os.UserCacheDir()
		if err != nil || base == "" {
			base = "."
		}
		*output = filepath.Join(base, "VirtualBluetoothDeviceStudio")
	}
	if err := os.MkdirAll(*output, 0o755); err != nil {
		log.Fatalf("cannot create output folder: %v", err)
	}
	if *scoUSBIPSmoke {
		if *scoCaptureMic && *scoMicTestTone {
			log.Fatal("choose either --sco-capture-mic or --sco-mic-test-tone")
		}
		if (*scoCaptureMic || *scoMicTestTone) && *scoSendTestTone {
			log.Fatal("--sco-send-test-tone cannot be combined with a microphone or helper-tone stream")
		}
		var err error
		if *scoUSBIPServer != "" {
			err = runSCOUSBIPClient(*scoUSBIPServer, *scoUSBIPBusID, *scoPeerAddress, *output, *scoPlay, *scoSendTestTone, *scoCaptureMic, *scoMicTestTone, *scoMicHelper)
		} else {
			err = runSCOUSBIPSmoke(*output, *scoPlay, *scoCaptureMic, *scoMicTestTone, *scoMicHelper)
		}
		if err != nil {
			log.Fatalf("USB/IP HFP/SCO audio smoke failed: %v", err)
		}
		return
	}

	loadConfig()
	appConfig := getCurrentConfig()
	if *audioCablePairs > 0 {
		var err error
		appConfig, err = audioCablePairConfig(*audioCablePairs)
		if err != nil {
			log.Fatal(err)
		}
		setCurrentConfig(appConfig)
		log.Printf("Split Bluetooth audio-cable profile enabled: %d A2DP output and %d HFP input peers", *audioCablePairs, *audioCablePairs)
		for _, device := range appConfig.Devices {
			log.Printf("Audio cable peer: %s kind=%s address=%s cable=%d", device.Name, device.Kind, device.Address, device.CableIndex)
		}
	}
	connectOnImport := appConfig.AutoConnect || *autoConnect
	if *manualConnect {
		connectOnImport = false
	}
	connectAddress := appConfig.AutoConnectAddress
	connectOutputName := appConfig.AutoConnectOutputName
	if *autoConnectAddress != "" {
		connectAddress = *autoConnectAddress
	}
	if *autoConnectOutputName != "" {
		connectOutputName = *autoConnectOutputName
	}
	if connectAddress == "" {
		for _, device := range enabledAccessories(appConfig) {
			switch device.Kind {
			case DeviceAudioHeadset, DeviceAudioSpeaker, DeviceAudioHandsFree:
				connectAddress = device.Address
				break
			}
			if connectAddress != "" {
				break
			}
		}
	}
	if connectOutputName == "" {
		for _, device := range enabledAccessories(appConfig) {
			if device.Address == connectAddress {
				switch device.Kind {
				case DeviceAudioHeadset, DeviceAudioSpeaker, DeviceAudioHandsFree:
					connectOutputName = device.Name
				}
			}
			if connectOutputName != "" {
				break
			}
		}
	}
	if connectOnImport && connectAddress == "" {
		log.Fatal("auto-connect requested, but no enabled audio accessory has a Bluetooth address")
	}
	if connectOnImport {
		if _, err := parseBDAddr(connectAddress); err != nil {
			log.Fatalf("invalid auto-connect address %q: %v", connectAddress, err)
		}
	}
	if *audioOnly {
		cfg := getCurrentConfig()
		filtered := cfg.Devices[:0]
		for _, device := range cfg.Devices {
			switch device.Kind {
			case DeviceAudioHeadset, DeviceAudioSpeaker, DeviceAudioHandsFree, DeviceAudioLegacy:
				filtered = append(filtered, device)
			}
		}
		cfg.Devices = filtered
		setCurrentConfig(cfg)
		log.Printf("Audio-only diagnostic mode: %d configured audio accessory/ies enabled; HID advertisements suppressed", len(filtered))
	}

	if runtime.GOOS == "windows" && !*console {
		if err := runGUI(*listen, *output, *verbose); err != nil {
			log.Printf("GUI stopped: %v", err)
		}
		return
	}

	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds)
	logPath := filepath.Join(*output, "VirtualBluetoothDeviceStudio.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		log.Fatalf("cannot create diagnostic log: %v", err)
	}
	defer logFile.Close()
	log.SetOutput(io.MultiWriter(os.Stdout, logFile))

	fmt.Printf("Virtual Bluetooth Device Studio %s\n", appVersion)
	fmt.Println("Configured accessories are exported behind virtual USB Bluetooth radio 1-1.")
	fmt.Println("Supported profiles: A2DP/HFP audio, keyboard, mouse, keyboard+mouse and gamepad HID.")
	fmt.Printf("Output directory: %s\n\n", *output)

	speed := uint32(3)
	if *usbSpeed == "full" {
		speed = 2
	} else if *usbSpeed != "high" {
		log.Fatalf("invalid --usb-speed %q (expected full or high)", *usbSpeed)
	}
	if *usbSCOAsBulk {
		log.Printf("EXPERIMENT: active HFP voice alternate endpoints are advertised as USB Bulk; this tests whether the host will submit HCI SCO data over a Bulk pipe")
	}
	if *usbHoldSCOAlt && !*usbSCOAsBulk {
		log.Fatal("--usb-experiment-hold-sco-alt requires --usb-diagnostic-sco-as-bulk")
	}
	if *broadcomTestProfile {
		log.Printf("WARNING: local Broadcom interoperability test profile enabled (USB VID/PID 0A5C:21E8); do not ship this identity")
	}
	if *csrUSBHCITestProfile {
		log.Printf("WARNING: local CSR USB HCI discovery profile enabled (USB VID/PID 0A12:0001); this is an identity probe, not CSR firmware emulation")
	}
	if *csrUSBHCITestProfile && (*broadcomTestProfile || *intelUSBIdentityTest || *intelReferenceDescriptorTest || *intelHCIResponseTest) {
		log.Fatal("choose only one local USB identity test profile")
	}
	if (*intelUSBIdentityTest || *intelReferenceDescriptorTest || *intelHCIResponseTest) && *broadcomTestProfile {
		log.Fatal("choose only one local USB identity test profile")
	}
	if *intelHCIResponseTest && !*intelUSBIdentityTest && !*intelReferenceDescriptorTest {
		log.Fatal("--intel-hci-response-test-profile requires an Intel descriptor or identity test profile")
	}
	if *intelUSBIdentityTest {
		log.Printf("WARNING: local Intel 8087:0032 identity clone enabled; physical controller must be captured; never ship this identity")
	}
	if *intelReferenceDescriptorTest {
		log.Printf("WARNING: local Intel descriptor-only test enabled with project VID/PID CAFE:4011; never ship this test profile")
		if *intelHCIResponseTest {
			log.Printf("Intel reference profile: captured USB descriptors; HCI replies match the recorded 2026-12-14 exchange, not every controller state")
		} else {
			log.Printf("Intel reference profile: exact captured USB descriptors; generic HCI replies remain active")
		}
	}
	if *intelHCIResponseTest {
		log.Printf("WARNING: local Intel HCI response profile enabled; replies match the recorded capture exchange, with a synthetic local address and neutralized private command inputs")
	}
	if *usbHCIEventPacket != 16 && *usbHCIEventPacket != 64 {
		log.Fatalf("invalid --usb-hci-event-max-packet %d (expected 16 or 64)", *usbHCIEventPacket)
	}
	if *usbBCDUSB < -1 || *usbBCDUSB > 0xFFFF || *usbBCDDevice < -1 || *usbBCDDevice > 0xFFFF {
		log.Fatal("USB BCD descriptor values must fit in 16 bits")
	}
	server := NewUSBIPServerWithIdentity(*listen, *output, *verbose, speed, *broadcomTestProfile)
	if *ownerPID > 0 {
		// A forcibly closed GUI must not leave a listener or audio session behind.
		go func(parent int) {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for range ticker.C {
				if os.Getppid() != parent {
					_ = server.Stop()
					return
				}
			}
		}(*ownerPID)
	}
	if *cableRoutesFile != "" {
		stopRoutes, err := server.watchCableRoutes(*cableRoutesFile, *audioCablePairs, *driverPCMSocket)
		if err != nil {
			log.Fatalf("Invalid cable routes: %v", err)
		}
		defer stopRoutes()
		if *cableTapHelper != "" {
			stopTaps, err := server.startCableTapOutputs(*cableTapHelper, *audioCablePairs)
			if err != nil {
				log.Fatalf("CoreAudio cable inputs: %v", err)
			}
			defer stopTaps()
		}
		if *cableSpeakerHelper != "" {
			if *cableTapHelper == "" {
				log.Fatal("--cable-speaker-helper requires --cable-tap-helper")
			}
			stopSpeakers, err := server.startCableSpeakerTaps(*cableSpeakerHelper, *audioCablePairs)
			if err != nil {
				log.Fatalf("CoreAudio cable playback: %v", err)
			}
			defer stopSpeakers()
		}
	} else if *cableTapHelper != "" || *cableSpeakerHelper != "" {
		log.Fatal("CoreAudio cable helpers require --cable-routes-file")
	}
	if connectOnImport {
		if runtime.GOOS != "darwin" {
			log.Fatal("--auto-connect is supported only on macOS; use the Bluetooth-Connect CLI on the Mac host")
		}
		server.SetOnImport(func(busid string) {
			if busid != "1-1" {
				return
			}
			log.Printf("Auto-connect enabled: will request a macOS baseband connection and SDP query to %s after USB/IP import", connectAddress)
			if err := autoConnectBluetoothPeer(connectAddress, connectOutputName); err != nil {
				log.Printf("Auto-connect attempt failed: %v", err)
			}
		})
		log.Printf("Auto-connect enabled for USB/IP radio 1-1, peer %s; disable with --manual-connect", connectAddress)
	}
	if *csrUSBHCITestProfile {
		for _, device := range server.devices {
			device.identity = csrUSBHCITestIdentity()
			device.csrReference = true
			device.speed = 2
			device.info.Speed = 2
			device.info.VendorID = device.identity.VendorID
			device.info.ProductID = device.identity.ProductID
			device.info.BCDDevice = device.identity.BCDDevice
			device.info.DeviceClass = device.identity.DeviceClass
			device.info.DeviceSubClass = device.identity.DeviceSubClass
			device.info.DeviceProtocol = device.identity.DeviceProtocol
			device.info.NumInterfaces = 2
			device.product = device.identity.ProductID
			device.controllerName = ""
			device.hci.SetCSRTestProfile(true)
		}
	}
	for _, device := range server.devices {
		if *intelReferenceDescriptorTest {
			// Hold the captured Intel descriptor topology constant while changing
			// only VID/PID. This avoids matching IntelBluetoothFirmware on the
			// known 8087:0032 identity and attributes any remaining HCI traffic.
			device.identity = intel80870032TestIdentity()
			device.identity.VendorID = usbVendorID
			device.identity.ProductID = 0x4011
			device.intelReference = true
			device.speed = 2
			device.info.Speed = 2
			if os.Getenv("VCOM_USBIP_HIGH_SPEED_EXPERIMENT") == "1" && *usbSpeed == "high" {
				device.speed, device.info.Speed = 3, 3
				log.Printf("Experimental Intel descriptor profile: USB high speed enabled")
			}
			device.info.VendorID = device.identity.VendorID
			device.info.ProductID = device.identity.ProductID
			device.info.BCDDevice = device.identity.BCDDevice
			device.info.DeviceClass = device.identity.DeviceClass
			device.info.DeviceSubClass = device.identity.DeviceSubClass
			device.info.DeviceProtocol = device.identity.DeviceProtocol
			device.info.NumInterfaces = 2
			device.product = device.identity.ProductID
			device.controllerName = "Intel Descriptor Generic Test Clone"
			device.serial = ""
			device.eventPacketSize = 64
			// HCI response emulation must not silently change the captured USB
			// topology. The internal Intel reference has only interface 0 alt 0;
			// the optional Bulk Serialization alt is a separate A/B test.
			device.omitBulkSerializationAlt = !*intelBulkAltTest
		}
		if *usbTestVendorID >= 0 || *usbTestProductID >= 0 {
			if (!*intelReferenceDescriptorTest && !*broadcomTestProfile) ||
				*usbTestVendorID > 0xFFFF || *usbTestProductID > 0xFFFF {
				log.Fatal("test VID/PID overrides require an Intel-descriptor or Broadcom test profile and 16-bit values")
			}
			if *usbTestVendorID >= 0 {
				device.identity.VendorID = uint16(*usbTestVendorID)
				device.info.VendorID = uint16(*usbTestVendorID)
			}
			if *usbTestProductID >= 0 {
				device.identity.ProductID = uint16(*usbTestProductID)
				device.info.ProductID = uint16(*usbTestProductID)
				device.product = uint16(*usbTestProductID)
			}
		}
		if *internalBTProductNameTest {
			if !*intelReferenceDescriptorTest && !*intelUSBIdentityTest {
				log.Fatal("--usb-internal-bt-product-name-test-profile requires an Intel descriptor test profile")
			}
		}
		if *usbTestProductName != "" {
			if !*intelReferenceDescriptorTest && !*intelUSBIdentityTest {
				log.Fatal("--usb-test-product-name requires an Intel descriptor test profile")
			}
			if *internalBTProductNameTest {
				log.Fatal("--usb-test-product-name cannot be combined with --usb-internal-bt-product-name-test-profile")
			}
			if len(utf16.Encode([]rune(*usbTestProductName))) > 126 {
				log.Fatal("--usb-test-product-name exceeds the USB string descriptor limit of 126 UTF-16 code units")
			}
			if *usbOmitStrings {
				log.Fatal("--usb-test-product-name cannot be combined with --usb-omit-device-strings")
			}
		}
		if *intelHCIResponseTest {
			device.hci.SetIntelTestProfile(true)
		}
		if *intelUSBIdentityTest {
			device.identity = intel80870032TestIdentity()
			device.intelReference = true
			device.speed = 2
			device.info.Speed = 2
			device.info.VendorID = device.identity.VendorID
			device.info.ProductID = device.identity.ProductID
			device.info.BCDDevice = device.identity.BCDDevice
			device.info.DeviceClass = device.identity.DeviceClass
			device.info.DeviceSubClass = device.identity.DeviceSubClass
			device.info.DeviceProtocol = device.identity.DeviceProtocol
			device.info.NumInterfaces = 2
			device.product = device.identity.ProductID
			device.controllerName = "Intel 8087:0032 Local Test Clone"
			device.serial = ""
			device.eventPacketSize = 64
			device.omitBulkSerializationAlt = true
			device.hci.SetIntelTestProfile(true)
		}
		if *internalBTProductNameTest {
			// Apply after either identity profile so this can test the internal
			// product name with both generic and exact 8087:0032 identities.
			device.identity.ProductIndex = 1
			device.identity.Product = "Bluetooth USB Host Controller"
			device.hci.SetInternalNameVSCProfile(true)
			log.Printf("LOCAL TEST ONLY: enabling internal-product-name VSC test mode; FC79 is synthetic and FCFE defaults to parser-progress candidate 00:04:00:02 (not hardware-captured)")
		}
		if *usbTestProductName != "" {
			device.identity.ProductIndex = 1
			device.identity.Product = *usbTestProductName
			if *usbTestProductName == "Bluetooth USB Host Controller" {
				device.hci.SetInternalNameVSCProfile(true)
				log.Printf("LOCAL TEST ONLY: enabling internal-product-name VSC test mode; FC79 is synthetic and FCFE defaults to parser-progress candidate 00:04:00:02 (not hardware-captured)")
			}
			log.Printf("LOCAL TEST ONLY: USB product string set to %q", device.identity.Product)
		}
		if *intelBulkAltTest {
			if !*intelUSBIdentityTest && !*intelReferenceDescriptorTest {
				log.Fatal("--intel-usb-bulk-alt-test-profile requires an Intel identity or descriptor test profile")
			}
			device.omitBulkSerializationAlt = false
		}
		if *broadcomStandardClass {
			if !*broadcomTestProfile {
				log.Fatal("--broadcom-standard-device-class requires --broadcom-bcm20702-test-profile")
			}
			device.identity.DeviceClass = 0xE0
			device.identity.DeviceSubClass = 0x01
			device.identity.DeviceProtocol = 0x01
			device.info.DeviceClass = 0xE0
			device.info.DeviceSubClass = 0x01
			device.info.DeviceProtocol = 0x01
			device.broadcomStandardClass = true
		}
		if *broadcomMinimalHCI {
			if !*broadcomTestProfile {
				log.Fatal("--broadcom-minimal-e0-hci requires --broadcom-bcm20702-test-profile")
			}
			device.identity.DeviceClass = 0xE0
			device.identity.DeviceSubClass = 0x01
			device.identity.DeviceProtocol = 0x01
			device.info.DeviceClass = 0xE0
			device.info.DeviceSubClass = 0x01
			device.info.DeviceProtocol = 0x01
			// The minimal fixture exposes only HCI and SCO interfaces. The
			// default Broadcom test identity reports four interfaces for the
			// full diagnostic/DFU reference descriptor, so keep USB/IP import
			// metadata consistent with this two-interface configuration.
			device.info.NumInterfaces = 2
			device.broadcomMinimalHCI = true
		}
		device.eventPacketSize = uint16(*usbHCIEventPacket)
		if *usbBCDUSB >= 0 {
			device.identity.BCDUSB = uint16(*usbBCDUSB)
		}
		if *usbBCDDevice >= 0 {
			device.identity.BCDDevice = uint16(*usbBCDDevice)
			device.info.BCDDevice = uint16(*usbBCDDevice)
		}
		if *usbOmitStrings {
			device.identity.ManufacturerIndex = 0
			device.identity.ProductIndex = 0
			device.identity.SerialIndex = 0
		}
		device.advertiseIdleSCO = !*usbOmitIdleSCO
		device.includeIAD = *usbIAD
		device.omitBulkSerializationAlt = *usbOmitHCIAlt
		device.spoofSCOAsBulk = *usbSCOAsBulk
		device.holdSCOAlternateExperiment = *usbHoldSCOAlt
		if *usbBulkOnly {
			if device.omitBulkSerializationAlt || *usbSCOAsBulk || !device.intelReference {
				log.Fatal("bulk-only experiment requires the Intel reference profile with Bulk Serialization enabled")
			}
			device.bulkOnlyExperiment = true
			log.Printf("EXPERIMENT: SCO streaming alternates removed; HFP audio requires host selection of interface 0 alt 1")
		}
		if *usbLegacyProtocol {
			device.identity.DeviceProtocol = 0x04
			device.info.DeviceProtocol = 0x04
		}
		if *intelUSBIdentityTest || *intelReferenceDescriptorTest {
			// These values are the remaining tested Intel HCI descriptor fields.
			device.eventPacketSize = 64
			if *intelHCI16EventTest {
				device.eventPacketSize = 16
				device.intelEventPacketSizeExplicit = true
			}
			// Keep the captured Intel topology byte-for-byte by default. Select
			// interface 0 alt 1 only through --intel-usb-bulk-alt-test-profile.
			device.omitBulkSerializationAlt = !*intelBulkAltTest
		}
	}
	if *cableCaptureWindow < 0 || *cableCaptureWindow > 30 {
		log.Fatal("cable monitor window must be between 0 and 30 seconds")
	}
	server.SetCableCaptureWindow(*cableCaptureWindow)
	server.SetSCOTestTone(*scoTestTone)
	server.SetSCOInputTestTone(*scoInputTestTone)
	if *scoInputTestTone {
		log.Printf("SCO-IN measurement fixture enabled: virtual headset microphone emits a 440 Hz signal; this is not live microphone audio")
	}
	if *audioCablePairs > 0 {
		// Cable pairs route decoded A2DP PCM directly to the paired HFP
		// microphone in memory. They do not use the Mac's physical audio I/O.
		log.Printf("Bluetooth cable audio routing enabled for %d pair(s); no host audio bridge required", *audioCablePairs)
	} else if runtime.GOOS == "darwin" {
		helper := *scoAudioHelper
		if helper == "" {
			helper = locateSCOAudioBridgeHelper()
		}
		if helper != "" {
			server.SetSCOAudioBridgeFactory(func() (SCOAudioBridge, error) {
				return newProcessSCOAudioBridge(helper), nil
			})
			server.SetA2DPAudioOutputFactory(func() (AudioPCMOutput, error) {
				return newProcessA2DPAudioOutput(helper), nil
			})
			log.Printf("Core Audio HFP bridge enabled: %s", helper)
		} else {
			log.Printf("Core Audio HFP/A2DP bridge unavailable: no bundled helper found; provide a built helper with --sco-audio-helper")
		}
	}
	scheduleAutoAttach(*autoAttach)
	if err := server.Run(); err != nil {
		log.Fatalf("server stopped: %v", err)
	}
}

func locateSCOAudioBridgeHelper() string {
	relative := filepath.Join(".mac-toolchain", "SCO-Audio-Bridge.app", "Contents", "MacOS", "SCO-Audio-Bridge")
	candidates := []string{}
	if executable, err := os.Executable(); err == nil {
		contentsMacOS := filepath.Dir(executable)
		candidates = append(candidates,
			filepath.Join(contentsMacOS, "..", "Helpers", "SCO-Audio-Bridge.app", "Contents", "MacOS", "SCO-Audio-Bridge"),
			filepath.Join(contentsMacOS, "..", "Resources", relative),
		)
	}
	candidates = append(candidates, relative)
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}
