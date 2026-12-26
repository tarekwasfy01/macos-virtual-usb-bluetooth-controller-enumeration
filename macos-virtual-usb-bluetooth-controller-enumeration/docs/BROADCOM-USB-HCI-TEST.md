# Broadcom USB HCI test profile

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

This is a local interoperability probe, not a production device identity. Start
the USB/IP server with `--broadcom-bcm20702-test-profile --verbose` to advertise
the Broadcom BCM20702-family test VID/PID (`0A5C:21E8`), the Bluetooth SIG
USB HCI class tuple (`E0/01/01`), and a reported BCM20702A0 product string.
The profile's complete configuration
descriptor has not been captured from that physical device, so this is not an
exact USB descriptor clone. Do not ship this profile or use
it on a network where a real `0A5C:21E8` device can be attached.

The probe uses only the project’s existing USB/IP transport and HCI state
machine. It handles the standard Bluetooth USB shape (EP0 HCI commands,
interrupt IN events, bulk ACL, and SCO alternate settings). In the Broadcom
test mode it also supports the documented command/response shapes used by the
Linux Broadcom host code for `Read USB Product`, `Read Controller Features`,
`Read Verbose Config`, and PCM interface read/write. Chip ID 63 and feature
byte `0x07` follow reported BCM20702A1 probe output; the rest of these replies
are synthetic and only intended to reveal whether the host asks for them.

It does **not** contain Broadcom firmware, PatchRAM, a BCM baseband, or the
proprietary firmware download data. In particular, acknowledging a minidriver
download without executing firmware would be dishonest, so that path remains
unsupported. The host-side Bluetooth stack may stop at that boundary.

## Why Bumble is a reference, not a USB device emulator

Google Bumble provides a software HCI Controller implementation and USB
transport for communicating with an already attached USB HCI controller. Its
USB transport enumerates devices that advertise Bluetooth's class/subclass/
protocol tuple, then claims and reads/writes their endpoints. It is not a USB
peripheral gadget that can be exported to macOS as a Broadcom dongle. Its
controller model is useful for HCI state-machine and protocol comparison, not
for replacing macOS's USB/IP host-controller attachment policy.

## Current macOS attachment result

The saved `composite-full-developer-virtual-first-automatic-5s.4g30sln2` run
listed the virtual device and fetched its descriptors, then `bluetoothd`
logged that it would use the internal Bluetooth controller. The analyzer now
decodes the actual USB device descriptor from the USB/IP trace: this run sent
`CAFE:4011` with class `EF/02/01`, not the current `E0/01/01` class. In the
same `bluetoothd` process, the log says `setting gUseInternalController to
TRUE` and `External Bluetooth dongle was not found`; USB/IP saw no HCI Reset
and no interrupt/bulk submissions. This places that run before Broadcom
vendor HCI initialization, but it does not test the current class tuple.

Do not treat `FoundBluetoothInterfaces() ... returned false` by itself as a
rejection reason: that log also returned false for the physical Intel
`8087:0032` device during this scan. The combined internal-controller / no
external-dongle messages and absent HCI traffic are the meaningful evidence.
The current source emits the Bluetooth SIG device-level class tuple
`E0/01/01`, and a separate standard-profile matrix run enumerated that tuple
and explicitly configured it. Its USB/IP server still saw no HCI class
request, HCI Reset, or non-control transfer; the filtered daemon log had no
candidate-attributable selection/open event. Thus E0 enumeration is tested,
but Bluetooth adoption and the exact daemon rejection/selection branch remain
unresolved. A capture-first restart test now adds a direct selection trace:
after launchd restarted `bluetoothd` while Intel was held by the capture helper,
the new process scanned virtual `CAFE:4011` (`E0/01/01`), logged
`gUseInternalController = TRUE` and “External Bluetooth dongle was not found”,
then repeatedly selected the internal controller. It created USB pipes for
interrupt IN `0x81` and bulk `0x82`/`0x02`, but never opened them for HCI: the
USB/IP server saw no HCI Reset or endpoint submissions. `FoundBluetoothInterfaces()`
returned false for both Intel and CAFE in that scan, so that single return
value is not sufficient to explain the rejection. A second restart case now
uses the Broadcom test identity to isolate the VID/PID/product-name effect.
The synthetic Broadcom responses cannot affect a selection decision that
never sends any HCI command.

