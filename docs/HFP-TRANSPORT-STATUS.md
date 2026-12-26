# HFP transport status

## Bulk-only experiment

Launch the developer build with `--bluetooth-bulk-only-experiment` to
remove the voice interface's streaming alternates and leave interface 0
alternate 1 available. The profile now preserves interface 1 alternate 0's
two zero-bandwidth isochronous endpoints, as shown by the Bluetooth USB
transport descriptor table. Active voice alternates remain unavailable.
The normal GUI launch retains the legacy voice descriptors.

## Verification

The bulk integration test now drives an HFP hands-free peer through the real
USB/IP Bulk Serialization endpoint: it connects ACL, negotiates L2CAP RFCOMM,
opens the RFCOMM DLCI, completes the HFP service-level AT exchange, then sets
up SCO. It reads 300 ms of generated 440 Hz SCO PCM from bulk IN and sends an
SCO PCM packet through bulk OUT, verifying that the controller receives it.
This establishes the emulator's end-to-end HFP/SCO bulk path in an offline
peer simulation. It does not show that macOS chooses Bulk Serialization or
that the live Bluetooth host sends or receives audio on that path.

The entitlement-free `--sco-usbip-smoke` CLI path now performs the same HFP
service-level exchange over a real localhost USB/IP TCP connection before
setting up SCO. Its test validates 80 received PCM packets (2,400 samples at
440 Hz), sends 80 reverse SCO packets, and checks the server-decoded reverse
PCM recording for the expected tone. It skips unrelated asynchronous HCI
events between SCO packets. This gives a repeatable application
diagnostic without USB host-controller attachment; the peer and audio are
simulated, so it remains an emulator-path check rather than a live Mac HFP
audio result.

On 2026-12-25, the targeted Bulk-only descriptor and serialized HCI/SCO
round-trip tests passed. The updated RFCOMM/HFP-SLC/SCO Bulk Serialization
integration test and the localhost USB/IP CLI smoke test both passed. The full
Go suite also passed when run with local
loopback access enabled. The HFP diagnostics Python suite passed all seven
cases, including bulk host-selection, per-direction SCO, and PCM-probe metric
reporting.
The universal signed diagnostics app was built to
`build/Virtual Audio Cables via Bluetooth Bulk Diagnostics Test.app` and its
deep signature/entitlements were validated by the build script. It was not
launched, so the existing Bluetooth session was left untouched.
Running that analyzer on the recorded live server log reports
`host_did_not_select_bulk_serialization`; the probe reports `passed=false`,
`peak=0`, `rms_dbfs=-160`, and `tone_fraction=0`.
This verifies emulator logic, USB/IP packet handling, and diagnostic
classification; live macOS selection of interface 0 alternate 1 and audible
HFP input/output are still unverified after the descriptor correction.

The 2026-12-25 live log now contains 17 HFP service-level connections and 14
synchronous setup/completion pairs. It contains no
successful interface-0-alt-1 transition, no bulk-SCO packets, and no
isochronous requests. The saved audio probe measured silence. The most recent
active Test Audio probe opened the A2DP output and HFP input. The server
received 315 A2DP media packets and wrote a decoded PCM WAV with approximately
440.6 Hz and -23.1 dBFS. At 11:05:12 macOS then issued HCI synchronous setup;
the controller reported SCO complete. No USB SCO packet followed because
macOS did not select Bulk Alt 1. The HFP input probe measured silence (`peak=0`,
`rms_dbfs=-160`). This live test disproves the earlier suspicion that no app
had opened the audio devices: the audio trigger runs and reaches HCI SCO, while
the remaining observed boundary is host USB transport selection. The
diagnostic reports `latest_hfp_attempt` independently so older attempts do
not mask a newer stage. When Test Audio fails, the GUI now checks that latest
SLC/SCO attempt and adds a plain-language transport failure if Bulk
Serialization was not selected. This keeps probe failure separate from the
transport diagnosis.

## Fact check: USB interface and packet framing

