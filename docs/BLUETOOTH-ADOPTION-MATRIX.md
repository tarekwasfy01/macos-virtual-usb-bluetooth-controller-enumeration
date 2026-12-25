# macOS Bluetooth controller adoption and audio tests

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

## Update 2026-12-07: HCI Reset gate

The saved capture-first trace reaches device descriptor enumeration and
`SET_CONFIGURATION(1)`. It then logs
`FoundBluetoothInterfaces() ... 0A5C:21E8 returned false`, selects the
internal-controller path, and sends no HCI class-control request to the
virtual USB/IP device. The virtual interface 0 is present in IORegistry with
the expected E0/01/01 class tuple and three endpoints. This pinpoints the
failure before HCI command handling; it does not yet prove whether the
remaining rejection is due to the UserHCI service topology or Apple’s
controller-selection policy.

The old Broadcom reference-shaped E0 test configuration omitted SCO
alternate setting 6 (the 63-byte mSBC setting in the Bluetooth USB transport
table). The reference fixture is kept unchanged; the E0 diagnostic now uses a
separate spec-complete variant with that alternate setting. This is a new
descriptor experiment, not yet a demonstrated `bluetoothd` fix. Run it on the
test Mac with:

```bash
bash "$HOME/Desktop/VirtualSerialPortCables/Virtual-Bluetooth-Audio/VirtualBluetoothDevices/tools/Run-Sequential-Bluetooth-Matrix-Interactive.sh" --broadcom-e0-restart-only
```

The success criterion is an OS-originated `HCI_Reset` (`03 0C 00`) observed as
a USB/IP class-control request (`bmRequestType` 0x20 or 0x21, `bRequest` 0)
while the virtual Broadcom-profile device is configured and the Intel device
is captured. An app-generated diagnostic reset does not count.

## Update 2026-12-07 20:33: Broadcom E0 capture-first trace

The E0/IAD/4-interface run used the intended descriptor, including SCO alt 6.
`bluetoothd` saw `0A5C:21E8`, set `bluetoothHostControllerSwitchBehavior=always`,
then logged `FoundBluetoothInterfaces() ... returned false`, chose the
internal-controller path, and reported no external dongle. The virtual device
did receive `SET_CONFIGURATION(1)`. The USB/IP capture contains no class HCI
control request, no interrupt-IN poll, and no ACL bulk request, so this run
still stops before HCI initialization. The trace also shows successful
`createPipe` completions for UserHCI endpoints; therefore a blanket claim that
UserHCI prevented standard HCI pipe creation is contradicted by this run.

The attach log includes EndpointPause commands for data endpoints 0x02, 0x81,
and 0x82 which the current native client answers `NotPermitted` while its state
machine reports `Paused`. This is a separate CI-lifecycle issue to investigate
if daemon discovery advances; it does not explain the earlier explicit
`FoundBluetoothInterfaces=false` decision.

To isolate the remaining descriptor uncertainty, a new local-only profile
keeps the same Broadcom test identity and `E0/01/01` class but removes the IAD,
vendor-diagnostic interface, and DFU interface. It retains HCI interface 0
(interrupt IN + bulk IN/OUT) and SCO interface 1 (alt 0..6). Run:

```bash
bash "$HOME/Desktop/VirtualSerialPortCables/Virtual-Bluetooth-Audio/VirtualBluetoothDevices/tools/Run-Sequential-Bluetooth-Matrix-Interactive.sh" --broadcom-minimal-e0-restart-only
```

This next test is not a claimed fix. If its `FoundBluetoothInterfaces` result
becomes true, the extra composite topology is implicated. If it remains false,
the evidence points past descriptors toward Apple's private discovery/transport
selection behavior on `AppleUSBUserHCI`; then further VID/PID guessing is not
justified. The run still must not use a physical device's identity as a release
identity.

## Correction: the first minimal-profile runs were invalid

The first pasted minimal-profile runs did **not** configure the virtual device.
Their `configure.log` says the diagnostic only allowed `cafe:4011`, while this
case targets `0a5c:21e8`; configuration stayed at 0. I fixed that allowlist and
made the runner fail when explicit configuration fails or times out. The next
run did configure the device, but exposed a second runner bug: the new case was
missing from the list that restarts `bluetoothd` during capture-first runs.
Consequently, no fresh daemon scan was captured (`bluetoothd_restart_requested`
was false and no candidate scan lines were present). I added the case to that
restart list and its post-run recovery path. Only the next run with successful
configuration **and** `bluetoothd_restart_requested=true` can answer whether
the minimal descriptor gets past `FoundBluetoothInterfaces`.

Updated 2026-12-07. Test host: Intel, macOS 26.7.4 (25G424), with an existing
physical Intel USB Bluetooth controller. Release target: a sandboxed Mac App
Store app using only the already granted IO USB Host Controller Interface
managed entitlement. No DriverKit, Kext, HAL installation, private API, or
required boot configuration change.

## What we have tried


- **Test** Direct virtual USB Audio Class path · **Result** Audio device enumerated. The recorded failing runs stopped at stream startup without a working isochronous pipe, and no PCM was transferred. · **What it establishes** Enumeration and streaming are separate milestones.
- **Test** Virtual Bluetooth with development VID/PID · **Result** macOS read device, configuration and string descriptors. A separate public USB probe successfully set configuration 1. · **What it establishes** The virtual bus and EP0 work.
- **Test** App-owned native Bluetooth HCI probe · **Result** HCI Reset over EP0, Command Complete over interrupt IN, and ACL over bulk OUT succeeded in the saved run. · **What it establishes** The native virtual USB host can carry conventional, non-isochronous HCI traffic when the app owns the USB interface.
- **Test** Historical CSR/Broadcom ID variants · **Result** Earlier CSR/ASUS experiments delivered no HCI traffic. The old Broadcom `0A5C:21E8` artifact used class `FF/01/01`; the corrected `E0/01/01` Broadcom case has now completed twice with explicit configuration and daemon restart. · **What it establishes** The corrected synthetic Broadcom profile did not change selection: both runs configured successfully, restarted `bluetoothd`, and produced no HCI Reset or non-control endpoint submissions. This is negative evidence for this emulated profile, not proof of a universal VID/PID filter.
- **Test** Controller selection preference · **Result** The historical NVRAM setting emitted a sync error and was absent after reboot. · **What it establishes** There was no confirmed active switch setting to test. No inference about its behavior on a current stock Mac follows.
- **Test** Apple descriptor proposal · **Result** Reviewed against HCI-USB. The four-interface Apple identity proposal has no verified source or hardware dump in the project and was not tested. · **What it establishes** It adds no evidence for controller adoption.
- **Test** Native SCO pipes · **Result** Tried alternate settings 1–5 with both Full-Speed and High-Speed. Some native pipe handles lacked endpoint descriptors. The aligned enqueue probe returned `kIOReturnNotAligned`. No matching SCO endpoint-create or USB/IP traffic was observed in those runs. · **What it establishes** The first observed failure precedes USB/IP data handling. This does not identify a specific entitlement check.
- **Test** Application SCO, Bulk Serialization · **Result** Fresh actual TCP loopback passed. 80 packets in each direction, decoded to 2,400 PCM samples at 440 Hz, with two checked WAV captures. In-memory SBC/SCO and USB/IP isochronous frame mapping checks also passed. · **What it establishes** The emulator and USB/IP bulk framing can carry duplex voice PCM when the test client selects the mode.
- **Test** Application A2DP, standard ACL and Bulk Serialization · **Result** Fresh regression passes in both modes. A synthetic AVDTP/SBC frame sent over USB/IP becomes nonzero 44.1 kHz stereo PCM in a WAV file. The fixture injects the ACL link and does not pair through macOS. · **What it establishes** Standard USB HCI ACL bulk is sufficient for the emulator playback path. No USB isochronous endpoint or optional Bulk Serialization is required for this A2DP check.
- **Test** Capture-first daemon restart · **Result** The signed matrix client ran with its temporary keychain; focused cases restarted `bluetoothd` while Intel was exclusively captured and the virtual device was present/configured. · **What it establishes** CAFE and corrected Broadcom `0A5C:21E8` both reached configuration 1, but the restarted daemon fell back to its internal-controller path and sent no HCI command to the virtual device.


## USB identity audit from the conversation history

These IDs represent different things and must not be conflated:


- **USB ID** `8087:0032` · **Meaning in this work** The physical Intel Bluetooth controller in this iMac; capture target at `0x14c00000`. · **Evidence / result** It is visible in the saved IORegistry/System Profiler snapshots and `bluetoothd` owns it when not captured.
- **USB ID** `CAFE:4011` / `CAFE:4012` · **Meaning in this work** Our development-only virtual radios. · **Evidence / result** They enumerate through `AppleUSBUserHCI`; configuration succeeds in some profiles. No OS-originated HCI start has been observed.
- **USB ID** `0A12:0001` · **Meaning in this work** A temporary CSR-style ID experiment, not a physical device attached to this Mac. · **Evidence / result** `SET_CONFIGURATION(1)` succeeded; IORegistry recorded a `bluetoothd` client, but there was no HCI Reset or interrupt/bulk HCI traffic and the system-controller identity did not change.
- **USB ID** `0B05:17CB` · **Meaning in this work** Temporary ASUS/Broadcom-family ID experiment, not a physical device attached to this Mac. · **Evidence / result** Same descriptors/configuration as the preceding test; no HCI Reset/control request or interrupt/bulk traffic.
- **USB ID** `0A5C:21E8` · **Meaning in this work** Temporary Broadcom BCM20702-family test identity, not physical hardware. · **Evidence / result** The old `FF/01/01` run was invalid for this comparison. The corrected `E0/01/01` capture-first explicit-configuration + daemon-restart case ran twice (22:34:05 and 22:34:59): both enumerated at 12 Mbps, configured successfully, and had no HCI Reset/class-control/interrupt/bulk/iso submissions. `bluetoothd` scanned this VID/PID, selected the internal-controller path, reported no external dongle, and retried the captured Intel controller.
- **USB ID** `05AC:828D` · **Meaning in this work** A suggested Apple identity/product hypothesis. · **Evidence / result** Never built or tested. Do not impersonate Apple hardware; it is not an acceptable release identity and the proposed descriptor set was not a verified hardware dump.
- **USB ID** `054C:0BA0` · **Meaning in this work** The user's PS4/DUALSHOCK 4 USB Wireless Adapter, if this is the connected stick. · **Evidence / result** The Linux kernel registers this ID as a PlayStation HID device, not as a generic Bluetooth HCI USB transport. It is not a suitable positive control for macOS taking over a USB-HCI dongle. Verify its live ID/class locally before relying on it. [Linux HID ID table](https://github.com/torvalds/linux/blob/master/drivers/input/joydev.c) · [PlayStation HID driver](https://github.com/torvalds/linux/blob/master/drivers/hid/hid-playstation.c)


The suggested CSR/Broadcom IDs were virtual-emulator experiments, not real
adapters whose firmware and descriptors had been imported. The old Broadcom
`FF/01/01` result cannot isolate the identity filter because the descriptor
was invalid for this Bluetooth HCI test. The corrected Broadcom profile is a
valid class/configuration comparison but is still synthetic, not an actual
BCM20702 or firmware-faithful clone. The strongest positive control remains the real
`8087:0032` device, but it is internal and cannot be exported as a second
physical dongle. A suitable external reference must first be shown to expose a
standard USB HCI interface and to be selected by this macOS installation when
connected directly.

## Staged matrix for a high-information native run

Do not execute the old 252-row Cartesian list as a blind batch. It crossed
profiles, client types, orders, configuration, and 0/1/2-second waits; the
wait-only repetitions add little evidence, and an invalid sandbox client would
make those rows uninterpretable. The reduced plan changes one factor at a time
and stops if the host reports an AppleUSBUserHCI fault or panic:


- **Stage** A. Host/USB baseline · **Fixed baseline** Internal Intel active, no capture · **Factor(s)** Snapshot actual connected Bluetooth-class IDs, configuration, interface owners, current system controller, and entitlement/signature preflight. · **Cases** 1 · **What it answers** Is the environment and app eligible to run the experiment?
- **Stage** B. Attach/configuration · **Fixed baseline** Composite, Full-Speed, developer build · **Factor(s)** Automatic configuration vs. one-shot `SET_CONFIGURATION`; do not run the one-shot configurator during the HCI observation window. · **Cases** 2 · **What it answers** Is the device configured by macOS, and does manual configuration alter matching?
- **Stage** C. Handoff order · **Fixed baseline** Composite, Full-Speed, same ID and config · **Factor(s)** Virtual device configured first, then capture Intel; control run without capture. · **Cases** 2 · **What it answers** Does removing the active controller make `bluetoothd` start the virtual one?
- **Stage** D. Identity screen · **Fixed baseline** Same composite descriptor, Full-Speed, virtual-first capture, automatic config · **Factor(s)** `CAFE:4011`, `0A12:0001`, `0B05:17CB`; add `0A5C:21E8` only as a clearly labelled temporary clone. · **Cases** 3–4 · **What it answers** Does identity alone change `bluetoothd` matching? Earlier CSR/ASUS tests are already negative observations; repeat only if instrumentation differs.
- **Stage** E. Descriptor screen · **Fixed baseline** A stable identity and exact same sequence · **Factor(s)** Composite vs standard class tuple; Full vs High Speed; zero-bandwidth SCO descriptors; HCI-only vs optional Bulk Serialization alternate. · **Cases** 6–8 · **What it answers** Which USB descriptor factor changes configuration, interface registration, or HCI start?
- **Stage** F. Firmware/HCI, only after first OS HCI request · **Fixed baseline** No synthetic app-generated HCI during the observation · **Factor(s)** Record command/event order, response status/length, endpoint and bulk selection; then test only actual requested commands. · **Cases** As triggered · **What it answers** Does initialization proceed and does the stack select legacy or serialized transport?


For every run record: monotonic timestamps; `bluetoothd` and Bluetooth-subsystem
unified logs; AppleUSBUserHCI/IOUSBHost logs; USB/IP server and raw CI client
logs; complete IOUSB tree and IOUSBHostInterface clients; Bluetooth and USB
System Profiler JSON before, while captured, and after release; capture-open
state; HCI command count by control/interrupt/bulk path; `SET_CONFIGURATION`
and `SET_INTERFACE`; and controller identity token. The success criterion is
not a client-open or enumeration: it is an OS-originated HCI Reset reaching the
virtual USB/IP device, followed by the virtual controller becoming the active
system controller. Keep App Store entitlements and development-only access
separate in each report.