## Transport-stage diagnosis from the capture-first trace

On the local macOS 26.7.4 binary, read-only `strings /usr/sbin/bluetoothd`
shows separate log points for `FoundBluetoothInterfaces()`, “Not in supported
list”, internal/external controller selection, `BTDeviceCreate`,
`BTDeviceConfigure`, `BTDeviceOpen`, and `OI_HciIfc_Init_USB`. This is a useful
map for filtering logs, but strings alone do not reveal branch order or prove
which check rejected this candidate.

The saved capture-first run recorded `DeviceFoundCB`, `RegisterBTDevice`, and
`BTDeviceCreate`, but did not record `BTDeviceConfigure`, `BTDeviceOpen`, or
`OI_HciIfc_Init_USB`. Initially those lifecycle entries looked like they might
belong to the newly enumerated virtual controller; timestamp correlation
shows that attribution is not established.

Re-analysis of run
`composite-full-developer-capture-first-automatic-5s.q2vu83a3` gives this
sequence:

- 20:43:25.686: virtual `CAFE:4011` enumerates at LocationID
  `0xFFFFFFFF80100000`; the server returns USB descriptors. The sample still
  reports `configuration=0`, and the server gets no `SET_CONFIGURATION(1)`.
- 20:43:25.690: IOUSBHostFamily logs an attempted open on the virtual node
  failing because its provider is already open exclusively by PID 468
  (Google Chrome). The log category is `ChatGPT@(null)`, not `bluetoothd`, so
  this line does not show `bluetoothd` trying and failing to open the device.
- 20:43:25.943: the test client stops and the virtual upstream port is torn
  down as part of the matrix runner's cleanup.
- 20:43:26.010–.027: the physical Intel `8087:0032` at LocationID
  `0x14C00000` is reset/re-enumerated; `IntelBluetoothFirmware` selects
  configuration 1; only then do the daemon's `DeviceFoundCB`,
  `RegisterBTDevice`, and one `BTDeviceCreate` call appear. The new analyzer
  confirms all these entries are from the same `bluetoothd[1627]` process; the
  messages themselves contain no VID/PID or USB LocationID.

The exact run has 15 EP0 submissions, zero successful configuration requests,
zero HCI class-control requests, zero interrupt/bulk/iso endpoint submits,
zero `BTDeviceOpen` calls, and no `HCI_Reset`. There is no `EndpointCreate`
for non-control endpoints. The best-supported reading is therefore that this
short capture-first sample never reached an open attempt for the virtual
controller; the observed `BTDeviceCreate` is temporally associated with the
physical Intel controller returning. Because the runner tears down the virtual
client immediately after its one `during` snapshot, it does not answer whether
a longer, stable virtual-only observation would change that outcome.

This evidence does **not** locate the failure at SCO isochronous pipe setup:
there is no recorded endpoint creation for any non-control endpoint. The more
likely boundary is candidate selection/open/configuration before HCI transport
startup, but the current records cannot distinguish the supported-device-list
check from IORegistry/provider matching or another open failure. A new run
must preserve targeted `bm3_usb` logs and CI ring traces to identify the exact
branch. The switch-matrix runner now filters the `bluetoothd` stream to those
selection/open/init markers and adds focused Broadcom `0A5C:21E8` capture-first
cases at one- and two-second settle times.

The examined `BlueToolFixup.cpp` does patch checks in `bluetoothd`, including
a comparison against Broadcom USB VID `0x0A5C` and a chipset-range check whose
comment mentions `THIRD_PARTY_DONGLE`. That source does not establish a general
rule that all non-Apple USB IDs are refused, nor that an Apple VID/string clone
will be accepted. A saved IORegistry snapshot shows `IntelBluetoothFirmware`
attached to the physical `8087:0032` device; it does not show
`BlueToolFixup`. The current `kmutil showloaded` check also found no loaded
`BlueToolFixup`/`BrcmPatchRAM` entry. Therefore the claim that Intel works only
because BlueToolFixup is loaded is not supported by the available snapshots.