The proposed workaround that selects interface 1 alternate 1 for Bulk SCO is
not compatible with these descriptors. Interface 1 alternate 1 is a legacy
SCO isochronous setting. Bulk Serialization is interface 0 alternate 1; the
Bluetooth host must select it. In Bulk mode each HCI Synchronous Data packet
uses the H:4 packet indicator `0x03`, followed by the normal three-byte SCO
header and its payload. The emulator's bulk round-trip test covers this
framing in both directions. A separate `0x05` HCI ISO packet fixture tests
packet validation only; it is not HFP audio.

The latest live Test Audio run already opened the audio devices and reached
SCO connection complete. Restarting a different app build is needed to test
new source changes, but does not itself make macOS select interface 0 alt 1.
Using `IOUSBHostInterface.selectAlternateSetting` from another process is not
a safe way around the host's decision: Apple documents that it aborts pending
I/O and closes the interface's open pipes.

Offline descriptor and serialized HCI/SCO round-trip tests cover the emulator
path. They do not prove that macOS selects the bulk alternate or delivers live
audio through it.

Linux `btusb` upstream has explicit Bulk Serialization support: it identifies
interface 0 alternate 1 by the pair of bulk endpoints without an interrupt
endpoint, selects alternate 1 during probe, then carries all HCI packet types
with H:4 packet indicators over bulk. In that mode it does not claim or switch
the isochronous interface. This is a useful host-side reference, but it does
not establish equivalent support in Apple's macOS Bluetooth host driver.

## Related upstreams

- HFPilot uses BTstack and private Skywalk channels for the built-in
  controller. Its documented test target is Apple silicon with BCM4388.
  It requires system Bluetooth to be off while it owns the controller.
  This Mac reports x86_64. Its transport does not target our virtual USB
  controller, so it cannot directly replace our USB transport.
- MacIntercom routes existing Core Audio devices. It can help with
  application-level audio routing but does not implement a USB HCI
  transport. Its repository is GPL-3.0.
- AppleBluetooth/IntelBluetoothFamily demonstrates a macOS kernel-extension
  transport layered onto Apple's IOBluetoothFamily and lists Intel 8087:0032
  among supported controllers. Its README's install path uses kexts in EFI
  and a reboot; it is a host-driver replacement/reference, not a user-space
  mechanism to switch an already-owned USB interface. The repository is
  GPL-2.0, so its implementation cannot be copied into this BSD-2-Clause app
  without resolving licensing first.
- Issue 4749 proposes private AirPods audio properties. These depend on
  the Apple audio driver and supported AirPods; they do not establish
  generic HFP or bulk transport support for an emulated headset.

Sources

- https://github.com/maratsarbasov/HFPilot
- https://github.com/thebutterzone/macintercom
- https://github.com/AppleBluetooth/IntelBluetoothFamily
- https://github.com/vorssaint/vorssaint-utils/issues/4749
- https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v7.0/out/en/host-controller-interface/usbtransport-layer-hci-usb--specification.html
- https://kernel.googlesource.com/pub/scm/linux/kernel/git/torvalds/linux/+/23c62304dde29abe92013d85910d03a77dada35d/drivers/bluetooth/btusb_main.c

## Bulk Serialization live test

The GUI's normal profile advertises optional standard interface 0 alternate 1.
The bulk-only experiment additionally removes voice streaming alternates while
keeping the spec's zero-bandwidth interface 1 alternate 0 endpoints.
The live test on 2026-12-25 reached HFP service-level and synchronous
connection establishment. macOS did not select the bulk alternate.
It selected interface 1 alternate 2, then alternate 0 about 0.85 ms later.
No isochronous requests reached the emulator and the audio probe measured
silence. Bulk-only HFP on this host remains unverified. The application
cannot force the host to select an alternate setting.

## Observed on the test Mac

The virtual controller enumerates and the HFP service-level connection is
established. In the recorded session, macOS requested interface 1 alternate 2
and then alternate 0 roughly one millisecond later. A2DP media packets were
observed separately. The Core Audio cable probe reported zero input energy.
These observations do not establish the reason for the alternate reset.

