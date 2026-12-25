# HCI vendor-response research (2026-12-14)

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

## `WriteLeHostSupported (status=628)` interpretation and fix

The 2026-12-14 21:13 daemon log records `OI_HCICMD_WriteLeHostSupported
(status=628)`, then `HCI initialization failed` and a Bluetooth stack restart.
That sequence makes “harmless initialization notice” an incorrect reading
for this run. The public OI status header defines 628 as
`OI_HCI_UNSUPPORTED_COMMAND`; it is an internal OI status, not the HCI
controller status byte and not evidence of `kIOReturnNotReady`.

The emulator's command handler already accepts Write LE Host Support
(`0x0C6D`, two parameter bytes) and returns successful Command Complete for
the captured `01 01` values. However, the emulator did not advertise that
command in Read Local Supported Commands (`0x1002`). HCI command bitmap
references map `0x0C6D` to octet 24, bit 6. The generic bitmap and focused
matrix observation now include this bit. The sanitized built-in Intel capture
records `0x0C6D` with parameters `01 01` and response `0E 04 01 6D 0C 00`.

This is a specific, evidence-backed fix for the latest failure, not proof
that the Bluetooth controller is adopted. The next live run must show a
`0x0C6D` command at USB/IP and a zero-status response, and then inspect the
next command/error. Public references: [OI status definitions](https://github.com/bluekitchen/btstack/blob/master/3rd-party/bluedroid/decoder/include/oi_status.h), [Bluetooth HCI specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core-60/out/en/host-controller-interface/host-controller-interface-functional-specification.html), and [host-side packet decoding example](https://github.com/PaulStoffregen/USBHost_t36/blob/master/bluetooth.cpp).

## The 2026-12-14 22:07 Intel-profile run: next stop at `0x0C5B`

The matrix run recorded three repeated `0x0C6D` commands, each answered with
`0E 04 01 6D 0C 00`; the following `0x2060` and `0x202F` commands also received
the capture-matching Intel replies with status 0. HCI setup advanced through
additional LE and controller configuration commands, then stopped at
`0x0C5B` with parameter `01`. The emulator returned `0E 04 01 5B 0C 01`, and
the daemon logged `Write Erroneous Data Reporting failed STATUS 701`, then
`initCmdWriteErroneousDataReportingCB failed` and `HCI initialization failed`.
The nearby `ReadLocalVersionInformation STATUS 408` was logged with “but we
move forward,” so it is not the failure that stopped this sequence.

The Bluetooth Core Specification defines `0x0C5B` as Write Default Erroneous
Data Reporting: one parameter byte, only `00` (disabled) or `01` (enabled),
and a Command Complete event carrying status. The matching read command is
`0x0C5A`. They map to Supported Commands octet 18, bits 3 and 2, respectively.
The emulator now implements both using shared state and advertises both bits;
this follows the spec, while the actual successful response bytes remain to be
confirmed in a fresh virtual run. See the [Bluetooth Core Specification §6.27
and §7.3.64–65](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v6.3/out/en/host-controller-interface/host-controller-interface-functional-specification.html)
and the [Linux HCI opcode and parameter definitions](https://linux.googlesource.com/linux/kernel/git/torvalds/linux.git/%2B/2076c0591c1f232f3c1e6ce047f189bcf59610b4/include/net/bluetooth/hci.h).

## What the latest virtual attach proves

The 2026-12-14 case `generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s` reached the virtual USB/IP device at UserHCI location `0x80100000`. The wire trace shows:

1. The host opened event-IN `0x81` and ACL-IN `0x82`.
2. It sent HCI Reset `03 0C 00`; the emulator returned Command Complete `0E 04 02 03 0C 00`.
3. It then sent parameterless `FC79` (`79 FC 00`). The Intel-reference test profile deliberately returned Unknown HCI Command: `0E 04 01 79 FC 01`.
4. `bluetoothd` logged `VSC Read Verbose Config Version Info failed STATUS 701 (status=65535)` followed by `HCI initialization failed`.

So the transport and event path are working through the first HCI command after Reset. This is not a successful Intel startup replay: the captured physical Intel startup profile has no `FC79` or `FCFE`, and the daemon's virtual-device path is asking a Broadcom-style VSC before the Intel standard-command sequence. The USB/IP trace proves the request reached the emulator; it does not, by itself, prove which host process originated it. Correlate with `BTDeviceOpen`, daemon logs, and ownership snapshots.

## The strongest explanation for why FC79 appears

The virtual profile deliberately returns the exact product name `Bluetooth USB Host Controller`. Reverse-engineering notes in [BrcmPatchRAM pull request #39](https://github.com/acidanthera/BrcmPatchRAM/pull/39) say `bluetoothd` compares a USB Bluetooth device's product name with that literal: an exact match is classified as the internal controller, while a different name is considered an external dongle. On that internal path, `bluetoothd` identifies the chipset by issuing Read Verbose Config Version Info (`FC79`). The same discussion says the Apple-only UHE/firmware VSC can be rejected by ordinary Broadcom chips, which is why the patch has VSC error bypasses.

That explains the latest trace more directly than “the Intel emulator returned a bad Intel answer”: the name is steering this USB candidate into an internal-controller / chipset-detection branch that sends `FC79`, even though the captured real Intel initialization did not. It also explains why trying to guess FC79/FCFE bytes is the wrong next move for an Intel clone. The preceding selection/classification path is inconsistent with the Intel reference.

The public PR also cautions that product-name matching and internal/external classification are based on the name actually read from the USB device. It is reverse-engineering/community evidence, not an Apple API contract, and the behavior may vary by macOS release or loaded patches.

## What public implementation code establishes about FC79

Linux's Broadcom helper sends opcode `0xFC79` with no command parameters. It requires the returned parameter buffer to have length 7 and reads the chip ID at return-parameter offset 1. In an HCI Command Complete event this means the event's return-parameter area must contain seven bytes (status plus six vendor bytes); the total event is therefore 12 bytes. The exact chip/build bytes are controller-specific. See [`btbcm_read_verbose_config()` and `btbcm_read_info()` in Linux `btbcm.c`](https://github.com/torvalds/linux/blob/master/drivers/bluetooth/btbcm.c#L2266-L2293) and [`btbcm_read_info()`](https://github.com/torvalds/linux/blob/master/drivers/bluetooth/btbcm.c#L2448-L2465).

This gives a structurally valid Broadcom response shape, **not** the correct bytes for the built-in Intel controller and not proof that macOS accepts a synthetic Broadcom chip identity. The old local test value `00 3F 00 00 00 00 00` was only a shape-compatible guess. It must not be presented as a captured response.

## Firmware-source review: what the blobs can and cannot tell us

I searched the project for local `.hcd`, `.sfi`, `.bcm`, and `.hex` firmware artifacts; none are checked in. The capture directories contain logs, not the controller firmware image. I therefore did not import or redistribute firmware blobs.

The public Broadcom `.hcd` format is a sequence of HCI command records used to patch controller RAM. Linux's [`btbcm_patchram()`](https://github.com/torvalds/linux/blob/master/drivers/bluetooth/btbcm.c#L2077-L2169) first enters Download Minidriver mode with `FC2E`, parses each record as an opcode/parameter-length/parameter tuple, sends it, then allows the patch to launch. The documented records are primarily RAM writes (`FC4C`) and a final Launch RAM (`FC4E`). This is **firmware upload data**, not a source listing of the controller's HCI command dispatcher or a table of replies to arbitrary host commands. A blob might support deeper reverse engineering of a specific chip/build after disassembly, but by itself it does not give a safe, portable reply for this emulator.

The Linux Broadcom helper does provide one useful response contract independently of a blob: `FC79` is sent with zero command parameters, and the synchronous result must contain seven return parameters (status plus six vendor bytes); the helper reads the chip ID from the first byte after status. That justifies the existing seven-byte return-parameter **shape**. It does not validate our current chip ID `0x3F` or the remaining five data bytes for any real BCM20702, much less this Mac's Intel controller. See [`btbcm_read_verbose_config()`](https://github.com/torvalds/linux/blob/master/drivers/bluetooth/btbcm.c#L2266-L2293).

For Intel, [IntelBluetoothFirmware](https://github.com/OpenIntelWireless/IntelBluetoothFirmware) explicitly describes its `.sfi` firmware as binary files sourced from Linux firmware and its role as uploading that firmware. Its source is useful for the **upload protocol and device/firmware mapping**, but the blob is not a host-side HCI response specification. The project docs also note that firmware-version behavior can affect HCI command validation (for example, LE Set Scan Enable returning Invalid HCI Command Parameters when a required random address has not been set); that is evidence that firmware behavior matters, not a byte recipe for Broadcom `FCFE`.

For `FCFE`, public PacketLogger traces identify selector `04` as “Read Current Bluetooth Mode” and show a host continuing after “Not in UHE Mode,” but omit raw return bytes. Linux `btbcm.c` does not implement FCFE, and HCD patch records do not define its response. The local daemon disassembly supplies a parser-derived minimum success candidate, not a hardware-verified payload. The `00 04 00 02` candidate is now the default only in the explicitly enabled internal-product-name local test profile because the fixed-setup matrix advanced with it; generic and Intel-only profiles retain their previous behavior.

### Correction: FCFE is not BFC Read Scan Enable

A newly supplied Google answer conflates two separate Broadcom/macOS commands. The Black Hat reverse-engineering table names opcode `0xFCFE` `DispatchHCIVendorSpecificBroadcomReadLocalFirmwareInfo` with format marker `Hbb`, while it names **BFC Read Scan Enable as `0xFD01`** and BFC Write Scan Enable as `0xFCFA`. The public PacketLogger trace independently records FCFE selector `04` as “Read Current Bluetooth Mode.” Thus the claim that FCFE is a parameterless “BFC Read Scan Enable” request is contradicted by both the observed command and the reverse-engineered dispatch table. The `Hbb` marker alone does not establish exact raw return bytes; use the USB/IP trace and raw PacketLogger to establish framing. See the [Black Hat presentation, slide 22](https://i.blackhat.com/eu-20/Thursday/eu-20-Wang-Please-Make-A-Dentist-Appointment-ASAP-Attacking-IOBluetoothFamily-HCI-And-Vendor-Specific-Commands.pdf) and the [decoded legacy PacketLogger trace](https://apple.stackexchange.com/questions/316196/bluetooth-module-do-not-see-any-discoverable-device).

### A real FC79 value from a different Broadcom controller

The Omarchy issue's follow-up reports a runtime read on a MacPro7,1 BCM4364B3 controller: `Read Verbose Config (0xfc79)` returned `96 fe ffff 0000` after the success status. The author cautions that this value did not prove the patch was active. This is a **publicly reported BCM4364B3 result**, but the issue does not attach raw HCI bytes for that event; it is weaker evidence than a raw capture. It is not BCM20702 or Intel ground truth. Do not transfer the value to another silicon family without qualification: [Omarchy issue #10119, BCM4364B3 runtime replay](https://github.com/omacom/omarchy/issues/10119).

To make this cross-chip observation testable without replacing the existing default fixture, the HCI test profile now accepts `VCOM_BROADCOM_FC79_RET_HEX`. It supplies the complete FC79 Command Complete return-parameter list, beginning with status. For the cited BCM4364B3 observation, the candidate is `00:96:FE:FF:FF:00:00`. This is a controlled comparison only: the current test setup advertises a different Broadcom USB identity, and successful use of this payload would not make it an exact BCM4364B3 clone. The Intel profile continues to reject FC79 unless the explicit internal-name VSC path is selected.

## Review of the supplied Google analysis

The Google answer correctly separates FCFE Read Local Firmware Info (`0xFCFE`) from BFC Read Scan Enable (`0xFD01`) and BFC Write Scan Enable (`0xFCFA`). The Black Hat `Hbb` dispatch marker plus the observed command bytes `FE FC 01 04` are consistent with opcode, parameter-length byte `01`, and selector `04`; the marker describes the request-side serialization, not the Command Complete response. Public PacketLogger text names selector `04` “Read Current Bluetooth Mode.” No raw FCFE response bytes or authoritative response-value table were found, so mode-byte interpretations remain hypotheses.

The Google answer's FC79 field labels go beyond the Linux source reviewed here. Linux `btbcm.c` requires seven returned parameters (status plus six vendor bytes) and reads the chip ID at `skb->data[1]`; a Linux patch discussion names bytes 3–4 as `baseline`. The reviewed source does **not** establish the proposed `target_id`, `build_num`, and `patch_num` names for all remaining positions. Keep the byte positions and unknown/vendor-specific fields separate from semantic labels unless a chipset specification or a raw trace validates them. The reported `96 FE FF FF 00 00` value is present in the public Omarchy issue, but as a textual test report rather than an attached raw HCI event; it is still useful as a chip-specific candidate, not a byte-perfect fixture.

The Intel SFI summary is broadly right that Intel firmware images are signed and the Linux loader handles multiple header forms, but “644-byte RSA header plus optional 320-byte ECDSA header” is not a universal layout description. The Linux source defines legacy RSA/ECDSA offsets and also separate hybrid ECDSA+LMS structures and command-buffer offsets. Those details concern Intel firmware loading and do not provide FC79/FCFE semantics. See the [Linux Intel Bluetooth firmware implementation](https://github.com/torvalds/linux/blob/master/drivers/bluetooth/btintel.c#L2196-L2236).

Practical implication: firmware inspection has not changed the emulator's response bytes. The next evidence that could do so is either (a) a raw PacketLogger capture from a real Broadcom USB controller running the same command, or (b) a reverse-engineered firmware image matched to the exact controller and firmware build, with the FCFE command handler and its output structure identified. Neither is present in the current project artifacts. Treat vendor firmware licensing separately before any redistribution; this repository should not absorb proprietary `.hcd`/`.sfi` files as test fixtures.

The currently captured built-in Intel data is a different profile. The sanitized 2026-12-14 PacketLogger record has Reset followed by standard HCI reads (`Read Local Version`, `Read Supported Commands`, `Read BD_ADDR`, features, LE features, buffers, then configuration). It explicitly records `fc79_observed=false` and `fcfe_observed=false`; the paired response records are in [`intel-8087-0032-reattach-2026-12-14-sanitized.json`](captures/intel-8087-0032-reattach-2026-12-14-sanitized.json). Replaying Intel replies cannot answer a vendor command that this physical Intel capture never issued.

## FCFE: parser-derived candidate; hardware reply still unknown

**Correction from local binary inspection:** the assertion reported in some earlier notes as `bcm_vsc.c:1185` maps to the UHE-mode callback `initVSCmdReadFWInfoCurrentUHEModeCB` in `hciapi.c:1825`. Its body requires at least one byte to remain in the callback's `ByteStream`. The old log attribution was imprecise; the callback makes FCFE the leading suspect, while a simultaneous timestamp alone does not establish packet causation.

Further read-only disassembly of this host's x86_64 `bluetoothd` slice shows
the callback's branch. `_BCM_ReadFWInfoParser` first consumes two bytes from
the return stream and passes them as callback arguments; the callback checks
success status and that the first byte is info type `0x04`, ignores the second
byte, then requires and consumes at least one more byte from the remaining
stream. The earlier interpretation of that last comparison was backwards:
when the consumed byte equals `0x02`, the callback dispatches completion with
status 0. Any other value logs “Bluetooth Controller in UHE mode” and
completes with internal error `0x277` (decimal 631). This yields a minimal
host-parser acceptance candidate of return parameters `00 04 00 02`, or event
`0E 07 01 FE FC 00 04 00 02`; the middle `00` is a placeholder for a byte the
callback ignores, not a value recovered from hardware. The callback does not
check an exact total length or bitmask. This is host-side parser evidence, not
the raw reply of a real Broadcom controller.

### Where the installed Kext fits

On this macOS 26.7.4 installation, `/System/Library/Extensions/IOBluetoothFamily.kext/Contents/Info.plist`
is present, but `Contents/MacOS/IOBluetoothFamily` is absent; the bundle on
disk therefore supplies metadata/resources, not a local executable we can
disassemble. Its `Bluetooth Entitlement` personality matches Apple VID
`0x05AC` product IDs and merges
`UsbUserClientEntitlementRequired = com.apple.bluetooth.control`. The same
plist declares the `IOBluetoothHCIController` IOResources personality. By
contrast, `/usr/sbin/bluetoothd` contains the private MobileBluetooth source
paths, callback names, assertion strings, and FCFE parser control flow; it
links to BluetoothServices, CoreBluetooth, and IOKit. So the useful split is:
the Kext plist exposes matching/entitlement metadata, while the FCFE response
parser found in this investigation is in the userspace daemon image. This
explains why grepping a nonexistent Kext Mach-O would not reveal the mode
callback.

## Local Apple BCM20702 DFU image: static inspection

The host's `/usr/share/firmware/bluetooth/20702_828D.dfu` is a useful exact-
generation artifact. Its standard 16-byte DFU suffix decodes to firmware
revision `0x0150`, Product ID `0x828D`, Vendor ID `0x05AC`, DFU version `0x0100`,
signature `UFD`, and length `0x10`. The stored CRC is the complement of the
CRC-32 over the preceding bytes. The image contains the readable firmware label
`BCM20702B0 Generic USB Class 1 @ 20 MHz`. This confirms the image is for the
Apple `05AC:828D` BCM20702-family device/revision, but does not mean its firmware
version or HCI responses match the Mac's Intel `8087:0032` controller.

The body is executable Thumb data, not a stream of ASCII HCI commands. The
observed record layout is consistent with `0x3A`, a length, a 24-bit address,
payload, and a trailing check byte; the address bytes are big-endian in the
records inspected. A later image area reuses target addresses, so records must
be kept in separate image groups when reconstructed. The meaning/check
algorithm of the per-record trailing byte has not been validated. Read-only
Thumb disassembly of the sparse records shows raw `FCFE`/`FC79` byte matches
inside instruction encodings (including Thumb-2 branch encodings). One
`FE FC` sequence occurs after an apparent function epilogue among literal data;
without validated symbols, cross-references, and the correct image map it is
not enough to call it an HCI opcode table or a Command Complete template. No
response bytes were recovered from this static pass.

Tool suitability for this file: [Frankenstein](https://github.com/seemoo-lab/frankenstein)
is an ARM firmware reassembly/emulation workflow with project-specific linker
maps and symbols, but its documented supported projects are CYW20735 and
partial CYW20819; it does not supply a BCM20702 map for this Apple DFU image.
[broadcom_tools](https://github.com/marcusml/broadcom_tools) handles Broadcom
`.hcd` patch records and a live BCM43430A1 memory-dump path, not this Apple DFU
container. [maskromtool](https://github.com/travisgoodspeed/maskromtool) extracts
bits from photographs of mask-ROM dies, so it cannot decode this existing
firmware file. Ghidra is not installed on this host; Apple's Clang/LLVM Thumb
disassembler is available and was used for the byte-level inspection. The next
useful static-analysis step is a correct per-image memory map and control-flow
analysis with symbols or known function anchors; until then the firmware does
not establish a valid FCFE response payload.

### Comparison with sibling Apple DFU images and the suggested tools

The host also contains `20702_8289.dfu` and `20702_828F.dfu`. All three local
images (`8289`, `828D`, `828F`) are 51,373 bytes, carry the same `0x0150` DFU
revision and `BCM20702B0 Generic USB Class 1 @ 20 MHz` label, and have valid
device-specific suffix CRCs. Comparing the bodies before the 16-byte suffix
shows 15 differing byte positions for `8289` vs `828D`, 31 for `8289` vs
`828F`, and 31 for `828D` vs `828F`; the differences cluster around offsets
`0xB780`–`0xBC91`. This is consistent with small per-product configuration or
integrity changes, but without record semantics and a validated load map it
does not identify those bytes as USB descriptors, HCI handlers, or FCFE
response data. The files were inspected in place and were not copied into the
repository.

[Frankenstein](https://github.com/seemoo-lab/frankenstein) is the closest
methodologically: it rebuilds supported Broadcom/Cypress firmware as an ELF
for QEMU and supports runtime state extraction. Its README currently targets
CYW20735 and partial CYW20819 and expects project-specific symbols or a
similar-chip symbol set; it does not provide a BCM20702 project/map.
[broadcom_tools](https://github.com/marcusml/broadcom_tools) can flatten
Broadcom `.hcd` patch records and dump live memory on a BCM43430A1. Its README
does not claim to parse Apple's `.dfu` container or support BCM20702 memory
access. It may help if a matching live chip and transport are available, but
not with the present file by itself. [maskromtool](https://github.com/travisgoodspeed/maskromtool)
is a CAD workflow for extracting bits from mask-ROM photographs; it is not a
binary firmware disassembler and is inapplicable to this task.

Public Linux `.hcd` archives provide useful **upload** references and embedded
build labels, not controller source. Their records are HCI vendor commands
that write patch RAM; they do not normally contain the ROM HCI command
dispatcher. InternalBlue's public [firmware table](https://github.com/bm16ton/internalblue/blob/master/doc/firmware.md)
identifies BCM20702A1/A3/B0 builds and hardware families, but does not publish
an Apple BCM20702 command-handler map. Therefore the static evidence still does
not derive an exact FCFE return payload.

The public decoded macOS PacketLogger trace identifies FCFE with parameter `04` as “Read Current Bluetooth Mode”; it shows the host continuing after reporting it is not in UHE mode. The trace does not include raw Command Complete bytes. Synthetic FCFE replies have not produced a verified success. The 2026-12-14 15:25 run logged a parser assertion in the same millisecond window as Reset/FC79/FCFE, but its timing does not identify which packet triggered it. In the 17:01 run, the daemon's UHE and initialization-failed log timestamps precede the USB/IP server's first recorded Reset and FCFE reply, so that run also cannot establish that the candidate FCFE bytes caused the failure. Do not attribute either failure to FCFE alone. A raw PacketLogger capture from a real Broadcom USB controller (or authoritative chipset documentation/source) is needed before implementing a successful FCFE reply.

Note that vendor opcodes are not universal protocol semantics. The Bluetooth SIG's current Assigned Numbers registry lists `0xFC79` for LG Electronics and `0xFCFE` for Sonova; Apple/Broadcom's historical use of these numbers is private/implementation-specific and is not portable to another vendor. See the [Bluetooth SIG Assigned Numbers registry](https://www.bluetooth.com/specifications/assigned-numbers/).

## Additional public startup-order evidence (legacy Broadcom host)

The public decoded [PacketLogger gist](https://gist.github.com/swidnikk/c4c280b04d1c09925c9e71b5ea6e85b0) provides useful command ordering even though it omits raw event parameters. One startup excerpt is Reset → FCFE → FC79 → FDD3 → FDD2 → FDD3 → standard buffer/features reads. Later excerpts repeatedly show a failed LE command (status `0x0C`, Command Disallowed) followed by FCFE and the log `Not in UHE Mode -- continue`. This supports FCFE as a mode probe/fallback decision, rather than evidence that any FCFE request itself is fatal. It does not disclose the FCFE return bytes, and the capture is from a legacy Broadcom-equipped Mac, not the current Intel controller or current macOS build.

That order differs from the current virtual run, which records Reset → FC79 → FCFE. Since the host chooses which HCI command to issue next based on previous replies and chipset/transport state, the difference is a useful diagnostic fingerprint. It is not something the emulator can reorder; the controlled variable is which previous reply/profile caused the host to take this branch. The current internal Intel PacketLogger fixture has no vendor commands at all, so it cannot serve as a byte oracle for either legacy Broadcom command.

## Local `bluetoothd` control-flow analysis (macOS 26.7.4, x86_64 slice)

I extracted the `IOBluetoothFamily` fileset image from the local `BootKernelExtensions.kc` for inspection, and separately disassembled the x86_64 slice of `/usr/sbin/bluetoothd`. The Kext image does not contain the FCFE/UHE callback strings or the `_BCM_ReadFWInfoParser` signature. Those strings and code are in `bluetoothd`; its embedded build paths identify Apple's private `MobileBluetooth/Stack/vsc/bcm/bcm_vsc.c` and `Stack/corestack/hci/hciapi.c`. This locates the parser more accurately than the earlier assumption that it was in `IOBluetoothFamily.kext`. The extracted Apple binary is local-only and is not included in this repository.

In the x86_64 slice, the FCFE response parser starts at VA `0x100191E9B`, the UHE callback at `0x100172396`, and `_BCM_ReadFWInfo` at `0x1001BEF75` (addresses are specific to this extracted OS build and slice). The disassembly gives the following specific behavior for `initVSCmdReadFWInfoCurrentUHEModeCB`:

1. A nonzero callback status takes the failure/logging path (`VSC Read FW Info For Read UHE Mode failed`) and exits through the generic callback path.
2. With success status, the first parsed response byte must equal `0x04`; otherwise it logs `wrong infoType` with that byte.
3. It then requires a readable `ByteStream` byte. The cursor must be before the stream length and the stream must be in read mode; the code advances the cursor by one.
4. It compares that byte with `0x02`. Equality takes the normal completion path (status remains success); other values enter the `Bluetooth Controller in UHE mode` log/error path, which uses internal status `0x277` (decimal 631).

The adjacent `_BCM_ReadFWInfoParser` consumes two bytes from its response stream and calls the callback with those two bytes plus the remaining stream. In particular, the callback’s first byte argument is checked against selector `0x04`, while the second argument is not read in this callback. Thus the local callback requires a third byte in that parsed stream. The callback does not use its second byte argument in the inspected code. This is stronger evidence than the guessed public `Hbb` interpretation, but it does **not** prove which exact wire-level return format the USB transport passes into that parser: the event envelope, status stripping, and stream construction are separate layers. A structurally plausible experimental event is therefore not yet an authoritative FCFE response.

### Correlation with the 2026-12-14 18:31 run

The captured USB/IP exchange contains FCFE selector `04` and returns `00 04 00 02`, then receives a successful USB completion. `bluetoothd` sends standard `HCI_Read_Local_Version_Information` (`0x1001`) about 3 ms later and the emulator returns a Command Complete with status zero and the expected 9 return parameters. The daemon logs `OI_HCICMD_ReadLocalVersionInformation failed: STATUS 408` roughly 15 ms after that `0x1001` transaction. Therefore that status line is temporally associated with the standard `0x1001` callback, not proof that FCFE parsing asserted. It is not the same as a USB/IP transport error: the command and successful response are both present in the trace.

In this earlier run the daemon logged `SetEventMask returned STATUS 46 (status=628)`, but the server trace contained no `0x0C01` request. The generic `0x1002` response omitted that command's support bit. Public OI headers name status 628 `OI_HCI_UNSUPPORTED_COMMAND`, so this was a plausible explanation for the missing classic Set Event Mask submission. It did not explain outer status 46. The subsequent run now confirms `0x0C01` and `0x0C63` reach the server; see “Live result after advertising the classic Event Mask commands” for the new failure at LE Set Event Mask. The old run also logs a nearby `secd` communication failure; its relation, if any, is unproven.

Preserve FCFE `00 04 00 02` in the local internal-name test profile and continue tracking the nonfatal `0x1001` status 408. The generic bitmap correction for classic `0x0C01` and `0x0C63` was later confirmed by a live run. The current outstanding `status=628` occurs at `OI_HCICMD_LE_SetEventMask`; the emulator now advertises the implemented `0x2001` command as well, and the next fixed-setup run must verify that it reaches USB/IP.

### Older public transport code and isochronous setup

The downloaded [AppleBluetooth/IOBluetoothFamily reference](https://github.com/AppleBluetooth/IOBluetoothFamily) is a partial macOS 10.15.7 decompilation, not source for this host build. Its USB transport initializes interrupt-IN and bulk-IN reads during initial bring-up; its isochronous SCO read setup is in a separate later method. That is useful historical evidence against assuming SCO isochronous I/O necessarily precedes the first HCI commands. It cannot establish the exact macOS 26.7.4 path, nor should its source be copied into this project: its repository README warns it is incomplete and unsuitable for commercial use.

The matching public KDK is not locally installed. Apple's matching KDK downloads are distributed through the Apple Developer downloads portal and are build-specific; the local Intel host's `kmutil emit-macho` does not support extracting the fileset. The current Kext was still available as a fileset entry in the local Boot KC and was extracted to a temporary path for read-only inspection. No public Kext/KDK download should be substituted for the exact build and then represented as matching evidence.

The more recent [BrcmPatchRAM PR #39](https://github.com/acidanthera/BrcmPatchRAM/pull/39) adds an important limitation: it reports that ordinary Broadcom chips reject Apple's internal-only UHE query, and that BrcmPatchRAM patches the error handling so initialization can proceed. Thus, even a genuine Broadcom reply may be an error response that Apple's unmodified internal-controller path does not tolerate. This is why a successful generic `Command Complete` with guessed data is not a sound substitute for a captured response or for the external-dongle path.

## Broader public traces: useful boundaries, not FC79/FCFE fixtures

- [AsahiLinux/docs issue #85](https://github.com/AsahiLinux/docs/issues/85) contains command/response bytes for several Apple/Broadcom vendor opcodes (including `0xFCE2`, `0xFD1C`, `0xFDF2`, and `0xFDE9`) and observations about later Continuity/AWDL and A2DP-related activity. It contains no `FC79` or `FCFE` entries. The trace is from an M1-era Broadcom controller and mixes initialization with later operating states; it is not a response fixture for the built-in Intel USB controller. Some command payloads carry addresses or opaque tokens, so this project records the scope and opcode families only, not those identifying or opaque payloads.
- [The Apple N1 controller analysis](https://almamatertech.com/notes/n1-1-meet-n1/) documents a different modern path: `bluetoothd` sends Apple-specific `FC06`, `FF0B`, and `FE44` before Reset, then identifies the controller as Apple (`0x004C`) and enables a feature based on controller capability. This is valuable evidence that startup is transport/chipset-specific, but N1 is not USB-HCI and those commands must not be added to the USB emulator's Intel or Broadcom profile.
- Linux [`btbcm.c`](https://github.com/torvalds/linux/blob/master/drivers/bluetooth/btbcm.c#L2266-L2293) confirms FC79 is sent parameterless and that the response must contain seven return parameters; Linux reads the chip ID from the first data byte after status. That validates the response shape only. It does not validate our compatibility fixture's chip ID or remaining fields.

Implementation decision: keep `FC79`/`FCFE` responses in the explicitly local test profile, and do not add Apple Silicon or unrelated Broadcom commands to the Intel profile. The public sources add useful command names, sequence comparisons, and response-shape constraints, but still provide no verified FCFE success bytes and no exact FC79 payload for this machine.

## Relevant GitHub findings

- [OpenIntelWireless/IntelBluetoothFirmware issue #513](https://github.com/OpenIntelWireless/IntelBluetoothFirmware/issues/513) documents a Tahoe Intel USB controller that enumerates and loads firmware but `bluetoothd` repeatedly fails in `GetProductAndVendorID`; reports describe clearing stale `bluetoothExternalDongleFailed` and `bluetoothInternalControllerInfo` NVRAM data as the effective fix. That is relevant evidence that controller selection/NVRAM policy can fail before or around transport initialization. It does not specify HCI vendor response payloads and does not establish that changing NVRAM is appropriate for this virtual-device experiment.
- [Acidanthera/BrcmPatchRAM pull request #39](https://github.com/acidanthera/BrcmPatchRAM/pull/39) records reverse-engineering of product-string classification, `FC79` chipset detection, and the Apple-only UHE VSC path. It strongly supports testing identity/classification separately from HCI byte responses.
- [AppleBluetooth/IntelBluetoothFamily](https://github.com/AppleBluetooth/IntelBluetoothFamily) describes dedicated Intel host-controller USB transports built on Apple's Bluetooth-family classes. This supports keeping Intel initialization distinct from a Broadcom identity/VSC path; it is a kernel-extension approach, not an App Store-safe userspace recipe.
- [Linux `btbcm.c`](https://github.com/torvalds/linux/blob/master/drivers/bluetooth/btbcm.c) is useful for Broadcom VSC response lengths and field offsets, but does not document Apple's FCFE “UHE/current mode” response.

## Current evidence and next data dependency

The product-name A/B and the internal-name capture-first run have already been performed. The exact internal product name repeats `BTDeviceOpen` and Reset, then enters a VSC path (`FC79`, `FCFE`) that is absent from the physical Intel capture. The nonmatching-name tests did not provide a successful Intel attach. Keep the known setup and HCI profile fixed; further VID/PID or descriptor permutations cannot reveal missing FCFE bytes.

The next evidence is a fixed-setup live run with the parser-derived candidate `VCOM_BROADCOM_FCFE_RET_HEX=00:04:00:02`, or a raw `FCFE` Command Complete capture from a real Broadcom USB controller. Keep it explicitly experimental until the daemon advances to another HCI request and remains attached; the host's built-in Intel trace contains no FCFE and is not a byte oracle. Even if this candidate passes this callback, it does not prove that the bytes match real firmware or that the full controller initializes.

## 2026-12-14: replies for the fixed internal-product-name path

The live run attached and opened the virtual device, returned HCI Reset, and then received FC79 while using the Intel HCI response profile. That profile correctly rejected FC79 because the physical Intel capture contains no such command; however, the exact product name selects Apple's separate internal-controller VSC path. The virtual test therefore needs a narrowly scoped compatibility mode for FC79/FCFE while keeping the USB identity, descriptor bytes, timing, and all standard Intel replies fixed.

The local `/usr/sbin/bluetoothd` disassembly identifies the FCFE callback as `initVSCmdReadFWInfoCurrentUHEModeCB` in `MobileBluetooth/Stack/corestack/hci/hciapi.c`. Its source assertion at line 1825 is `ByteStream_NumReadBytesAvail(*pBs) >= 1`. `_BCM_ReadFWInfoParser` consumes the first two return-stream bytes before invoking the callback; the callback checks the first as info type `0x04`, ignores the second, and consumes one remaining byte. The actual branch is: byte `0x02` => common callback completion with status 0; any other byte => log `Bluetooth Controller in UHE mode`, then callback status `0x277`. Thus the prior synthetic `00 04 00 00` reached the error branch because its final byte was zero. The parser-derived success candidate is `00 04 00 02`, but its middle byte remains unknown and the result is not a hardware capture. This still does not establish the complete authoritative response layout.

The HCI handler now has a dedicated local-only `SetInternalNameVSCProfile` switched on only with the exact internal product-name test option. It returns a structurally valid FC79 response (status plus the six documented fields; chip ID 63 is the Linux BCM20702A1 compatibility fixture) and an FCFE selector-04 candidate with return parameters `00 04 00 00`. The 16:47 run tried `00 00 00` after status and logged `wrong infoType 0x00000000 (status=65535)`. The 17:01 rerun sent `00 04 00 00`; the wrong-infoType message disappeared, but `bluetoothd` logged `Bluetooth Controller in UHE mode (status=65535)` and `HCI initialization failed`. No later USB/IP HCI command was seen. Thus selector echo `04` addresses the earlier parser diagnostic, but the response is still not accepted as a non-UHE mode result. These are test candidates, not a byte-for-byte capture from the Intel radio or a verified Broadcom dongle. Normal Intel-only mode continues to reject these unobserved Broadcom VSCs, and generic/default USB and HCI behavior is unchanged.

### FCFE response matrix: 2026-12-14 20:17–20:22

The saved five-case matrix is indexed at
`.mac-toolchain/bluetooth-adoption-matrix/fcfe-response-matrix-20261214-201735/index.tsv`.
Every case completed its runner lifecycle (exit status 0); that status is not
an HCI attach result. Across the cases, `BTDeviceOpen` was attributed to the
virtual location `0x81100000` three or four times while capture was active.
Thus this matrix began after discovery/open; its decisive differences are in
the HCI initialization branch, not whether macOS noticed the USB candidate.


- **FCFE return parameters** `01` · **Virtual HCI sequence after FCFE** no `0x1001`; retries Reset → FC79 → FCFE · **Daemon result during the virtual capture** HCI initialization failed; UHE callback failed with a non-success status
- **FCFE return parameters** `00 04 00 00` · **Virtual HCI sequence after FCFE** no `0x1001`; retries Reset → FC79 → FCFE · **Daemon result during the virtual capture** `Bluetooth Controller in UHE mode`, then initialization failed
- **FCFE return parameters** `00 04 00 01` · **Virtual HCI sequence after FCFE** no `0x1001`; retries the same VSC sequence · **Daemon result during the virtual capture** `Bluetooth Controller in UHE mode`, then initialization failed
- **FCFE return parameters** `00 04 00 02` · **Virtual HCI sequence after FCFE** proceeds to `0x1001`, `0x1002`, `0x1009`, `0x1003`, `0x1004`, `0x2003`; retries this extended sequence · **Daemon result during the virtual capture** `ReadLocalVersionInformation` reports status 408 but explicitly continues; `SetEventMask` reports status 46, then initialization fails. No `0x0C01` request was observed at USB/IP.
- **FCFE return parameters** `00 04 01 02` · **Virtual HCI sequence after FCFE** same progression as `00 04 00 02` · **Daemon result during the virtual capture** same status-408/46 and initialization-failed sequence


The two `...02` cases are the first candidates in this matrix to pass the
UHE-mode branch and reach standard HCI reads. The middle byte variation did
not alter the observed branch. These bytes remain parser-derived experiments,
not confirmed Broadcom firmware replies. Status 408 is not the terminal
failure in the captured flow because the daemon says it continues. The later
SetEventMask status 46 is a host-side failure, not an HCI response: the old
`0x1002` bitmap omitted `0x0C01` and the USB/IP trace saw no Set Event Mask
request. The matching inner status 628 makes the missing support bit the
leading cause. The emulator now advertises the implemented bit; a new run must
confirm whether the request is sent and the status 46 disappears.

The reports previously counted `Stack initialization complete` across the
whole daemon log. In cases that later recovered the physical Intel controller,
that global marker could describe the physical controller, not the virtual
attempt. The runner now separates daemon outcomes inside the capture interval
from records after capture release. A “stack initialization complete” marker
is only attach evidence when it is correlated to the virtual location and the
same lifecycle window; it must not override a virtual `HCI initialization
failed` record.

The 17:01 follow-up kept the previously successful `BTDeviceOpen` setup fixed and enabled this compatibility path through the internal product-name option. It returned FC79 and FCFE but did not advance to another recorded HCI command. The daemon's UHE/failure timestamps precede the server's first recorded Reset, so use this run only to say that the HCI events were emitted by the server and that initialization failed; do not infer that the FCFE candidate alone caused the failure. If another vendor opcode appears in a future capture, add it only after preserving exact request/reply bytes.

## Implementation decision: vendor replies are profile-scoped and evidence-labeled

The emulator now keeps the physical Intel replay separate from the Broadcom
VSC branch selected by the internal-product-name experiment. In the Intel-only
profile, `FC79` and `FCFE` return the HCI Unknown Command status (`0x01`),
matching the fact that neither command was present in the saved Intel startup
capture. In the Broadcom test profile, `FC79` retains a seven-byte
return-parameter fixture because Linux `btbcm.c` establishes that response
shape; its chip byte and remaining data are still a synthetic BCM20702-family
fixture, not values captured from this Mac. The optional
`VCOM_BROADCOM_FC79_RET_HEX` override is the route for trying another
chip-specific return list.

For selector-04 `FCFE`, the generic profile still returns Unknown HCI Command.
The exact internal-product-name diagnostic profile now defaults to candidate
`00 04 00 02`, because this was the only tested reply that advanced to
`HCI_Read_Local_Version_Information`. This is a local parser-progress fixture,
not an asserted Broadcom firmware truth: the test also logged status 408 for
the version callback, then SetEventMask status 46 without a corresponding
`0x0C01` reaching USB/IP, and ultimately failed initialization. A
`VCOM_BROADCOM_FCFE_RET_HEX` override remains available for controlled A/B
experiments; record any override with its case and logs.

The supplied Google text's FCFE-as-“BFC Read Scan Enable” identification is
not supported: the Black Hat table maps FCFE to the local-firmware-info
handler, and separately lists BFC Read Scan Enable as FD01. Likewise, Linux
source establishes only FC79's seven-byte result size and chip-ID offset; it
does not establish the proposed target/build/patch field names as universally
correct. The reported `96 FE FF FF 00 00` value is from a different Mac's
BCM4364B3, so it remains a comparison sample, not the right answer for this
iMac's Intel `8087:0032` controller.

No tests were run for this documentation/expected-output update. Existing
FCFE unit expectations were changed to describe the new conservative default.

## Additional public PacketLogger capture: BCM4364B0, macOS 10.15.6

The public [PacketLoggerBluetoothTraceFile gist](https://gist.github.com/swidnikk/c4c280b04d1c09925c9e71b5ea6e85b0)
is a useful additional sequence reference. Its header identifies a built-in
Broadcom 4364B0 (`05AC:007B`) on a MacBookPro15,2, macOS 10.15.6, with UART
transport. Immediately after Reset, the decoded trace shows FCFE, FC79, FDD3,
FDD2, FDD3, then standard reads; later FCFE is issued after LE operations
return `Command Disallowed`, and the host logs “Not in UHE Mode -- continue”.
This establishes that this particular Apple Broadcom path accepts a
Command Complete event for FCFE and continues through initialization. It does
not expose the event's raw return parameters, the FCFE command payload, or a
byte-exact FDDx sequence, and it is an internal UART controller on an older
macOS release rather than a USB dongle or this iMac's Intel device. It cannot
justify changing our emulator's FCFE success bytes.

The decoded startup order in that capture is more specific than the other
public trace: Reset → FCFE → FC79 → FDD3 → FDD2 → FDD3 → Read Buffer Size →
LE Read Buffer Size → Read Local Supported Features → LE Read Local Supported
Features → Read BD_ADDR → Read Local Version. After `bluetoothd` registers, it
re-reads version/address, issues FC36, and configures classic/LE state. This is
useful as a Broadcom-internal reference ordering only. PacketLogger's text
rendering labels the vendor events but hides raw command and return parameters,
so it cannot be replayed byte-for-byte from this gist.

The raw `.snoop` mentioned in Omarchy issue #10119 is offered in the context
of a 60-second A2DP run that the author explicitly says contains no HCI
commands (only ACL data and completed-packet events). It is therefore not a
promising source for the FCFE initialization response. The issue's separately
reported FC79 value remains a cross-chip BCM4364B3 comparison, not a local
Intel reference.

### Additional result-parser evidence from the local Kext

The extracted Kext does contain a generic HCI event/result parser, even though it does not contain the MobileBluetooth UHE callback. In `_ParseHCIEvent`, event `0x0E` (Command Complete) is length-checked, the opcode is read from the event header, and the remaining return-parameter bytes are passed to `_DecodeHCICommandResult`. That dispatcher routes OGF `0x3F` to `_ParseVendorSpecificCommand`. This confirms there are two parser layers to account for: the Kext's HCI-result decoder and `bluetoothd`'s OI/MobileBluetooth callback.

The local Kext's vendor parser has these relevant branches:

- OCF `0x79` (`FC79`) calls `_UnpackData` with format `bbbWW` (seven bytes total, including the status byte in this parser's result view). This independently matches Linux `btbcm.c`'s seven-return-parameter requirement. It validates structure/length, not the chip-specific field values.
- OCF `0xFE` (`FCFE`) selects a parser using a byte at offset `+2` in the Kext parser's result buffer. For selector/type `0x04`, it uses format `bbbW` and reports a six-byte decoded result size. Other type values take distinct paths or the generic error path. This establishes that the Kext has a typed FCFE result parser and that its `0x04` branch expects a wider shape than a lone mode byte in its own view.
- Standard OGF `0x04`, OCF `0x01` (`Read Local Version Information`) is decoded with format `bbHbHH`, which is nine bytes in the Kext's view. The observed response is status plus the eight standard version fields, also nine bytes total.

Do **not** copy `bbbW` into an HCI response without resolving how the Kext's offset `+2` maps to the bytes `bluetoothd`'s callback receives. In the 18:31 wire trace, return parameters are `00 04 00 02`; the daemon proceeds to `0x1001`, but the Kext parser's typed FCFE branch may see an additional framing/status convention or may reject/transform the result. The current artifacts do not correlate the Kext parser's internal decoded result with the OI callback arguments. This is the remaining cross-layer ambiguity, not permission to append guessed bytes to the default reply.

For reproducibility, the local functions are `_ParseHCIEvent` (`0xffffff800251b788`), `_DecodeHCICommandResult` (`0xffffff800251c4a6`), `_ParseInformationalGroupCommand` (`0xffffff800251cda4`), and `_ParseVendorSpecificCommand` (`0xffffff800251d264`) in this extracted x86_64 fileset. These addresses belong to the current local image and are not stable across macOS builds. Only the analysis is in this repo; the extracted binary remains under `/private/tmp`.

### Callback-side state gates and Read Local Version handling

Additional disassembly ties two nearby log messages to guarded internal command submissions:

- The `SetEventMask` routine reads a byte from controller state, masks its low bit, and only takes its first send path when the masked value is `0x04`. A second path is gated on the byte being at least `0x06`. The routine calls the internal command scheduler with ID `0x36`; when that returns nonzero it logs `OI_HCICMD_SetEventMask returned`. This is consistent with the 18:31 run's log occurring without a USB/IP `0x0C01` request: the failure can occur in the local state gate/scheduler before an HCI packet is emitted. It does not reveal what state value the virtual attach had, so it remains a diagnostic lead, not a proven cause.
- `initCmdReadLocalVersionCB` has an error-status path that logs `Read Local Version failed`. On success, the callback sets a feature bit when its first version byte is at least `0x02`, copies a 16-bit field at offset 2, a byte at offset 4, and a 16-bit field at offset 8 into controller state. The offsets are consistent with an aligned internal structure, but the complete producer/consumer layout is not yet proven. The function itself does not show a vendor-ID comparison in this callback.

The 18:31 `0x1001` event has the correct standard Command Complete envelope and nine return parameters. The Kext parser's `bbHbHH` path also expects nine bytes in its result view. That removes a simple packet-length mismatch as the leading explanation for `STATUS 408`, but it does not prove the event was delivered to this exact callback or that all internal state was populated. A public Open Interface status header maps `408` to `OI_STATUS_INVALID_STATE`; treat this as the likely mapping for this embedded stack, not a confirmed mapping for Apple's exact build. An independent Tahoe 26.7.3 trace from an Intel USB controller logs this same status with “but we move forward”, then reports further command/feature reads and “Stack initialization complete”. This demonstrates that `408` alone is not necessarily fatal. Sources: [Open Interface status enum in BTstack](https://github.com/bluekitchen/btstack/blob/master/3rd-party/bluedroid/decoder/include/oi_status.h#L88-L96), [independent macOS Intel-controller trace](https://github.com/retropineaple/ForbiddenItlwm/issues/138) (external corroboration, not a matching run on this host).

#### Exact state-gate control flow (x86_64 `bluetoothd` slice)

The guarded routine is at `0x1001711E4` in the extracted build. Its RIP-relative
load resolves to `0x100B53088`, then it reads the byte at `+8` (`0x100B53090`):

```text
state = *(uint8_t *)0x100B53090
if ((state & 0xFE) == 0x04) submit scheduler ID 0x36
else if (state >= 0x06)   submit scheduler ID 0x36
else                      take a separate tail-call path
```

Both send branches pass the same command-scheduler ID `0x36`. A nonzero return
from that scheduler is what reaches the `OI_HCICMD_SetEventMask returned` log
path. The comparison therefore proves there is a state/scheduler gate before
the HCI command is submitted; it does not prove whether the virtual run failed
the state comparison or whether the scheduler rejected the operation. The
disassembly contains no USB endpoint operation in this routine itself.

The scheduler ID mapping can be checked against the local command-descriptor
table rather than inferred from the log label. The descriptor lookup at
`0x1001C2E46` computes `base + commandID * 24`; the table base in this slice is
`0x100B1C230`. Entry `base + 0x36 * 24 = 0x100B1C740` begins with bytes
`0E 00 01 0C ...`; the opcode field at bytes 2–3 is `0x0C01` (Set Event
Mask). The record's other fields are not decoded here. This confirms scheduler
ID `0x36` maps to the HCI command whose USB/IP submit is absent in the reported
run. The table entry proves the command mapping, but does not tell us why the
scheduler returned nonzero or which `state` byte value was present at runtime.

The same calculation for ID `0x7E` lands at `0x100B1CE00`, whose opcode field
is `0x0C63` (Set Event Mask Page 2). This confirms the neighboring state gate
is for the standard Page 2 command as well. It is still a scheduler request,
not evidence that either command reached the USB transport in this run.

Nearby initializer code at `0x100171304` reads the same state byte and only
attempts scheduler ID `0x7E` when `state >= 0x0C`; that path logs
`OI_HCICMD_SetEventMaskPage2 returned` on a nonzero scheduler result. This is
consistent with an ordered controller-initialization state machine. The byte
is part of an unnamed global structure in this stripped binary, not a public
API or documented enum. A separate initialization/reset routine at
`0x10015D244` clears a 16-byte region beginning at `0x100B53088`, which
includes the byte read by these gates. Since no runtime memory snapshot was
captured during the virtual attach, the state value and the transition that
should advance it remain unknown. Do not set or spoof this byte in the USB
emulator: it is private `bluetoothd` memory, not a controller response field.

The version callback's success branch checks only that the HCI-version byte is
at least `0x02` before copying several returned fields into controller state.
It does not visibly compare the manufacturer ID in that branch. The observed
generic response (`00 0C 00 07 0C 0F 00 00 07`) satisfies that visible version
threshold and the standard nine-byte layout. The likely
`OI_STATUS_INVALID_STATE` mapping means the callback or related transition
reported an invalid internal state; the comparison run shows this may be
nonfatal. The callback's state write is now located, but the exact source of
that status and event-to-ByteStream framing remain untraced. The productive next capture must preserve
the same wall-clock ordering across USB/IP and `bluetoothd`, and include the
full `0x1001` event bytes plus the first subsequent command. Do not change the
emulator's `0x1001` payload based only on this status number.

#### State byte provenance from the `0x1001` callback

The callback writes the byte consumed by the `SetEventMask` gate: its RIP-
relative base resolves to `0x100B53088`, and the `movb 0x4(%r14), %al` followed
by `movb %al, 0x8(%rcx)` stores callback-buffer byte `+4` at state offset `+8`
(`0x100B53090`). Under the usual HCI Read Local Version return-parameter
layout, byte `+4` is `LMP_Version`. For the recorded virtual reply
`00 0C 00 07 0C 0F 00 00 07`, that would write `0x0C`; `0x0C >= 0x06`, so the
second `SetEventMask` send branch would be eligible. This makes “state too low”
an unlikely explanation for that particular reply if the callback receives
the return-parameter bytes in the assumed alignment. The disassembly does not
prove that alignment at the HCI-event-to-ByteStream boundary, so retain that
qualification.

With that condition met, a source comparison found a likely reason for the
pre-submit failure: the virtual `0x1002` response omitted the Supported
Commands bit for `0x0C01`, even though the emulator implements it. The daemon's
`status=628` annotation matches the OI `HCI_UNSUPPORTED_COMMAND` value. The
outer returned status `46` remains unmapped, and binary inspection alone does
not prove that 628 came directly from this bitmap check. No emulated
`SetEventMask` Command Complete can explain the old trace because the host did
not send that command. The source now advertises `0x0C01` (and the implemented
`0x0C63`) in the bitmap; a new fixed-setup capture is needed to confirm that
the command reaches USB/IP and to see what the outer status becomes. New
verbose server logs and matrix reports expose the advertised event-mask bits,
so the next report can verify the intended `0x1002` payload without dumping
unrelated controller fields.

#### Live result after advertising the classic Event Mask commands

The next current-source run (`...internal-product-string-generic-hci...`,
logs under `generic-cafe-auto-enumeration-internal-product-string-generic-hci-capture-first-restart-hold-20s.oyyuyl7k`)
confirms the classic bitmap fix worked: `hci_supported_command_observation`
reported `set_event_mask=true` and `set_event_mask_page2=true`; USB/IP saw
`0x0C01` with mask `FF FF FF FF FF FF FF 3F` and `0x0C63` with
`00 00 00 00 00 00 00 00`. The failure moved forward to
`OI_HCICMD_LE_SetEventMask returned STATUS 46 (status=628)`. The three
observed command sequences contain `0x2003` (LE Read Local Supported Features)
but no `0x2001` (LE Set Event Mask), and each attempt then logs HCI
initialization failure. The later `Stack initialization complete` belongs to
the post-capture physical-controller recovery window, not the virtual attach.

This gives a tighter source-level diagnosis than the previous classic-mask
hypothesis: the generic `0x1002` Supported Commands bitmap had omitted the LE
Set Event Mask capability at octet 25, bit 0. The emulator already implements
`0x2001` and returns a Command Complete, but the host can reject it before USB
submission when the capability bit is clear. The Bluetooth Core's
[Supported Commands table](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core-60/out/en/host-controller-interface/host-controller-interface-functional-specification.html)
places HCI_LE_Set_Event_Mask at octet 25, bit 0. The emulator now advertises
that bit and its verbose observation reports all three relevant mask bits.
The focused unit tests pass. The follow-up live run confirmed
`le_set_event_mask=true`; USB/IP saw `0x2001` after `0x2003`, with LE event-mask
parameters `7F FA 86 3F FF F3 0B 00`. The former LE Set Event Mask
`STATUS 46` / `status=628` diagnostic disappeared. Initialization proceeded
to the next unsupported command, `OI_HCICMD_WriteSimplePairingMode
(status=628)`, and no `0x0C56` submit appeared. This is the HCI Write Simple
Pairing Mode command, already implemented in the emulator but absent from its
generic Supported Commands bitmap. AOSP's [HCI command-bit definitions](https://android.googlesource.com/platform/system/bt/%2B/d9649ce9570634e5af858c361f6985f90beb8098/stack/include/hcidefs.h)
place it at octet 17, bit 6. The emulator now advertises that bit, and its
focused report logs the value. Next live run: confirm `write_simple_pairing_mode=true`,
check that `0x0C56` reaches USB/IP, and record whichever command or error comes
next. The matrix still reports the virtual device is not shown as owned by
`bluetoothd` in its IORegistry snapshots and that the internal controller
remained selected; USB/IP command attribution therefore remains correlated
with, not proven by, the daemon's `BTDeviceOpen` records.

The public [BTstack OI status header](https://github.com/bluekitchen/btstack/blob/master/3rd-party/bluedroid/decoder/include/oi_status.h)
is useful for separating namespaces: it assigns `OI_STATUS_INVALID_STATE` to
408, `OI_HCI_DEVICE_NOT_INITIALIZED` to 627, and
`OI_HCI_UNSUPPORTED_COMMAND` to 628, while HCI protocol error `0x2E` maps to
OI value 746. Thus the inner `status=628` is consistent with the controller
support bit being absent, whereas outer `STATUS 46` is not the Bluetooth HCI
status byte `0x2E`. The public header does not identify 46 as a named OI
status, so its exact meaning on Apple's private build remains unknown. The
Set Event Mask bit is octet 5 bit 6; the page-2 bit is octet 22 bit 2, as
defined in AOSP's [HCI supported-command constants](https://android.googlesource.com/platform/system/bt/%2B/8372aa5fa535ee4f09c09981b6125b54ace31fe2/stack/include/hcidefs.h#1892).
An independent [IntelBluetoothFirmware issue trace](https://github.com/retropineaple/ForbiddenItlwm/issues/138)
also shows `ReadLocalVersionInformation ... STATUS 408, but we move forward`
followed by feature reads and `Stack initialization complete` on a real Intel
controller; that corroborates 408 being nonterminal in at least one path, not
the cause of this virtual run's 46.

#### Generic OI command dispatcher path

The call target used by the state-gated routines, `0x100173498`, is a shared
command dispatcher (LLDB disassembly started at the exact entry; linear
`otool` output begins one byte earlier and misdecodes its first instruction).
It checks global stack state, resolves command IDs through the descriptor table,
validates descriptor metadata and a support bitmap, and then passes a
constructed command record to the HCI command queue. The dispatcher has an
explicit small-ID exception for IDs `0x36` and `0x37`, so `0x36` is not excluded
by its general high-ID allow-list. The record's descriptor maps ID `0x36` to
`0x0C01` as documented above.

The queue path is separate from the USB transport. Its enqueue routine stores
the command in a ring buffer and may synchronously invoke the queue pump when
its ready flags are set. The pump checks command-credit/queue state, expected
event bookkeeping, dark-sleep state, and transport callbacks; only later does
it call the internal `OI_HCIIfc_SendHciCommand` path. `0x0C01` is explicitly
among the commands that bypass the `isDarkSlept` rejection. These code paths
explain how the public initializer can receive a nonzero return without an
observed USB/IP submit, but they do not prove which check produced this run's
status `46`; the readiness globals and queue state were not captured at runtime.

I also checked the concrete metadata/return paths for ID `0x36`. Its local
24-byte descriptor at `0x100B1C740` is
`0E 00 01 0C 40 05 08 00 95 FD 92 00 00 00 90 00 00 00 00 00 00 00 00 00`;
the `+0x10` selector is zero, so the dispatcher calls
`genericCommandFormatter` at `0x10017A544`. The visible formatter returns
success, `0x68` on allocation failure, or `0x267` for an unknown parameter
type; the dispatcher has other explicit errors (`0x67`, `0x268`, `0x273`,
`0x274`, `0x28F`), and the queue has explicit `0x263` (full) and `0xE7C`
(dark-sleep) returns. None of those visible constants is decimal `46` (`0x2E`).
That makes a simple literal guard in the inspected wrapper less likely. It
does not exclude a dynamic lower-layer return, a different status domain, or
the possibility that the runtime log value came through another call path.
The current disassembly therefore still cannot attribute `46` to a specific
condition.

#### Disambiguating decimal 46 from the `0x2E` log category

One easy source of confusion in this area is that the same binary also uses
the literal `0x2E` (decimal 46) as a **logging category selector**. For
example, the `SetEventMask` caller checks logging enablement with
`(2, 0x2E)` before emitting its message, and passes `0x2E` to the logger
object lookup. The queue enqueue/pump and several other Bluetooth stack
functions do the same. Those occurrences are not return statuses and say
nothing about an HCI response.

The `SetEventMask` error value is separately carried in `EAX` from dispatcher
`0x100173498`, copied to `EBX`, and supplied to the `%!` status-formatting
path for `OI_HCICMD_SetEventMask returned %!`. So if the captured log's
`STATUS 46` is that formatted value, it is a real nonzero dispatcher result;
the nearby `0x2E` category constant is only coincidental. The matching
`status=628` annotation matches `OI_HCI_UNSUPPORTED_COMMAND`. The old
`0x1002` reply also omitted the Set Event Mask support bit, so a supported-bit
rejection is a specific candidate for that inner status. It is not yet a
proven explanation for outer `STATUS 46`, especially because visible formatter
and queue errors do not include decimal 46.

The call chain narrows what can be asserted about that result:

- The formatter `0x10017A544` returns its own result to the dispatcher. Its
  visible explicit errors are not decimal 46.
- On successful formatting, the dispatcher calls queue enqueuer
  `0x10017F832`. That routine can return queue-full `0x263`, dark-sleep
  `0xE7C`, or propagate a nonzero result from expected-event insertion
  `0x100186ECD`; it returns zero when queued successfully.
- In the inspected `0x100186ECD` path, the visible capacity error is
  `0x25B`, otherwise the insertion returns zero. The queue pump's explicit
  transport/expected-event errors are also different constants.

None of these *visible* branches explains a returned `0x2E`. A dynamic error
from an untraced helper, another dispatcher path, or a mismatch between the
captured text and this exact log site remains possible. Therefore the next
useful artifact is the original unified-log record with its full message and
subsystem/category metadata (redact addresses), aligned with the USB/IP trace.
Do not treat every printed `46` as the same field, and do not invent a
SetEventMask reply: in the failing virtual trace, `0x0C01` never reached USB.

Apple's published
[`IOBluetoothHCIController::ConvertErrorCodeToString`](https://github.com/AppleBluetooth/IOBluetoothFamily/blob/main/IOBluetoothFamily/IOBluetoothFamily.cpp#L2387)
adds a useful, but not conclusive, status-domain clue. It has separate branches
for IOReturn and Bluetooth HCI error codes: decimal 46 means
`kIOReturnNoCompletion` in the IOReturn branch, while decimal 46 means
`kBluetoothHCIErrorChannelClassificationNotSupported` in the HCI branch.
The log's `STATUS 46` text alone does not tell us which branch applies, and
that public helper is not proof of the formatter used by this private
`bluetoothd` log site. Since `Set Event Mask` is not a channel-classification
command, the HCI-error interpretation is a poor semantic fit. The no-completion
interpretation is a lead to check against the actual dispatcher return and
transport callback, not a confirmed decoding.

The focused supported-command bitmap unit tests pass. A full package test run
was attempted, but sandbox networking prevents tests which bind a local TCP
listener (`operation not permitted`); this was an environment restriction, not
a Bluetooth assertion failure. The next live run must use the current build
and verify the transmitted `0x1002` support bit while correlating daemon logs
and USB/IP traffic. If that bit is true and the daemon still reports 628/46
without a `0x0C01` submit, the bitmap correction was insufficient and the
remaining target is the dispatcher/interface callback readiness boundary.

#### Exact `SetEventMask` input and formatter path

Recomputing the RIP-relative operands from the instruction bytes corrected an
earlier address transcription. In this `bluetoothd` image, the first
`SetEventMask` call at `0x1001711FF` passes callback `0x100172CBE` and a
variadic pointer to `0x100A74B21`. The second call at `0x100171276` passes a
pointer to `0x100A74B29`. Those addresses are derived from the instruction-end
RIP plus signed displacement, not from nearby byte-pattern matches.

The eight bytes at those actual addresses are:

```text
Set Event Mask:       FF FF FF FF FF FF FF 1F
Set Event Mask Page 2:FF FF FF FF FF FF FF 3F
```

This static-data result differs from the live built-in Intel captures in this
repository: the host sent `FF FF FF FF FF FF FF 3F` for `0x0C01` and
`00 00 00 02 00 00 00 00` for `0x0C63`. The captures also show successful
Command Complete events for both. The static initializer may belong to a
different state/path or be changed before transmission; the available evidence
does not resolve why. The emulator therefore stores and echoes the actual
eight-byte request state and does not hardcode either host mask.

The command descriptor for scheduler ID `0x36` specifies opcode `0x0C01` and
an eight-byte parameter length. Its format string begins with `e`; the `e`
case in formatter `0x10017A544` consumes the variadic pointer, dereferences
the pointed-to 64-bit value, and copies all eight bytes to the HCI command
buffer. So the examined formatter does not truncate the event mask to six
bytes. This eliminates a tempting but incorrect theory based on a different
six-byte formatter branch.

This establishes what the host would serialize **if** dispatch reaches the
transport. It still does not establish that the virtual run's callback took
the eligible state branch, that the descriptor support bit was set at
runtime, or that the enqueue/transport readiness checks passed. In the
reported failing run there is no USB/IP `0x0C01`, so the emulator has not yet
had an opportunity to answer with this command's `Command Complete`.

The next useful capture should now test the specific bitmap correction and
retain the same-time `OI_HCIExpEvQ` / `OI_HCIIfc_SendHciCommand` / transport
records. If the command reaches USB/IP, inspect its exact eight-byte event mask
and completion. If it still does not, the queue/transport records will tell us
whether the dispatcher has another support-state gate. Neither outcome is
addressed by inventing an old `0x0C01` response; the key new variable is that
the controller now truthfully advertises support for the implemented command.

#### Indirect HCI-interface send callback

The queue pump's last send step is not a direct USB call. At
`0x10017FD2A`, it calls wrapper `0x1001701E7` with packet type `1`, the queued
opcode, a pointer to the command buffer, and the payload length. The wrapper
stores those values in shared HCI state, evaluates a dark-sleep predicate, and
when sending is allowed calls `0x10014C13E` with `(packetType, opcode,
payloadLength)`. The wrapper at `0x10014C13E` loads a global interface-table
pointer from `0x100B1C1A0`, fetches the function pointer at byte offset
`+0x30`, and tail-calls it. The status returned by that runtime callback is
copied back through `0x1001701E7` to the queue pump. A nonzero value is logged
as `OI_HCIIfc_SendHciCommand failed` and enters the queue error path.

This gives a precise boundary for the missing `0x0C01` packet: if the observed
`SetEventMask returned 46` is from this synchronous queue-pump path, `46` may
be a return from the installed HCI-interface callback, before the USB/IP
client submits anything. The inspected daemon slice only shows the indirect
call; it does not identify the concrete callback implementation or prove
that the historical `46` came from this exact return. That requires runtime
correlation of the `OI_HCIIfc_SendHciCommand failed` log (including its
formatted status) with the same attempt's USB/IP trace and callback/transport
logs. Do not treat this as a controller response or change emulator reply
bytes based on it.

Static call-chain summary:

```text
SetEventMask initializer
  -> command dispatcher (ID 0x36 / opcode 0x0C01)
  -> queue enqueue / synchronous pump, if ready
  -> expected-event registration
  -> HCI send wrapper 0x1001701E7
  -> interface-table slot +0x30 via 0x10014C13E
  -> runtime-selected transport callback
  -> [USB submission, if callback reaches it]
```

The last two arrows are runtime-dependent. Disassembly alone cannot establish
whether the callback opens/sends through the virtual interface, rejects the
command because the transport is not ready, or belongs to a different
controller backend.

#### Meaning of the separate transport status 1205

The repository's earlier log set also contains
`OI_HCIIfc_SendHciCommand failed (status=1205)`. The Open Interface status
header used by the Bluetooth stack lineage defines `OI_HCITRANS_IO_ERROR =
1205` (“TRANSPORT: IO error”). This is a transport-layer error, not an HCI
status byte and not evidence that the controller returned a malformed
Command Complete. The same status appears in an unrelated macOS Bluetooth
re-enumeration report immediately before a queued vendor opcode fails, which
is consistent with the name but does not establish that the internal cause is
identical here. Treat this as a strong status-domain mapping, not proof of the
specific failing USB operation. References: [Open Interface status header in
BTstack](https://github.com/bluekitchen/btstack/blob/master/3rd-party/bluedroid/decoder/include/oi_status.h),
[AOSP copy of the status definition](https://android.googlesource.com/platform/system/bt/%2B/oreo-dev/embdrv/sbc/decoder/include/oi_status.h),
[macOS log example](https://github.com/dortania/bugtracker/issues/301).

### FCFE typed branches in the Kext parser


### FCE9 LE-meta response fixtures from a public Broadcom trace

The 2026-12-14 22:42 virtual attach reached stack initialization complete,
then the exact internal product-name path sent Broadcom vendor opcode `0xFCE9`
with subcommands `0x01`, `0x1E`, and `0x32`. Before this update, all three
received `Unknown HCI Command` and `bluetoothd` logged status 701 while
repeating LE advertising-matching setup.

The public [AsahiLinux issue #85](https://github.com/AsahiLinux/docs/issues/85)
includes PacketLogger-derived command/response examples from a Broadcom Mac
controller. The HCI Command Complete return parameters shown there are:


- **FCE9 subcommand** `0x01` · **Observed input shape** 5 bytes, subcommand plus four bytes · **Observed return parameters** `00 01` · **Interpretation** success, echoed subcommand
- **FCE9 subcommand** `0x1E` · **Observed input shape** 1 byte · **Observed return parameters** `00 1E 64 64` · **Interpretation** success, subcommand, two 0x64 thresholds
- **FCE9 subcommand** `0x32` · **Observed input shape** 54 bytes · **Observed return parameters** `11 32` · **Interpretation** Unsupported Feature or Parameter Value, echoed subcommand


The emulator now serves these observed shapes only when the internal-name
compatibility profile is enabled. The third response is intentionally the
observed unsupported-feature status, not fabricated success. Other subcommands
remain unsupported. These samples come from a different Broadcom controller
and macOS generation than the local Intel host, so the next live run must check
whether the 701 retry loop stops; this is a compatibility experiment, not proof
that the local Intel firmware emits identical answers. In particular, do not
extrapolate the opaque encrypted/rule payloads into a feature implementation.