## Current native-test status (2026-12-05)

The focused CAFE capture-first test has now run with the interactive matrix's
temporary signing keychain. It restarted `bluetoothd` while Intel was held by
`intel-bt-capture`, kept the virtual device at configuration 1, and captured
the new process's selection trace. `bluetoothd` found no external dongle,
selected the internal-controller path, and sent no HCI Reset. The live USB
report after cleanup again showed `bluetoothd` owning Intel. This demonstrates
the native test runner and temporary signing setup work for this controlled
case; it does not demonstrate virtual-controller adoption.

The corrected Broadcom identity case ran twice using `0A5C:21E8`, device class
`E0/01/01`, Full-Speed, explicit configuration, Intel capture, and a
`bluetoothd` restart while capture was active. Both run summaries report 23
USB/IP submissions, successful configuration, zero class-control requests,
zero HCI Reset, and zero interrupt, bulk, or isochronous endpoint submissions.
The second daemon log scanned both `8087:0032` and `0A5C:21E8`, set
`gUseInternalController` to `TRUE`, and logged
`External Bluetooth dongle was not found`; it repeatedly attempted to reopen
the captured Intel device. The virtual device remained visible at configuration
1 while the capture helper exclusively held Intel. The repeated result is
reproducible, but the two runs are near-identical and do not identify which
eligibility check rejected the virtual candidate. They do not prove an
AppleUSBUserHCI isochronous limitation: no virtual HCI transport was opened,
and no HCI or SCO request reached the emulator.

In the second run, the UserHCI trace recorded five endpoint lifecycle events
covering EP0 and non-control addresses `0x81`, `0x82`, and `0x02`. Thus the
virtual host created the normal interrupt/bulk Bluetooth pipes. USB/IP saw no
endpoint submissions, which means pipe creation did not result in
`bluetoothd` opening the virtual HCI transport.

## Review of proposed selection workarounds

- **Apple VID/PID spoofing and IORegistry imitation:** the proposed Apple IDs
  and string set are not verified as a supported public selection mechanism.
  `BlueToolFixup` source shows runtime patches to `bluetoothd` checks; its
  README also documents bootloader NVRAM setup and says the fixup is needed on
  macOS 12+. This is evidence against treating ID/string spoofing as a supported
  no-kext route. We do not advertise Apple IDs in the test profile.
- **Cached-controller and hot-plug timing:** plausible experiments, not yet
  proven as a way to make `bluetoothd` choose the virtual device. The proposed
  sequence “capture Intel, wait, then attach virtual” has already been run as
  `composite-full-developer-capture-first-automatic-1s`. The capture helper
  opened `8087:0032` first; the virtual `CAFE:4011` device was attached one
  second later. Its USB/IP server recorded 17 control transfers, all for USB
  descriptor/configuration work, and zero HCI class-control requests. There
  were no submissions on an HCI interrupt or bulk endpoint and no HCI Reset.
  Therefore this timing change alone did not make the OS start the virtual HCI
  controller. Device Capture also did not physically remove Intel from the
  IORegistry; it only displaced the existing client while the capture object
  was alive. This does not test the separate condition where firmware or the
  boot USB map prevents Intel from enumerating at all.
- **Apple or Intel VID/PID cloning:** not tested. Copying USB identity fields
  does not copy the provider/parent path in IORegistry. More concretely, an
  `8087:0032` clone risks matching the installed `IntelBluetoothFirmware`
  driver, which is already attached to the real Intel controller on this Mac.
  An Apple VID/PID clone is not a verified public way to select the system
  controller and could create confusing duplicate identities. Keep the
  released product on its assigned VID/PID; do not treat identity spoofing as
  a shipping solution.
- **Broadcom firmware “already loaded” responses:** no generic success reply
  was found. Linux `btbcm.c` starts PatchRAM with opcode `0xFC2E`, waits, then
  sends the HCI command records from the selected firmware image. We leave that
  path unsupported rather than lying to the host with success status.
- **Audio:** A2DP media is carried through the Bluetooth ACL path, while HFP
  voice uses SCO/eSCO transport. A working ACL route would make A2DP worth
  testing independently, but it does not demonstrate that macOS accepts this
  controller or that SCO works over `AppleUSBUserHCI`.