The supported Apple `IOUSBHostObjectInitOptionsDeviceCapture` behavior is to
terminate existing device/interface clients and re-match them on destroy.
Apple documents that callers need either root privileges or the VM device
access entitlement plus authorization; it is not an entitlement named
`com.apple.developer.usb.device-capture`. A root capture on this development
Mac is therefore a diagnostic technique, not proof that the current Store app
can perform it or that a virtual controller will be selected. See [Apple's
deviceCapture documentation](https://developer.apple.com/documentation/iousbhost/iousbhostobjectinitoptions/devicecapture) and
[VM device access entitlement](https://developer.apple.com/documentation/bundleresources/entitlements/com.apple.vm.device-access).

Apple's lifecycle documentation also explains the observed capture result:
destroying a captured `IOUSBHostDevice` normally resets it and re-registers its
interfaces for matching; `IOUSBHostDevice.reset()` likewise terminates the
service tree and attempts to enumerate a new device object. The
`deviceSurrender` destroy option suppresses that reset/re-match, but Apple
documents it for accepting the specific `kUSBHostMessageDeviceIsRequestingClose`
message. It is not documented as a general-purpose way to power off or remove
a physical USB port. See [capture lifecycle](https://developer.apple.com/documentation/iousbhost/iousbhostobjectinitoptions/devicecapture),
[`deviceSurrender`](https://developer.apple.com/documentation/iousbhost/iousbhostobjectdestroyoptions),
and [`reset()`](https://developer.apple.com/documentation/iousbhost/iousbhostdevice/reset()).
So neither the current capture helper nor calling reset is a credible way to
keep the internal device absent while `bluetoothd` selects the virtual one.

## Controller selection is not exposed as an app API

Apple's public `IOBluetoothHostController` represents a local HCI controller;
its `powerState` property is read-only, and Apple's documentation says only
Apple adapters support power-off. The documented public IOBluetooth API does
not expose a method for selecting a different host controller for
`bluetoothd`. See [Apple's controller class](https://developer.apple.com/documentation/iobluetooth) and [`powerState` reference](https://developer.apple.com/documentation/iobluetooth/iobluetoothhostcontroller/powerstate).

The host currently has no `bluetoothHostControllerSwitchBehavior` NVRAM value.
An attempt to write it with `nvram` failed with
`IONVRAM-SYNCNOW-PROPERTY`; this matches systems where OpenCore blocks macOS
NVRAM writes. For a development-only selection experiment, the repository now
includes `tools/Configure-OpenCore-Bluetooth-Switch.sh`. It updates an explicit
OpenCore `config.plist` with `bluetoothHostControllerSwitchBehavior=always`
as Data under Apple's NVRAM GUID and puts the key in `NVRAM -> Delete` so
OpenCore replaces any existing value at boot. It creates a timestamped backup.
The active EFI config is not mounted in the current shell, so the script has
not been applied. This boot-time setting is only a diagnostic preference; it
cannot be shipped or set by a sandboxed App Store app and is not proof the
virtual HCI will be accepted.

Saved native references: `.mac-toolchain/debug-results/run-20261205T134612Z/{hci-transport,bulk-serialized,sco-alt-1}.json`. The saved bulk JSON demonstrates that both bulk pipes exist, but lacks the SCO success fields. The fresh TCP test and this archived native pipe probe are distinct.

## Built-in Intel controller comparison

The same archived run contains an IORegistry snapshot of both configured devices.


- **Property** Parent and link rate in this sample · **Built-in controller** Physical `AppleUSBXHCIPCI`, 12 Mb/s · **Virtual controller** `AppleUSBUserHCI`, 480 Mb/s
- **Property** Device Bluetooth class · **Built-in controller** `E0/01/01` · **Virtual controller** `E0/01/01`
- **Property** Configuration and interface 0 at alt 0 · **Built-in controller** Configuration 1, three endpoints · **Virtual controller** Configuration 1, three endpoints
- **Property** Interface 1 at alt 0 · **Built-in controller** Two advertised endpoints · **Virtual controller** No advertised endpoints
- **Property** System ownership in this snapshot · **Built-in controller** Exclusive `bluetoothd` owner at device and interface 0, plus user clients on both interfaces · **Virtual controller** No `bluetoothd` owner or user client on either interface
- **Property** Firmware property · **Built-in controller** `FirmwareLoaded = Yes` · **Virtual controller** Absent


The snapshot records endpoint counts, not raw endpoint descriptors. Bluetooth
Core HCI-USB Table 2.1 recommends two zero-bandwidth isochronous endpoints
in interface 1 alt 0. Check the physical endpoint descriptors before calling
that an exact match. An isolated follow-up is to compare the current virtual
descriptor with a standards-based zero-bandwidth alt 0 variant, holding link
speed, identity and configuration procedure fixed. Record AppleUSBUserHCI
validation separately from `bluetoothd` ownership and first HCI traffic.
Repeat the baseline at Full-Speed before varying alt 0. The host-generated
firmware and ownership properties are observations rather than USB descriptor
fields. The live read also found the built-in controller. It did not enumerate
a new virtual controller.

## Ordered test matrix

### Live removal of the built-in Intel controller

The user ran the bounded USB Device Capture probe on `8087:0032` at
`0x14c00000`. It opened and released the device after ten seconds. At
17:15:26 local time the unified log recorded `[bm3_usb][BTDeviceRemoved]`
for the Bluetooth USB Host Controller. After release, the system profiler
reported the same Intel controller identity powered on, and IORegistry showed
a new/current `bluetoothd` USB client. The device-level exclusive-owner
property was absent at the later sample, so use the interface clients and
controller identity as corroboration.

`tools/Run-Intel-Bluetooth-Capture-Matrix.sh` records before, during, after,
and recovery snapshots and a daemon trace during a timed capture. The
baseline mode ran successfully. The user-run capture was not instrumented
with the new script, so there is no controller-identity sample from inside
that capture window. No virtual HCI controller was attached in this test.

The subsequent `composite-full-developer-capture-first-automatic-1s` run
did attach the virtual controller during Intel capture. IORegistry showed
`intel-bt-capture` holding the Intel device exclusively and a separate,
automatically configured virtual device. The USB/IP server received zero
HCI commands over either control or Bulk Serialization. The reported system
controller identity did not change, and the recovered registry again showed
a `bluetoothd` client on Intel. The daemon log had no removal or rejection
message attributable to the virtual device in this run. This rules out
Intel capture alone as sufficient under this setup, while leaving controller
matching and other attach sequences open. Artifacts:
`.mac-toolchain/bluetooth-adoption-matrix/composite-full-developer-capture-first-automatic-1s.uuvg6rae`.

### Expanded native matrix, macOS 26.7.4 (25G424)

### Virtual-first HCI-start attempt, 2026-12-05 17:55 local

The signed development client attached the composite Full-Speed `CAFE:4011`
device and configured it automatically before the 45-second capture of the
physical Intel `8087:0032` controller. Capture opened and remained active at
the observation point. The virtual device remained present in IORegistry.

This is the first fully instrumented **virtual-first** capture run. It did not
start HCI on the virtual radio:


- **Observation** USB/IP control submissions · **Result** 21, all on endpoint 0
- **Observation** Requests · **Result** 15 descriptor reads, one `SET_CONFIGURATION(1)`, one `CLEAR_FEATURE`, and four `SET_INTERFACE(0)` requests for interface 1
- **Observation** Legacy HCI class-control requests (`bmRequestType` `0x20`/`0x21`) · **Result** 0
- **Observation** HCI command packets received by the emulator · **Result** 0; no `HCI_Reset`
- **Observation** Bulk submissions on endpoint `0x02` · **Result** 0
- **Observation** USB/IP submissions on the SCO isochronous endpoints `0x03`/`0x83` · **Result** 0
- **Observation** Endpoint-create events · **Result** EP0, interrupt IN `0x81`, bulk IN `0x82`, bulk OUT `0x02`; no SCO endpoints
- **Observation** `bluetoothd` decision · **Result** It read the virtual device's `CAFE:4011` descriptors, then logged “Use internal Bluetooth USB Host Controller” and retried obtaining the active controller's vendor/product IDs
- **Observation** Active controller identity · **Result** System Profiler changed its reported controller fields during capture, but did not report the virtual radio as active; it remained an internal Apple-vendor controller
- **Observation** Intel ownership after capture · **Result** The first recovered snapshot at +2s had no `UsbExclusiveOwner`; a later live IORegistry read showed `bluetoothd` owning Intel again. The +2s result was premature, not evidence that reclamation failed


The failure point is after descriptor discovery and configuration, but before
the first HCI command reaches the emulator. In legacy USB Bluetooth transport,
HCI commands use EP0 class-control requests (`0x20` for a single-function
controller or `0x21` for a composite interface); bulk endpoint `0x02` carries
ACL data. Neither the class-control command nor bulk traffic appeared here.
The four `SET_INTERFACE` requests explicitly select alternate setting 0, not
an active SCO setting. This matches the Bluetooth Core USB transport
specification, sections 1, 2.1, and 2.2: [Bluetooth Core v6.3, USB Transport
Layer](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v6.3/out/en/host-controller-interface/usb-transport-layer.html).

Artifacts:
`.mac-toolchain/bluetooth-adoption-matrix/composite-full-developer-virtual-first-automatic-5s.4g30sln2`.
The matrix runner previously looked for controller identity in the fast
registry-only JSON, which has no System Profiler controller object. It now
reads the phase-specific `*.bluetooth.json` snapshots and reports endpoint
submission counts plus non-private controller fingerprints for future runs.
It also waits 15 seconds before the recovered snapshot. A later live IORegistry
read showed `bluetoothd` had reclaimed Intel, so the prior +2s recovered
snapshot was too early to judge restoration.

All server variants used our `CAFE:4011` test identity. The historical
composite variant changed the device class tuple to `EF/02/01` while keeping
the Bluetooth IAD and interface classes. The legacy variant omitted the Bulk
Serialization alternate. Each native run checked automatic configuration
before invoking the one-shot configuration helper. Archived outputs are under
`.mac-toolchain/bluetooth-adoption-matrix/results` at the workspace root.

The saved `composite-full-developer-virtual-first-automatic-5s.4g30sln2`
daemon log resolves an ambiguity in the table: USB configuration succeeded,
but Bluetooth adoption did not. `bluetoothd` logged
`FoundBluetoothInterfaces() for deviceClass (239), idVendor = 0xCAFE,
idProduct = 0x4011 returned false`, then set
`gUseInternalController` to `TRUE` and logged `External Bluetooth dongle was
not found`. Therefore the “Automatic configuration: Yes” entry below means
only that the USB device reached configuration 1; it is not evidence that
`bluetoothd` selected or opened its HCI transport. The class-239 result applies
to that historical EF/02/01 profile only. The production emulator and the
Broadcom test identity now use the Bluetooth USB device-class tuple
`E0/01/01`. A later restart case captured the daemon's class-224 scan, detailed
below. Because `FoundBluetoothInterfaces()` also returned false for the
physical Intel controller in that same scan, its boolean alone is not a
rejection reason; interpret it with the subsequent internal/external selection
messages and HCI traffic.

Separate saved runs did test the current class tuple directly. In
`standard-full-developer-control-explicit-5s.neu5sn6m`, macOS enumerated
`CAFE:4011` as `E0/01/01`; configuration was initially 0 and the explicit
configuration helper changed it to 1. The controller trace reported two
endpoint-created lifecycle events, both for address 0; there were no
non-control endpoints. The USB/IP server recorded 17 control completions, no
class-control HCI request, no interrupt/bulk/iso submission, and no HCI Reset.
The paired `standard-full-developer-control-automatic-5s.yzt3j984` case left
the device at configuration 0 and likewise produced no HCI traffic. These
E0 results confirm enumeration works but do not reveal why `bluetoothd` never
opens the virtual HCI transport: the filtered daemon log contains no
candidate-attributable `BTDeviceOpen` or selection message.

### Restarting bluetoothd after Intel capture

The system service is present as `system/com.apple.bluetoothd` and launchd
reports it running. Restarting that service while the capture helper still
holds Intel is a valid way to force a fresh daemon process to rescan; it is a
diagnostic experiment, not a way to override its candidate-selection policy.
The matrix now supports
`--restart-bluetoothd-after-capture`, restricted to a capture-first case. It
records the old/new launchd PID, captures IORegistry before and after restart,
and keeps both the virtual device and Intel capture active during the scan.
The restart case
`standard-full-developer-capture-first-explicit-5s` completed on 2026-12-05
in artifact
`.mac-toolchain/bluetooth-adoption-matrix/standard-full-developer-capture-first-explicit-5s.pgi5z9th`.
The daemon PID changed from 159 to 11169 while Intel remained present and
exclusively held by `intel-bt-capture`; the virtual `CAFE:4011` stayed present
at configuration 1. The new daemon scanned both class-224 devices, logged
`FoundBluetoothInterfaces() ... returned false` for each, set
`gUseInternalController` to `TRUE`, and said `External Bluetooth dongle was
not found`. It then repeatedly chose “Use internal Bluetooth USB Host
Controller” and retried `GetProductAndVendorID`; no virtual `BTDeviceOpen`,
HCI class request, or HCI Reset followed.

This run also overturns the idea that UserHCI cannot create the standard
interrupt/bulk endpoint pipes: its command trace created EP0, interrupt IN
`0x81`, bulk IN `0x82`, and bulk OUT `0x02`. The USB/IP endpoint submit counts
were still zero, so pipe creation did not mean `bluetoothd` opened the virtual
HCI transport. Restarting `bluetoothd` therefore did not make macOS adopt the
CAFE identity, but it gave us direct evidence of the selection fallback. The
class-correct Broadcom comparison is now complete twice; it reached the same
fallback with `0A5C:21E8`. Run focused cases with
`bash tools/Run-Sequential-Bluetooth-Matrix-Interactive.sh --restart-only`,
or only the Broadcom comparison with
`bash tools/Run-Sequential-Bluetooth-Matrix-Interactive.sh --broadcom-restart-only`.
Restarting this system service briefly interrupts active Bluetooth
connections; launchd relaunches the managed daemon.

The two completed Broadcom runs are recorded in
`../../.mac-toolchain/bluetooth-adoption-matrix/sequential-20261205-223405/summary.json`
and `../../.mac-toolchain/bluetooth-adoption-matrix/sequential-20261205-223459/summary.json`.
The detailed second trace is under
`../../.mac-toolchain/bluetooth-adoption-matrix/broadcom-standard-full-developer-capture-first-explicit-restart-5s.zr7_ojqz/`.
It shows why “Intel captured” is not equivalent to “Intel detached”: the
`8087:0032` IOUSBHostDevice remained registered under the physical XHCI port,
with `intel-bt-capture` as exclusive owner. The virtual Broadcom device was
registered under `AppleUSBUserHCIPort`. After restarting, `bluetoothd` kept
trying to reopen the still-present physical node, while the virtual node had
no exclusive owner. These runs show fallback behavior while the internal
controller is unavailable to `bluetoothd`, but do not test the stronger
condition where it is absent from IORegistry. The next high-information
comparison needs a genuinely supported external USB HCI adapter as a positive
control, or a test host where firmware/hardware prevents the internal
controller from enumerating. Changing another VID/PID without such a control
would repeat the same ambiguous selection experiment.

### Four-profile capture-first matrix with persisted logs, 2026-12-05 23:55 local

The interactive runner rebuilt and signed the local USB/IP client from the
current source, then ran four sequential capture-first cases: standard,
composite, omit-idle-SCO, and Broadcom identity. Intel capture remained active
at the sample point in each case. The completed run is
`.mac-toolchain/bluetooth-adoption-matrix/sequential-20261205-235433/summary.json`.


- **Profile** Standard Full-Speed · **Identity** `CAFE:4011` · **USB configured** Yes · **USB/IP submits** 24 · **`FoundBluetoothInterfaces` for virtual** false · **HCI Reset / HCI pipe submits** none · **daemon fallback** internal controller; external not found
- **Profile** Omit idle SCO · **Identity** `CAFE:4011` · **USB configured** Yes · **USB/IP submits** 25 · **`FoundBluetoothInterfaces` for virtual** false · **HCI Reset / HCI pipe submits** none · **daemon fallback** internal controller; external not found
- **Profile** Composite Full-Speed · **Identity** `CAFE:4011` · **USB configured** Yes · **USB/IP submits** 24 · **`FoundBluetoothInterfaces` for virtual** false · **HCI Reset / HCI pipe submits** none · **daemon fallback** internal controller; external not found
- **Profile** Broadcom comparison · **Identity** `0A5C:21E8` · **USB configured** Yes · **USB/IP submits** 24 · **`FoundBluetoothInterfaces` for virtual** false · **HCI Reset / HCI pipe submits** none · **daemon fallback** internal controller; external not found


All four cases restarted `bluetoothd` successfully (PID changed), and all four
produced zero HCI class-control requests, zero interrupt-IN submissions on
`0x81`, zero bulk ACL submissions, and zero SCO isochronous submissions. The
failure is therefore before HCI transport initialization; the data does not
support blaming the HCI command/event implementation or SCO handling yet.
The configured virtual USB interfaces are visible in IORegistry as class
`E0/01/01` (interface 0, three endpoints; interface 1, two endpoints). The
daemon nevertheless reports `FoundBluetoothInterfaces() ... returned false`
for the virtual candidate and then explicitly falls back to its internal
controller. `FoundBluetoothInterfaces() == false` for captured Intel as well,
so that boolean by itself is not a complete explanation; the virtual false
plus the explicit external-not-found/fallback messages are the decisive
selection evidence.

A read-only check on 2026-12-06 found these NVRAM values already set:
`bluetoothExternalDongleFailed=%00`,
`bluetoothInternalControllerInfo` = 14 zero bytes, and
`bluetoothHostControllerSwitchBehavior=always`. These match the community
workaround reported for Tahoe systems that otherwise log “External Bluetooth
dongle was not found” ([OpenIntelWireless issue #513](https://github.com/OpenIntelWireless/IntelBluetoothFirmware/issues/513)).
That workaround is therefore not the missing change in this run. The issue's
hardware is a real Intel USB controller; it does not prove that `bluetoothd`
will accept a device attached to `AppleUSBUserHCI`.

The post-matrix read-only inventory found only the internal Intel `8087:0032`
controller, mouse, and keyboard. No PS4 USB Bluetooth adapter was attached,
so this run did not contain the requested physical positive control. Separate
reverse-engineering notes for macOS 26.4.1 report candidate USB classes and a
vendor allowlist including Broadcom `0A5C`, CSR `0A12`, and ASUS `0B05:190E`
([analysis](https://www.picklog.cc/blog/usb-bluetooth-adapter-mac)); this is
not Apple documentation and does not establish support on this Mac's 26.7.4
build. We already tested a Broadcom-ID virtual profile, but its interface scan
still returned false. The next useful evidence is a real external dongle's
USB descriptor/ownership and `bluetoothd` scan result, not more arbitrary
virtual VID/PID combinations.

One unrelated USB-host log entry records Google Chrome failing to open the
virtual device because it was already exclusively open by PID 695, `ChatGPT`.
The saved virtual device subtree does not show that process as its
`UsbExclusiveOwner`, so this is not yet evidence that ChatGPT blocked
`bluetoothd`. It should be correlated with the live process and the USB/IP
client's ownership in a follow-up; the USB-host log also records expected
failed Intel opens while `intel-bt-capture` owns the physical device.

Artifacts for the four cases are in
`.mac-toolchain/bluetooth-adoption-matrix/standard-full-developer-capture-first-explicit-5s.whgge5ao/`,
`.mac-toolchain/bluetooth-adoption-matrix/omit-idle-sco-full-developer-capture-first-explicit-5s.5zkavwng/`,
`.mac-toolchain/bluetooth-adoption-matrix/composite-full-developer-capture-first-explicit-5s.sazpdhp8/`, and
`.mac-toolchain/bluetooth-adoption-matrix/broadcom-standard-full-developer-capture-first-explicit-restart-5s.20_vzz19/`.


- **Variant** Standard Full-Speed · **Virtual USB enumerated** Yes · **Automatic configuration** No · **Configuration after helper** Yes · **System HCI** None observed
- **Variant** Standard High-Speed · **Virtual USB enumerated** Yes · **Automatic configuration** No · **Configuration after helper** Yes · **System HCI** None observed
- **Variant** Full-Speed, idle SCO endpoints · **Virtual USB enumerated** Yes · **Automatic configuration** No · **Configuration after helper** Yes · **System HCI** None observed
- **Variant** Full-Speed, composite (`EF/02/01`) · **Virtual USB enumerated** Yes · **Automatic configuration** **Yes** · **Configuration after helper** Already configured · **System HCI** **Rejected by `bluetoothd`; no HCI traffic**
- **Variant** Full-Speed, legacy HCI only · **Virtual USB enumerated** Yes · **Automatic configuration** No · **Configuration after helper** Yes · **System HCI** None observed
- **Variant** Sandbox, USB host entitlement · **Virtual USB enumerated** No · **Automatic configuration** — · **Configuration after helper** — · **System HCI** Host interface open rejected
- **Variant** Sandbox, host entitlement and standard USB device access · **Virtual USB enumerated** No · **Automatic configuration** — · **Configuration after helper** — · **System HCI** Host interface open rejected
- **Variant** Sandbox, host entitlement and project's IOKit exception · **Virtual USB enumerated** Host probe succeeded · **Automatic configuration** — · **Configuration after helper** — · **System HCI** Attach case interrupted before measurements


Bare App Sandbox and App Sandbox with standard USB access both returned
`kIOReturnNotOpen` for the controller-open probe. The separately signed
development probe with the project's existing IOKit exception opened the
virtual host controller. That verifies local access in this configuration.
It does not establish acceptance during App Review or Bluetooth adoption.

Application positive controls passed again: legacy ACL and Bulk Serialization
for A2DP, and 80 SCO packets in each direction over local TCP with a measured
440 Hz tone. The physical Bluetooth controller remained active in the completed
native tests. The external physical reference is still unavailable.

### Kernel panic and isolation

The supplied panic on build 25G424 is a divide error in
`AppleUSBUserHCI::processInterrupts(bool) + 0x2aa`. The final sandbox case
has no attach trace and cannot be identified as the cause. The fault location
does not identify which input AppleUSBUserHCI divided by zero. The machine is
also running OpenCore components, BlueToolFixup, and Lilu, so these results
cannot certify behavior on a stock Mac.

Native attach testing stopped when the panic was reported. The default
native runtime was changed to reply to frame queries without unsolicited
startup and periodic frame messages. Periodic messages remain available as
an explicit experimental option. This removes one source of frame interrupts
from the baseline and is not a verified fix for the panic. Retest audio and
controller handoff on an unmodified Mac after isolating the frame update
sequence. The native test doubles exercise local command routing and cannot
execute the Apple kernel interrupt handler.

### Findings recovered from the chat history

The SQLite export is truncated. Read-only SQLite recovery recovered the
relevant history. These are historical reports, not new hardware tests.

- The same `AppleUSBUserHCIUserClient` sandbox exception previously enabled
  native attach and detach for CDC and RTL-SDR. The CDC report recorded 65,537
  bytes in each direction at 115,200 and 230,400 baud. This gives us a practical
  non-audio control for the current host runtime.
- The UAC test had a successful `SET_INTERFACE` completion before the missing
  audio `EndpointCreate`. The no-audio result also appeared at 1,000 Hz and with
  immediate interrupt delivery. This rules out that single delivery setting in
  those tests, not all clock behaviour.
- The unsolicited 10 ms frame update was introduced as a later Audio experiment.
  It was not part of the original working CDC/SDR baseline. Removing it from the
  default remains an isolation step, not a confirmed kernel-panic fix.

The [Zephyr multi-controller issue](https://github.com/zephyrproject-rtos/zephyr/issues/93641)
is a closed RFC about routing inside the Zephyr host. Zephyr's
[HCI RAW mode](https://docs.zephyrproject.org/latest/services/connectivity/bluetooth/api/hci_raw.html)
can provide independent reference hardware, but supplies no adapter registration
API for macOS. [WTLWireless](https://labs.watchthelight.org/WTLWireless/docs/HOW-IT-WORKS/)
describes composite USB auto-configuration and separately uses a Kext for
firmware loading. The local matrix reproduced the former using our own descriptor.

The Full-Speed idle-SCO A/B test was run natively on 2026-12-05 using a freshly
signed copy of the development client and the matching Apple profile. The USB
host probe succeeded. Both variants appeared in IORegistry and successfully
accepted `SET_CONFIGURATION(1)` from the one-shot configuration helper. The
wire configuration was 194 bytes for baseline and 208 bytes for idle-SCO.
IORegistry reported zero versus two endpoints on interface 1 alt 0 as expected.
No class HCI control request or Bluetooth ownership of the virtual interfaces
appeared in either observation window. The physical controller remained active.
The earlier optional variant used `--usb-idle-sco-endpoints`. The corrected
server now includes the specification's zero-bandwidth endpoints by default;
`--usb-omit-idle-sco-endpoints` is the explicit negative control. This changes
descriptor shape without making those zero-bandwidth endpoints routable.
This run used the existing development signing configuration and did not verify
the App Store sandbox configuration. Local raw logs are intentionally omitted.

### T1–T3 review

- T1 remains pending. The live USB inventory showed only the built-in
  Bluetooth-class device, `8087:0032`. A physical external adapter that macOS
  demonstrably adopts directly is needed as a positive control.
- T2: Both virtual variants were present before the one-shot helper, with no
  active USB configuration or published interfaces. The helper caused the only
  successful `SET_CONFIGURATION(1)` in each USB/IP trace. After that,
  configuration was active and neither run showed HCI commands or Bluetooth
  ownership on the virtual interfaces. The daemon log did not contain a
  decision attributable to the virtual device. This confirms missing automatic
  configuration on these profiles and shows that manual configuration alone
  is insufficient. It cannot distinguish primary-controller preference, vendor
  matching, or other transport eligibility. Prefer testing the same physical
  adapter direct and exported through USB/IP over descriptor impersonation.
- T3: USB Audio Class 1/2 PCM uses isochronous AudioStreaming endpoints.
  Control and the optional AudioControl interrupt endpoint handle requests
  and notifications. Adaptive is a synchronization type of an isochronous
  endpoint, not a bulk or interrupt PCM mode. See [USB-IF Audio 1.0](https://www.usb.org/sites/default/files/audio10.pdf),
  [USB-IF Audio 2.0, §3.16](https://www.usb.org/sites/default/files/Audio2_with_Errata_and_ECN_through_Apr_2_2025.pdf#page=39),
  and [Apple TN3190](https://developer.apple.com/documentation/technotes/tn3190-usb-audio-device-design-considerations).


- **Order** 1 · **Test** Verify a correctly signed sandboxed local build for the app under test. Compare the signed and embedded profile entitlements and verify attach. · **Record and decision** A failed signature or controller-open is a prerequisite failure. A successful controller-open does not imply Bluetooth support or isochronous scheduling.
- **Order** 2 · **Test** On a stock Mac, use a physical Bluetooth adapter that this OS actually takes over and verify the active controller changed. Keep Bluetooth enabled. · **Record and decision** Positive control. Record USB topology and the system's active controller. If the OS never adopts the adapter, it is not a suitable reference for virtual-transport matching.
- **Order** 3 · **Test** Export that same physical adapter over USB/IP and import it through the entitled client without an interface probe claiming it. · **Record and decision** Capture attach, configuration, CI commands, all EP0 and bulk traffic, and the active controller. If the direct adapter works but import fails, the virtual bus or its setup is the differentiator while hardware identity and firmware remain constant.
- **Order** 4 · **Test** Attach the existing standard virtual controller. Run once with automatic configuration, then separately with a one-shot configuration helper that exits before observing system traffic. · **Record and decision** Catch the first natural EP0 HCI command or serialized bulk command and confirm the active controller. If there is no HCI, classify the failure only when IORegistry/logs disclose a reason. Do not mix in HCI traffic generated by our probe. Compare this with the physical-adapter import.
- **Order** 5 · **Test** Once system HCI starts, pair the emulated A2DP sink and play a test tone. Leave HFP unselected and watch standard ACL bulk. · **Record and decision** Success requires a selectable system output plus actual PCM in the emulator. A2DP is a playback proof.
- **Order** 6 · **Test** Test system microphone/HFP separately. Enable the optional Bulk Serialization alternate, but let the system choose. · **Record and decision** Interface 0 / alternate 1 and SCO-framed bulk packets prove that the system selected the non-iso mode. Interface 1 / nonzero alternate instead points to legacy USB SCO. Require a recorded tone through system microphone capture.
- **Order** 7 · **Test** In parallel with the physical HCI comparison, compare the same working USB Audio Class device directly on the Mac and via USB/IP. · **Record and decision** Record `SET_INTERFACE`, endpoint-create, first iso request and PCM. This isolates USB Audio descriptors from virtual host pipe creation. An isochronous queue failure alone does not establish how the entitlement was enforced.
- **Order** 8 · **Test** Repeat any successful path with the sandboxed distribution configuration and test the actual product format. · **Record and decision** Verify system input and output, all cables running on the same clock, 32-bit/192-kHz routing, and the Pair/Split/Merge cases. A Bluetooth voice or 44.1 kHz SBC smoke result does not qualify as 192 kHz duplex.


Apple's [TN2295](https://developer.apple.com/library/archive/technotes/tn2295/_index.html)
documents an OS X-era external controller preference. It does not document a
current app API to force adoption. [IOBluetooth](https://developer.apple.com/documentation/iobluetooth)
describes already present controllers. [Bumble](https://google.github.io/bumble/platforms/macos.html)
opens an adapter for its own stack. [BrcmPatchRAM](https://github.com/acidanthera/BrcmPatchRAM)
uses a Kext patch for the relevant path. None supplies a supported takeover
mechanism for the proposed Mac App Store product. The
[Bluetooth 6.2 overview](https://www.bluetooth.com/bluetooth-core-6-2-feature-overview/)
defines Bulk Serialization as optional and selected by the host.

## PacketLogger baseline (2026-12-05)

PacketLogger 26.0.0 was installed from Apple's Additional Tools for Xcode image
and opened a live macOS trace. The saved baseline is
`.mac-toolchain/bluetooth-adoption-matrix/sequential-20261205-224936/packetlogger-before-matrix-20261205.pklg`.
It contains five metadata/configuration records (`THIRD_PARTY_DONGLE`, USB
transport, firmware and OS/model metadata), but **zero HCI, ACL, SCO, or ISO
packets**. This confirms PacketLogger is attached to the macOS live trace, but
does not capture an HCI exchange for the virtual device. The latest completed
Broadcom capture-first/restart case likewise recorded successful USB
configuration but no HCI Reset and no interrupt/bulk/isochronous submits.

The four-profile capture-first run completed later at
`VirtualBluetoothDevices/.mac-toolchain/bluetooth-adoption-matrix/sequential-20261205-235433/`.
Its per-case Unified Logs confirm the same pre-HCI selection failure for the
standard, no-idle-SCO, composite, and Broadcom profiles. No new `.pklg` file
was produced for that run, so PacketLogger did not add a per-case capture; the
saved PacketLogger baseline remains only the five metadata/configuration
records described above.

## Latest capture-first result (2026-12-05 23:10 local)

The subsequent Broadcom identity case (`0A5C:21E8`, full-speed, explicit
configuration, capture-first, then `bluetoothd` restart) completed with 24
USB/IP control requests and successful USB configuration. It still had zero
HCI Reset commands and zero interrupt, bulk, or isochronous endpoint submits.
PacketLogger remained at five metadata/config records and zero HCI/ACL/SCO/ISO
packets throughout. The daemon log is in
`.mac-toolchain/bluetooth-adoption-matrix/broadcom-standard-full-developer-capture-first-explicit-restart-5s.fd72wxv4/`.

The key daemon lines are: `bluetoothHostControllerSwitchBehavior ... always`;
`FoundBluetoothInterfaces()` returned `false` for both Intel `8087:0032` and
Broadcom `0A5C:21E8`; `gUseInternalController` became `TRUE`; then it logged
`External Bluetooth dongle was not found` and repeatedly selected the internal
Bluetooth USB Host Controller. This means the failure is before HCI transport
startup; the capture does not show a rejected HCI command or endpoint transfer.

After cleanup, IORegistry still showed Intel on USB but not owned by
`bluetoothd`, and `system_profiler SPBluetoothDataType` returned an empty
controller record. A privileged `launchctl kickstart -k system/com.apple.bluetoothd`
is needed to restore the controller; it was not possible from this session
because `sudo` required an interactive password. Restore Bluetooth before
another capture-first run.

The interactive runner's `--standard-restart-only` performs a second
`bluetoothd` restart after capture release and saves an `after-recovery.json`
controller snapshot. A descriptor batch mode is also available for one-factor
comparisons. The previous shell syntax and case-selection checks passed; the
live run still needs the user-entered temporary keychain password and sudo
authentication.

## Interface 1 alternate-0 comparison

The saved `during.interfaces.ioreg` snapshot from the old build shows the
physical Intel device with two endpoints on interface 1, alternate 0, while
the old virtual standard profile had zero there. The Bluetooth SIG Core 7.0
USB HCI transport table specifies endpoints `0x83` and `0x03` on that alternate
with `wMaxPacketSize=0`, so the old default was incomplete. The server now
advertises those two zero-bandwidth endpoints by default. The omission is
retained only as an explicit negative-control profile.

The `FoundBluetoothInterfaces() = false` line is not yet a descriptor verdict:
the same capture-first log reports false for Intel while the capture helper
owns Intel's USB device. The next controlled comparison keeps identity
(`CAFE:4011`), speed (full), order (capture-first), and explicit configuration
fixed while comparing the corrected standard profile, the omitted-alt-0
negative control, the composite IAD profile, and the known Broadcom USB
identity. The Broadcom row separates a VID/PID match from the virtual-parent
and endpoint-topology checks. Unlike the prior runner, these cases now pass
distinct flags to the server. The batch is
`--descriptor-restart-matrix`; it restarts `bluetoothd` after each capture and
again after releasing captures. The focused descriptor tests pass. The server
Go suite passed; the broader USB/IP client package also has an unrelated
`TestAudioBridgeSchedulesOnRemoteClockAndReportsPacketFailure` loopback timeout
in the restricted shell. Live execution needs the temporary keychain password
and sudo authentication in Terminal.

## Bluetooth SIG descriptor correction

The official [Bluetooth Core 7.0 USB HCI transport specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v7.0/out/en/host-controller-interface/usbtransport-layer-hci-usb--specification.html)
lists interface 1 alternate 0 with isochronous IN `0x83` and OUT `0x03`, both
with zero maximum packet size, and specifies an IAD for Bluetooth controller
functions inside a composite device. The server now uses the zero-bandwidth
SCO descriptors by default, omits the IAD for its single-function standard
profile, and exposes real diagnostic variations through `--usb-iad`,
`--usb-legacy-device-protocol`, and `--usb-omit-idle-sco-endpoints`. The matrix
runner now maps its `standard`, `composite`, `legacy`, and negative-control
profile names to those server flags; previously only the idle-SCO case changed
the descriptor, so earlier matrix rows with other names were duplicates.

## Capture-first client rejection (2026-12-05 23:32)

In the 23:32 descriptor batch, the `standard` and `composite` cases did not
reach Bluetooth attach. Their `attach.log` contains
`invalid full-speed isochronous endpoint`: the signed client binary was last
built at 19:44, before the validator exception for the Bluetooth zero-bandwidth
SCO endpoints. It rejected descriptors locally and detached before the
configuration helper could find the virtual device. The `omit-idle-sco`
negative control did enumerate and accept `SET_CONFIGURATION(1)`, but produced
no HCI Reset, class control request, interrupt-IN, or bulk transfer. During
that case `bluetoothd` scanned `CAFE:4011`, returned false from
`FoundBluetoothInterfaces()`, and fell back to the internal controller. So
we have one useful result: the USB/IP virtual host can enumerate the omitted
endpoint profile, while `bluetoothd` still does not select it as an HCI
transport. This does not yet isolate the cause to the IDs, interface topology,
or the virtual parent service. The interactive runner now stages a fresh copy
of its signed app, rebuilds the USB/IP client from current source, re-signs it
with the team development identity and embedded HCI profile, and uses that
binary for the matrix. A regression test covers both Bluetooth SCO endpoints
at zero bandwidth in the Full-Speed idle alternate and passed.

## Fresh client protocol-only preflight (2026-12-05 23:47)

Built the current USB/IP server and client from source, then ran the client's
non-attaching `--plan 1-1` path against the live loopback server. It imported
the default Full-Speed descriptor successfully and produced an attachment
plan containing both alt-0 SCO endpoints (`0x83`/`0x03`, packet size zero) plus
their active alternates. The result explicitly reports `nativeAttached=false`:
this proves the fresh client no longer rejects the descriptor locally, but it
does not establish that macOS accepts every endpoint or that `bluetoothd`
selects the virtual controller. Repeated the same wire-level plan check at
High-Speed after allowing the Bluetooth-specific zero-bandwidth alt-0 endpoints
at both speeds; that plan also passed. Both are protocol-only checks, not native
attach tests.

## USB/IP descriptor profile matrix (2026-12-05 23:50)

Ran 32 loopback cases against the rebuilt USB/IP server and current client:
Full-Speed and High-Speed crossed with IAD on/off, legacy device protocol
on/off, zero-bandwidth idle SCO endpoints on/off, and standard/Broadcom test
identity. All 32 imported and produced a valid attachment plan. Each correctly
reported `nativeAttached=false`, because this matrix validates only USB/IP
descriptors and transport parsing. It does not involve
`IOUSBHostControllerInterface`, PacketLogger, or `bluetoothd`; the remaining
failure is still the native attach and controller-selection path.

## Unified Log completeness

Some live `log stream` captures reported dropped messages. The matrix runner
now also exports a persisted `log show` window for `bluetoothd` and USB host
subsystems from immediately before each case through cleanup, saving
`bluetoothd-persisted.log` and `usbhost-persisted.log` alongside the streams.
Summary classification prefers those complete logs when the export succeeds;
the stream files remain as a live timing trace. The query was checked locally
against macOS Unified Logging.

## 2026-12-06: `FoundBluetoothInterfaces` and userspace alternatives

The focused four-case run (`sequential-20261205-235433/summary.json`) produced
the same outcome for the standard CAFE profile, composite CAFE profile,
zero-endpoint idle SCO profile, and corrected Broadcom-test `0A5C:21E8`
profile: `SET_CONFIGURATION(1)` succeeded, but HCI Reset, class-control,
interrupt-IN, bulk-OUT, and SCO-isoc submits all remained zero. The captured
`bluetoothd` log for the Broadcom case says `FoundBluetoothInterfaces()` was
false first for the built-in `8087:0032`, then for the virtual `0A5C:21E8`,
followed by `setting gUseInternalController to TRUE` and “External Bluetooth
dongle was not found”. The same pattern occurred for `CAFE:4011`. This
narrows the problem to interface discovery/selection before HCI, but does not
prove a vendor allowlist, an isochronous restriction, or a specific missing
descriptor.

The raw `server.log` for the December 5 23:54–23:55 standard, composite,
Broadcom-test, and omit-idle-SCO runs confirms the descriptor variants were
actually distinct: standard/composite/Broadcom interface 1 alt 0 advertised
both zero-bandwidth isochronous endpoints (`bNumEndpoints=2`), while the
omit-idle-SCO case advertised none (`bNumEndpoints=0`). IORegistry reports the
same endpoint counts. Therefore the no-HCI result persisted with the
specification-shaped idle SCO alt setting present; the earlier 22:34 log with
missing idle endpoints was an older build and should not be used as evidence
against that descriptor fix.

Local disassembly of this Mac's `bluetoothd` (x86_64, macOS 26.7.4) shows the
`FoundBluetoothInterfaces` helper using the legacy IOUSBLib plugin path to
query interface numbers, class/protocol, endpoint counts/properties, and
alternate settings. More specifically, its HCI-interface check creates an
IOUSBLib plugin, queries the interface, opens it, and inspects pipe properties;
the accepted HCI pipe set is an interrupt-IN endpoint and bulk endpoints in
both directions. Thus the failure occurs before any HCI Reset, but the false
result alone does not distinguish plugin creation/open failure from an
endpoint-property mismatch. The same routine also examines alternate settings
for SCO later; that is downstream of initial HCI discovery.

The new `tools/Probe-USB-Bluetooth-Interface.m` records the plugin/getter view,
and its targeted `--exact-check --vendor VID --product PID` mode mirrors the
daemon's open + pipe-property check only for one synthetic device. The matrix
runner calls that mode after enumeration and saves
`virtual-attached.iousblib-exact-check.txt`. The probe compiles cleanly. The
previous run saw only physical devices; plugin creation for the internal Intel
interface returned `kIOReturnNoResources` while macOS owned it, so that result
does not identify the virtual interface failure. A new live run still needs a
trusted signed matrix client; attempting to reuse the old temporary-keychain
app failed preflight with `CSSMERR_TP_NOT_TRUSTED`, before USB/IP or capture
started.

The fresh signed run `sequential-20261206-002702` now resolves that gap. Its
targeted IOUSBLib exact check passed for virtual `CAFE:4011` and test Broadcom
`0A5C:21E8`: plugin creation and `IOUSBInterfaceInterface500` query returned
success, `USBInterfaceOpen` returned success, and the opened interface
reported exactly one interrupt-IN endpoint (`0x81`, type 3, 16 bytes), one
bulk-IN endpoint (`0x82`, type 2, 64 bytes), and one bulk-OUT endpoint (`0x02`,
type 2, 64 bytes). The probe closed the interface successfully. This confirms
that the virtual interface and its standard HCI pipes are visible and usable
through the same legacy IOUSBLib path, despite the daemon's scan result.

The probe's `exact-check` has since been tightened: PASS now requires all three
pipe-property queries to succeed, unique nonzero endpoint numbers, the
interrupt-IN + bulk-IN + bulk-OUT type/direction combination, and nonzero
packet sizes. It reports whether endpoint numbers match the suggested `0x81`,
`0x82`, `0x02` addresses separately as informational data. Bluetooth Core
describes those addresses as suggestions that may be dynamically recognized,
so they are not a hard acceptance condition. See the official [USB transport
specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v6.3/out/en/host-controller-interface/usb-transport-layer.html),
section 2.1.

In that same run, all four descriptor/identity cases completed USB
configuration successfully, yet each had `FoundBluetoothInterfaces() = false`,
zero HCI Reset, zero class-control requests, zero interrupt/bulk/SCO submits,
and fallback to the internal controller. Thus a missing standard endpoint,
failed IOUSBLib plugin creation, or inability to open the interface is no
longer a plausible explanation for the virtual case. The failing predicate is
at a later check inside/around Apple's discovery routine, or the daemon is
enumerating a different interface instance than the diagnostic probe; the
available logs do not reveal which. `FoundBluetoothInterfaces=false` for the
physical Intel controller too, so it is a candidate-discovery result, not a
proof of a vendor allowlist. The existing run has not isolated the exact
predicate, and the claims about an internal-controller switch property or SCO
isochronous endpoints being required before HCI remain unproven.

One further distinction from `attach.log` in the same run is important: the
raw USB Host Controller command ring contains `IOUSBHostCIMessageTypeDeviceCreate`
(`0x20`), then `EndpointCreate` (`0x28`) for device address 1 and endpoints
`0x81`, `0x82`, and `0x02`. The SDK header confirms `0x28` is the EndpointCreate
message. All five create commands in each of the four captures were handled
successfully by our controller code; there were no failed command responses.
Thus the kernel asks the virtual controller to create all three standard HCI
pipes and the client accepts them. This directly rules out the earlier claim
that AppleUSBUserHCI blocks creation of the standard interrupt/bulk HCI pipes.

Transfer submissions use the separate doorbell path, so absence of
`SetupTransfer`/`NormalTransfer`/`StatusTransfer`/`IsochronousTransfer` message
types (`0x38`–`0x3B`) in the command-ring trace does not mean there were no USB
transfers at all: the USB/IP counts include descriptor-enumeration requests.
The actual HCI-specific evidence is narrower: no USB/IP HCI Reset setup packet,
class-control request, interrupt-IN polling, bulk transfer, or SCO isochronous
transfer was observed after pipe creation. The logs therefore place the break
after successful endpoint creation but before the HCI transport starts sending
commands; they do not prove which internal `bluetoothd` predicate blocks it.

Next useful experiment: instrument the HCI-interface helper with per-step
observations (service registry ID, interface number, alternate setting,
open/close ownership, endpoint addresses/types/max-packet values) and compare
those to this successful standalone probe for both the captured Intel and the
virtual interface. In particular, inspect the daemon's full matching/service
iterator path and test whether the same service can be opened by the daemon
after the diagnostic probe closes. Do not spend more cycles changing VID/PID
or SCO alternate settings until that difference is identified.

Follow-up source inspection found a second-interface branch in the daemon's
USB interface scan: it opens the alternate-setting interface, checks that it
has two endpoints, selects alternate settings 0 through 6, and checks both
pipe properties at each setting. The probe can now perform that same live
sequence and records each select result, endpoint count, transfer type,
direction, packet size, and interval, then restores alt 0 before closing.
Because changing settings itself sends USB control traffic, the normal attach
matrix deliberately does not run this probe. Run the dedicated
`Run-Sequential-Bluetooth-Matrix-Interactive.sh --sco-alt-probe` mode for the
intrusive SCO measurement; its requests must not be attributed to
`bluetoothd`.

In the existing USB/IP captures, the server saw repeated `SET_INTERFACE`
requests for interface 1 alt 0, but no requests for alts 1 through 6, despite
those settings being present in the descriptors. This is consistent with the
daemon entering the SCO-interface path and failing during its initial alt-0
pipe check, before it advances to the nonzero bandwidth settings. That remains
a hypothesis until the dedicated probe records `GetPipeProperties` for alt 0
and the explicit alt 0–6 sequence. Its report includes the SCO interface open
status, whether all seven settings passed, and the failed alt numbers.

The pasted claim that raw-bluetooth/Bumble can make `bluetoothd` adopt our
virtual controller is not supported by those projects. Bumble's macOS USB
transport opens a **local physical USB HCI dongle** using libusb and asks
macOS not to use it with the native stack (`bluetoothHostControllerSwitchBehavior=never`).
The raw-bluetooth project likewise takes exclusive access to an external
physical dongle and runs its own Bumble stack. It implements BLE mouse and
keyboard input via CoreGraphics; its repository calls system-audio-to-A2DP
experimental and says microphone/HFP/SCO input is not implemented. This is a
possible separate app-owned route to a physical Bluetooth audio sink, not a
way to attach our virtual USB/IP radio to `bluetoothd`, and it does not create
a native Core Audio device. Sources: [raw-bluetooth README](https://github.com/saikrishna488/raw-bluetooth),
[Bumble macOS USB HCI](https://google.github.io/bumble/platforms/macos.html),
[Bumble USB transport](https://google.github.io/bumble/transports/usb.html).

## 2026-12-06: SCO pipe reference at alternate setting 0

The saved Broadcom-profile probe from `sequential-20261206-004043` adds a
useful distinction. `USBInterfaceOpen` on the virtual SCO interface succeeded,
and descriptor lookup reported the expected isochronous IN/OUT endpoints at
alt 0 with `wMaxPacketSize=0`. But live `GetPipeProperties` for pipe refs 1 and
2 returned `0xe0004061` (`pipe ref not recognized`). The same endpoint
descriptors remain visible through `GetEndpointProperties`, which is a
descriptor-only query. Therefore descriptor presence is established, while
live pipe refs for the zero-bandwidth idle setting are not.

This is a plausible explanation for the `FoundBluetoothInterfaces() = false`
result, but it is not proven to be the daemon's exact predicate. The SCO
alternate-setting probe now has its own `--sco-alt-probe` run mode. Its key
question is whether selecting alts 1–6 creates live pipe refs with the expected
packet sizes; the normal adoption matrix must remain separate so its
`bluetoothd` traffic is uncontaminated.

The dedicated run completed as `sequential-20261206-005328`. It narrows the
result: the SCO interface opened successfully; `SetAlternateInterface(0..6)`
all returned success and `GetAlternateSetting` reported the requested value.
However, `GetPipeProperties` for both SCO pipe references returned
`0xe0004061` at every alternate setting. Descriptor-only lookup still showed
the expected isochronous addresses and packet sizes (9, 17, 25, 33, 49, 63).
The USB/IP trace confirms that the probe's own `SET_INTERFACE` requests for
alts 1–6 were accepted by the virtual device. The HCI command-ring trace has
`EndpointCreate` for EP0, `0x81`, `0x82`, and `0x02`, but none for SCO endpoints
`0x83`/`0x03`.

So the immediate failure is now localized: switching the USB alternate setting
works, but macOS does not expose live SCO pipes to IOUSBLib for any advertised
setting. That strongly points at the virtual-host isochronous endpoint path
(`AppleUSBUserHCI`/the host-controller interface), before SCO data transfer.
It could explain why `bluetoothd` does not reach HCI initialization if the
daemon requires live SCO pipes during discovery. That dependency is unproven.
The early alt 1–6 transitions came from the diagnostic probe. Later
`SET_INTERFACE(alt 0)` requests lack enough attribution to establish that
`bluetoothd` ran the SCO check.

## USB Bulk Serialization is a separate, optional path

The Bluetooth SIG's current HCI-USB specification defines Bulk Serialization
as an **optional** controller mode. In that mode, commands, events, ACL, and
synchronous (SCO) packets are all carried over the first interface's bulk
endpoints with a one-byte HCI packet indicator. The host selects alternate
setting 1 on interface 0; while in this mode it must not use the isochronous
second interface. See the [Bluetooth Core 7.0 HCI-USB specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v7.0/out/en/host-controller-interface/usbtransport-layer-hci-usb--specification.html)
and the [Core 6.2 transport description](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core-62/out/en/host-controller-interface/usb-transport-layer.html).

Our descriptor advertises interface-0 alt 1 and the USB/IP server implements
the packet indicators, but the captured macOS runs only selected interface 1
alt 0; they never selected interface 0 alt 1 and never sent serialized HCI
packets. Therefore Bulk Serialization is a legitimate protocol-level
workaround to investigate, but it is **not** currently a working macOS path.
The matrix report now explicitly records `usb_bulk_serialization_selected`
and `bulk_hci_commands` so a future run can prove whether Apple's stack uses
it. Do not treat the optional SIG feature as evidence that macOS supports it.

A separate `--bulk-serialization-probe` now actively selects interface 0 alt 1,
checks that the two bulk pipe references are live, writes a USB Bulk
Serialization HCI Reset (`01 03 0C 00`), and waits for the serialized Command
Complete event. This validates the device/USBIP path independently of
`bluetoothd`; it runs as a control case and does not capture or restart the
internal controller. It does not establish that the macOS Bluetooth stack
will select the mode.

The first attempt at this probe used automatic configuration and ended before
`SET_CONFIGURATION(1)`: the device was enumerated but the USB/IP trace stayed
at configuration 0, so no interface probe ran. The dedicated mode now uses an
explicitly configured control case. Treat that first attempt as a setup miss,
not as evidence that Bulk Serialization itself failed.

The corrected run `sequential-20261206-010623` passes this separate probe:
`SET_CONFIGURATION(1)` succeeded, interface 0 alt 1 was selected, both bulk
pipe references opened, and serialized HCI Reset bytes (`01 03 0C 00`) crossed
USB/IP. The server returned a serialized Command Complete event
(`04 0E 04 01 03 0C 00`), then the probe restored alt 0 and detached cleanly.
This establishes that the local virtual controller, user-space probe, and
USB/IP Bulk Serialization implementation can complete a command/event
round-trip on this Mac.

It does **not** show that `bluetoothd` selected Bulk Serialization. The HCI
Reset was sent by the explicit diagnostic probe. The server logs the decoded
command both as `HCI BULK SERIALIZED RX` and `HCI COMMAND RX`; the matrix
parser now correlates those records by USB/IP sequence number, excludes the
duplicate from the legacy HCI count, and reports bulk-probe and legacy-path
resets separately. This avoids treating a probe-generated reset as daemon
traffic. macOS's Bluetooth stack still did not autonomously select interface
0 alt 1 or issue HCI commands in this run.

A fresh repeat using the corrected parser (`standard-full-developer-control-explicit-5s.ag5ycdke`)
confirms the separation in the generated report: `legacy_hci_commands=0`,
`legacy_hci_reset_observed=false`, `bulk_hci_commands=1`,
`bulk_serialized_hci_reset_observed=true`, and
`iousblib_bulk_hci_reset_roundtrip_passed=true`. No physical-controller
capture or bluetoothd restart was requested for this repeat.

A paired explicit-configuration run without the probe
(`standard-full-developer-control-explicit-5s.vvh3bwn7`) is the host-side
control: `SET_CONFIGURATION(1)` succeeded, but there was no `SET_INTERFACE`
for interface 0 alt 1 (or any other interface), no HCI command, and no bulk
traffic. So the proven Bulk Serialization round-trip is available to an app
that explicitly claims/selects the interface; macOS's Bluetooth stack did not
choose that optional mode for this virtual candidate in the observed window.

The host log for this same case also contains two transient exclusive-open
conflicts at enumeration: Google Chrome's open failed because PID 695
(`ChatGPT`) held the USB device exclusively. A read-only process listing later
confirmed PID 695 as `/Applications/ChatGPT.app/Contents/MacOS/ChatGPT` (the
active Codex desktop app). The snapshot later showed no exclusive owner, and
the log does not identify the failed open as a bluetoothd attempt. This means
the desktop app may have raced the Bluetooth discovery window; this is a
confounder, not yet a proven reason for bluetoothd's rejection. The matrix and
attach analyzer surface such failures and the owner process for future
controlled runs. A conclusive adoption run must happen after the desktop app
that owns the USB device is fully quit, then be inspected after reopening the
chat.

## 2026-12-06: HCI initialization matrix and capability correction

Run `standard-full-developer-control-explicit-5s.hrs_5vgw` exercised ten
standard initialization commands through interface 0 alternate setting 1's
Bulk Serialization path. All ten command/event pairs were framed correctly,
returned the matching opcode and success status, and passed the probe's minimum
payload checks (`bulk_hci_init_commands_passed=10`, failures `0`). This proves
the tested USB/IP bulk bridge can carry this small HCI initialization subset;
it is not evidence that `bluetoothd` opened the transport. The host still sent
no `SET_INTERFACE` selecting alt 1 and no HCI commands on its own.

The host log for this run shows one exclusive-open collision: ChatGPT's
USB-host client was denied because PID 696 (`Google Chrome`) held the virtual
device. This is the reverse ownership direction from the earlier collision.
It confirms the desktop/browser processes race to open this device exclusively,
but it does not identify a failed `bluetoothd` open or prove that this race is
why daemon adoption is absent. Do not terminate either process as part of the
automated matrix.

The HCI emulator had also been returning `0xFF` in all 64 octets of
`Read_Local_Supported_Commands`, falsely advertising commands that are not
implemented. It now reports a conservative bitmap for only the nine standard
commands verified in its corresponding command handlers. The bit positions
follow Bluetooth Core Specification Vol 4, Part E, Section 6.27, and regression
tests verify the bitmap and the emitted Command Complete payload. This corrects
a real controller-protocol inconsistency; its effect on Apple's candidate
selection remains unproven until a fresh daemon attach attempt.

Verification: Go regression tests for the bitmap and HCI response pass, the
matrix shell/Python syntax checks pass, and the full Go suite passes when run
outside the restricted socket sandbox (`go test ./...`). No capture of the
built-in controller or `bluetoothd` restart was performed.

The Bulk Serialization integration test now also sends
`HCI_Read_Local_Supported_Commands` over endpoint 2 and verifies the returned
64-octet bitmap after reading it as consecutive 64-byte USB transfers. The
first attempt exposed that a USB transfer request is limited to 64 bytes in
this simulated endpoint path; the test now reads the retained remainder in the
next transfer and checks the full event. The complete Go suite passes with this
end-to-end check.

### Log-filter correction

The saved live/persisted `bluetoothd` logs for this run were not complete: the
runner pre-filtered messages to a list of guessed phrases. I queried the saved
Unified Log for the same 15-second window with an unfiltered
`process == "bluetoothd"` predicate. It contains only three Bluetooth
coexistence status notifications and no USB, transport, candidate, or HCI
messages. This still does not prove that `bluetoothd` rejected the candidate;
it shows this daemon emitted no useful attach trace in the sampled window. The
matrix now captures all `bluetoothd` messages plus all Bluetooth-subsystem
messages for the bounded run, then searches them offline. The old run must not
be cited as a comprehensive daemon trace.

A fresh read-only controller snapshot still shows the physical Intel
`8087:0032` controller configured and exclusively owned by `bluetoothd`; the
virtual `CAFE:4011` device is absent. Thus this snapshot confirms normal
internal-controller operation but provides no new attach evidence. A new
native matrix run was not started because the available signed diagnostic app
currently fails local signature verification with `CSSMERR_TP_NOT_TRUSTED` and
the available temporary keychains expose no valid signing identity. No
certificate or key material was changed.

### IORegistry ownership attribution correction

The `UsbExclusiveOwner` and `IOUserClientCreator = bluetoothd` records in the
saved IORegistry dump were initially misattributed to the virtual device. They
are under `Bluetooth USB Host Controller@14c00000`, the physical Intel
`8087:0032` device at `locationID=348127232`. Under the virtual
`Virtual Bluetooth Device Radio A@80100000` (`CAFE:4011`), the dump shows the
device and both Bluetooth-class interfaces but no `UsbExclusiveOwner` and no
`bluetoothd` interface user-client child. The earlier conclusion that
`bluetoothd` created a user client on the virtual device was incorrect.

The virtual USB device is enumerated and its descriptors are fetched by the
USB host stack. The diagnostic USB/IP client later performs
`SET_CONFIGURATION(1)` and selects interface 0 alt 1. Its probe sends the HCI
commands; none are attributable to `bluetoothd`. The evidence still places the
failure before the daemon claims/opens the virtual HCI interface. In the same
window, a ChatGPT USB open was denied because Google Chrome held exclusive
access, but that is a separate desktop-client collision and is not logged as a
`bluetoothd` open attempt.

The updated unsigned local server build starts and prints its CLI usage, and
`--selftest` passes. It is suitable for USB/IP protocol tests, not for launching
the entitled macOS USB-host client.

### Native HCI control probe, 2026-12-06 01:06

The non-capture `standard-full-developer-control-automatic-5s` run did not
configure the virtual device and observed no HCI Reset. The paired explicit
configuration run did configure `CAFE:4011`, selected the Bulk Serialization
alternate, opened both bulk pipes, and completed one app-originated
`HCI_Reset` round trip successfully (`iousblib_bulk_alt_pipe_check_passed=true`,
`iousblib_bulk_hci_reset_roundtrip_passed=true`). It recorded one OUT transfer
on endpoint 2 and no event traffic on interrupt IN because Bulk Serialization
was selected. This verifies the app's USB/HCI path after configuration; the
case did not capture Intel or restart `bluetoothd`, so it says nothing about
system-daemon adoption. The saved daemon log for this control case contains
only its filter header, and the persisted query contains no daemon records.

The SCO interface probe from the preceding run opened interface 1 but failed to
obtain a usable pipe for each of alternate settings 0 through 6. This is a
separate AppleUSBUserHCI pipe result, not evidence that the Bluetooth daemon
rejected a controller. The next valid adoption experiment must combine the
fresh unfiltered daemon trace, virtual-first ordering, and Intel capture while
keeping the diagnostic client idle until the observation window ends; the
current temporary signing identity is unavailable, so that native run has not
been repeated yet.

### HCI event endpoint packet-size discriminator

The saved IOUSBLib dump reports the built-in Intel controller's interrupt-IN
endpoint `0x81` with a 64-byte maximum packet. Our normal virtual descriptor
uses 16 bytes. The event endpoint is one remaining descriptor difference that
can be varied without changing the HCI protocol implementation. The USB/IP
server now has a local-only `--usb-hci-event-max-packet 16|64` option, and the
interactive runner has `--event-packet-matrix`, which repeats the same
Full-Speed, explicit-configuration, capture-first/restart case at 16 and 64
bytes. This matrix has not yet run against `bluetoothd`; its client must first
be signed from the interactive temporary keychain prompt. Go tests, Python
syntax validation, and shell syntax validation pass for the new factor. The
USB/IP import integration test also reads the exported configuration response
and verifies the requested 64-byte value on endpoint `0x81`.

That same saved USB/IORegistry comparison found three device-descriptor
metadata differences: Intel reports `bcdUSB=0x0201`, `bcdDevice=0x0000`, and
zero manufacturer/product/serial string indices; our virtual default reports
`0x0200`, `0x0703`, and indices 1/2/3. These fields now have local-only
diagnostic overrides, with defaults unchanged. `--physical-descriptor-matrix`
runs the baseline, each metadata factor individually, and the combined
physical-like metadata profile. All variants retain our `CAFE:4011` VID/PID;
the test does not impersonate Intel. Integration coverage checks that USB/IP
actually exports the selected device and configuration descriptors.

### HCI observation attribution

The matrix now reports `host_hci_reset_observed` separately from
`hci_reset_from_diagnostic_probe` and `capture_first_hci_reset_candidate`.
This prevents a successful IOUSBLib probe in a control case from being read as
evidence that `bluetoothd` adopted the virtual controller. A capture-first HCI
reset is only a system-originated candidate: it still needs to line up with
the virtual interface's exclusive owner and contemporaneous daemon logs before
it can be attributed to `bluetoothd`.

The saved control run
`standard-full-developer-control-explicit-5s.dktlxnkc` demonstrates why this
distinction matters: the server received HCI Reset after the probe selected
interface 0 alternate 1 and opened the bulk pipes, while the case did not
capture the built-in controller. It proves the USB/IP bulk HCI round trip, not
native controller adoption. Older `summary.json` files predate the new
attribution fields and should be interpreted using their case mode and probe
artifacts.

## 2026-12-06: Physical-metadata capture-first matrix

The fresh signed `--physical-descriptor-matrix` run is
`sequential-20261206-023842`. It compared the baseline, `bcdUSB=0x0201`,
`bcdDevice=0`, omitted USB strings, and the combined Intel-like metadata
profile. All five used the same `CAFE:4011` identity and Full-Speed transport.

The per-VID/PID Bluetooth log parser now preserves which candidate each
`FoundBluetoothInterfaces()` result belongs to; the old aggregate false count
mixed the captured Intel controller with the virtual one. The virtual
candidate's result was `false` in every case. The USB/IP transport still
successfully enumerated/configured it, but recorded no HCI class requests,
HCI Reset, interrupt-IN event submissions, bulk ACL submissions, or SCO
submissions. The ordinary USB/IP descriptor/configuration and interface-zero
requests account for the remaining server submit counts (18–28 per case).

The virtual `IOUSBHostInterface` is visible and the targeted IOUSBLib pipe
probe opened the interface and verified interrupt-IN `0x81` plus bulk-IN
`0x82` and bulk-OUT `0x02` for four of the five variants. In the baseline
standard case, the targeted probe returned no interface output while the
snapshot showed `UsbExclusiveOwner = bluetoothd`; that is consistent with the
daemon holding the interface during its own scan. A `during.json` snapshot
showed the configured virtual device exclusively owned by `bluetoothd`. That
ownership is evidence of a device/interface open, but it does not prove the
HCI transport started. It coincided with no HCI requests or endpoint data
submissions.

This changes the stage diagnosis: the device is not absent from USB or
unconfigurable, and standard non-isochronous pipes can be opened through the
public IOUSBLib probe. The remaining observed stop is in Apple's
`FoundBluetoothInterfaces()` acceptance path, before HCI traffic. The logs do
not identify the exact predicate that returns false, so they do not justify
blaming isochronous SCO pipes or asserting a VID/PID-only block. The combined
metadata clone also did not change that result.

The matrix summary now records each Bluetooth interface-scan result with
VID/PID and line number, plus per-phase virtual-device presence, configuration,
and exclusive owner. `bluetoothd_external_not_found` is retained for
compatibility but means only that an exact diagnostic phrase appeared; it
must not be read as proof that no virtual candidate was enumerated.

One structural difference remains untested: our interface 0 advertises an
optional alternate setting 1 for USB Bulk Serialization, while the saved
physical IORegistry view shows only interface 0 alternate 0 as a published
interface service. A local-only `--usb-omit-hci-alt1` profile now removes that
alternate while retaining the same HCI endpoints and Intel-like metadata. It
is appended as a sixth, one-factor case to `--physical-descriptor-matrix`.
This is a hypothesis test, not an asserted Apple requirement; the current
five-case batch does not include it.

The first non-capture control for the new profile completed as
`no-hci-alt-full-developer-control-explicit-5s.g6ggnmk_`: USB configuration
succeeded, but there was no HCI Reset, endpoint data traffic, or active
`bluetoothd` candidate scan in the captured log window. Because the daemon log
contained only five non-HCI lines, this control is inconclusive about adoption;
it does not show a rejection.

The capture-first attempt from the non-interactive agent process stopped before
opening the internal USB device because the helper requires interactive `sudo`
authentication. No capture occurred in that attempt. The focused runner
`tools/Run-HCI-Alt1-Capture-Test.sh` now reuses the already signed matrix client,
builds the current USB/IP server, asks for the administrator password in
Terminal, and runs only the missing capture-first comparison. It does not need
the temporary signing-keychain password.

### 2026-12-06: Live controller reference and native-support check

A read-only check on the current iMac found the internal Intel Bluetooth USB
device at `8087:0032`, location `348127232` (`14c00000`), USB configuration 1,
Full-Speed (`12 Mb/s`), with device class `E0/01/01`, `bcdUSB=0x0201`,
`bcdDevice=0`, and all three device string indices set to zero. `bluetoothd`
currently owns it and IORegistry reports `FirmwareLoaded=Yes`. The active USB
inventory contained the Intel controller and two wired peripherals; the PS4
Bluetooth dongle was not present in this snapshot. This is a useful local
descriptor/ownership reference, but not a stock-Apple native-controller
reference: the OS Bluetooth report identifies its chipset as
`THIRD_PARTY_DONGLE`, and this machine uses an OpenCore-based Intel Bluetooth
setup. `kmutil showloaded` failed with a kernel-request error, so this check
does not identify the exact loaded extension responsible for firmware setup.

This host is macOS 26.7.4 (build 25G424), x86_64. Strings in its current
`/usr/sbin/bluetoothd` include distinct `Use internal Bluetooth USB Host
Controller` and `Use external Bluetooth USB Host Controller` paths, plus
`Found external Bluetooth dongle`, `Not in supported list`, `BTDeviceOpen`,
and `OI_HciIfc_Init_USB` messages. This shows an external USB adoption path
exists in the daemon; it does not show which candidate IDs/configuration are
accepted. The captured matrix continues to show `FoundBluetoothInterfaces()`
returning false for both the Intel and virtual identities in its scan, while
the daemon's separate controller discovery selects the Intel device. Keep
those two observations separate: the former is not itself a definitive
rejection reason.

The system-profiler Bluetooth JSON query returned an empty dictionary even
though IORegistry and the project inventory found the controller. Treat that
profiler result as unavailable, not as evidence that no controller is active.

### Capture-first timeline from the saved USB/daemon trace

The saved baseline capture-first case
`standard-full-developer-capture-first-explicit-5s.bu4k0ccl` gives a more exact
selection sequence:

1. `bluetoothd` reads `bluetoothHostControllerSwitchBehavior=always` and logs
   the decoded policy as `always`.
2. Its USB scan reads both `8087:0032` at `0x14C00000` and virtual `CAFE:4011`
   at `0x80100000`. `FoundBluetoothInterfaces()` returns false for each.
3. It sets `gUseInternalController=TRUE`, logs `returned FALSE`, and reports
   `External Bluetooth dongle was not found`; its USB worker then chooses the
   internal controller.
4. During capture, IORegistry still lists the internal `8087:0032` device;
   `intel-bt-capture` owns it. At the same sample, `bluetoothd` owns the
   configured virtual device. This is interface capture, not USB bus removal.
5. After `bluetoothd` restarts, it scans both identities again, repeats the
   internal fallback, and sends no HCI class requests or endpoint data through
   USB/IP.

This establishes that the switch policy was read and that the daemon scanned
the virtual identity. It also shows an open/ownership event on the virtual USB
device. It did **not** make the daemon adopt that device as its active HCI
transport. The stop is between USB candidate scanning and HCI initialization;
the trace does not expose the private predicate behind
`FoundBluetoothInterfaces() == false`. Because that function also returns
false for the Intel device while another discovery path still selects Intel,
the return value alone cannot identify the failed predicate. The later
`External Bluetooth dongle was not found` plus internal fallback is the
stronger evidence that the external candidate was not accepted in this run.

The virtual descriptors currently advertise the USB Bluetooth class at both
device and interface level and expose the standard HCI endpoints from the
Bluetooth SIG table. The user-space pipe probe can open those interrupt/bulk
pipes. Therefore, repeating VID/PID-only variants is unlikely to distinguish
the current failure; next diagnostics should compare exact service matching
and IORegistry parent/interface properties, or obtain a native trace from a
currently supported external controller. No such stock-macOS controller
reference has yet been confirmed.

The saved `during.interfaces.ioreg` dump provides an additional direct check:
macOS published `IOUSBHostInterface` services for **both** the captured Intel
device and the virtual device. For each, interface 0 alt 0 is `E0/01/01` with
three endpoints, and interface 1 alt 0 is `E0/01/01` with two endpoints. The
matrix parser now extracts these interface rows and compares interface 0 alt
0 automatically. The two active layouts compare equal. This means the
`FoundBluetoothInterfaces() == false` log is not simply evidence that no
`IOUSBHostInterface` service exists; it is a failure of that daemon query's
own matching/acceptance path despite the published services.

Public sources also narrow the “Apple-supported native USB dongle” reference:
Apple's archived Bluetooth documentation describes the USB HCI transport
class, but it is old OS X documentation and does not promise that arbitrary
USB HCI dongles are accepted by current macOS. The Intel family project lists
`8087:0032` but requires OpenCore kexts and explicitly describes itself as a
third-party Intel transport. A recent Apple Developer Forums report says a
BCM20702A0 external USB dongle did not attach to Apple's Bluetooth driver on
macOS 15.6.1 and was used through userspace BTstack instead. These references
do not establish a current, stock-macOS generic dongle that `bluetoothd` will
adopt; VID/PID spoofing alone remains an unproven experiment.

Sources checked:

- Apple archived Bluetooth stack/USB transport overview:
  https://developer.apple.com/library/archive/documentation/DeviceDrivers/Conceptual/Bluetooth/BT_Bluetooth_On_MOSX/BT_Bluetooth_On_MOSX.html
- Bluetooth SIG USB HCI transport specification:
  https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v7.0/out/en/host-controller-interface/usbtransport-layer-hci-usb--specification.html
- IntelBluetoothFamily (lists `8087:0032`; documents the required kext/OpenCore setup):
  https://github.com/AppleBluetooth/IntelBluetoothFamily
- Apple Developer Forums external BCM20702A0 report:
  https://developer.apple.com/forums/thread/850783
- Bumble macOS USB HCI instructions (the OS must release the USB controller
  before Bumble can use it directly):
  https://google.github.io/bumble/platforms/macos.html

The next focused capture-first test is still blocked locally: `sudo` is not
available to the current non-interactive process, and the saved matrix app
currently fails strict signature verification with `CSSMERR_TP_NOT_TRUSTED`.
No device capture was attempted in this continuation. Re-run the focused
`tools/Run-HCI-Alt1-Capture-Test.sh` from an authenticated Terminal after
creating/rebuilding a matrix app signed by a currently trusted Apple Development
identity. The script will then isolate whether omitting the optional interface
0 alternate setting changes `bluetoothd`'s candidate scan or HCI traffic.

### Latest descriptor-matrix readout and attribution fix

The saved five-case descriptor run `sequential-20261206-023842` completed for
`bcddevice0`, `bcdusb201`, `intel-metadata`, `no-strings`, and `standard`.
Across all five, `bluetoothd` logged the virtual `CAFE:4011` candidate one or
two times and every matching `FoundBluetoothInterfaces()` result was `false`.
None produced an HCI Reset, HCI class control request, or interrupt-IN submit
on endpoint `0x81`. The interface variations therefore did not move the
failure past candidate scanning. These records are from an old matrix client
and do not include the new explicit selection-result field.

The current matrix code now distinguishes four states: candidate absent from
the daemon scan, candidate scanned but its interface predicate returned false,
candidate passing that predicate but not selected, and external path selected.
Small synthetic checks cover all five outcomes including an indeterminate
case. This avoids reporting the observed `FoundBluetoothInterfaces() == false`
as merely “dongle not found.”

The Go package smoke suite passes when run with loopback access:
`go test ./...` passed for `src` and `src/sbcdecode`. In the restricted process,
the two tests that bind ephemeral `127.0.0.1` ports failed with
`operation not permitted`; rerunning outside that network restriction passed.

Remaining blocker for the next physical capture-first experiment is local
authorization state rather than a code compile failure: the available saved
matrix app still reports `CSSMERR_TP_NOT_TRUSTED`, and this shell has no sudo
ticket. The focused runner refuses to start capture until both checks pass.

### Current read-only USB inventory

The latest live snapshot still contains only one USB Bluetooth candidate:
Intel `8087:0032` at LocationID `14c00000`, configuration 1, Full Speed,
exclusively owned by `bluetoothd`. The PS4 dongle is not currently enumerated,
so it cannot serve as a live comparison reference yet. To avoid missing
composite dongles whose device descriptor is generic, the inventory tool now
also enumerates interface-level `E0/01/01` services. The same snapshot found
Intel interface 0 alt 0 with three endpoints and interface 1 alt 0 with two;
no other Bluetooth-class interface was present. This is read-only and does
not seize a USB interface.

### Newly isolated IORegistry difference: USB location identity

Comparing the saved `during.interfaces.ioreg` records field by field reveals a
not-yet-tested difference: the physical Intel interface has `locationID`
`0x14C00000`; the virtual device and both of its interfaces have
`0xFFFFFFFF80100000` (low 32 bits `0x80100000`). The virtual host's parent
also uses the `0x80000000` range. Class, subclass, protocol, configuration,
speed, interface number, alternate setting, and endpoint counts matched in
that snapshot. The virtual profile's `bcdDevice` and strings also differed;
the descriptor matrix tested some of these, but did not change the synthetic
controller location.

This makes the virtual-controller location/topology a stronger remaining
candidate than another VID/PID-only sweep. It is not yet a proven cause:
IORegistry reports the location assigned by the virtual host, and the public
`IOUSBHostControllerInterface` initializer accepts controller and port
capabilities but has no documented parameter for forcing a physical
controller `locationID`. The matrix should record this as an OS-assigned
property and check whether `bluetoothd`'s behavior changes under any supported
port-capability/topology setting, rather than trying to overwrite the property
after enumeration.

`Report-Bluetooth-Controllers.py` now formats location IDs as explicit hex in
both the device and interface inventories; this preserves the high bits that
were hidden by the previous decimal-only display.

### Prepared topology discriminator: internal-connector port capability

The installed macOS 26.5 SDK documents an `InternalConnector` bit in
`IOUSBHostCIPortCapabilitiesMessageControl`; its description says the port is
not user-accessible (for example, a captive device). Our virtual controller
currently leaves that bit clear. This is a more direct, supported topology
factor to compare than trying to overwrite `locationID`.

The host now supports a diagnostic-only environment switch
`VCOM_USBIP_INTERNAL_CONNECTOR=1`. It sets the SDK's public port-capability bit
and logs the selected value; default production behavior remains unchanged.
The matrix includes one control case,
`internal-connector-full-developer-control-explicit-5s`, which does not capture
the physical Intel controller. It will compare the virtual device's assigned
`locationID`, `built-in`/port properties, daemon scan result and HCI submits
against the standard control case.

The current source builds successfully as an x86_64 Go client, and the matrix
lists the focused control case. The live control case has not run yet because
the available signed app fails strict verification. The local `IOUSBHost`
header confirms the capability exists; it does not document that setting this
bit changes `bluetoothd` policy or the assigned `locationID`.

To run only this discriminator, use
`bash tools/Run-Sequential-Bluetooth-Matrix-Interactive.sh --internal-connector-only`.
This mode builds and signs the current client, asks for a temporary keychain
password locally, and skips sudo and physical-controller capture because it is
a virtual-first control run. Do not send the keychain password in chat.

The controller inventory and matrix interface parser now also retain
`USBPortType` and `built-in` alongside the full location ID. In the baseline
snapshot both physical and virtual interfaces reported `USBPortType=0`, while
`built-in` was absent. The internal-connector control run will show whether
that supported capability changes either registry property.

### Internal-connector control result (Dec 6, 2026)

The user ran `internal-connector-full-developer-control-explicit-5s` with a
fresh Apple Development-signed client. Its startup log confirms
`internalConnector=1`; USB enumeration and `SET_CONFIGURATION(1)` succeeded.
The virtual interface still appeared at `0xFFFFFFFF80100000`, with
`USBPortType=0` and no `built-in` property. The physical Intel interface stayed
at `0x14C00000`, also `USBPortType=0` and no `built-in` property. Thus this
public capability bit did not alter the visible USB location or these
IORegistry properties in the control run.

The internal Intel controller remained owned by `bluetoothd`. In this
virtual-first control case the daemon did not log a candidate scan for the
virtual device, and there were no HCI or endpoint data submissions. This is
expected for a control with the internal controller left active; it does not
answer whether `bluetoothd` accepts the virtual device after the internal
controller is captured.

A paired capture-first case is now available as
`--internal-connector-capture-first`. It keeps the same capability setting,
captures the Intel controller, attaches/configures the virtual device, and
restarts `bluetoothd` during the capture window so its scan and HCI result can
be attributed. The runner releases capture and waits for recovery afterward.

### Internal-connector capture-first result (Dec 6, 2026)

The user ran `--internal-connector-capture-first` with a freshly built and
signed client. The client log confirms `internalConnector=1`; the virtual
device enumerated and accepted `SET_CONFIGURATION(1)`. The physical Intel
controller was exclusively held by `intel-bt-capture` while `bluetoothd` was
restarted (PID 43615 -> 52289).

This run provides the clearest attribution so far:

* The restarted daemon logged the switch preference as `always`.
* It scanned both Intel `8087:0032` at `0x14C00000` and virtual `CAFE:4011`
  at `0x80100000`; `FoundBluetoothInterfaces()` returned `false` for both.
* It then logged `setting gUseInternalController to TRUE`,
  `External Bluetooth dongle was not found`, and `Use internal Bluetooth USB
  Host Controller`.
* The virtual device was configured but had no exclusive owner. No
  `bluetoothd` `BTDeviceOpen`/USB HCI initialization marker, HCI Reset,
  class-control request, interrupt-IN event poll, or bulk ACL transfer was
  observed. The server counted 24 USB/IP submits, all within enumeration and
  configuration activity; zero were class-control requests or HCI endpoint
  traffic.
* While capture remained active, the daemon's attempts to open the *physical*
  Intel controller failed because `intel-bt-capture` held exclusive access.
  This is a separate, expected capture contention and not an attempt to open
  the virtual controller.

The result rules out “the daemon never noticed the virtual device” and shows
that `always` plus the public `InternalConnector` port bit is insufficient.
The selection fails before an HCI handshake: the observable gate is the
private `FoundBluetoothInterfaces()` result / fallback path. The current
evidence does **not** identify which exact interface property makes that
private predicate false. Also, because the predicate returned false for the
working Intel controller in this same startup, `false` alone is not a
standalone proof of rejection; the stronger evidence is its combination with
the explicit external-dongle-not-found and internal-controller fallback
messages, lack of virtual ownership, and absence of HCI traffic.

The diagnostic InternalConnector bit did not change the virtual location ID,
`USBPortType`, or `built-in` property, and it did not alter daemon selection.
Repeating that same capability toggle or restarting `bluetoothd` again without
changing interface matching evidence is unlikely to add information. Next
experiments should compare the exact raw interface/endpoint properties of a
known-good, OS-supported USB Bluetooth controller (if available) against the
virtual interfaces, or vary one interface-level descriptor/property at a time
while preserving the physical controller capture and daemon-log attribution.
The PS4 dongle was not present in this run and remains untested as a USB HCI
candidate.

### Source and evidence review (Dec 6, 2026)

The corrected control case `sequential-20261206-043439` did execute the
post-configuration check. `SET_CONFIGURATION(1)` succeeded, IOUSBLib opened
virtual interface 0, and `GetPipeProperties` succeeded for interrupt-IN
`0x81` (16 bytes), bulk-IN `0x82` (64 bytes), and bulk-OUT `0x02`
(64 bytes). The probe closed the interface successfully. This confirms usable
standard HCI pipe handles through IOUSBLib after configuration. It does not
show that `bluetoothd` accepted the interface or sent HCI traffic, and it
does not validate the SCO pipe path.

The 19 saved sequential summaries contain 56 case records, of which 37
report successful USB configuration. The sole recorded HCI Reset came from
the app's Bulk Serialization round-trip probe in
`sequential-20261206-010623`. Older summaries lack several attribution
fields. The raw traces and the documented probe mode are needed to interpret
those runs. A fresh registry-only inventory on build 25G424 found only the
physical Intel Bluetooth candidate, currently owned by `bluetoothd`.

The most useful unresolved distinction is **SCO validation versus controller
selection**. The project probe proved that command, event and ACL pipes
work. Its separate SCO test proved that IOUSBLib can read SCO descriptors
and select the alternates while live pipe references remain unavailable.
The [Bluetooth SIG USB HCI specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v6.3/out/en/host-controller-interface/usb-transport-layer.html)
shows both zero-bandwidth SCO descriptors at idle and nonzero bandwidth at
active settings. Idle pipe absence is therefore weaker evidence than the
absence of live pipes at active settings. An A2DP stream uses ACL bulk
transport. Optional Bulk Serialization still requires the host to select it.
Neither establishes how Apple's candidate scan treats SCO.

The latest capture-first run's exact pipe-open probe ran while configuration
was still 0. Its empty output with exit 0 does not measure pipe availability.
The later snapshot at configuration 1 shows both interfaces and successful
descriptor lookups. The descriptor-only probe reported endpoints from both
interfaces under each interface heading, so compare those lines as a device
endpoint inventory. For per-interface evidence use raw USB configuration
descriptors or live pipe queries tied to an opened interface.

Apple documents [the USB host controller interface](https://developer.apple.com/documentation/iousbhost/iousbhostcontrollerinterface)
and [IOBluetooth's controller representation](https://developer.apple.com/documentation/iobluetooth).
Neither reference documents a registration or selection contract for a
virtual USB HCI controller in `bluetoothd`. The open-source
[BlueToolFixup implementation](https://github.com/acidanthera/BrcmPatchRAM/blob/master/BrcmPatchRAM/BlueToolFixup.cpp)
supports the existence of vendor and chipset checks on some OS versions.
It does not establish where the observed `CAFE:4011` scan returns false.
An [IntelBluetoothFirmware field report](https://github.com/OpenIntelWireless/IntelBluetoothFirmware/issues/513)
shows a similar internal retry loop and a later successful external selection
in a modified environment. The internal Intel controller in our inventory
is also from a modified environment, so it remains a USB descriptor and
ownership reference, not a known-good external stock-macOS control.

The missing positive control is a physical external USB HCI device whose
selection and first HCI traffic are confirmed on stock macOS. Pair Apple's
[Bluetooth diagnostics profile](https://developer.apple.com/feedback-assistant/profiles-and-logs/)
and [PacketLogger](https://developer.apple.com/bluetooth/) with the existing
USB/IP trace and timestamped registry snapshots. Attribute a daemon attach
using an explicit external selection log and HCI traffic tied to the same
device. An exclusive open alone can occur during inspection. Without the
physical control, the most direct Apple support question is whether
`bluetoothd` is expected to adopt a Bluetooth USB HCI function published by
`IOUSBHostControllerInterface`, and whether discovery requires working SCO
pipes even for A2DP over legacy ACL. A successful attach would still leave
system audio routing, microphone support, and 32-bit/192-kHz cable parity to
be verified separately.

## BCM20702A0 capture-first follow-up (2026-12-07)

The 14:44 capture-first run exported the complete 218-byte, four-interface
`0A5C:21E8` reference configuration and the client fetched it successfully.
The attach client then stopped locally before `SET_CONFIGURATION(1)` with
`invalid full-speed isochronous endpoint`. The planner accepted zero-bandwidth
SCO endpoints only when the interface class was `E0`; the published BCM20702A0
descriptor uses `FF/01/01` on its HCI and SCO interfaces. No Bluetooth HCI
command reached USB/IP, and this run therefore did not test the daemon's
selection of the virtual device.

The planner now recognizes the idle zero-bandwidth Bluetooth SCO endpoints on
both `E0/01/01` and vendor-specific `FF/01/01` interfaces. A regression test
covers both class tuples at Full-Speed and High-Speed. The matrix output also
labels this row `broadcom-bcm20702a0-reference` so the result cannot be confused
with the generic standard descriptor profile. Rerun
`Run-Sequential-Bluetooth-Matrix-Interactive.sh --broadcom-restart-only` to
continue past enumeration and observe `SET_CONFIGURATION`, the daemon's scan
for `0A5C:21E8`, and any first HCI traffic.

## Native BCM20702A0 profile rejection and fix (2026-12-07 14:55)

The next run used the updated Go planner, but `attach.log` still stopped before
`SET_CONFIGURATION(1)`, now with `Unsupported or inconsistent USB
interface/endpoint descriptors`. The server trace confirms the full 218-byte
configuration was returned successfully; the native macOS profile validator
was the remaining rejection point. It recognized idle zero-bandwidth SCO only
on `E0/01/01`, while the BCM20702A0 reference reports `FF/01/01`.

The native validator now accepts the same narrowly-scoped Bluetooth HCI
interface tuple as the Go planner (`E0/01/01` or `FF/01/01`) and still permits
zero-bandwidth isochronous endpoints only for Full-Speed SCO alternate 0. A
native regression test builds the complete four-interface BCM20702A0 topology
(HCI interrupt/bulk, SCO alternate settings, diagnostic bulk, and DFU) and
passes it through the actual Objective-C validator. The test and
`tools/Test-Mac-Native.sh` pass. PacketLogger was opened in live mode, but the
failed run generated no HCI packets. Rerun the same capture-first matrix against
this build; only after the virtual device remains configured can the resulting
PacketLogger trace and `bluetoothd` scan logs answer the adoption question.

## Broadcom scan rejection after successful enumeration (2026-12-07 15:06)

The 15:06 run got past enumeration: USB/IP `SET_CONFIGURATION(1)` succeeded,
and the virtual `0A5C:21E8` candidate was present and configured. The daemon
logged `FoundBluetoothInterfaces() ... deviceClass (255) ... returned false`,
then `setting gUseInternalController to TRUE`, followed by `returned FALSE`.
It did not open the virtual interface or send an HCI command. The device
descriptor therefore reached the daemon's scan; this is a concrete rejection
before HCI transport startup, rather than a failed HCI handshake. PacketLogger
was expected to remain empty because there was no HCI traffic to record.

The observed Broadcom reference configuration used `FF/01/01` on the device
and Bluetooth interfaces and placed Bluetooth beside diagnostic and DFU
interfaces without an IAD. The Bluetooth SIG specification requires the
Bluetooth class tuple in the device descriptor and requires an IAD when a
controller function is part of a composite device. A new one-case matrix row
keeps the Broadcom VID/PID, product strings, four-interface topology, endpoint
layout, and capture/restart ordering fixed while changing the Bluetooth class
tuple to `E0/01/01` and adding an IAD for interfaces 0–1. Run
`tools/Run-Sequential-Bluetooth-Matrix-Interactive.sh --broadcom-e0-restart-only`
to test this corrected descriptor profile. This is a local-only impersonation
fixture; do not ship it or use it against a physical device.

The public 0A5C:21E8 capture also exposed one string mismatch in the local test
fixture: the captured `iProduct` is `BCM920702 Bluetooth 4.0`, while the test
profile advertised `BCM20702A0`. The test identity now uses the captured
product string. This is a descriptor-fidelity correction only; the existing
capture-first evidence still shows `FoundBluetoothInterfaces() = false`, so
the string change is not claimed to fix controller selection by itself.

The rebuilt Broadcom E0/IAD capture-first run completed at 01:33 on 2026-12-08
with the corrected product string. `SET_CONFIGURATION(1)` succeeded and the
kernel identified the node as `BCM920702 Bluetooth 4.0`; therefore the updated
string was present in the live test. `bluetoothd` scanned the virtual
`0A5C:21E8` candidate but still reported `FoundBluetoothInterfaces() = false`,
then logged that no external dongle was found and selected the internal
controller. It also reported `false` for the captured physical Intel device
and unrelated USB nodes, so that boolean alone does not identify which field
failed validation.

The USB/IP trace records repeated, successful `SET_INTERFACE` requests for
SCO interface 1 alternate setting 0 (`bmRequestType=0x01`, `bRequest=0x0B`,
`wValue=0`, `wIndex=1`, status 0). It records no HCI class-control request,
interrupt poll, or bulk transfer. Thus the current failure is after USB
configuration and SCO-interface default selection, but before HCI transport
startup; the product-string correction did not move that boundary. The
configured device had no exclusive owner, and `bluetoothd` issued no
`BTDeviceOpen` or USB HCI initialization marker.

The host NVRAM was also read after this run: `bluetoothHostControllerSwitchBehavior`
is present as the string `always`, and `bluetoothExternalDongleFailed` is `00`.
Apple's archived TN2295 describes `always` as disconnecting the built-in HCI
and attaching a newly connected external HCI. The switch policy is therefore
not simply unset; the virtual device is failing to qualify as a usable
external candidate before HCI startup. The next discriminating run is the
existing `--broadcom-minimal-e0-restart-only` case: keep capture-first,
Broadcom test identity, and `E0/01/01`, but remove the IAD, diagnostic, and DFU
interfaces. A positive result would implicate composite topology; another
negative result leaves the HCI/SCO endpoint profile or the UserHCI-to-Bluetooth
transport boundary as the remaining layer. PacketLogger is not useful until an
HCI command is actually issued.

The raw host-controller trace also shows `EndpointPause` for EP0, `0x81`,
`0x82`, and `0x02`. The data endpoints were reported as `command-rejected`
with status 3 (`NotPermitted`), whereas EP0's pause was delegated and completed
successfully. This is a separate host lifecycle issue to revisit if the
spec-oriented class/IAD run advances further; it does not explain the daemon's
explicit `deviceClass (255)` scan result by itself.

## Additional Bluetooth references reviewed (2026-12-07)

These projects are useful for BLE application behavior, but none implements
macOS USB-HCI host-controller discovery or makes `bluetoothd` select an
`IOUSBHostControllerInterface` device:

* [`dfrankland/bluster`](https://github.com/dfrankland/bluster/) is a BLE
  peripheral crate. Its manifest uses D-Bus dependencies on Linux/Android and
  Objective-C bindings on Apple platforms. It is an application-level BLE
  peripheral reference, not a USB HCI transport or controller-selection path.
* [`ble-peripheral-rust`](https://github.com/rohitsangwan01/ble-peripheral-rust/)
  similarly exposes BLE services, characteristics, advertising and events.
  Its platform dependencies are BlueZ on Linux, Windows Bluetooth APIs on
  Windows, and CoreBluetooth bindings on Apple platforms. That could inform a
  separate BLE GATT peripheral mode using the Mac's system Bluetooth stack;
  it does not provide Classic HFP/A2DP audio, raw HCI injection, or selection
  of a USB controller.
* Chromium's [macOS adapter implementation](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/device/bluetooth/bluetooth_adapter_mac.mm)
  queries `IOBluetoothHostController.defaultController`, reads its address and
  power state, and checks for `IOBluetoothHCIController` services. Its power
  helper is explicitly documented in Chromium's source as an undocumented
  global preference API that affects all adapters; it is not a per-adapter
  selector. This is a useful independent cross-check of the public app-facing
  path, not evidence that a virtual USB candidate can be adopted.
* The [BTLEmap demo paper](https://arxiv.org/abs/2007.00349) and
  [repository](https://github.com/seemoo-lab/BTLEmap) cover BLE discovery,
  GATT enumeration, advertising fingerprints and PCAP export through Apple's
  CoreBluetooth API. The project can also receive data from an external
  Raspberry Pi scanner. That is useful for BLE observation when Apple's API
  limits visibility, but does not attach a new USB HCI controller to macOS.
* The [Mac Internals USB lifecycle article](https://www.macinternals.app/en/blog/how-a-usb-device-gets-driven)
  is a general explanation of USB enumeration, IOKit matching, driver start,
  user-client access, and IORegistry inspection. It supports keeping descriptor
  matching separate from later transport operation. It is not an Apple
  specification and does not document `bluetoothd`'s private
  `FoundBluetoothInterfaces` acceptance logic.

Conclusion for the current matrix: these sources do not change the diagnosis
from the 15:06 trace. The next discriminating experiment remains the same-ID
Broadcom class/IAD profile. If `FoundBluetoothInterfaces` becomes true but
HCI still does not start, investigate the endpoint-pause responses and daemon
ownership next. If it stays false, capture the exact resulting device and
interface descriptors and compare them against the daemon's logged scan; do
not infer a transport limitation solely from BLE peripheral APIs.

## 2026-12-07 15:21: Broadcom E0/IAD capture-first result

The E0/IAD capture-first row enumerated and configured `0A5C:21E8` successfully.
The live IOUSBLib probe reports interface 0 as `E0/01/01`, with interrupt IN
`0x81` (16 bytes), bulk OUT `0x02` (64 bytes), and bulk IN `0x82` (64 bytes);
the SCO interface and extra diagnostic/DFU interfaces are also present. The
Bluetooth SIG USB HCI specification requires an IAD for a controller function
inside a composite device and specifies the `E0/01/01` controller tuple.

No HCI request followed. `bluetoothd` logged `FoundBluetoothInterfaces=false`
for both the virtual Broadcom device and the physical Intel `8087:0032`
device, then chose its internal-controller path. Thus the false result is not
by itself a diagnosis of a malformed virtual descriptor; it is also logged for
the physical controller on this machine. The run did not perform the direct
`USBInterfaceOpen` check, because that intrusive probe is intentionally kept
out of capture-first adoption cases. The IOUSBLib plugin creation and
descriptor getters succeeded, but these only establish that macOS can inspect
the interface, not that it can open it or that `bluetoothd` will choose it.

The next isolating test is the new no-capture control row
`broadcom-e0-full-developer-control-explicit-1s`. It configures the same
spec-class fixture, leaves the internal controller alone, opens and closes
interface 0 to inspect the HCI pipes, and probes the SCO interface alternate
settings. It sends no HCI commands. Run it from Terminal with:

```sh
bash "$HOME/Desktop/VirtualSerialPortCables/Virtual-Bluetooth-Audio/VirtualBluetoothDevices/tools/Run-Sequential-Bluetooth-Matrix-Interactive.sh" --broadcom-e0-interface-probe
```

Interpret `virtual-configured.iousblib-exact-check.txt` and
`virtual-configured.iousblib-sco-alt-matrix.txt` together. An HCI
`exact-check result=PASS` means interface 0 and its three expected pipes are
openable. The SCO matrix checks whether interface 1 opens and whether each
alternate setting can be selected. In the current Broadcom fixture the SCO
descriptor has alt 0 through 5 (packet sizes 0, 9, 17, 25, 33, 49); the
physical Intel comparison exposed alt 6 at 63 bytes. The Bluetooth SIG table
includes a 63-byte mSBC example, but that alone does not establish that every
controller or Apple's private scanner requires alt 6. The probe will show
whether the UserHCI path accepts the current set; if the HCI check passes but
the SCO matrix fails, we can add an alt-6 A/B profile and retest daemon
discovery. This control does not capture or reset the built-in controller.

## 2026-12-07: Review of proposed BCM20702 descriptor bytes

The pasted descriptor proposal is not byte-consistent as written. Counting
the descriptors shown gives 209 bytes (`9` configuration + `30` HCI interface
and endpoints + `6 × 23` SCO alternate-setting descriptors + `23` diagnostic
interface/endpoints + `9` DFU interface), not the declared 177 bytes. A DFU
functional descriptor would add another 9 bytes. The proposal also describes
four interfaces but omits an IAD for the Bluetooth function, which the
Bluetooth SIG USB HCI specification requires for a controller function in a
composite device.

Our existing Broadcom `FF/01/01` reference profile already has the same
`0A5C:21E8`, `bcdDevice 1.12`, HCI interrupt/bulk endpoint tuple, SCO interface,
diagnostic interface and DFU interface. It computes `wTotalLength` from the
actual generated bytes (218 bytes without IAD). The 15:06 Broadcom reference
run reached successful USB configuration but still logged
`FoundBluetoothInterfaces=false`. The later `E0/01/01` plus IAD profile also
enumerated successfully and stayed false. Consequently, the pasted descriptor
claim that this tuple necessarily makes Apple's predicate true is not
verified; the proposed byte array itself should not be used as-is.

The remaining useful discriminator from that proposal is SCO-interface
validation. The added `--broadcom-e0-interface-probe` run now records the HCI
interface open/pipe check and selects the SCO alternate settings on the same
configured fixture, while leaving the internal controller untouched. It also
exposes whether the current Broadcom profile's lack of a 63-byte alt setting
is relevant; the Bluetooth SIG lists 63 bytes for its mSBC example, but that
is not proof Apple requires it for controller discovery.

## 2026-12-07: Further comparison against the live internal Intel controller

I reread the current USB tree and the saved descriptor-matrix artifacts. The
physical controller is currently `8087:0032` at `locationID 0x14C00000`,
configuration 1, Full-Speed (12 Mb/s), `E0/01/01`, `bcdUSB 0x0201`,
`bcdDevice 0`, `bMaxPacketSize0 64`, and has no manufacturer/product/serial
strings. `bluetoothd` owns it. Its HCI interface exposes interrupt-IN `0x81`
with a 64-byte packet, bulk OUT `0x02` and bulk IN `0x82` with 64-byte
packets. SCO interface 1 exposes alternate settings 0–6, with packet sizes
0, 9, 17, 25, 33, 49, and 63 bytes.

The saved `intel-metadata` capture-first case already combined the Intel-like
USB version, device revision, absent strings, and 64-byte HCI event endpoint
while retaining the project's own `CAFE:4011` test identity. USB configuration
succeeded; IOUSBLib opened interface 0 and passed the interrupt/bulk pipe
check. The restarted daemon logged `FoundBluetoothInterfaces() = false` for
both the physical Intel device and the virtual `CAFE:4011` device, selected
the internal-controller path, and sent no virtual HCI class request, event
poll, or ACL bulk transfer. This is a valid negative result for that combined
metadata profile. It is not a test of the Intel VID/PID or physical XHCI
provider.

The recent Broadcom E0 capture-first runs also configured successfully and
logged a false interface predicate for `0A5C:21E8`. A corrected minimal E0
profile (only HCI + SCO interfaces; no IAD, diagnostic, or DFU interfaces)
configured successfully and, in the latest run with a daemon restart, was
scanned and returned false too. This weakens the hypothesis that the four-
interface composite layout alone causes the rejection. Earlier minimal runs
that remained at configuration 0 are invalid and are not counted.

Status of the remaining differences:


- **Difference from live Intel device** HCI class tuple and three non-isochronous endpoints · **Test status** Tested · **Result / limit** `E0/01/01`; interrupt + both bulk pipes opened successfully.
- **Difference from live Intel device** 64-byte interrupt-IN packet · **Test status** Tested in `intel-metadata` · **Result / limit** Did not change daemon selection or produce HCI traffic.
- **Difference from live Intel device** `bcdUSB 0x0201`, `bcdDevice 0`, zero string indices · **Test status** Tested together in `intel-metadata` · **Result / limit** Did not change the result.
- **Difference from live Intel device** SCO alternates through alt 6 / 63 bytes · **Test status** Present in the spec-complete E0 fixture · **Result / limit** Interface descriptors are visible; daemon still reports false. This does not prove it attempted to open SCO pipes.
- **Difference from live Intel device** IAD + four-interface Broadcom topology vs. two-interface HCI/SCO topology · **Test status** Both tested · **Result / limit** Both remained false after successful configuration and daemon restart.
- **Difference from live Intel device** `InternalConnector` port-capability bit · **Test status** Tested in a separate capture-first run · **Result / limit** Did not change selection; the OS-assigned virtual location remained in the `0xFFFFFFFF...` range.
- **Difference from live Intel device** Omitting the optional interface-0 Bulk Serialization alt setting · **Test status** Prepared, not validly tested capture-first · **Result / limit** The recorded attempt did not hold the physical controller in capture while the virtual device was present/configured; do not count it as a negative adoption result.
- **Difference from live Intel device** Exact Intel VID/PID `8087:0032` on the virtual device · **Test status** Captured after correcting the matrix to automatic configuration · **Result / limit** `IntelBluetoothFirmware` configured the virtual device and sent `FC05 FF`, then `FC52` with an 8-byte mask. This is kernel-driver traffic, not proof that `bluetoothd` attached. The daemon's own log reports `FoundBluetoothInterfaces() = false` for both physical and virtual instances.
- **Difference from live Intel device** Physical XHCI provider / physical `locationID` · **Test status** Cannot be reproduced through the documented UserHCI API · **Result / limit** The virtual device remains under `AppleUSBUserHCI` with an OS-assigned location. The public controller interface has no documented control to place a synthetic device under the physical XHCI provider or assign its physical location ID.
- **Difference from live Intel device** Physical firmware state (`FirmwareLoaded=Yes`) · **Test status** Not equivalent in the USB/IP emulator · **Result / limit** Descriptor changes cannot supply the actual Intel firmware/ACPI/parent-controller state.


The live A/B was run with the physical controller captured and the virtual
`8087:0032` clone present. A subsequent daemon restart produced
`FoundBluetoothInterfaces() = false` for both the physical provider at
`0x14C00000` and the virtual provider at `0x80100000`; it selected the
internal-controller path and did not own the virtual provider. The capture
helper matched the physical device by its fixed VID/PID and physical
locationID; it did **not** capture the virtual clone.

Independently, the USB/IP server trace proves that the virtual device was
bound by `IntelBluetoothFirmware`, not that `bluetoothd` attached to it: after
`SET_CONFIGURATION(1)`, the host sent Intel vendor request `FC05 FF`, and the
emulator returned a successful TLV event. The host then sent `FC52` with the
8-byte Intel event mask `87 0C 00 00 00 00 00 00`; the old emulator answered
Unknown HCI Command (`status=0x01`). It sent no standard HCI Reset. Linux's
Intel Bluetooth driver uses opcode `0xFC52` for Intel Set Event Mask with this
8-byte payload ([upstream btintel.c](https://github.com/torvalds/linux/blob/master/drivers/bluetooth/btintel.c)).
The local Intel test profile now validates, stores and acknowledges this
command; generic profiles continue to reject the Intel-only command. This is
the next kernel-driver handshake step, not evidence of `bluetoothd` adoption.

The attempt then failed in the matrix wrapper because it redundantly invoked
the explicit configurator with the old generic target `CAFE:4011`, even though
the Intel clone had already auto-configured as `8087:0032`. The case now uses
automatic configuration, targets the profile's actual VID/PID for any
diagnostic lookup, and keeps daemon restart/capture ordering intact.

As a local protocol check, `go test ./...` passed for both `src` and
`src/sbcdecode` when run with loopback networking enabled. The restricted
shell run alone could not bind the USB/IP tests' ephemeral `127.0.0.1`
listeners (`operation not permitted`); the approved rerun with loopback access
passed.

### Intel identity and version-handshake test under UserHCI

The focused local-only profile is now implemented as
`--intel-8087-0032-test-profile`, with matrix case
`intel-8087-0032-clone-full-capture-first-automatic-restart-5s`. It clones the
observed USB identity fields (`8087:0032`, `bcdUSB 0x0201`, `bcdDevice 0`,
`E0/01/01`, zero string indices, 64-byte event endpoint, and conventional
interface-0 setting without optional Bulk Serialization alt 1). The SCO
interface remains present. After the observed `FC05 FF` request, this local
profile now returns a successful Intel Read Version TLV response and reports
Intel as the standard HCI manufacturer. It also handles the observed `FC52`
Set Event Mask request. The FC05 response uses a synthetic TyP
CNVi tuple strictly to test whether the host proceeds past the version query;
it is not a clone of the actual controller firmware. The profile emits a
warning and is not a release configuration.

Focused Go tests for the Intel profile pass, as do Python compilation and shell
syntax checks. The full Go suite passes when its localhost USB/IP tests are
allowed to bind. The live capture-first rerun needs the local keychain password
and `sudo`, so start it from Terminal:

```bash
bash "$HOME/Desktop/VirtualSerialPortCables/Virtual-Bluetooth-Audio/VirtualBluetoothDevices/tools/Run-Sequential-Bluetooth-Matrix-Interactive.sh" --intel-clone-restart-only
```

The runner rebuilds and signs its diagnostic client, asks for the temporary
keychain password locally, captures the physical Intel controller, and then
attaches the virtual clone. For the next result, inspect whether the kernel
Intel firmware driver advances beyond `FC52`; keep that traffic distinct from
`bluetoothd` ownership and a standard `HCI_Reset`. A successful vendor-command
response is not evidence that the controller became active.

### Local follow-up after the 22:46 Intel clone run

The Go test profile now accepts only an 8-byte Intel `FC52` event-mask
parameter, stores the mask, returns `Command Complete` success, and leaves
generic profiles returning `Unknown HCI Command`. Offline tests cover the
observed `FC05` -> `FC52` sequence and validate a possible subsequent standard
Reset response. The focused Intel tests, package compile, binary build,
`--selftest`, and the full `go test ./...` suite all pass. The first restricted
run could not bind three ephemeral localhost listeners; rerunning the complete
suite with approved local-network access passed. A user-side hardware rerun is
still needed to tell whether `IntelBluetoothFirmware` advances beyond `FC52`.

The optional Bumble differential probe could not run here: this Mac shell has
Python 3.9.6 and no Bumble installation, while current Bumble requires Python
3.11+. Its docs/source were consulted as an HCI reference. No Bumble source is
bundled; if adopted later, its Apache-2.0 license and applicable notices must
be included.

### Intel clone run at 23:01 and USB/IP counter correction

The 23:01 capture-first run used the automatic configuration path. USB/IP
enumeration completed and the virtual `8087:0032` device was configured. The
host then sent Intel vendor command `FC05 FF`; the test emulator returned its
synthetic successful version event. The host polled endpoint number 1 IN and
then sent `FC52` with mask `87 0C 00 00 00 00 00 00`; the emulator returned a
successful Command Complete and the host polled endpoint 1 IN again. No
standard HCI Reset or further command followed. At daemon restart,
`bluetoothd` logged `FoundBluetoothInterfaces() = false` for both physical and
virtual `8087:0032` instances, fell back to the internal-controller path, and
did not own the virtual device. This is kernel Intel-firmware-driver traffic,
not evidence that `bluetoothd` attached.

The JSON summary incorrectly showed zero endpoint-`0x81` polls because it
treated the USB/IP endpoint field as a full descriptor address. USB/IP records
endpoint number `1` and direction `IN` separately. The parser now counts
endpoint 1 + direction 1 as `0x81`, endpoint 2 + direction 1 as `0x82`, and
endpoint 3 by direction for SCO. Regression tests cover both directions and
zero-traffic traces. The separate human-readable attach analyzer had the same
full-address-vs-endpoint-number mistake; it now uses the same wire semantics
and reports the event polls separately from bulk and SCO. Rerunning the
physical capture is not needed to correct the interpretation of this saved
run; the raw `server.log` already proves two event-IN polls, and the analyzer
now reports them as `interruptIN=2`.

### Built-in controller PacketLogger comparison

The saved `packetlogger-before-matrix-20261205.pklg` was decoded with Apple's
PacketLogger CLI. It contains only five Note/Config records (OS/model,
firmware `v13719 c13719`, chipset label `THIRD_PARTY_DONGLE`, USB transport,
and a connection-state record); it contains **no HCI Command or HCI Event
packets**. It therefore cannot provide the built-in controller's response
bytes for comparison.

The virtual Intel-identity run at 23:01 provides concrete emulated traffic:
the host sent Intel vendor command `FC05 FF` and then `FC52` with mask
`87 0C 00 00 00 00 00 00`; the emulator returned Command Complete status 0
and the host polled event endpoint 0x81 twice. This is the Intel USB firmware
driver's exchange with the virtual clone. The daemon log independently says
`FoundBluetoothInterfaces() = false`, so it must not be attributed to
`bluetoothd` or treated as a successful Bluetooth controller attach.

An actual built-in HCI response comparison remains unmeasured. PacketLogger's
documented live capture requires root; the current shell has no non-interactive
sudo credential, so no live capture was made. Do not infer the physical
controller's `FC05`/`FC52` response payloads from the synthetic virtual reply.

The first user-side live-capture attempt reached PacketLogger after sudo
authentication but omitted its required stdout option, so it stopped before
capturing anything. The correct invocation is:

```bash
sudo /Applications/PacketLogger.app/Contents/Resources/packetlogger convert --format pr --stdout | tee ~/Desktop/builtin-hci.txt
```

Let it run briefly with the built-in controller restored, then stop it with
Ctrl-C. Format `pr` includes timestamps, packet types, and raw bytes for
comparing HCI command/event payloads.

### Built-in Intel controller capture/re-attach run

The 00:19 run enabled `HCISkipAuth` and `HCILiveTraces`; `bluetoothd` logged
`PacketLogger skipping authentication` and `Starting Live Logging`, so the
profile/authentication barrier was cleared. PacketLogger captured the
controller metadata and one HCI command, `Set Ext Advertising Disabled`
(`39 20 02 00 00`). It then logged a USB control-pipe failure
(`0xE00002C0`) and `USBDeviceReEnumerate()` returning the same status. No
HCI Command Complete or standard HCI Reset response was captured.

The Intel capture helper opened and released the physical `8087:0032` device.
During the run, `bluetoothd` changed PID (4374 -> 4687); the PacketLogger XPC
session was interrupted at that daemon transition. A later registry snapshot
showed the internal controller owned by the new `bluetoothd` PID, proving the
physical controller did re-attach. The new daemon's first scan logged
`FoundBluetoothInterfaces() = false` for `8087:0032`, even though the later
snapshot showed ownership. The HCI handshake after re-attach was not captured
because PacketLogger remained attached to the old daemon instance.

`Capture-Builtin-Bluetooth-HCI.sh` now watches the `bluetoothd` PID during the
capture and starts a second PacketLogger session against a replacement daemon,
appending its records to the same output file. This is intended to capture the
commands/events generated when the released physical controller is reclaimed.

### Re-attach capture and physical descriptor evidence (2026-12-08)

The newer run `builtin-hci-20261208-002341` confirms the internal Intel device
was reclaimed by the replacement daemon: the recovered IORegistry snapshot
shows `8087:0032`, configuration 1, owned by the new `bluetoothd` PID. The
first scan while capture was active returned `FoundBluetoothInterfaces() =
false`; after the daemon restarted and the controller returned, a later scan
returned `true` for that same physical VID/PID. Thus the earlier inference that
macOS rejects USB Bluetooth interfaces categorically is not supported.

PacketLogger still did not capture a complete HCI initialization exchange.
The only HCI command in the trace was `Set Ext Advertising Disabled`; the
transport then logged `DeviceRequestAsync` / `USBDeviceReEnumerate()` failure
`0xE00002C0`. No command-complete/event response or HCI Reset response was
recorded. The helper also found `bluetoothd` owning the physical interface
again after recovery. A daemon restart plus device capture therefore did not
provide the native controller's complete HCI response profile.

The descriptor-only `Probe-USB-Bluetooth-Interface.m` attempt could not create
an IOUSB interface plug-in while `bluetoothd` owned the controller
(`0xe00002be`, resource shortage). The capture helper now supports
`--dump-descriptors`; it reads the device and configuration descriptors while
the physical device is captured and sends no HCI commands. Run:

```bash
bash "$HOME/Desktop/VirtualSerialPortCables/Virtual-Bluetooth-Audio/VirtualBluetoothDevices/tools/Capture-Builtin-Bluetooth-Descriptors.sh"
```

The resulting `builtin-usb-descriptors-20261208-003507.txt` captured a
device descriptor with USB 2.01, VID/PID `8087:0032`, device class `E0/01/01`,
EP0 size 64, revision 0, and no string descriptors. Its 200-byte configuration
has two interfaces, attributes `E0`, max power `0x32`; interface 0 has endpoint
order `81 interrupt/64/1`, `02 bulk/64/1`, `82 bulk/64/1`; interface 1 exposes
OUT `03` then IN `83` isochronous endpoints with packet sizes 0, 9, 17, 25,
33, 49, and 63, all at interval 1. This was an actual captured descriptor,
not an inferred template.

The local Intel clone previously differed in configuration attributes and
power, bulk endpoint interval, and endpoint ordering. Its capture-only profile
now emits the observed 200-byte configuration descriptor in that order and
forces USB Full-Speed. `Capture-Builtin-Bluetooth-Descriptors.sh` uses portable
`grep` for its summary so it works without Homebrew `ripgrep` installed.

This establishes USB descriptor parity for the captured fields, not HCI
response parity. The PacketLogger trace still contains no response payloads;
the emulator's Intel `FC05` TLV remains marked synthetic and has not been
changed to guessed hardware values. Re-run the local Intel-clone capture-first
case to see whether this exact descriptor profile changes
`FoundBluetoothInterfaces()` from false to true before tuning HCI replies.

Use the resulting descriptor bytes to compare interface classes, alternate
settings, endpoint addresses/types/packet sizes/intervals, configuration
attributes, and the device descriptor against the Intel local test profile.
Do not treat guessed HCI payloads as native Intel responses: update the
emulator's Intel response fixture only from an actual command/event trace or a
verified controller firmware specification. The current Intel `FC05` test
profile contains explicitly synthetic TLVs and is not an exact native clone.

### Intel clone run with exact captured descriptors (2026-12-08 00:38)

The run `intel-8087-0032-clone-full-capture-first-automatic-restart-5s`
used the captured 200-byte configuration and successfully enumerated the
virtual `8087:0032` device at UserHCI location `0xFFFFFFFF80100000`. Its two
interface objects expose the expected `E0/01/01` class and endpoint counts
(3 on interface 0, 2 on interface 1). The descriptor match therefore did not
make `bluetoothd` accept the clone: after restart it logged
`FoundBluetoothInterfaces() = false` for both the captured physical controller
and the virtual clone, then selected the internal-controller fallback.

This run also clarifies who generated the observed HCI vendor traffic. The
kernel log says `IntelBluetoothFirmware selected configuration 1` for the
virtual device before the server received Intel commands `FC05 FF` and
`FC52 87 0C 00 00 00 00 00 00`; the emulator returned Command Complete events
for both. This strongly points to the IntelBluetoothFirmware USB match path
as the source of the sequence; the current trace does not tag the individual
USB requests with their issuing process, so attribution is not conclusive.
It is not evidence of a successful `bluetoothd` attach. `bluetoothd` logged `DeviceFoundCB`,
`RegisterBTDevice`, and `BTDeviceCreate` for the new device, but the available
trace has no `BTDeviceOpen`, no `HCI_Reset`, and no proof that the daemon owned
the virtual interface. The old daemon's callback is evidence that it noticed
the candidate, not that it adopted it.

The trace also shows UserHCI issuing endpoint-create commands, including the
interrupt and bulk endpoints. Kernel `createPipe` diagnostics print the opaque
descriptor range as `offs:59 len:0` but report completion status `0x0`; this
log line alone is not evidence that pipe creation failed. The matrix snapshots
show no exclusive owner on the virtual device. Meanwhile, every attempted
open of the physical internal device during capture failed because
`intel-bt-capture` held its exclusive claim. Thus the physical device's
`FoundBluetoothInterfaces=false` in this run is capture-contended and cannot
serve as a clean physical-reference result.

Next discriminating run: prevent IntelBluetoothFirmware from binding to the
virtual clone in a controlled test profile, while leaving the built-in
controller recovered and confirming `bluetoothd` is its owner. Then capture
the virtual attach without restarting the daemon and correlate (a) the USB
class requests, (b) the exact process/provider ownership, and (c) the daemon's
`DeviceFoundCB` / `BTDeviceOpen` / `FoundBluetoothInterfaces` messages. This
separates the kernel firmware driver's HCI initialization from the daemon's
candidate-selection path. Do not copy the synthetic `FC05` TLVs as native
hardware replies without a PacketLogger trace from the real controller.

The paired control case is now implemented as
`intel-reference-descriptors-generic-id-control-automatic-5s`. It keeps the
captured Intel device metadata and complete configuration descriptor, but
changes only VID/PID to the project's local `CAFE:4011` identity. It neither
captures nor restarts the physical controller. Its report explicitly records
whether the kernel says `IntelBluetoothFirmware` selected the device
configuration, which vendor HCI opcodes reached USB/IP, and whether
`bluetoothd` logged `BTDeviceCreate` or `BTDeviceOpen`.

Run the control case from Terminal with:

```bash
bash "$HOME/Desktop/VirtualSerialPortCables/Virtual-Bluetooth-Audio/VirtualBluetoothDevices/tools/Run-Sequential-Bluetooth-Matrix-Interactive.sh" --intel-reference-generic-control
```

If the generic-ID run has no `IntelBluetoothFirmware selected configuration`
and no `FC05`/`FC52`, that confirms those requests in the Intel-ID run came
from that driver's match path. If `bluetoothd` still sees the generic-ID
candidate but reports `FoundBluetoothInterfaces=false`, its interface
acceptance gate is independent of the Intel firmware match. If it reports
true but never opens it, the remaining issue is controller selection/ownership.

### BOS descriptor gate discovered by the generic-ID run (2026-12-08 00:55)

The generic-ID case did not reach `SET_CONFIGURATION(1)`. It successfully
returned the exact Intel device and configuration descriptors, then the host
requested `GET_DESCRIPTOR` type `0x0F` (BOS) because `bcdUSB` is `0x0201`.
The server returned `status=-32` (STALL) for that request. The report's
`successful_usb_configuration=false`, zero class requests, and zero
`FoundBluetoothInterfaces` scans are therefore an enumeration failure before
the Bluetooth daemon's interface test; they say nothing yet about whether
`bluetoothd` accepts the generic identity.

The capture helper subsequently recorded the internal controller's actual BOS:
`05 0F 0C 00 01 07 10 02 0E 04 00 00` (12 bytes, one USB 2.0 Extension
capability). The local Intel-reference profile now returns these exact bytes,
and the Go fixture test compares them against the capture. The descriptor
capture script's earlier `rg: command not found` was from an older copy; the
current script uses `grep` and printed the BOS successfully.

The descriptor capture was already completed. The BOS-aware generic-ID rerun
and its outcome are recorded below.

### BOS rerun result and explicit-configuration discriminator (2026-12-08)

The refreshed CAFE:4011 run now returns the exact 12-byte BOS successfully:
the 5-byte header request returns `05 0F 0C 00 01`, and the 12-byte request
returns `05 0F 0C 00 01 07 10 02 0E 04 00 00`, both with USB/IP status 0.
The host then detaches without issuing `SET_CONFIGURATION(1)`. It emits no
class requests, endpoint polling, or Bluetooth interface scan. Therefore this
run confirms the BOS fix but does **not** test `bluetoothd`'s interface gate;
the device never reaches a configured interface state.

The Intel-identity capture-first control is a separate result: macOS sends
`SET_CONFIGURATION(1)`, then the kernel's `IntelBluetoothFirmware` path sends
`FC05 FF` and `FC52 87 0C 00 00 00 00 00 00`. Those commands and replies are
visible on USB/IP, but the trace still has no standard `HCI_Reset`, no
`BTDeviceOpen`, and no IORegistry ownership by `bluetoothd`. Do not count this
as a successful daemon attach or as evidence that the synthesized Intel
firmware TLVs match the physical chip.

An explicit-configuration control case was added to force `SET_CONFIGURATION`
on the descriptor-identical CAFE:4011 device without capturing or restarting
the physical controller. Run it from Terminal with:

```bash
bash "$HOME/Desktop/VirtualSerialPortCables/Virtual-Bluetooth-Audio/VirtualBluetoothDevices/tools/Run-Sequential-Bluetooth-Matrix-Interactive.sh" --intel-reference-generic-explicit-control
```

Its outcome will answer whether `bluetoothd` scans a configured generic-ID
interface and returns `FoundBluetoothInterfaces() = false`, or whether its
candidate scan itself is VID/PID or transport-match gated. It deliberately
does not impersonate Intel hardware.

The explicit case completed on 2026-12-08 as
`intel-reference-descriptors-generic-id-control-explicit-5s`. It returned
`SET_CONFIGURATION(1)` successfully and `GET_CONFIGURATION` returned 1.
The post-configuration IOUSBLib probe opened interface 0 successfully and
reported all three HCI pipes present: interrupt IN `0x81`, bulk OUT `0x02`,
and bulk IN `0x82` (`exact-check result=PASS`). Thus the configured CAFE:4011
device and its ordinary HCI pipes are visible and openable through IOUSBLib on
this UserHCI path. This rules out a missing EP0 configuration or absent
interrupt/bulk pipe as the explanation for this particular no-attach result.

However, the daemon report still shows zero `FoundBluetoothInterfaces` scans,
zero virtual-candidate scan records, and no `BTDeviceOpen` or HCI traffic.
The short observation therefore ends before there is evidence that
`bluetoothd` even examined this generic VID/PID. It does **not** show
`FoundBluetoothInterfaces() = false`, and it does not prove a blanket
UserHCI limitation for interrupt/bulk HCI. The current discriminator is
candidate discovery/transport matching (or insufficient observation time),
upstream of HCI initialization. The client-side exact-pipe probe itself is
not daemon ownership and is not an HCI attach.

Next safe run: repeat this configured, virtual-only case with a longer
read-only observation window (15–20 seconds), without capturing the built-in
controller or restarting `bluetoothd`. Correlate daemon scan markers and
IORegistry ownership throughout the window. If the scan remains absent while
the device stays configured and its pipes remain openable, the result points
to identity/transport candidate matching; if a scan appears, inspect its
`FoundBluetoothInterfaces` result before changing descriptors again.

That longer observation completed as
`intel-reference-descriptors-generic-id-control-explicit-5s` on 2026-12-08.
The saved `observe-*.json` samples show CAFE:4011 configured (`configuration=1`)
and with an empty exclusive owner in all 12 samples spanning approximately
20 seconds. The daemon log contains no USB-interface scan for the virtual
candidate; the summary remains at zero `FoundBluetoothInterfaces` results,
zero candidate scans, zero `BTDeviceOpen`, and zero HCI initialization markers.
This makes a too-short observation window unlikely. The observed failure is
before pipe opening by `bluetoothd` and before any HCI handshake; the available
evidence points to the generic USB identity/transport not being registered as
a Bluetooth-controller candidate on this host. It still does not establish a
general ban on UserHCI interrupt/bulk pipes, since the separate IOUSBLib exact
check successfully opened those pipes.

### Built-in descriptor comparison and Broadcom minimal-profile correction (2026-12-08)

The saved built-in descriptor capture at `~/Desktop/builtin-usb-descriptors-20261208-003507.txt`
provides a byte-level reference. It reports device class `E0/01/01`, BCD USB
`0201`, BCD device `0000`, zero string indices, and a 200-byte configuration
with two interfaces. Interface 0 endpoints are ordered `81` interrupt IN,
`02` bulk OUT, `82` bulk IN; each SCO alternate setting lists `03` OUT before
`83` IN. The configuration header ends in `E0 32`.

Reviewing the earlier minimal Broadcom fixture found three untested differences:
its interrupt endpoint stayed at 16 bytes even when the 64-byte flag was set,
because the specialized descriptor builder ignored the configured value; its
bulk and SCO endpoint order differed from the capture; and its configuration
power byte was zero. The fixture now takes the event packet size, matches the
captured endpoint order and power byte, and reports the actual two-interface
count in USB/IP import metadata. A Go regression test asserts that its
64-byte configuration descriptor is byte-for-byte identical to the captured
Intel configuration. A localhost USB/IP import/control-transfer check also
confirmed two interfaces and an exact 200-byte descriptor match, while using
the Broadcom VID/PID in the device descriptor.

This verifies the emulator's bytes and import metadata only. It does not show
that `bluetoothd` selects the virtual controller. The next live run is the
three-case sequential descriptor matrix: baseline minimal, 64-byte event
endpoint, then all captured Intel metadata except VID/PID. Capture/daemon
restart cases must remain serialized because they manipulate the same physical
controller and `bluetoothd` process.

### Persistent debug-session live comparisons (2026-12-08)

The user started `tools/Start-Bluetooth-Debug-Session.sh`; the persistent
service is `debug-session-20261208-022804`. It successfully queued and ran
multiple sequential tests without asking for another sudo password or signing
keychain password. Its active session directory remains available for follow-up
jobs and logs.

The key capture-first runs were:


- **Case** `broadcom-minimal-e0-internal-metadata...` with a daemon restart · **Observed selection and USB result** `bluetoothd` read switch behavior `always`, scanned `0A5C:21E8`, logged `FoundBluetoothInterfaces() = false`, set `gUseInternalController=TRUE`, and reported the external dongle missing. There was no `BTDeviceOpen`, HCI init marker, HCI Reset, class-control request, or event/bulk endpoint traffic.
- **Case** `intel-reference-descriptors-generic-id-control-automatic-5s`, overridden to capture-first + restart · **Observed selection and USB result** The virtual `CAFE:4011` reported the same `E0/01/01` interface tuple and endpoint counts as the captured Intel reference. It configured successfully. The daemon scanned `CAFE:4011`, returned false, fell back to the internal path, and emitted no HCI or endpoint transfers.
- **Case** `intel-8087-0032-clone-full-capture-first-automatic-restart-5s` + restart · **Observed selection and USB result** The daemon scanned `8087:0032` for the physical and virtual nodes; all three captured scan lines were false. The virtual device configured, but the daemon did not log `BTDeviceOpen` or USB HCI initialization. USB/IP recorded two control-class requests, two interrupt-IN submits, and vendor HCI opcodes `FC05`/`FC52`; the matrix attributes these to `IntelBluetoothFirmware`, not `bluetoothd`. They are firmware-driver traffic, not evidence that the Bluetooth daemon adopted the clone or sent `HCI_Reset`.


The no-capture control batch also completed six cases (Broadcom E0/composite,
generic ID with captured descriptors in automatic/explicit modes, metadata
variant, and internal-connector profile). It produced no `BTDeviceOpen` or
HCI Reset; the generic reference automatic configuration did not complete,
while its explicit configuration did. These controls do not replace the
capture-first evidence because `bluetoothd` did not scan candidates in those
controls.

The strongest supported diagnosis is now that daemon adoption fails before its
HCI transport initialization: with
`bluetoothHostControllerSwitchBehavior=always`, the daemon's scan does see the
configured virtual device, but its private interface predicate rejects it and
the daemon reports no external dongle before entering the HCI transport. The
same reference descriptors do not change that result for the neutral project
ID, Broadcom test ID, or Intel clone. This narrows the blocker to the private
candidate/transport eligibility gate or UserHCI-specific registry topology;
the public logs do not reveal which private predicate failed. It does not
support a claim that an HCI command was sent and rejected, nor does it prove
that `IOUSBHostControllerInterface` lacks interrupt/bulk transport support.
For the Intel-ID clone specifically, the separate `IntelBluetoothFirmware`
path did send vendor firmware traffic and poll its event endpoint; that is
distinct from `bluetoothd` adoption and may itself affect who can open the
virtual interface during the capture window.

For future matrix runs, explicitly pass
`--set restart_bluetoothd_after_capture=true`; a case name containing
`restart` alone does not enable that action. The debug service's job-result
reader was also corrected to parse the matrix's multiline JSON summary so
future `job` queries can return structured measurements.

### Capture-derived Intel HCI response values (2026-12-08)

The saved built-in capture `<local-home>/Desktop/builtin-hci-20261208-002341-unified.log`
shows `bluetoothd` reclaiming the physical `8087:0032` controller after the
capture (`BTDeviceOpen` at 00:24:08.096). During that initialization,
`bluetoothd` logged the 64-byte supported-command mask, extended-features page
2, and LE-supported-features bytes. Those values now populate the Intel test
profile responses to HCI `0x1002`, `0x1004` page 2, and `0x2003` in `src/hci.go`.
The new unit test compares them with the saved daemon-log values.

The same capture explicitly says `ReadLocalVersionInformation failed: STATUS
408`; it does not contain the successful version response or raw response
bytes for `Read_Local_Features`, `Read_Buffer_Size`, `Read_BD_ADDR`, or
`Read_Local_Name`. Those responses are therefore not validated as matching the
physical Intel controller. The profile's current values for these commands
remain synthetic test data and must not be described as a complete hardware
clone.

The earlier 10-command bulk-serialization test did successfully send
`HCI_Reset` and the remaining commands through the virtual USB/IP device and
receive valid Command Complete events. That traffic came from the explicit
IOUSBLib diagnostic probe, while IORegistry showed `bluetoothd` owning the
physical Intel controller and not the virtual device. This proves the
virtual bulk-serialized HCI path works for the probe; it does not prove that
`bluetoothd` sent those commands to the virtual controller.

The focused repeat on 2026-12-08 used the project VID/PID and the Intel
descriptor-reference profile with the test-only Intel HCI response profile
enabled. It again completed all 10 HCI initialization pairs over USB/IP bulk
(`HCI_Reset` observed from the IOUSBLib probe; 10/10 passed; zero failures).
The server log records the capture-derived `0x1002` command bitmap and
`0x2003` LE feature bytes in the returned events. The test also confirms that
the physical Intel VID/PID is unnecessary for this transport test. It did not
make `bluetoothd` own the virtual device, and does not establish that the
other HCI responses match the physical controller. The actual run directory
was `<workspace-root>/.mac-toolchain/bluetooth-adoption-matrix/intel-reference-descriptors-generic-id-control-explicit-5s.9nfkyga8`.

The 2026-12-14 reattach capture now verifies 79 paired responses across 48
opcodes, and the local Intel test profile replays those byte-for-byte, except
for the six physical BD_ADDR bytes that are replaced with a synthetic local
address. Commands outside that capture window remain unverified. In
particular, the Supported Commands bitmap advertises more commands than this
single run exercises, and the Intel firmware `FC05`/`FC52` responses still use
synthetic test data. This is a capture-backed compatibility profile, not a
complete controller firmware implementation.

For durable machine-readable values and the ordered next-gate diagnosis, see
[`docs/intel-8087-0032-hci-reference.json`](docs/intel-8087-0032-hci-reference.json)
and [`docs/BLUETOOTH-VIRTUAL-ATTACH-RETHINK.md`](docs/BLUETOOTH-VIRTUAL-ATTACH-RETHINK.md).

### Bulk-serialized HCI ISO packet handling (2026-12-08)

The transport now validates Bulk Serialization packet indicator `0x05` using
the HCI ISO Data header length, dispatches valid host-to-controller ISO packets
to an optional `HCIController.SetISODataHandler` callback, and retains
controller-to-host ISO packets across legacy/Bulk Serialization mode changes
in a bounded 64-packet queue. Targeted Go tests cover malformed packet lengths,
callback buffer ownership, queue transitions, queue limits, and the USB/IP
Bulk Serialization request path. This is only transport framing: the app does
not implement LE ISO connection setup, CIS/BIS, or an LE Audio data plane, so
the captured Intel capability masks remain unsuitable as a claim of full
controller fidelity.

The same reference now contains the captured built-in Intel Device,
Configuration, and BOS descriptors. `TestIntelReferenceDescriptorRequestsMatchSavedCapture`
issues the actual USB/IP GET_DESCRIPTOR requests through the server's control
path and compares every returned byte. It also checks that a manufacturer
string request stalls because the physical descriptor has zero string indices.
The descriptor capture is local test evidence and remains a hardware identity
clone; it is not a shippable USB identity.

### 2026-12-09: matching USB-block attribution in attach analysis

`Run-Bluetooth-Switch-Matrix.py` and `Analyze-Bluetooth-Attach.py` no longer
assign a candidate's `locationID` from any merely nearby log line. They now
require a recent `Found USB Device` block whose VID, PID, and device class
match the `FoundBluetoothInterfaces` record. The saved
`intel-8087-0032-clone-internal-connector` log now resolves as:


- **Candidate** Physical Intel controller, held by `intel-bt-capture` · **LocationID** `0x14C00000` · **Interface result** `false`
- **Candidate** PS4 USB device · **LocationID** `0x14A00000` · **Interface result** `false`
- **Candidate** Virtual Intel clone under UserHCI · **LocationID** `0x80100000` · **Interface result** `false`


This confirms the virtual candidate's own predicate result while preserving
the fact that the physical false result is capture-contended. The analyzer
still reports no virtual `BTDeviceOpen` or daemon HCI Reset. It counts two
virtual USB/IP HCI commands (`0xFC05`, `0xFC52`) and attributes those to the
Intel firmware-driver path based on the matching kernel log, not to
`bluetoothd`.

External USB dongle support should not be described as universally disabled:
recent independent research reports macOS `bluetoothd` claiming some physical
third-party dongles on the native USB host path, sometimes after device-specific
HCI compatibility handling. That report has not been independently reproduced
here and does not establish that `bluetoothd` accepts a synthetic device under
`AppleUSBUserHCI`. See the [reported USB HCI transport research](https://lakr233.github.io/vphone-cli/research/Guest/bluetooth_hci_transport.html),
the [Bluetooth SIG HCI-over-USB specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v7.0/out/en/host-controller-interface/usbtransport-layer-hci-usb--specification.html),
and Apple's [IOUSBHostControllerInterface documentation](https://developer.apple.com/documentation/iousbhost/iousbhostcontrollerinterface).

### 2026-12-09: distinguish controller capture from physical removal

The exact-Intel-identity capture-first runs establish an important limitation
of the current experiment: `intel-bt-capture` obtains exclusive ownership, but
the physical `8087:0032` remains enumerated in IORegistry at `0x14C00000` while
the virtual clone is present at UserHCI location `0x80100000`. The saved
`bluetoothd` log repeatedly says `Use internal Bluetooth USB Host Controller`
while capture is active. The clone's own interface scan is false, and the
virtual device has no `BTDeviceOpen` owner. Thus capture is not equivalent to
removing or disabling the internal USB device; these runs do not establish
that `bluetoothd` was choosing between only the virtual controller and no
controller.

The same runs contain one `BTDeviceCreate`, two interface scans, and two USB/IP
HCI commands (`0xFC05` and `0xFC52`). The HCI commands correlate with
`IntelBluetoothFirmware` selecting the virtual clone's configuration, not with
`bluetoothd` opening it. They are not `HCI_Reset` evidence.

A later generic-identity control test sent `SET_CONFIGURATION(1)` one second
after enumeration, before slow diagnostic snapshots. Configuration succeeded,
but `bluetoothd` still produced no virtual candidate scan, `BTDeviceOpen`, or
HCI command. The device's configuration descriptor matched the captured Intel
layout, while its service ancestry remained `AppleUSBUserHCI` rather than the
physical device's XHCI path. This narrows the failure to service/transport
eligibility or controller-selection policy; it does not prove which one.

The runner now records physical and virtual instances separately even when
they share VID/PID, and reports whether the internal device stayed enumerated
and `bluetoothd` selected it during capture. It also distinguishes a transient
failed exclusive-open attempt by ChatGPT/Chrome from an exclusive owner still
present at the observation snapshot. A failed open alone is not evidence that
the process kept the device or caused the attach failure.

For a conclusive selector test, the physical controller must actually leave
the USB registry before the virtual clone is enumerated. The previous
`uhubctl` attempt found no compatible controllable hub, so the existing
capture-first matrix cannot provide that condition on this host.

### 2026-12-09: exact Intel clone scan and post-restart retry path

The saved `intel-8087-0032-clone-internal-connector` run contains two
`Found_USB_Dongle` records after the fresh `bluetoothd` process starts:


- **USB identity** Physical Intel controller · **Location** `0x14C00000` · **`FoundBluetoothInterfaces()`** `false`
- **USB identity** Exact Intel clone under UserHCI · **Location** `0x80100000` · **`FoundBluetoothInterfaces()`** `false`


The two `UsbDeviceSignature` values in the IORegistry snapshot are identical,
and both devices publish interface 0 and interface 1. This is evidence that
the tested USB descriptor identity/layout is not the differentiator in that
run. The scan then sets `gUseInternalController` to `TRUE`, reports that no
external dongle was found, and enters `IOThreadFunc`. The thread repeatedly
queries the physical location and logs `Can't obtain vendorID and productID --
try again`; it does not switch that retry to the virtual location. This shows
where the current selection path goes, but does not reveal the private reason
the predicate returned false or prove that a truly absent internal controller
would still be rejected.

The USB/IP trace records two interrupt-IN polls on endpoint `0x81`, but no
bulk-OUT HCI command from `bluetoothd` and no `HCI_Reset`. Earlier `0xFC05` and
`0xFC52` packets belong to Intel firmware configuration before the restarted
daemon's scan and must remain separate from daemon HCI evidence.

The matrix report now preserves each `bluetoothd` USB discovery record
(including source and location) and counts the identity-read retry branch.
That makes future runs able to show both the candidates considered and the
specific location the daemon keeps polling, instead of only aggregate scan
counts.

### Historical HCI Reset attribution audit

An audit of 49 saved matrix summaries found only one older case reporting an
HCI Reset. That Dec 6 control case was a diagnostic success, not a
`bluetoothd` attach: its `virtual-configured.iousblib-bulk-serialization.txt`
records `HCI-Reset-write=successful` and `HCI-Reset-roundtrip=PASS`, while the
same summary has zero `BTDeviceOpen` markers and the captured `bluetoothd.log`
has no corresponding open or USB-HCI initialization marker. The USB/IP trace
shows the reset sent as bulk-serialized traffic immediately after the probe
selects interface 0 alternate 1. This is the earlier result that could look
like a `bluetoothd` HCI Reset if only the aggregate `hci_reset_observed` field
is read. Later report versions retain the probe-vs-daemon distinction.

A separate scan of 211 saved `bluetoothd.log` files found exactly one
`BTDeviceOpen` call. It is not a virtual attach: the next log line configures
`Bluetooth USB Host Controller [0x14C00000]`, and the matching IORegistry
snapshot contains only physical `8087:0032` at that location, with no virtual
UserHCI Bluetooth candidate. The call occurs after the 45-second capture
window; it records `bluetoothd` reopening the built-in controller during host
recovery. The matrix now parses the configured location beside each open
marker and reports separate virtual, physical, and unknown-location counts.

The audit also found a diagnostics collector regression: the matrix called
`capture_driver_inventory()`, but its `kmutil showloaded`, system-extension,
and OS-version collection loop had become unreachable after that function was
split. The loop is restored and covered by a regression test, so new runs will
actually preserve those read-only host-driver snapshots at the observation
boundaries. This improves the next comparison but does not change controller
selection or claim that the virtual device attaches.

New reports also flag known Bluetooth stack modifiers from `kmutil showloaded`
as an explicit host test variable. The Dec 9 captures contain both
`as.acidanthera.BlueToolFixup` and `com.zxystd.IntelBluetoothFirmware`; this
means those results describe the OpenCore-modified host path. The flag is
diagnostic only: it does not claim either component caused the virtual attach
failure. A comparison on an unmodified Mac remains necessary to separate host
environment effects from UserHCI service-path eligibility.

### 2026-12-11: shutdown crash report and descriptor control batch

The Dec 11 crash report is from the earlier interface-probe run. It shows a
SIGSEGV in the `IOUSBHostControllerInterface` command callback while a
`probe_sco_alternates` job was active; it is not an HCI failure. Callback
draining and a destroy gate were added before freeing runtime state. A later
virtual-only run with interface probes disabled completed without a client
crash, with successful USB configuration and zero failed DeviceDestroy
commands.

Six virtual-only control cases were then run sequentially with interface
probes disabled: captured Intel metadata, Broadcom E0/IAD, Broadcom standard,
no HCI alternate setting, 64-byte event packets, and omitted USB strings. All
six configured successfully. None produced a `bluetoothd` candidate scan,
`BTDeviceOpen`, HCI control request, interrupt-IN request on `0x81`, or bulk-OUT
HCI command. No descriptor factor in this batch changed the attach result.
Some runs recorded a transient exclusive-open attempt by Google Chrome or
ChatGPT at the virtual UserHCI location, but the owner was absent from the
observation snapshot; this is not by itself proof of why `bluetoothd` did not
attach.

The shutdown trace identifies the final controller message correctly:
`0x13` is `ControllerPause`, not `ControllerPowerOff`. The state machine
accepted it and reached Paused. `IOUSBHostControllerInterface::destroy()` then
caused a UserHCI Terminated exception and a kernel power-state error after the
client had logged a clean shutdown. Increasing the pre-destroy wait from 100 ms
to 1 second did not prevent that event, so the delay was restored to 100 ms.
The client now logs controller transition type and resulting state. The
remaining exception is post-shutdown and separate from the missing HCI attach.

The batch report is in
`VirtualBluetoothDevices/.mac-toolchain/bluetooth-adoption-matrix/debug-session-20261211-175505/`;
its session was stopped afterward and the temporary signing keychain removed.

### Pre-HCI gate instrumentation and exact-identity product-name case

`Run-Bluetooth-Switch-Matrix.py` now reports `pre_hci_attach_gate` separately
from HCI results, preserving the distinction between an unconfigured device,
missing daemon discovery, candidate scan, device open, and actual HCI traffic.
It also captures a separate log stream for BlueTool and related Bluetooth
services. `Analyze-Bluetooth-Attach.py` includes USB provider-chain properties
and interface properties in the physical-versus-UserHCI comparison.

The generic-ID product-name test returned the internal product string but did
not produce virtual daemon discovery or HCI traffic. A paired test now uses
captured Intel descriptors, exact local `8087:0032` identity and that product
name while the physical controller is captured. Run the diagnostic-only
20-second case with:

```bash
bash "$HOME/Desktop/VirtualSerialPortCables/Virtual-Bluetooth-Audio/VirtualBluetoothDevices/tools/Run-Sequential-Bluetooth-Matrix-Interactive.sh" --intel-clone-product-name-capture-hold
```

The decisive result remains a matching virtual LocationID at `BTDeviceOpen` /
IORegistry ownership followed by endpoint or HCI traffic. Product identity,
`FoundBluetoothInterfaces`, and recovery events alone do not count as attach.
See [`docs/BLUETOOTH-VIRTUAL-ATTACH-RETHINK.md`](docs/BLUETOOTH-VIRTUAL-ATTACH-RETHINK.md)
for the full pre-HCI differential plan and source caveats.

### 2026-12-12 03:50: Physical versus virtual SCO pipe result

The physical reference at
`.mac-toolchain/bluetooth-adoption-matrix/builtin-sco-pipes.JgG7RA/` and the
virtual run `sequential-20261212-035039` now isolate the isochronous pipe
difference on the same Mac:

- Physical Intel `8087:0032`, below the hardware `XHC` parent: interface 1
  opens, alt 0–6 select successfully, and all 14 pipe-property queries
  succeed. Active alternates expose isochronous type 1, endpoint 3 in both
  directions, with the expected 9/17/25/33/49/63-byte packet sizes.
- Virtual CAFE:4011, below `AppleUSBUserHCI`: interface 1 opens and alt 0–6
  select successfully with two endpoints, but all 14 pipe queries return
  `0xe0004061` (`kUSBPipeNotRecognized`). The descriptors and alternate-setting
  control requests are visible; no live SCO pipe refs are exposed.

The virtual probe also produced zero HCI control requests, interrupt-IN
polls, bulk HCI traffic, and isochronous USB/IP submissions. Thus the proven
break is before USB/IP audio transfer and before HCI initialization. This
confirms a UserHCI-backed isochronous-pipe capability mismatch, not a bad HCI
response. It does not by itself identify why `bluetoothd` rejects the device
earlier: the daemon did not open the virtual interface in this probe. Candidate
matching/publication remains a separate unresolved gate.

The invalid Bulk SCO control is not a workaround. UserHCI exposed those
ordinary Bulk pipes, but changing descriptor transfer types cannot create
kernel isochronous pipe refs or the bus-frame scheduler. Any native SCO fix on
this path needs host-controller support for isochronous endpoints. Updated
regression tests now cover the physical-success and virtual-`kUSBPipeNotRecognized`
signatures separately.

### 2026-12-13 20:04: Exact Intel clone plus internal product-name capture

Run `sequential-20261213-200447`, case
`intel-8087-0032-clone-internal-product-name-capture-first-no-restart-hold-20s`.
The virtual clone enumerated at `0x80100000`, auto-configured as configuration
1, and returned the exact product string `Bluetooth USB Host Controller`.
`bluetoothd` logged `DeviceFoundCB` / `RegisterBTDevice` / `BTDeviceCreate`
during enumeration, but no corresponding `BTDeviceOpen` or
`OI_HciIfc_Init_USB` was observed. There was no standard HCI Reset.

USB/IP recorded two EP0 vendor commands (`0xFC05`, `0xFC52`) and two interrupt
IN polls on `0x81`; no bulk HCI command was seen. Sender attribution is
unresolved. The kernel logged `IntelBluetoothFirmware selected configuration
1` for the virtual clone and the extension was loaded. The old summary JSON
missed this line because its matcher expected `IOUSBHostDevice@LocationID`,
but this log used `Bluetooth USB Host Controller@LocationID`. The matcher is
fixed and now finds one virtual match (two total including recovery of the
physical device). This supports the Intel firmware-path explanation, but does
not identify the sender process per packet or make this a `bluetoothd` HCI
handshake.

The during IORegistry sample contains a `bluetoothd` USB user-client at the
virtual node, but no `BTDeviceOpen` marker or exclusive-owner property. The
kernel separately recorded ChatGPT as the existing exclusive holder when
Chrome's open attempt failed at that location. This is a real interference
and a useful A/B variable, not yet proof of the sole cause. The virtual
controller shut down cleanly; its one UserHCI unrecoverable exception was
logged after shutdown. A regression test covers the location-matcher fix. The
detailed stage-by-stage record is in `docs/BLUETOOTH-VIRTUAL-ATTACH-RETHINK.md`.

### 2026-12-13 20:25: Exact Intel clone, exact product string, clean-client hold

Run `sequential-20261213-202502`, case
`intel-8087-0032-clone-internal-product-name-capture-first-no-restart-hold-20s`.
The virtual `8087:0032` enumerated at 12 Mbps and configured successfully.
Its configuration and BOS descriptors matched the captured reference. The
device descriptor differed at byte offset 15 only: the clone sets `iProduct`
to 1 so the host can retrieve `Bluetooth USB Host Controller`, whereas the
captured physical device has `iProduct=0`. The product-string length probe
returned two bytes, followed by one complete, valid 60-byte string response.
The run reported eight deferred no-worker endpoint commands acknowledged and
no failed acknowledgements.

During the 20-second hold, `bluetoothd` logged `DeviceFoundCB`,
`RegisterBTDevice`, and `BTDeviceCreate`, but no `BTDeviceOpen` or
`OI_HciIfc_Init_USB`; the virtual device had no exclusive owner. USB/IP saw
two EP0 Intel vendor commands (`FC05 FF`, then `FC52` with
`87 0C 00 00 00 00 00 00`) and two interrupt-IN polls on endpoint `0x81`.
It saw no standard HCI Reset and no ACL bulk traffic. The report does not
include the raw interrupt event bytes, so it cannot prove the contents of the
emulator's replies from this run alone.

The host loaded `IntelBluetoothFirmware` and logged that it selected
configuration 1 for the virtual device. This makes the two vendor commands
consistent with Intel firmware-driver initialization; USB/IP itself cannot
attribute a packet to a process. In particular, they are not evidence that
`bluetoothd` opened the virtual controller. The `FC05` reply in our Intel test
profile is explicitly synthetic, not a capture of this controller's actual
version TLVs. Do not tune standard HCI responses based on this traffic.

The next isolating test should retain the same captured Intel descriptors and
product string but switch only the VID/PID back to the project's generic test
identity. That prevents the installed Intel firmware extension from matching
`8087:0032` and tests whether `bluetoothd` gets as far as a virtual
`BTDeviceOpen` without the Intel firmware-provider path. A positive attach
still requires the virtual LocationID to be associated with `BTDeviceOpen`
or an exclusive owner, then attributable HCI traffic.

### 2026-12-13 20:33: Generic identity plus internal product name reaches BTDeviceOpen

Run `sequential-20261213-203333`, case
`intel-reference-descriptors-generic-id-internal-product-name-capture-first-no-restart-hold-20s`.
The generic `CAFE:4011` device used the captured Intel interface layout and
the exact string `Bluetooth USB Host Controller`. `bluetoothd` discovered the
virtual candidate at `LocationID 0x80100000` and logged `BTDeviceOpen` for that
same location. The capture helper still owned the physical `8087:0032` device;
later physical open failures and its recovery are a separate confound.

This is the first direct virtual-open result, but not a successful HCI attach:
there was no HCI command on USB/IP, no HCI Reset, and no bulk OUT. USB/IP saw
one interrupt-IN poll (`0x81`) and one bulk-IN poll (`0x82`). The kernel then
reported `AppleUSBUserHCICommandQueue::executeCommand: command 0x0000802b
00000001 0000000000000000 timed out`, followed by a UserHCI command-timeout
exception and an EP0 timeout. The SDK enum identifies `0x2b` as
`IOUSBHostCIMessageTypeEndpointPause`; `data0=1` means device address 1 and
endpoint address 0. So the observed break is an EP0 pause response timeout,
after candidate discovery/open and before any HCI opcode reached the device.
The raw `attach.log` does contain the native client trace; it was the summary
filter that omitted those lines. Reading that saved log shows that `bluetoothd`
caused the client to create EP0 plus interrupt `0x81`, bulk OUT `0x02`, and bulk
IN `0x82`, and the client acknowledged the endpoint setup commands. At
20:33:56.117 the client received and successfully completed an EP0 SETUP with
`bmRequestType=0x21`, `bRequest=0x00`, and `wLength=3`. This is consistent with
an HCI command control transfer, but the three-byte command payload is not in
the SETUP packet, so it does not prove that the payload was `HCI_Reset`.

After that SETUP completion, the trace has no EP0 NormalTransfer/data-stage
completion and the USB/IP server has no corresponding control submit. At
20:34:01.144 the client accepted another EP0 `EndpointPause` and logged it as
delegated, but no asynchronous response followed. The kernel timed out that
command about two seconds later and tore down the virtual device. This narrows
the break to EP0 data-stage progression and/or the deferred EP0 pause response;
the log does not yet distinguish whether the worker never saw the data stage,
stopped while capturing it, or remained busy while processing it. The summary
now reads native trace lines from `attach.log` and the client logs pump,
capture, data-stage, cancellation, and response phases. The next run can
identify which transition is missing.

The first attempt at adding that trace modified `Laptop-Bluetooth-Test/HostUSBIP`,
but the matrix runner builds the entitled client from the workspace root's
`cmd/usbip-client` package. Therefore the 21:05 rerun did **not** contain the
new state-machine/worker instrumentation. Its raw trace still confirms a
successful EP0 SETUP completion, then an EP0 `EndpointPause` timeout about five
seconds later, with no data-stage USB/IP submit. The correct workspace-root
client now logs each EP0 doorbell, current message, completion advancement,
capture failure reason, worker commit, and next pump. The root package's unit
suite now includes an automatically advancing SETUP → DATA → STATUS control
transaction.

### 2026-12-13 21:12: EP0 tracing works, but another client owns the device

Run `sequential-20261213-211219`, same generic-ID/product-name capture-hold
case. The new EP0 trace is present. It shows descriptor control requests
advancing through SETUP, DATA, and STATUS; the Go worker captures the DATA
stage, completes the USB/IP request, and commits each stage. This demonstrates
that the worker path handles ordinary descriptor control transfers.

This run does not test the Bluetooth attach: `bluetoothd_virtual_candidate_discovered`
is false, there is no `BTDeviceOpen` during capture, no HCI class-control setup,
and no HCI command on USB/IP. The kernel log records that Chrome and ChatGPT
already held exclusive opens on virtual location `0x81100000`, preventing the
other application from opening it. Therefore do not infer a Bluetooth transport
or HCI regression from this run. The older 20:33 run had no recorded virtual
open conflict and did reach `BTDeviceOpen`; its unanswered EP0 class request
remains the relevant HCI case.

Use the clean wrapper for the next rerun. It waits until Chrome and ChatGPT
release the USB device, then runs the same capture-hold case with the newly
instrumented client:

```bash
bash "$HOME/Desktop/VirtualSerialPortCables/Virtual-Bluetooth-Audio/VirtualBluetoothDevices/Run-Generic-ID-Product-Name-Capture-Hold-Clean.command"
```

In that run, the decisive log pair is `VCOM EP0 completion advanced` in the
native trace and `VCOM EP0 stage captured kind=2` in the worker trace. If the
native state machine reports a valid NormalTransfer but the worker does not
capture it, the loss is in doorbell/pump scheduling. If the state machine
reports no valid current transfer immediately after SETUP completion, the
boundary is inside the native state-machine progression. If the worker captures
DATA but no USB/IP control SUBMIT appears, inspect its buffer-copy/validation
trace. This rerun still does not establish that the three-byte command is
`HCI_Reset`; it establishes only whether its payload stage reaches USB/IP.

The USB configuration and product-string requests succeeded. This makes a
descriptor-read or `SET_CONFIGURATION` failure an unlikely explanation for
this run's teardown. Do not infer firmware-response problems yet; no firmware
or HCI command was observed on the virtual wire.

### Next native Bulk Serialization A/B

The previous `8087:0032` capture-hold run is confounded by
`IntelBluetoothFirmware`: it selected configuration 1, the virtual wire saw
`FC05`/`FC52`, and `bluetoothd` later attempted USB re-enumeration before its
fresh scan fell back. The separate generic-ID capture-hold run avoids that
firmware identity but did not advertise Bulk Serialization alt 1.

The new case `intel-reference-descriptors-generic-id-bulk-alt-capture-first-no-restart-hold-20s`
combines the generic `CAFE:4011` identity, captured Intel USB layout, and only
the optional interface-0 Bulk Serialization alt. It compares against the
existing generic-ID case without that alt. To run it, use:

```bash
bash "$HOME/Desktop/VirtualSerialPortCables/Virtual-Bluetooth-Audio/VirtualBluetoothDevices/tools/Run-Sequential-Bluetooth-Matrix-Interactive.sh" --intel-reference-generic-bulk-alt-capture-hold
```

The 20-second physical capture is released automatically, then the wrapper
restarts `bluetoothd` for recovery. A positive result requires interface 0
alt 1 selection plus serialized HCI traffic and matching daemon ownership;
the standalone IOUSBLib probe is not part of this capture window. No such
native result has been collected yet.

### 2026-12-13 21:19: Virtual BTDeviceOpen reaches EP0; fix poll starvation

The clean capture-hold run (`sequential-20261213-211953`) reached the
important milestone: `bluetoothd` logged `BTDeviceOpen` and configured
`Bluetooth USB Host Controller` at virtual LocationID `0x80100000`. A later
open at physical LocationID `0x14C00000` occurred after the capture release
and is a separate Intel-controller recovery event.

For the virtual device, the trace then captured EP0 setup
`bmRequestType=0x21`, `bRequest=0`, `wIndex=0`, `wLength=3`, followed by an
EP0 NormalTransfer data stage. The data stage reached the Go worker, but no
matching USB/IP control submit reached the server. Inspection found the
causal lock contention: a long-lived interrupt-IN poll kept
`DeviceBridge.mu.RLock()` while waiting on the network; `ControlDetailed`
needed that mutex exclusively, so it could not forward the HCI command while
the idle event poll remained pending. Endpoint transfers now release the state
lock before network I/O, and EP0 requests serialize on their own `controlMu`.

The emulator also rejected `bmRequestType=0x21`: its class-control path only
accepted a device recipient. It now accepts the device recipient (`0x20`) and
interface-zero recipient (`0x21`, `wIndex=0`). A focused test checks both
forms and the queued Reset Command Complete event. Its USB/IP test helper was
corrected to avoid reading an OUT payload from `RET_SUBMIT`; OUT data belongs
to the original `SUBMIT` packet.

Focused regression results:

- Root `internal/usbipclient` pending-poll/EP0 and configuration tests: pass.
- Emulator HCI-recipient and descriptor tests: pass.

The next live capture-hold rerun must confirm the new sequence on the wire:
EP0 command submit, successful USB/IP completion, HCI event interrupt-IN
completion, then further initialization. `BTDeviceOpen` alone does not prove
that `HCI_Reset` completed, that the system adopted the controller, or that
audio works.

### 2026-12-13 21:41: HCI Reset completes; FC79 is the next failure

Run `sequential-20261213-214046` used the same generic VID/PID, captured Intel
descriptors, internal product string, and capture-hold ordering. The virtual
candidate was discovered at `0x80100000`; `bluetoothd` then logged
`BTDeviceOpen` and configured that same location. At 21:41:00.881 and again
after the daemon retried at 21:41:11.411, USB/IP received the exact HCI Reset
command (`03 0C 00`). The emulator sent Command Complete (`0E 04 01 03 0C 00`)
over interrupt-IN, and the host completed the control transfer. Thus this run
gets beyond the earlier EP0 lock/recipient failure.

The next host command was `0xFC79` with no parameters. The generic HCI profile
reports manufacturer `0x000F` (Broadcom) for `Read Local Version Information`,
but its handler previously rejected Broadcom `Read Verbose Config Info` with
status `0x01`. The log confirms the consequence: `bluetoothd` reports
`VSC Read Verbose Config Version Info failed STATUS 701`, then `HCI
initialization failed` and restarts. So this is now the observed HCI-init
failure, rather than a failure to deliver Reset.

The generic profile's `0xFC79` response now matches the existing local
BCM20702 compatibility fixture: success status with chip ID 63 and five
reserved zero bytes. A focused test checks the manufacturer's advertised
Broadcom ID and successful response length/content. This payload has not been
captured from the physical Intel controller; the next live rerun must confirm
whether the host advances past the VSC query. The run had no bulk-OUT traffic,
and the daemon retried Reset/FC79 twice before its initialization failure.