## What the software tests establish

The Go tests cover SBC decoding, PCM routing, SCO packet construction and USB
fragment reconstruction. The 32-route test checks isolation and route-change
flushing. These tests run without a macOS Bluetooth connection and cannot
establish native SCO transfer or continuous playback.

## Next live measurement

Use the build containing USB transport diagnostics and run Test Audio. When
alternate 1 is closed, the server logs `USB SCO alternate closed` with
`iso_in_requests` and `iso_out_requests`. Zero counts mean no accepted
isochronous requests reached the emulator during that alternate. Counts
above zero establish requests only. Check the probe's RMS and tone fraction
to establish signal delivery.

For Bulk Serialization, the decisive host-side event is
`SET_INTERFACE(interface=0, requestedAlt=1)`. After that, verify HCI event
indicator `0x04`, SCO indicator `0x03`, and bidirectional SCO bulk packet
counters. HFP setup completion alone does not show that the host selected the
bulk mode.

## Alternatives

The Bluetooth Core USB specification defines legacy SCO on isochronous
endpoints. Optional Bulk Serialization requires host selection of interface
0 alternate 1. Advertising it does not force macOS to select it. In this
mode, classic HFP/SCO still uses a synchronous Bluetooth radio link, but its
HCI Synchronous Data packets (indicator `0x03`) travel over USB bulk endpoints;
the USB isochronous endpoints are not used. HCI ISO Data (indicator `0x05`)
is a different packet type and is not the HFP/SCO audio path. The offline HFP
round-trip test exercises `0x03` in both directions; its separate parser
fixture for `0x05` is only a structural packet-validation check.

The emulator also contains optional Core Audio process-tap helpers
(`cable_taps.go`). These use a separate audio path and may require additional
privacy permissions and aggregate devices. They are disabled in the Bluetooth
GUI. They cannot establish that Bluetooth HFP works, and should be evaluated
separately before enabling them.

## macOS alternate-setting ownership

Apple's `IOUSBHostInterface.selectAlternateSetting` issues `SET_INTERFACE`,
but it also aborts pending pipe I/O and closes every open pipe on that
interface. DriverKit documents that only one service at a time can open an
interface session. A second app therefore cannot safely force interface 0
alternate 1 while the Bluetooth host service owns the controller; attempting
to seize the interface risks disrupting the active Bluetooth session. The
diagnostic tool reports `host_did_not_select_bulk_serialization` when HFP/SCO
setup completed but the bulk-only run has no successful interface-0-alt-1
transition. If bulk is selected, it separately reports missing SCO flow in
each direction. The emulator now logs a one-time `HFP bulk-only blocked`
message one second after successful SCO setup if the link is still active and
the host still has not selected bulk. The app CLI `diagnose` reports the same
transport boundary and includes saved PCM-probe metrics when available.

## Host-driver precedent

The upstream Linux `btusb` implementation makes the missing host-side step
explicit. It detects interface 0 alternate 1 when that alternate has a bulk
IN/OUT pair and no interrupt endpoint, selects it during controller probe,
then routes H:4-framed HCI traffic, including synchronous data, over bulk and
does not claim the isochronous interface. If the selection fails, it keeps
legacy mode. This is host-driver behavior; advertising the alternate from the
virtual controller does not itself switch macOS into Bulk Serialization.

References:

- [Bluetooth Core USB transport, Bulk Serialization requirements](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v7.0/out/en/host-controller-interface/usbtransport-layer-hci-usb--specification.html)
- [Linux `btusb` Bulk Serialization support](https://github.com/torvalds/linux/commit/c2163c83e76b988746b0145b954b58e7f7187e3f)

## Recheck 2026-12-25

The focused Go test run passed the Bulk-only descriptor, warning, malformed
packet, queue-preservation, and HFP/SCO round-trip cases. The round-trip
logged a successful interface-0-alt-1 selection and SCO traffic in both
directions inside the simulated USB/IP peer test. This remains an offline
emulator result.

The newly rebuilt universal app passed verification in the build process,
but failed an independent `codesign --verify --deep --strict
--all-architectures` check afterward with `invalid signature (code or
signature have been modified)` in x86_64. The user keychain search list was
found to contain malformed paths and reset to the existing login keychain;
its identities later became unavailable again. The current build is not
independently signature-verified and was not launched. No live Bluetooth
session was touched.

## Host-side alternate-setting attempt

`cmd/usb-host-alt-switch` adds a narrow IOUSBHost diagnostic for the
synthetic `CAFE:4011` controller. It requests only interface 0 alternate 1;
it does not send HCI Reset or SCO commands. Its safe no-device run reports
`No matching configured virtual AppleUSBUserHCI interface is registered`.
The IORegistry at the time contained only the built-in `8087:0032`, owned by
`bluetoothd`, so the physical controller was not targeted.

The app's controller-hold attach path calls the privileged controller-capture
broker through `osascript` and then requests a `bluetoothd` restart. The
host-side switch could not be attempted without that attach step. The
attempted hold was stopped while waiting for privileged capture; no virtual
controller appeared and no alternate-setting change occurred. This leaves
the macOS IOUSBHost selection result untested.

Apple API references:

- https://developer.apple.com/documentation/iousbhost/iousbhostinterface/selectalternatesetting%28_%3A%29
- https://developer.apple.com/documentation/usbdriverkit/iousbhostinterface/open?language=objc

Specification: https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v7.0/out/en/host-controller-interface/usbtransport-layer-hci-usb--specification.html

## Live capture authorization recheck 2026-12-25

The app runs `BluetoothCaptureBroker.sh` through macOS's administrator
authorization sheet. A nonprivileged `IOUSBHostDevice` capture failed with
`IOUSBHostErrorDomain -536870174` (`kIOReturnNotPermitted`); Apple's
`IOUSBHostObjectInitOptionsDeviceCapture` documentation requires root, or
`com.apple.vm.device-access` together with `IOServiceAuthorize`. The managed
USB host-controller entitlement is a separate capability.

The capture helper's extra HCI entitlement was removed so it inherits the
parent app's sandbox entitlements. Its signature and the rebuilt x86_64 app
bundle passed strict `codesign` verification while the temporary signing
keychain was available. A later independent verification, after that keychain
was removed, returned `CSSMERR_TP_NOT_TRUSTED`; the app itself still launched.
The live retry reached the
administrator authorization step but returned AppleScript error `-60005`
(administrator username or password was incorrect). The root capture helper
did not open, so this run produced no USB/IP controller attach, HFP SLC, SCO
packets, or audio measurement. This is an authorization blocker; HFP transport
behavior remains untested in this run.

References:

- [Apple: IOUSBHostObjectInitOptionsDeviceCapture](https://developer.apple.com/documentation/iousbhost/iousbhostobjectinitoptions/devicecapture)
- [Apple: IOKit `kIOReturnNotPermitted`](https://developer.apple.com/documentation/iokit/1580096-ioreturn/kioreturnnotpermitted)

## Existing session evidence

Session `25C08E10-F332-4EE1-9874-24DB4E8CDD45` records HFP service-level
connection and SCO establishment (`acl=0x000B`, `sco=0x0042`). At
18:11:02 and 18:11:12 the host selected interface 1 alternate 2 and
immediately returned to alternate 0. Both requests reported success and
`bulkSerialized=false`. These events establish signaling and link setup,
but do not establish bidirectional PCM delivery. The subsequent privileged
capture attempt expired without a capture log; its outcome is unverified.

## Host transport selection

Bluetooth Core 7.0 section 2 and section 7 require legacy USB transport and
make Bulk Serialization optional. The host selects the first interface's
bulk alternate with SET_INTERFACE. The Linux btusb implementation explicitly
implements that selection. Its behavior does not establish support in Apple's
driver. Advertising the alternate alone cannot require macOS to select it.

- [Bluetooth Core USB transport specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v7.0/out/en/host-controller-interface/usbtransport-layer-hci-usb--specification.html)
- [Linux btusb bulk support change](https://github.com/torvalds/linux/commit/c2163c83e76b988746b0145b954b58e7f7187e3f)

The diagnostic report now records elapsed milliseconds between successful
voice alternate selections and the next setting. Failed requests do not end
the measurement. This measures the host's selection lifetime and does not
identify why the host changed it.

An independent implementation describes a bounded ring and frame scheduling
for forwarding physical isochronous USB devices through IOUSBHost. It uses
a physical device and a guest stack, so it does not demonstrate Bulk
Serialization support in Apple's Bluetooth host driver or in our virtual
controller interface. See [OSMates ADR-0208](https://github.com/osmates/osmates/blob/main/docs/adr/0208-isochronous-usb-devices-on-the-engine.md).

## Host diagnostic test, 2026-12-26

The signed `build/host-diagnostics` build recorded a rejected native message
at endpoint 0x81 in `usb-host.log`: `native adapter requires a
completion-bearing endpoint transfer`. Its type was not recorded in that
build. The detailed build adds type and control fields to this error.

The live probe reported 272 input callbacks, 234 output callbacks, no enqueue
errors, peak 0 and -160 dBFS. The driver bridge observed nonzero PCM with no
socket errors. HFP service level and synchronous connection completion were
observed, followed by interface 1 alternate 2 then 0, with zero SCO isochronous
requests. End-to-end audio remains unverified. The GUI reported reconnecting.
The rejected interrupt message may contribute to the failure; causality is
not established.

Bluetooth Core specifies optional Bulk Serialization on interface 0 alternate 1;
legacy SCO uses the second interface's isochronous endpoints. Advertising the
alternate cannot compel the host to select it. Apple exposes endpoint state and
completion interfaces, but the public documentation does not explain the
observed Bluetooth driver's alternate reset.

- https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v6.3/out/en/host-controller-interface/usb-transport-layer.html
- https://developer.apple.com/documentation/iousbhost/iousbhostciendpointstatemachine
## Live retest 2026-12-26

The signed `smoke-driver-fix` build corrected the smoke-test source when the
driver socket is active. The test now sends the tone to the virtual driver
output and starts the driver transmitter. The transmitter reported PCM frames,
peak 3277 and zero socket errors. The Bluetooth input still measured peak 0
and −160 dBFS. The HCI synchronous connection completed, but the host changed
interface 1 from alternate 2 to 0 in about 1.3 ms, with zero ISO requests.
End-to-end microphone injection remains unverified. Session evidence is in
`~/Library/Caches/BluetoothCableSessions/E533A4B4-11E4-4DF5-BA39-3EAD8608FA84`.
The server log contains 1,680 queued SCO packets, 1,113 with nonzero payloads.
These are enqueue records, with no corresponding ISO submissions observed.

The subsequent raw controller trace (`0A5F0EAB-C4ED-4870-A93F-D58C6D8C4E2C`)
contained no endpoint-create command for SCO. A separate experimental periodic
frame-update run (`72C6224D-518E-4060-AAA1-E086D29FAE4B`) also returned from
alternate 2 to 0 with zero ISO requests and silent microphone input. Periodic
updates remain opt-in because of the earlier kernel-panic risk. Neither run
establishes why the Apple driver resets the alternate setting.

## SCO flow-control correction

The host enabled synchronous flow control with HCI `0x0C2F`. The emulator
previously returned completed-packet credits for ACL but omitted them for
SCO. It now emits event `0x13` for consumed SCO packets when enabled. The
regression test passes. The signed `sco-credit-fix` live test still showed
zero ISO requests and silent microphone input. This correction does not
resolve the earlier USB pipe creation failure. Session
`F4957DBF-1C65-4804-AA13-ED711078EC13` contains the logs.

## USB high-speed comparison

The opt-in `VCOM_USBIP_HIGH_SPEED_EXPERIMENT=1` profile changes bulk packet
sizes to 512 bytes and periodic intervals to 1 ms at high speed. It removes
zero-bandwidth idle endpoints. The default remains full speed. The first run
`3E459E5B-17B2-43C3-9F5F-4227EB1411C9` inadvertently retained full speed
because the Intel test profile overwrote the requested speed. This was fixed.
The verified high-speed run `EE656666-E2D1-471D-BA1E-9234DDEE9754` showed
512-byte bulk descriptors and still showed alternate 2
returning to 0, zero ISO requests and silent input. The experiment did not
resolve the transport problem.

## Local driver stream and USB bulk-only retest

The signed `bulk-driver` build uses a framed local Unix stream for
driver-to-HFP PCM. This does not select USB HCI Bulk Serialization.
The live bulk-only run 087FE4DF-948D-4BF5-9010-F3E57414B3EA
reported nonzero driver PCM with zero socket errors and completed HFP SLC
and synchronous connection. No USB bulk alternate selection was observed.
The Bluetooth input probe remained silent (peak 0, −160 dBFS). End-to-end
audio remains unverified. See the session's server.log and
smoke-driver-transmit.log.


## Bulk SCO endpoints on the voice interface

A further live experiment advertised interface 1's active voice endpoints as
USB Bulk, while preserving the Bluetooth voice alternate settings. In session
`2BA91611-2CE4-420F-9A32-7446ADA6EB41`, macOS selected alternate 2 and the
DriverKit host reported successful creation of endpoint 0x03. The host then
reset interface 1 to alternate 0 after about 9 ms. No USB/IP bulk request on
endpoint 0x03 or 0x83 followed. The input probe stayed silent.

A second run returned a USB STALL for the reset request. macOS kept alternate
2 in the emulator's state and continued HCI control traffic, but issued no
SCO bulk data requests and the input probe remained silent. Session
`D6692AA1-26D0-42C7-BE33-407852E8CA28`.

This narrows the issue: macOS can request the voice alternate and create an
SCO endpoint object, but this experiment did not make it schedule data over a
Bulk pipe. The alternate reset alone is not the whole failure. The experiment
is opt-in through `--bluetooth-sco-bulk-endpoint-experiment`; the optional
reset rejection adds `--bluetooth-hold-sco-alt-experiment`.

The macOS 26.5 SDK also declares `IOBluetoothAddSCOAudioDevice`, but its
header says the call has been unnecessary and does nothing since macOS 10.9.
`IOBluetoothHandsFree.connectSCO()` can request link setup, but does not
provide a public raw-PCM interface that bypasses the controller transport.
A system log during these runs showed bluetoothd and coreaudiod opening an
internal Bluetooth AudioPipe, but that observation alone does not establish a
public injection API or a route around USB HCI transport.

## Input-only SCO Bulk probe

The 2026-12-26 session `CED1FDD3-B775-418B-A610-33E9B3578772` isolated
the HFP microphone input queue and enabled the emulator's 440 Hz SCO-IN
test source. The probe opened only the Bluetooth CoreAudio input. The
emulator logged 1,405 HCI SCO packets on controller-to-host endpoint 0x83.
The host created USB SCO endpoint 0x03, but sent no USB/IP submissions to
endpoint 0x83 or 0x03. The input remained at peak 0 and −160 dBFS.

The test command-line switches are
`--bluetooth-hfp-input-only-experiment --bluetooth-sco-tone-test`.
Combined with `--bluetooth-sco-bulk-endpoint-experiment`, this separates
the mic-input direction from local driver playback. It confirms the input
PCM is queued in the emulator and the missing step is a host USB request for
controller-to-host SCO data.

The follow-up isolated run `10647518-3652-48E7-997A-F71A785B3D7B` repeated
the same probe with the driver playback transmitter disabled. It completed
248 microphone input callbacks with no enqueue errors, zero output callbacks,
and measured peak 0 / −160 dBFS. The controller test source produced 1,438
HCI SCO packets addressed to endpoint 0x83. The server log contains zero
USB/IP SUBMIT records for endpoint 0x83 and zero for endpoint 0x03. This
rules out the parallel local playback transmitter as the cause of the silent
probe; macOS still did not request the emulated SCO payload over USB/IP.