## References inspected

- Google Bumble USB transport: <https://github.com/google/bumble/blob/main/bumble/transport/usb.py>
- Google Bumble software controller: <https://github.com/google/bumble/blob/main/bumble/controller.py>
- Bumble USB transport documentation: <https://github.com/google/bumble/blob/main/docs/mkdocs/src/transports/usb.md>
- Linux Broadcom USB host driver: <https://github.com/torvalds/linux/blob/master/drivers/bluetooth/btbcm.c>
- Linux generic USB Bluetooth transport and device matching: <https://github.com/torvalds/linux/blob/master/drivers/bluetooth/btusb.c>
- BrcmPatchRAM's tested BCM20702A1 IDs and required NVRAM setup: <https://github.com/acidanthera/BrcmPatchRAM/blob/master/README.md>
- BlueToolFixup's actual patched `bluetoothd` checks: <https://github.com/acidanthera/BrcmPatchRAM/blob/master/BrcmPatchRAM/BlueToolFixup.cpp>
- Bluetooth Core v7.0 HCI-USB descriptor and transfer requirements: <https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v7.0/out/en/host-controller-interface/usbtransport-layer-hci-usb--specification.html>
- Example `0A5C:21E8` descriptor strings and firmware identification: <https://forums.raspberrypi.com/viewtopic.php?t=346475>

No source code from these projects was copied into this test profile. The
Linux source is GPL-2.0-or-later; Bumble is Apache-2.0. The profile only
implements response shapes based on the public upstream host code.

## Descriptor audit and newest saved run (2026-12-05)

The saved `composite-high-developer-control-explicit-5s.05n889fd` run shows
that the USB/IP server returned all descriptors successfully. The virtual
device was first observed at configuration 0; a separate diagnostic call to
`IOUSBHostDevice.configureWithValue(1)` then succeeded. During the resulting
snapshot the virtual device reported configuration 1, while
`bluetoothd_exclusive_owner` remained false and the internal Intel device was
still present. The USB/IP trace contains no HCI class request with payload
`03 0C 00`, no non-control endpoint submissions, and no SCO endpoint traffic.
Thus this run proves that descriptor enumeration and explicit USB
configuration work. It does not show that `bluetoothd` selected or opened the
virtual HCI transport: the configuration request came from the diagnostic
probe, and the Bluetooth-daemon log is only a filtered log stream.

An offline comparison with Bluetooth Core v7.0 found one definite descriptor
omission: the SCO interface advertised alternate settings 0–5 but omitted
setting 6 (63-byte mSBC). The implementation now includes setting 6 and permits
`SET_INTERFACE(1, 6)`. The Broadcom test identity also now retains the required
device-level Bluetooth class tuple `E0/01/01`; the earlier `FF/01/01` tuple was
not compliant with the HCI-USB class-code requirement. Tests cover both fixes.
These corrections improve USB HCI descriptor conformance, but do not by
themselves establish that macOS will hand the controller to `bluetoothd`.

Offline verification after the corrections: `go test ./...`, `go vet ./...`,
the emulator build, and `--selftest` pass. The native attach test was not rerun:
the current host has no valid code-signing identity, and previous
`IOUSBHostControllerInterface` experiments caused a machine crash. The next
useful live run should keep the device attached for at least 30–60 seconds and
capture unfiltered IOUSBHostUserClient lifecycle events plus daemon logs; it
must distinguish the diagnostic probe's configure/open from a `bluetoothd`
open. Do not interpret `nativeControllerStarted` in the USB/IP client output
as evidence that macOS made the virtual Bluetooth device its active radio; it
describes the virtual USB host-controller session.

## USB/IP device lifecycle hardening

The server review found two local lifecycle issues independent of macOS's
controller-selection policy. First, disconnect cleanup marked a device
available before resetting its state, allowing a fast new USB/IP import to
race the prior session's reset. Cleanup now resets USB configuration,
alternate settings, queues, and HCI state before clearing the imported flag.
The import/disconnect integration test asserts the device returns to config 0
and both interfaces return to alternate 0. Second, HCI reset/disconnect now
closes per-connection A2DP outputs and media/decoded-PCM capture files; reset
finalizes an open WAV header before closing it. These cases have direct tests.

The USB speed selector also normalizes low-speed values to high-speed because
the exported Bluetooth function includes bulk and isochronous endpoints, which
are not legal for USB low-speed. Full-speed and high-speed retain their packet
sizes. The full suite passes under both the normal and Go race detector runs.

The current host snapshot has only the physical Intel `8087:0032` controller;
the virtual device is not attached now. These fixes improve descriptor
conformance and local reconnect/audio resource handling, but they do not prove
that `bluetoothd` selects the virtual controller. The last saved test still
shows the daemon had not opened the virtual HCI transport or sent HCI Reset.

## Public BCM20702A0 dump and firmware/driver source review (2026-12-07)

The public Plugable USB-BT4LE `lsusb -v` dump for `0a5c:21e8` is a useful
real-device reference. It reports a 218-byte, four-interface configuration:
HCI interface 0 has interrupt IN `0x81`/16 bytes and bulk IN/OUT `0x82`/`0x02`
at 64 bytes; SCO interface 1 has alternates 0–5 with isochronous IN/OUT
`0x83`/`0x03`, packet sizes 0, 9, 17, 25, 33, and 49 bytes; interface 2 is a
vendor diagnostic interface with 32-byte bulk endpoints; interface 3 is DFU.
The captured device and Bluetooth-interface class tuples are vendor-specific
`FF/01/01` (the diagnostic interface is `FF/FF/FF`, DFU is `FE/01/01`). The
same report includes an OS X 10.8.5 kernel log in which
`BroadcomBluetoothHostControllerUSBTransport::start` completed and the
controller registered. Source: https://gist.github.com/pklaus/65da8fc2e20d26290df0

That is positive evidence for the *historical* Apple Broadcom USB transport,
not evidence that current macOS accepts a virtual UserHCI device. It also
clarifies that the 2026 `broadcom-minimal-e0` run was deliberately not an exact
clone: it used only two interfaces and `E0/01/01` on the device and both
interfaces, omitting the diagnostic and DFU functions. The earlier full
reference-profile run did use the public four-interface/`FF` topology, but
`bluetoothd` still reported `FoundBluetoothInterfaces() = false` and sent no
HCI command. The new minimal run likewise found the candidate, returned false,
fell back to the internal controller, and sent no HCI Reset. Thus neither the
descriptor-class variation nor removing the extra functions has made the
candidate pass the current daemon's interface scan.

Linux's upstream `btusb` source shows the generic host-side sequence: probe the
currently selected interface, find interrupt-IN plus bulk-IN/OUT endpoints,
then treat the next interface number as the SCO interface and select an
alternate only when synchronous audio is needed. This is a useful behavioral
reference, but cannot explain Apple's private scan predicate by itself:
https://code.googlesource.com/linux/torvalds/linux/+/c9049984f0e470af865c497c7f785fe895e5da9c/drivers/bluetooth/btusb.c

There is open Linux *driver code* for Broadcom initialization (`btbcm.c`), but
the BCM20702 firmware itself is distributed as `.hcd` binary blobs, not as
source. The firmware repository states those blobs are under Broadcom's
WIDCOMM Bluetooth Software License Agreement; they are not established as
redistributable in an App Store product. Linux's driver requests a firmware
file after identifying the controller and performs PatchRAM initialization;
this occurs after USB transport/interface setup, so firmware cannot explain
the present `FoundBluetoothInterfaces() = false` gate, which happens before
any HCI traffic. References:
https://github.com/torvalds/linux/blob/master/drivers/bluetooth/btbcm.c
https://github.com/winterheart/broadcom-bt-firmware
https://github.com/winterheart/broadcom-bt-firmware/blob/master/LICENSE.broadcom_bcm20702

Correction: the user does not have a Bluetooth USB dongle; the mentioned PS4
adapter is not a Bluetooth reference device. Do not request or plan a PS4
Bluetooth capture. The available physical reference is the built-in Intel
`8087:0032` controller, but capturing it removes it from service and does not
provide a separate dongle's descriptor set. For independent dongle references,
use published `lsusb -v` dumps (such as the Plugable BCM20702A0 dump) and
compare them with the current virtual descriptor bytes and IORegistry snapshot.
Repeating VID/PID or HCI-response mutations is premature while the daemon
rejects the interface set before HCI begins.

## Additional transport references (2026-12-07)

Google Bumble documents direct USB-HCI selection by VID/PID and also a forced
mode that opens the first USB interface even when its class tuple is custom.
It uses libusb on macOS and Linux. It can be used if a real Bluetooth adapter
becomes available, but the user currently has no such dongle; the PS4 adapter
is not one. Bumble's example identifies the ASUS BCM20702A0 as `0b05:17cb`.
Source: https://github.com/google/bumble/blob/main/docs/mkdocs/src/transports/usb.md

The Bluetooth Core v7 USB transport specification is more specific than the
older shorthand in earlier notes: the normal controller function has two
interfaces (HCI events/ACL with three endpoints, then SCO with two isochronous
endpoints across alternate settings). Device/interface class codes are
specified as `E0/01/01`; Bulk Serialization is optional. When selected, it
moves all HCI packet types, including SCO and ISO data, onto bulk endpoints,
and the host must select the HCI interface's alternate setting that advertises
the mode. This is a legitimate possible transport experiment, but it only
helps if Apple's transport supports/selects that mode; it is not evidence that
macOS will use it automatically. The spec also says the second (SCO) interface
is unused while Bulk Serialization is active.
Source: https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v7.0/out/en/host-controller-interface/usbtransport-layer-hci-usb--specification.html

Linux `btusb` is an independent, inspectable reference for the runtime order:
it scans the interface for interrupt-IN and bulk-IN/OUT, separately tracks
the SCO interface, chooses an alternate based on SCO/eSCO and voice mode,
then enumerates the selected alternate's isochronous IN and OUT endpoints.
It explicitly reports invalid SCO descriptors when either direction is
missing. This confirms that the SCO alternates are not ordinarily needed to
start basic HCI/ACL transport; they become active when SCO voice is requested.
Source: https://gbmc.googlesource.com/linux/%2B/f5b4df96ee890a075b3004f913fea8d2143df7ca/drivers/bluetooth/btusb.c

Apple's public API documentation describes `IOUSBHostInterface`/`IOUSBHostPipe`
as supporting control, bulk, interrupt, and isochronous I/O for USB function
drivers. Separately, `IOUSBHostControllerInterface` is Apple's API for a
software host-controller implementation. That distinction matters: public
support for isochronous I/O on the *device-side function-driver API* does not
prove that a third-party UserHCI implementation can create or schedule an
isochronous endpoint. We still have no public Apple statement proving a hard
UserHCI isochronous prohibition. Sources:
https://developer.apple.com/documentation/usbdriverkit/iousbhostpipe
https://developer.apple.com/documentation/iousbhost/iousbhostcontrollerinterface

The public AppleBluetooth `IOBluetoothFamily` repository is explicitly a
decompilation of macOS 10.15.7, says its reverse engineering is in progress,
and warns against commercial use. Its snippets may help formulate hypotheses
about old IOBluetooth internals, but are not authoritative source for current
macOS 26 `bluetoothd` and are not a safe code source for a commercial/App Store
product. Its visible `FoundBluetoothd()` / controller lifecycle snippets do
not expose a verified current `FoundBluetoothInterfaces()` predicate.
Source: https://github.com/AppleBluetooth/IOBluetoothFamily

Next discriminator without external hardware: compare the built-in Intel
controller's available IORegistry/device properties with the virtual USB
device, and compare the virtual descriptors against multiple published
Bluetooth dongle dumps. A physical-vs-virtual same-device test is unavailable
until a real Bluetooth dongle is provided. If descriptor tuples match public
references but the virtual candidate still fails the scan, the difference is
likely outside descriptor bytes (provider/registry path, ownership, or daemon
policy); that remains an inference until directly measured.

Linux's Broadcom initialization source confirms another ordering point: it
first resets the controller, reads local version/subversion, identifies the
chip, and for USB reads product information before selecting a firmware name
and requesting a `.hcd`. The BCM20702A0 subversion is mapped as `0x2118` and
BCM20702A1 as `0x220e` in the USB chipset table. This is a useful diagnostic
sequence only after a host has established HCI transport. It cannot explain
why the present macOS run sends no HCI traffic at all.
Source: https://github.com/torvalds/linux/blob/master/drivers/bluetooth/btbcm.c

## Built-in Intel controller as live USB reference (2026-12-07)

A fresh read-only `ioreg -p IOUSB -l -w0` snapshot confirms the built-in
Bluetooth controller is a USB device under the physical XHCI tree, not a
virtual UserHCI child. It reports `8087:0032`, device class `E0/01/01`,
`bcdUSB=0x0201`, `bcdDevice=0`, EP0 max packet size 64, Full-Speed (12 Mb/s),
configuration 1, and zero manufacturer/product/serial string indices. Its
USB location is `0x14c00000`; the active tree shows `UsbExclusiveOwner` as
`bluetoothd` and `FirmwareLoaded=Yes`. The current IOUSB-plane device node
does not expose endpoint descriptors inline. A prior matrix inventory
recorded interface 0 alt 0 with three endpoints and interface 1 alt 0 with
two; use its saved detailed interface inventory for endpoint-level comparison
rather than inferring endpoint details from the device node.

This reference narrows the comparison: the virtual device already uses the
same `E0/01/01` class and reaches configuration 1, but its synthetic location
is `0x80100000` (with the UserHCI parent at `0x80000000`) and its USB provider
is `AppleUSBUserHCI`, while the built-in device sits at physical XHCI location
`0x14c00000`. Thus the current evidence does not support “wrong class tuple”
as the only cause. Provider/port topology, interface nubs, interface ownership,
and the firmware/transport layer remain separate candidate differences. The
Intel device is also an OpenCore-managed Intel Bluetooth setup, not evidence
that a stock Apple external-dongle policy accepts arbitrary USB HCI devices.

## Field-by-field Intel vs. virtual comparison (2026-12-07)

The paired artifacts from
`.mac-toolchain/bluetooth-adoption-matrix/broadcom-e0-full-developer-capture-first-explicit-restart-5s.kbwjk5b5/`
provide the cleanest same-window comparison. They show that device and
interface nubs exist on both sides, so the virtual interface is not simply
missing from IORegistry.


- **Field** USB identity · **Built-in Intel reference** `8087:0032` · **Virtual Broadcom E0/IAD test** `0A5C:21E8` · **Evidence / status** Different VID/PID by design
- **Field** Device class · **Built-in Intel reference** `E0/01/01` · **Virtual Broadcom E0/IAD test** `E0/01/01` · **Evidence / status** Match
- **Field** USB revision (`bcdUSB`) · **Built-in Intel reference** `0x0201` · **Virtual Broadcom E0/IAD test** `0x0200` · **Evidence / status** Different; separately tested with generic `CAFE:4011`, still rejected
- **Field** Device revision (`bcdDevice`) · **Built-in Intel reference** `0x0000` · **Virtual Broadcom E0/IAD test** `0x0112` · **Evidence / status** Different; separately tested with generic profile, still rejected
- **Field** EP0 max packet · **Built-in Intel reference** 64 · **Virtual Broadcom E0/IAD test** 64 · **Evidence / status** Match
- **Field** Device string indices · **Built-in Intel reference** manufacturer/product/serial all `0` · **Virtual Broadcom E0/IAD test** indices `1/2/3`, strings Broadcom Corp / BCM920702 Bluetooth 4.0 / VBTA-21E8-11 · **Evidence / status** Different; no-strings variant separately tested with generic profile, still rejected
- **Field** Speed · **Built-in Intel reference** Full-Speed, 12 Mb/s · **Virtual Broadcom E0/IAD test** Full-Speed, 12 Mb/s · **Evidence / status** Match
- **Field** Configuration · **Built-in Intel reference** 1 · **Virtual Broadcom E0/IAD test** 1 · **Evidence / status** Match at sample time
- **Field** Bluetooth interface 0 · **Built-in Intel reference** `E0/01/01`, alt 0, 3 endpoints · **Virtual Broadcom E0/IAD test** `E0/01/01`, alt 0, 3 endpoints · **Evidence / status** Match at IORegistry-summary level
- **Field** Bluetooth interface 1 · **Built-in Intel reference** `E0/01/01`, alt 0, 2 endpoints · **Virtual Broadcom E0/IAD test** `E0/01/01`, alt 0, 2 endpoints · **Evidence / status** Match at IORegistry-summary level
- **Field** HCI event endpoint `0x81` · **Built-in Intel reference** Interrupt IN, max packet **64**, interval 1 · **Virtual Broadcom E0/IAD test** Interrupt IN, max packet **16**, interval 1 · **Evidence / status** Concrete untested endpoint difference in paired E0 run
- **Field** ACL endpoints · **Built-in Intel reference** Bulk OUT `0x02` 64; Bulk IN `0x82` 64 · **Virtual Broadcom E0/IAD test** Bulk OUT `0x02` 64; Bulk IN `0x82` 64 · **Evidence / status** Match for Full-Speed E0 fixture
- **Field** SCO alt 0 · **Built-in Intel reference** Iso IN/OUT `0x83`/`0x03`, zero packet size · **Virtual Broadcom E0/IAD test** Same endpoint addresses and zero packet size · **Evidence / status** Match
- **Field** SCO alternate settings · **Built-in Intel reference** Probe reports alts 1–6, packet sizes 9/17/25/33/49/63 · **Virtual Broadcom E0/IAD test** Spec E0 fixture advertises alts 1–6 with same sizes · **Evidence / status** Descriptor construction matches; virtual endpoint getters were not collected in this capture
- **Field** Extra interfaces · **Built-in Intel reference** Two Bluetooth interfaces in saved interface inventory · **Virtual Broadcom E0/IAD test** Four total interfaces: Bluetooth, diagnostic, DFU; IAD associates first two · **Evidence / status** Different topology; virtual fixture is composite
- **Field** USB parent/provider · **Built-in Intel reference** Physical XHCI tree, parent XHC, location `0x14c00000` · **Virtual Broadcom E0/IAD test** `AppleUSBUserHCI`, synthetic location `0xffffffff80100000` · **Evidence / status** Fundamental provider/topology difference; cannot be made equal by device descriptors
- **Field** Active ownership · **Built-in Intel reference** `bluetoothd` normally; `intel-bt-capture` during this sample · **Virtual Broadcom E0/IAD test** No `bluetoothd` exclusive owner in failed adoption sample · **Evidence / status** Virtual ownership/HCI open did not occur
- **Field** Firmware/controller state · **Built-in Intel reference** `FirmwareLoaded=Yes` · **Virtual Broadcom E0/IAD test** No loaded controller firmware state; virtual radio is an emulator · **Evidence / status** Different stage/state, downstream of successful HCI attach
- **Field** Daemon result · **Built-in Intel reference** Intel separately selected through internal path · **Virtual Broadcom E0/IAD test** Virtual candidate scanned, then external-not-found/internal fallback; no HCI Reset or endpoint traffic · **Evidence / status** Observed failure occurs before HCI handshake


The paired E0 test does **not** establish byte-for-byte equivalence. Its most
actionable USB-level delta is the event endpoint's 16-vs-64-byte maximum packet
size. The Intel-like metadata matrix covered `bcdUSB`, `bcdDevice`, and absent
strings, but retained the generic test VID/PID and did not combine all Intel
metadata with a 64-byte event endpoint and the physical device's two-interface
topology. The Broadcom E0/IAD run used the right class tuple, but retained
Broadcom identity/strings and a four-interface composite configuration.
Thus a single local test fixture combining the measured device/interface
fields is still a valid discriminator; its result would not overcome the
unchangeable physical-XHCI vs UserHCI provider difference.

Important attribution: `FoundBluetoothInterfaces=false` is also logged for
the physical Intel candidate in some daemon scans, even while the daemon uses
the Intel controller through its internal-controller path. Treat this helper
result as a sub-check, not the final ownership decision. The virtual failure
is established by the combined scan/fallback messages, no virtual
`bluetoothd` owner, no HCI request, and zero event/bulk endpoint traffic—not
by that boolean on its own.
