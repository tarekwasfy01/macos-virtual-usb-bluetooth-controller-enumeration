# Findings (updated 2026-12-25)

This is an evidence ledger, not a claim that macOS's private Bluetooth transport implementation is fully understood.

## Consolidated current state

The project is a USB/IP Bluetooth HCI emulator and a collection of local
macOS diagnostics. Its central experiment is whether the macOS Bluetooth stack
will open a virtual USB Bluetooth device attached to the UserHCI controller.
The latest measured result is a **successful live virtual-controller attach,
HCI initialization, HFP service-level connection, CVSD negotiation, and SCO
link setup** on the development iMac. The emulator's separate USB/IP Bulk
Serialization SCO path passes duplex synthetic audio. The live Mac did not
select that optional bulk mode and did not transfer HFP audio frames. Earlier
dated matrix observations below are retained as historical evidence; some
describe intermediate configurations that preceded the current measured path.

### Latest successful session (maintainer report, 2026-12-19)

The project maintainer reports that the virtual Bluetooth controller was
active in a live session and that emulated Bluetooth audio devices connected
to it. This advances the result beyond USB enumeration, `BTDeviceOpen`, and
HCI initialization: the controller was used for Bluetooth accessory/profile
connections. The specific run's sanitized `summary.json`, daemon log, and
USB/IP trace have not yet been added to the public repository, so this entry
is identified as a maintainer-reported result rather than a fully
artifact-reproducible matrix case.

The maintainer's earlier report establishes connected audio devices/profiles,
not necessarily audible playback or microphone capture. The December 25
run-correlated measurements now establish the live HFP/SCO control path but
show the macOS transport switching back before SCO endpoint creation. The
separate duplex bulk smoke establishes the software audio path without
establishing live `bluetoothd` audio. These results do not establish
stock-macOS support, cross-Mac compatibility, simultaneous controller
operation, or App Store distribution. Raw host traces remain local.

### December 25 measured update

See [AUDIO-MATRIX-2026-12-25.md](AUDIO-MATRIX-2026-12-25.md) for run IDs and
details. In brief: macOS imported and initialized the controller, completed
HFP signaling and CVSD negotiation, and established SCO handle `0x0042`.
Advertising Bulk Serialization and omitting idle SCO descriptors did not
change the host behavior: it chose interface 1 alt 2 then alt 0, with no SCO
endpoint/data. A separate localhost USB/IP Bulk Serialization smoke passed 80
packets / 2,400 samples at 440 Hz in each direction. Therefore the virtual
controller and HFP/SCO setup work; live host-routed HFP audio remains unproven.

A later Test Audio run in the standalone Bluetooth audio app opened the A2DP
output and HFP input. The server received 315 A2DP media packets; decoded PCM
measured about 440.6 Hz at -23.1 dBFS. The host then completed synchronous
SCO setup, but in the bulk-only run did not select interface 0 alt 1 or send
bulk SCO packets. The HFP input probe measured digital silence. This confirms
that the client audio stream triggered SCO setup in that run; the unresolved
boundary remains host selection of Bulk Serialization.

### Supporting evidence from earlier live runs

- The host's built-in Intel `8087:0032` controller is a USB device. The
  development capture helper can temporarily take exclusive ownership of it,
  allow a capture-first virtual-device test, then release it so macOS can
  re-enumerate the physical controller. `uhubctl` found no compatible
  switchable hub on this iMac; this matrix uses the capture helper, not USB
  port power switching.
- The four-profile run indexed at
  `.mac-toolchain/bluetooth-adoption-matrix/four-identity-matrix-20261216-185827/index.tsv`
  completed four cases sequentially. In every case the virtual USB device was
  configured, `BTDeviceOpen` was attributed to its virtual location, the
  during-capture IORegistry snapshot named `bluetoothd` as owner, HCI Reset
  was observed, and a `Stack initialization complete` marker appeared. No
  HCI-initialization-failed marker appeared. The per-case counts are in
  [`LIVE-TESTING.md`](LIVE-TESTING.md).
- The device-side USB/IP trace alone cannot identify its packet sender. The
  `BTDeviceOpen` location attribution and matching exclusive-owner snapshot
  corroborate that the virtual device was opened by `bluetoothd` during these
  runs. The report's stricter selection field still says
  `internal-path-selected`; `External Bluetooth dongle was not found` also
  remains. So the daemon opened the virtual candidate through an internal
  compatibility/fallback path, while normal third-party controller selection
  remains unproven.
- The four cases are not four different complete chip emulations. They use
  one shared Intel-reference USB descriptor/HCI response profile and vary the
  USB identity: generic `CAFE:4011`, Broadcom-family `0A5C:21E8`, ASUS `0B05:17CB`,
  and CSR-style `0A12:0001`. Identity changes alone do not provide each
  chipset's firmware or prove native macOS support.
- The physical Intel controller was present again in each recovered snapshot.
  Each orderly virtual-client shutdown was followed by one AppleUSBUserHCI
  exception, with none attributed to active traffic. Treat this as a teardown
  warning and verify built-in Bluetooth recovery after every live matrix.

### What remains unproven

- The test Mac is not a stock macOS baseline: `BlueToolFixup 2.7.3` and
  `IntelBluetoothFirmware 2.5.0` were loaded. Results do not establish
  App-Store-compatible deployment or behavior on another Mac.
- The reports contain `status_408` and `read_local_version_failed` markers
  despite the stack-init-complete markers. Some vendor-specific commands also
  returned non-success HCI statuses (`0xFD3C`, `0xFD47`, `0xFCE9`, among
  others). This path is not a clean, byte-accurate clone of Intel or Broadcom
  hardware.
- A2DP profile setup and CoreAudio output publication have been observed.
  Earlier runs captured SBC media and once decoded a clean 440 Hz tone, while
  another run decoded near-silence. In the 2026-12-16 run, macOS configured
  and opened the A2DP channel and listed the virtual headset as the default
  output, but the test gate skipped `afplay`; no AVDTP Start or media packets
  were produced. The probe now has a System Profiler fallback gate, but that
  change still needs a new live run.
- Live macOS microphone PCM over the virtual HFP/SCO link is not verified.
  The host did not create a SCO endpoint or submit audio transfers in the
  December 25 run.
- Bulk Serialization is implemented and its USB/IP SCO PCM path passed a
  local duplex smoke test. macOS did not select the optional bulk mode in the
  live attach, so that pass does not yet bridge Core Audio through
  `bluetoothd`.
- A `BTDeviceOpen`, HCI Reset, successful emulator self-test, or descriptor
  enumeration alone is not proof of persistent controller adoption. Keep
  USB enumeration, daemon ownership, HCI exchange, stack initialization,
  profile state, actual media/input payloads, and recovery as separate checks.

Raw per-run logs, key material, provisioning profiles, PacketLogger sessions,
physical addresses, machine paths, and host identifiers are intentionally
kept out of Git. The detailed run folders live under the ignored
`.mac-toolchain/` directory; only sanitized observations and fixtures belong
in this evidence ledger.

## 2026-12-15 22:58: Identity-only cases reach PoweredOn; native Broadcom topology still fails scan

The attached controller-profile matrix is recorded at
`.mac-toolchain/bluetooth-adoption-matrix/controller-profile-matrix-20261215-225858/index.tsv`.
With captured Intel interface descriptors, the internal product string, and
the Intel HCI response profile, each identity-only case (`CAFE:4011`,
`0A5C:21E8`, `0B05:17CB`, and `0A12:0001`) was configured, had a
`BTDeviceOpen` attributed to the virtual UserHCI location, and received 143–157
HCI commands. The first four daemon logs each contain `Stack initialization
complete`, `PoweredOn`, and `Bluetooth state changed: PoweredOn`; none contains
`HCI initialization failed`. This is evidence that the UserHCI USB/IP path can
carry a full startup exchange on this host.

The selection path matters: during the virtual runs, `bluetoothd` logged
`External Bluetooth dongle was not found`, set `gUseInternalController` to
`TRUE`, reported the default chipset as `BCM_4350C2`, then opened
`Bluetooth USB Host Controller` at the virtual LocationID. When capture was
released, it switched back to the physical Intel location. The result is a
virtual controller opened through the internal-fallback path, not proof that
macOS accepted a third-party controller as a normal external dongle. The host
also had `BlueToolFixup` and `IntelBluetoothFirmware` loaded, so this does not
establish behavior on an unmodified Mac.

The neutral product-string control received no `BTDeviceOpen` and no HCI
traffic. Conversely, the published Broadcom and ASUS-shaped descriptor profiles
were configured but returned `FoundBluetoothInterfaces() == false` and got no
HCI traffic. The identity-only A/B therefore points at the descriptor topology
and product classification, rather than VID/PID alone. The broader matrix now
adds three two-interface Broadcom cases (minimal E0/SCO, 64-byte event endpoint,
and Intel-like BCD/string metadata) to isolate the extra IAD/diagnostic/DFU
interfaces in that rejected profile.

The Intel-reference HCI responses are not a clean match for the internal-name
path: startup issues Broadcom vendor opcodes such as `FC79`, `FCFE`, and `FCE9`,
as well as Intel-specific opcodes. Some optional replies are non-success, but
the first four cases still reach `PoweredOn`. Do not infer native Broadcom
firmware compatibility or headset audio from that milestone.

## 2026-12-15: related headset projects and what they can (and cannot) solve

Reviewed the repositories suggested for headset emulation and automatic connection:

- [`VirtualDrivers/VirtualBT`](https://github.com/VirtualDrivers/VirtualBT) implements Windows BLE/GATT input peripherals (keyboard and planned mouse/gamepad). It does not implement classic Bluetooth audio, SDP, A2DP, or HFP, so it is not a headset transport reference. Its GPL-3.0 license would also matter before copying code.
- [`michaellee8/esp32-bluetooth-voice-agent`](https://github.com/michaellee8/esp32-bluetooth-voice-agent) is the relevant profile-level example: an ESP32 acts as an HFP Hands-Free Unit and moves voice over SCO. That matches the intended accessory role (virtual headset = HF, Mac = Audio Gateway); its source is useful for the HF-side SDP/RFCOMM/AT/SCO behavior. It runs on a real ESP32 Bluetooth controller, however, so it is not a USB HCI emulator or a drop-in transcript for the Mac's AG-side requests.
- [`xav-ie/virtual-headset`](https://github.com/xav-ie/virtual-headset) creates a software USB telephony headset/microphone plus a separate HID mute control, and can use a Bluetooth headset as its underlying microphone. It is not a Bluetooth peripheral and does not provide an A2DP speaker/HFP peer. Its macOS instructions require Nix and an AMFI boot argument with SIP disabled, so it is not a fit for the stated App Store/no-system-modification constraints; it may still be a useful architecture reference for a separate virtual-CoreAudio input.
- [`timschmolka/hush`](https://github.com/timschmolka/hush) publishes a silence-only CoreAudio input using an Audio Server Plug-In. It can let a *real, already working* Bluetooth headset keep its high-quality output codec while another input is selected. It does not connect a Bluetooth peer or create A2DP/HFP links, so it cannot unblock this emulator's current SDP stage.
- [`atika/osx-bluetooth-audio/BluetoothAudio`](https://github.com/atika/osx-bluetooth-audio/blob/master/BluetoothAudio) enumerates already-paired audio-class devices with `IOBluetoothDevice.pairedDevices()`, calls `openConnection()` on a selected address, waits, then asks `SwitchAudioSource` to select an output by name. Apple's API confirms that `openConnection()` creates a baseband link; it does not perform A2DP/HFP negotiation by itself. That makes the script a possible *trigger* for the host-initiated connection attempt, followed by output selection, but not a pairing, SDP, AVDTP, A2DP, HFP, or SCO implementation. It cannot force macOS to accept incomplete profile records, and it cannot connect a synthetic peer that has not been paired/registered with IOBluetooth. The script is Python 2 era and needs porting before use on current macOS.
- The [`bluetooth-headphones` topic](https://github.com/topics/bluetooth-headphones) is a broad discovery index, not a protocol specification; repository names and topic tags alone do not demonstrate profile support.

The December 15 capture progressed beyond SDP: the host discovered the A2DP Sink/HFP records, completed AVDTP Discover/Get All Caps/Set Config/Open, and opened the AVDTP media channel. CoreAudio still delayed publishing the unified audio device because it reported an incomplete profile connection mask. RFCOMM logging stopped immediately after the host's control-channel SABM (`03 3F 01 ...`). The emulator's old reply was `03 63 01 ...`, which omitted the Final bit even though the SABM had Poll=1. RFCOMM requires the UA response's F bit to match that poll; Linux's reference implementation sets P/F on `rfcomm_send_ua`. The reply is now generated as `UA 0x73` for a polled SABM. The RFCOMM responder also now sends UIH frames with C/R=0, as required for responder-originated UIH data/control frames. Byte-level regression tests cover both details. This is a protocol-grounded fix, not yet proof that macOS will continue to PN, open the HFP DLCI, complete the AT service-level exchange, or publish CoreAudio endpoints. The USB/HCI attach profile remains unchanged.

The follow-up RFCOMM code review found additional defects that would have blocked HFP after the control-channel UA. PN responses now negotiate responder credit flow with CL `0xE` when the Mac offers CL `0xF`, clamp the returned MTU to the requested value, set the fixed zero timer/retry fields, and track each direction's credits. Credit-bearing UIH frames are decoded separately from AT payload; outbound AT frames consume peer credits and queued AT commands wait for credits. The responder sends the initial MSC after accepting the HFP RFCOMM server-channel-1 DLC. MCC responses are no longer answered as if they were new commands, avoiding response echo loops. Byte-level tests cover PN, credits, UA, MSC and the initial `AT+BRSF=0` sequence. Go and Python suites pass; a new live capture is still needed to verify the Mac actually sends PN and proceeds into the HFP service-level exchange. References: [Bluetooth RFCOMM PN/CFC rules](https://www.cs.bilkent.edu.tr/~korpe/lab/resources/Bluetooth_1_1_vol1.pdf#page=413), [Linux RFCOMM implementation](https://github.com/torvalds/linux/blob/master/net/bluetooth/rfcomm/core.c#L988), and [RFCOMM conformance tests](https://files.bluetooth.com/wp-content/uploads/2024/10/RFCOMM.TS_.p7.pdf).

GitHub source cross-check for the RFCOMM C/R bits: Linux BlueZ handles an initiator's PN request (`C/R=1`) by sending the PN response with `cr=0`, does the same for an initiator MSC command, and sends an initial MSC after accepting the DLC with `cr=1` ([`rfcomm_recv_pn`](https://github.com/torvalds/linux/blob/master/net/bluetooth/rfcomm/core.c#L1460), [`rfcomm_recv_msc`](https://github.com/torvalds/linux/blob/master/net/bluetooth/rfcomm/core.c#L1647), [`__rfcomm_dlc_accept`](https://github.com/torvalds/linux/blob/master/net/bluetooth/rfcomm/core.c#L1314)). That distinction confirms the emulator's existing PN/MSC C/R encoding; changing all MCC responses to preserve or uniformly invert the bit would break the exchange. This source comparison is not a new live macOS verification.

The source now includes `tools/Bluetooth-Connect.m`, an opt-in native macOS command-line connector built on the public IOBluetooth API. It supports listing paired devices, opening a baseband connection, and requesting Apple's full SDP service query. The Go app also has an `auto_connect` config switch (default false) and `--auto-connect`/`--manual-connect` CLI overrides; on import of USB/IP radio `1-1`, it invokes the helper for the configured audio peer. This is a host-side trigger for normal connection/SDP, not a way to force CoreAudio profile activation. See `tools/README.md` for exact build and use instructions.

For interpreting that next capture, keep the profile paths separate. A2DP playback requires SDP discovery and then an L2CAP channel to AVDTP PSM `0x0019`; AVDTP endpoint discovery/capability/configuration/opening must complete before media packets appear. HFP microphone audio first requires SDP discovery, RFCOMM PSM `0x0003`, the HFP service-level AT exchange, then an SCO/eSCO link. The Bluetooth SIG assigns A2DP Audio Sink service class `0x110B` and AVDTP PSM `0x0019`; BlueZ's HFP trace guide describes SDP/RFCOMM discovery and SCO/eSCO audio. See the [Bluetooth SIG Assigned Numbers](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Assigned_Numbers/out/en/index-en.html), [A2DP specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/a2dp_v1-4-1_1752513648/A2DP_v1.4.1/out/en/index-en.html), and [BlueZ HFP trace guide](https://github.com/bluez/bluez/blob/master/doc/btmon-hfp.rst). A successful connection request or SDP record alone is not an audio connection.

## Restore the last headset-visible run profile

The 2026-12-15 00:20 run (`generic-cafe-auto-enumeration-internal-product-string-capture-first-hold-20s.niksvtqq`) used the generic HCI response profile. `bluetoothd` retried initialization three times, logged `OI_HCICMD_LE_ReadFilterAcceptListSize (status=628)`, and then `HCI initialization failed`; it produced no LE advertising reports. That explains why the virtual headset stopped appearing.

The last run that did surface `Virtual Bluetooth Headset` in `bluetoothd`'s LE scan logs is `generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s.w5g8chbx`. Its known settings are generic `CAFE:4011` IDs, captured Intel USB descriptors, internal product string, captured Intel HCI response profile, capture-first, automatic USB configuration, a fresh `bluetoothd` restart, and a 20-second observation window. It reached `Stack initialization complete` and emitted synthetic LE advertisements that `bluetoothd` named as `Virtual Bluetooth Headset`.

The clean wrapper now defaults to that exact profile. Its `--internal-name-generic-hci` option preserves the experimental generic-HCI path for A/B diagnosis. Headset discovery in the scan log does not prove pairing, an audio route, a CoreAudio endpoint, speaker playback, or microphone capture; the known successful run did not establish those.

## 2026-12-15 00:31: headset link reaches SDP, L2CAP channel setup needed a CID fix

The new run `generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s.dd4zy87h` kept the established USB attach profile and reached further into headset connection. The report records two `BTDeviceOpen` markers, `bluetoothd` ownership of the virtual device, 19 LE Extended Advertising Reports, and `Stack initialization complete`. `bluetoothd` then initiated classic `Create Connection` (`0x0405`) to the virtual headset; the ACL connection completed successfully and host ACL data reached the emulator.

The first SDP L2CAP channel setup exposed a configuration-negotiation problem. With local CID `0x0040` and host CID `0x0108`, the emulator sent an MTU option of 1008 and received a negative Configuration Response (result `0x0001`) with proposed options; it did not retry. The attempted correction then targeted local CID `0x0040` in the outgoing Configuration Request. The 00:37 run (`dcswgi3y`) shows the host never answered that request and disconnected the channel ten seconds later; macOS logged `SDP client connect failed STATUS 464`. The [Bluetooth Core L2CAP specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core-54/out/en/host/logical-link-control-and-adaptation-protocol-specification.html) defines Configuration Request DCID as the endpoint on the receiving device and requires the Configuration Response SCID to match the requester's local CID paired with the original DCID; an empty request is valid and defaults are implied. The implementation now targets host CID `0x0108`, starts with the default MTU (empty options), maps responses by local SCID `0x0040` and signaling identifier, and retries a bounded number of times using options proposed in an unacceptable-parameters response. A channel is marked open only after both configuration directions complete. USB/HCI attach configuration remains unchanged. A live run must verify the Configuration Response, SDP requests/service discovery, A2DP/HFP negotiation, and a CoreAudio endpoint.

## 2026-12-15 00:46: second SDP setup trace exposes the response-SCID mismatch

The next run (`generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s.7jpj3puj`) confirms that the previous fixes moved the exchange forward but did not open the channel. The host opened SDP channels twice (local CIDs `0x0040` and `0x0041`, host CID `0x0108`); each side sent a Configuration Request and each received a success result. However, the emulator answered the host's Configuration Request with SCID equal to its own local CID (`0x0040`/`0x0041`). L2CAP defines that response SCID as the endpoint on the device receiving the response, which here is the host, so the correct value is host CID `0x0108`. The host then sent no SDP PDU on the channel and closed it about 9.9 seconds later. The trace is recorded without device addresses in `docs/captures/l2cap-sdp-config-scid-mismatch-2026-12-15.txt`.

The implementation now uses the host CID in this response, echoes the Configuration Request continuation flag, logs both endpoint CIDs and the resulting channel state, and sends an Invalid-CID Command Reject instead of silently abandoning an unknown configuration CID. The emulator's own Configuration Response still correctly matches the emulator's local CID and its outstanding signaling identifier. This byte-level error explains why the previous run showed a success result in the emulator log but never reached SDP. The next capture must confirm a peer SDP PDU; only then can its SDP records and A2DP/HFP negotiation be judged. The [BlueZ L2CAP implementation](https://github.com/bluez/bluez/blob/master/tools/l2cap-tester.c) and [Bluetooth Core L2CAP state machine](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core-54/out/en/host/logical-link-control-and-adaptation-protocol-specification.html) provide independent protocol references. USB/HCI attach configuration remains unchanged.

## 2026-12-15: headset discovery is blocked by the mandatory LE state query

In `generic-cafe-auto-enumeration-internal-product-string-capture-first-hold-20s.kfptpsln`, USB configuration succeeded and the virtual candidate had two `BTDeviceOpen` markers. The USB/IP trace shows 30 successful HCI command/event exchanges across two retries, with no non-zero HCI Command Complete status. However, the daemon logged `OI_HCICMD_LE_ReadSupportedStates (status=628)` immediately after `LE Read Buffer Size` (`0x2002`) and then `HCI initialization failed`. No `0x201C` command reached the emulator because the generic `Read Local Supported Commands` bitmap omitted its capability bit (octet 28, bit 3). The capture-backed Intel bitmap already contains that bit.

This abort occurs before Bluetooth discovery/profile negotiation: the run has no LE advertising reports, classic ACL connection, SDP query, A2DP/HFP negotiation, or Bluetooth CoreAudio endpoint. Therefore the headset's absence in this run does not yet diagnose its pairing, codec, speaker, or microphone behavior. Controller selection still needs careful attribution: the report's selection verdict says the internal path remained selected, so `BTDeviceOpen` alone is not proof of stable system adoption.

The generic profile now advertises `LE Read Supported States` and answers `0x201C` with a successful Command Complete and the eight-byte state bitmap observed in the built-in Intel capture. The Bluetooth Core specification maps this command to Supported Commands octet 28 bit 3 and classifies it as mandatory for LE controllers; see the [Supported Commands table](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v6.3/out/en/host-controller-interface/host-controller-interface-functional-specification.html) and [LE Read Supported States definition](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v6.3/out/en/host-controller-interface/host-controller-interface-functional-specification.html). The next live run must confirm that `0x201C` reaches USB/IP, gets status zero, and that HCI initialization completes before testing headset discovery.

## 2026-12-15: LE state query passes; accept-list-size query is next gate

The follow-up run `generic-cafe-auto-enumeration-internal-product-string-capture-first-hold-20s.niksvtqq` confirms that `0x201C` now reaches the virtual USB/IP device three times and receives `0E 0C 01 1C 20 00 FF FF FF FF FF 03 00 00` (Command Complete, status 0). The daemon then logs `OI_HCICMD_LE_ReadFilterAcceptListSize (status=628)` and aborts HCI initialization. No `0x200F` request appears on the USB/IP trace because the generic Supported Commands bitmap did not advertise it. The sanitized built-in Intel capture records the exact `0x200F` return parameters `00 40` (status success, 64 entries); the Intel bitmap also sets octet 26 bit 6. The generic profile now advertises that bit and returns the capture-backed size. The same run still reports no LE Extended Advertising Reports and no `Stack initialization complete`, so headset discovery and audio remain untested; a fresh run must establish HCI completion first.

## 2026-12-14 23:32: role discovery was rejected before SDP and audio profiles

The capture-first run `generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s.g6568zi6` reached a classic headset connection three times. For each attempt, `bluetoothd` sent `Create Connection` (`0x0405`), received a successful ACL Connection Complete, then sent `Change Connection Packet Type` (`0x040F`, mask `0xCC18`); the emulator returned the successful Command Status and Connection Packet Type Changed event. The host then sent `Role Discovery` (`0x0809`, handle `0x000B`). The emulator incorrectly grouped this standard command with unsupported link-policy commands and returned Command Status `0x01` (Unknown HCI Command). In the same window, `bluetoothd` logged `SDP client connect failed STATUS 720` and disconnected; the USB/IP trace contains no ACL OUT packets, so SDP records never reached the emulator and A2DP/HFP negotiation did not start.

The emulator now validates the Role Discovery handle and returns the required Command Complete shape: status, handle, and current role. For the observed host-initiated `Create Connection`, the local controller role is Central/Master (`0`). The Supported Commands bitmap now advertises Role Discovery. This is the next concrete protocol fix on the speaker/microphone path; a new live run must confirm that `0x0809` succeeds and that ACL OUT then carries SDP traffic before claiming audio progress. The [Bluetooth Core HCI specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core-54/out/en/host-controller-interface/host-controller-interface-functional-specification.html) defines Role Discovery and its return fields.

The same run's Core Audio inventories (`before`, `during`, `recovered`) were identical and contained no Bluetooth headset endpoint. This is expected because profile negotiation stopped at SDP. The next attach runner now suppresses HID accessory advertisements and records `SPAudioDataType` even in quick mode, so the subsequent report stays focused on A2DP speaker and HFP microphone state.

Static review of the next-run instrumentation found an off-by-one in its
Command Complete parser: the event omits the HCI packet-type byte, so status
is byte 5 and opcode is bytes 3–4. The report parser now uses those offsets
and accepts the shortest valid Command Complete event. This affects failure
attribution only; it does not change controller responses. The next run should
show whether `0x0809` now completes successfully and expose any subsequent
non-zero HCI status instead of silently missing it.

## 2026-12-14 23:46: Role Discovery passes; Write Link Policy blocks SDP

The next live run opened the virtual controller twice and sent `0x0809` for
handle `0x000B`; the server returned the correct success event
`0E 07 01 09 08 00 0B 00 00`. The next host command was `0x080D` with
`handle=0x000B` and `Link_Policy_Settings=0x0004` (Sniff enabled). The old
handler returned `0E 04 01 0D 08 01`: failure status `0x01` and no returned
connection handle. The Bluetooth SIG HCI specification requires a
Command Complete return containing both Status and Connection_Handle, and
defines only bits 0–2 as valid policy settings. I changed the handler to
validate the handle/reserved bits, store the policy on the ACL connection,
and return `status + handle`; the default Supported Commands bitmap now
advertises Read/Write Link Policy Settings at octet 5 bits 1 and 2. The
adjacent Read Link Policy Settings command (`0x080C`) now returns the stored
state, initialized from the controller default.

## 2026-12-15: link-policy read parameter length corrected

A focused regression check of the new link-policy handlers found a second
parser defect before another live run: `0x080C` had been listed among
zero-parameter commands even though Read Link Policy Settings takes a
two-byte Connection_Handle. The command-length table now classifies it as a
two-byte command. Focused tests cover the observed `0x080D` Sniff write and
the corresponding `0x080C` read-back, plus reserved-bit and unknown-handle
errors; they pass locally. This fixes parser readiness for the next expected
query but does not prove macOS will issue that query or continue to SDP.

The capture still had zero bulk-OUT submits and no SDP payload: macOS logged
`SDP client connect failed STATUS 720` and then disconnected. Therefore this
fix is the next protocol gate, not proof that SDP or audio now works. On the
next run, confirm the expected `0E 06 01 0D 08 00 0B 00`; then inspect whether
ACL packets begin on endpoint `0x02`, whether L2CAP signaling requests the SDP
PSM, and whether `handleSDP` logs a query for the A2DP Sink (`0x110B`) or
Hands-Free (`0x111E`) service. The official command and response layout is
documented in the [Bluetooth Core HCI specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core-54/out/en/host-controller-interface/host-controller-interface-functional-specification.html).

## 2026-12-14 23:12: macOS attempts the virtual headset; packet-type negotiation was missing

The run `generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s.hpbbfxf0` is now focused on the audio accessory. macOS issued classic `Create Connection` (`0x0405`) to the configured virtual headset address, and the emulator returned Command Status success followed by a successful Connection Complete on handle `0x000B`. This is a host initiated link attempt, not just a discovery result.

Immediately afterward macOS sent `Change Connection Packet Type` (`0x040F`) for handle `0x000B` with packet mask `0xCC18`. The emulator had no handler and returned Unknown HCI Command (`0x01`). macOS later sent `Disconnect` (`0x0406`) about 4.1 seconds after the attempt; `bluetoothd` logged `Connect failed` (`CBErrorDomain:320720`). The trace contains no ACL OUT (`0x02`) packets, so SDP/AVDTP negotiation and audio never began. This identifies a concrete next protocol gap before profile traffic.

The emulator now advertises `0x040F` in its generic Supported Commands bitmap, validates the four parameter bytes, stores the ACL packet mask for an active link, returns Command Status, and emits the specification-defined Connection Packet Type Changed event (`0x1D`). The parameter/event structure follows the [Bluetooth Core HCI specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core-54/out/en/host-controller-interface/host-controller-interface-functional-specification.html). A focused unit test covers the exact observed `0xCC18` mask and event. This change is intended to advance the speaker connection path; it does not yet establish A2DP or microphone audio. Keyboard and mouse advertisements are incidental to this audio-only goal.

## 2026-12-14 23:04: full HCI startup, controller PoweredOn, synthetic LE devices discovered

The rebuilt capture-first case `generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s.w5g8chbx` reached a substantially later stage than the earlier `Write LE Host Support` failures. `bluetoothd` opened the virtual `CAFE:4011` candidate at UserHCI LocationID `0x80100000`; the sampled owner during capture was `bluetoothd`. The host sent HCI Reset, the standard and vendor initialization sequence, and `Write LE Host Support` (`0x0C6D`, parameters `01 01`). The emulator returned `0E 04 01 6D 0C 00` (Command Complete, status 0), then the host proceeded to `0x2060` and `0x202F`; the log also records successful `0x0C5B` and `0x0C7A` replies. `bluetoothd` logged `ReadLocalVersionInformation ... STATUS 408, but we move forward`, then `Stack initialization complete`, `PoweredOn`, and `Bluetooth state changed: PoweredOn`. In this run, 408 did not stop initialization.

The extended-scan implementation was exercised live: the USB/IP trace reports 120 interrupt events, including nine LE Meta events (`0x3E`, subevent `0x0D`), and `bluetoothd` logged the configured synthetic headset, keyboard, and mouse as connectable devices. The controller-info log reports `BCM_20702A3`, USB transport and HCI 5.3; these are the emulator's spoofed values on a host where `BlueToolFixup` and `IntelBluetoothFirmware` were loaded, not proof of actual BCM hardware or stock-macOS compatibility. One optional `FCE9` matching-rule subcommand still receives status `0x11` and is logged as unsupported; stack initialization nevertheless completes.

This capture did **not** show a link attempt: neither classic Create Connection (`0x0405`) nor LE Create Connection (`0x200D`) appeared in the 111 observed HCI commands. Therefore it establishes controller initialization and LE discovery only; it does not establish pairing, A2DP/HFP negotiation, Bluetooth CoreAudio device creation, microphone input, or audio playback. The service-plane IORegistry sample had no `BluetoothAudio`/`A2DP` node, but the runner did not capture a dedicated `system_profiler SPAudioDataType` snapshot, so that sample alone is not a complete CoreAudio inventory. Next test should initiate pairing/connection for the discovered headset and capture HCI connection events, ACL/L2CAP/AVDTP traffic, and a before/during/after CoreAudio inventory. Do not treat advertisements as audio transport.

## 2026-12-14 22:53: FCE9 errors are now classified; extended scan reports were missing

The rebuilt run `generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s.c6qd5n6c` opened the virtual candidate once at UserHCI location `0x82100000`; the during-capture snapshot names `bluetoothd` as its exclusive owner. The run recorded 120 HCI commands and one `Stack initialization complete`. `ReadLocalVersionInformation` again logged 408 with “but we move forward”; there was no `HCI initialization failed` marker.

The new FCE9 fixtures were exercised: subcommands `0x01` and `0x1E` completed with status 0, while `0x32` produced the reference status `0x11`, which `bluetoothd` reports as status 717. The daemon logged `Failed to add rule` and retried matching-rule setup, but continued into LE advertising and scanning commands. This is now a specific unsupported optional feature, not the previous Unknown HCI Command/status-701 response. `LE Set Extended Scan Parameters` (`0x2041`), `LE Set Extended Scan Enable` (`0x2042`), and subsequent `0x2036`/`0x2037`/`0x2039` advertising setup requests received successful command responses. The host emitted no `LE Extended Advertising Report` (`0x3E`, subevent `0x0D`) during the captured interval.

That absence exposed a code-path gap: the Intel test profile generated synthetic LE reports only when legacy scan enable (`0x200C`) was used, while this macOS run used Extended Scan Enable (`0x2042`). The emulator now emits a correctly structured Extended Advertising Report for configured test accessories when extended scanning transitions on. The field layout and legacy `Event_Type=0x0013` follow the [Bluetooth Core HCI specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v6.3/out/en/host-controller-interface/host-controller-interface-functional-specification.html). Focused tests cover the report fields, event-mask gating, scan enable/disable, and existing legacy scan behavior. This is a local synthetic-radio feature; it has not yet been validated in a live `bluetoothd` run, and its report does not imply an RF device exists. The host report also shows `BlueToolFixup` and `IntelBluetoothFirmware` loaded, so this remains a modified-host result rather than stock-macOS proof.

Next live check: rebuild and rerun the same bounded attach case; confirm the USB/IP server emits subevent `0x0D` only after `0x2042` enables extended scanning, and check whether macOS registers the configured synthetic accessory. Do not infer A2DP or HFP from discovery alone; those need link establishment and profile traffic.

## 2026-12-14 22:42: live attach advances through LE initialization

The run `generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s.bhn8cact` was rebuilt from the current source and used the bounded capture-first path. macOS configured the generic `CAFE:4011` candidate with the captured Intel USB layout and the product string `Bluetooth USB Host Controller`. The report attributes two `BTDeviceOpen` calls and 149 host HCI commands to the virtual candidate while its sampled exclusive owner was `bluetoothd`. Reset and the Intel-profile standard HCI setup both ran; `Write LE Host Support` (`0x0C6D`, `01 01`) and `Write Default Erroneous Data Reporting` (`0x0C5B`, `01`) each returned successful Command Complete twice. `bluetoothd` logged `Stack initialization complete` twice. `ReadLocalVersionInformation` still logged status 408 followed by “but we move forward”; status 46 and `HCI initialization failed` were absent from this run. This demonstrates progress through initialization, not a verified stable PoweredOn controller or successful audio path.

The endpoint-0x82 ACL bulk-IN requests remained pending for about 0.6 seconds and 28 seconds before USB/IP unlink during lifecycle teardown. Neither was canceled at the old fixed 10-second deadline, and the Bluetooth log contains no `BulkPipeReadCB failed`/status-1210 sequence. This is consistent with the earlier pending-read fix working; the observed unlinks are teardown, not idle-read timeout evidence. One AppleUSBUserHCI exception was logged after clean client shutdown, with none during the active run.

After the stack-complete messages, the internal-name path issued Broadcom LE-meta vendor commands on opcode `0xFCE9`. The emulator had answered all with Unknown HCI Command (`0x01`); `bluetoothd` logged status 701 for `BD_VSC_LE_META_*` and retried scan-matching setup while continuing to send standard LE scan/advertising commands. A public PacketLogger-derived Broadcom trace records responses for subcommands `0x01`, `0x1E`, and `0x32`: respectively `00 01`, `00 1E 64 64`, and `11 32` as return parameters. I added these three observed response shapes only to the internal-name compatibility profile; `0x32` explicitly reports Unsupported Feature or Parameter Value (`0x11`). They are cross-device Broadcom references, not bytes captured from this Intel controller. Unsupported subcommands remain Unknown HCI Command. The source trace and command context are documented at [AsahiLinux docs issue #85](https://github.com/AsahiLinux/docs/issues/85).

The new response unit tests pass. The full `go test ./src` run remains blocked in this sandbox because five existing USB/IP integration tests cannot bind a local TCP listener (`operation not permitted`). That run also exposed a stale unit-test vector that mislabeled `0x0C5B` (Write Default Erroneous Data Reporting) as a Local OOB command; the vector now uses the proper Read Local OOB opcode `0x0C57`, and the focused regression passes. The next live check is the same bounded attach run rebuilt from this source, then verify whether the 701 retry loop is gone and whether LE scan events arrive; do not infer A2DP or microphone audio until ACL/profile traffic is observed.

## 2026-12-14 22:17: `0x0C6D` and `0x0C5B` now pass; idle bulk-IN expires

The run in `generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s.qzu0dfgb` opened the virtual candidate twice and observed 163 HCI command submissions. Both captured Intel-profile `Write LE Host Support` (`0x0C6D`, parameters `01 01`) and `Write Default Erroneous Data Reporting` (`0x0C5B`, parameter `01`) received successful Command Complete responses. It then entered LE setup and issued repeated LE advertising/scanning commands; this is materially beyond the earlier `0x0C6D` initialization failure.

The first concrete host transport error is `BulkPipeReadCB failed with 0xE0004051` followed by `OI_HCIIfc_DataErrorDetected STATUS 1210`. The kernel log records endpoint `0x82` as offline (`0xE00002D6`). The USB/IP trace shows a bulk-IN read submitted at `22:17:23.694205` and canceled at `22:17:33.694382`, exactly ten seconds later, with USB/IP `-104` (`ECONNRESET` from the host's unlink). The native endpoint worker had been applying a ten-second context deadline to every transfer, including idle HCI ACL bulk-IN reads. That is not an HCI response mismatch: an empty ACL input endpoint must remain pending until data or explicit endpoint teardown. The shared app host path now leaves bulk-IN reads unbounded, like interrupt-IN reads, while still canceling them on pause/close. Focused session, bridge, and native-worker tests pass.

The same run also shows that the internal product-name path triggers Broadcom LE-meta vendor commands (`0xFCE9`, subcommands including `0x01`, `0x1E`, and `0x32`) even though the HCI profile is based on the built-in Intel capture. The emulator currently returns `Unknown HCI Command` for these; `bluetoothd` reports status `701` for `BD_VSC_LE_META_*` operations and retries its scan rules, but continues issuing LE commands. Public traces identify these as Broadcom LE-meta functions, but do not give enough raw return bytes to claim an exact response. Keep this as a separate compatibility gap; the Intel built-in capture does not contain `0xFCE9`, so its responses must not be invented from Intel data.

## 2026-12-14: five FCFE replies compared after virtual `BTDeviceOpen`

The saved FCFE response matrix (`fcfe-response-matrix-20261214-201735`)
shows the virtual candidate being opened at LocationID `0x81100000` in every
case. Replies ending in mode byte `00` or `01` did not advance to standard
`0x1001`; the daemon logged the UHE path and retried. Replies ending in `02`
(with either tested middle byte) advanced through `0x1001`, `0x1002`, `0x1009`,
`0x1003`, `0x1004`, and `0x2003`. The daemon then logged
`ReadLocalVersionInformation ... STATUS 408, but we move forward`, followed by
`SetEventMask ... STATUS 46` and `HCI initialization failed`. No `0x0C01`
reached the virtual USB/IP server, so there is no SetEventMask response to
change. The `02` variants are the best current parser-progress candidates,
not verified Broadcom firmware values or a successful controller attach.

The initial report's whole-log `Stack initialization complete` flag was too
permissive: a later physical-controller recovery could set it after a failed
virtual attempt. The matrix runner now records daemon outcome markers in
separate capture and recovery scopes; a completion outside the virtual
candidate's capture window cannot be counted as its initialization result.
See the per-case reports listed in
`fcfe-response-matrix-20261214-201735/index.tsv` and the detailed table in
[`HCI-VENDOR-RESPONSE-RESEARCH.md`](HCI-VENDOR-RESPONSE-RESEARCH.md).

The parser-progress reply `00 04 00 02` is now the default only when the
explicit internal-product-name local test profile is enabled. It is tagged in
the emulator log as a synthetic, non-captured candidate. FCFE behavior in the
generic and Intel-only profiles remains unchanged. The 21:03 run confirmed
that `0x0C01` and `0x0C63` reached USB/IP, then logged
`OI_HCICMD_LE_SetEventMask ... status=628` without a `0x2001` submit. The
21:08 run confirms the new LE capability bit (octet 25, bit 0): the host sent
`0x2001` with parameters `7F FA 86 3F FF F3 0B 00`, and the LE-mask
`STATUS 46`/`status=628` failure disappeared. Initialization progressed to
`OI_HCICMD_WriteSimplePairingMode (status=628)`, with no `0x0C56` submit. The
emulator implements `0x0C56` but the generic Supported Commands bitmap had not
advertised it. Public AOSP HCI definitions map Write Simple Pairing Mode to
octet 17, bit 6. The source now advertises that bit and reports it in the
focused bitmap observation. The next live run must confirm `0x0C56` reaches
USB/IP and identify the following initialization step. Inner 628 fits
unsupported-command handling; the outer 46 did not recur, but its precise
namespace remains unresolved.

The 2026-12-14 21:13 capture then progressed through `0x0C56` and failed at
`OI_HCICMD_WriteLeHostSupported (status=628)`, followed by `HCI initialization
failed` and a daemon restart. This is not a harmless BLE informational line:
the public OI status header names 628 `OI_HCI_UNSUPPORTED_COMMAND`. The
emulator implements `0x0C6D` with its two-byte parameters and validates it, but
the generic `Read Local Supported Commands` bitmap omitted its capability bit.
The HCI Supported Commands table maps `Write LE Host Support (0x0C6D)` to
octet 24, bit 6; that bit is now advertised and included in the focused log
and report parser. The internal Intel reattach capture contains a successful
`0x0C6D` request with parameters `01 01` and Command Complete status 0, so the
implementation and response are grounded in the host's own capture. Next
live run: confirm the `0x0C6D` USB/IP submit and zero-status completion, then
record the next init step.

The saved built-in Intel startup capture provides the continuation after that
gate: `0x0C6D` (`01 01`) succeeds, then the host issues `0x2060` (LE Read Buffer
Size V2) and `0x202F` (LE Read Maximum Data Length). Both return status zero,
with response bytes preserved in the fixture. The capture-backed Intel
Supported Commands bitmap advertises these commands at octet 41 bit 5 and
octet 35 bit 3 respectively; the same bitmap advertises `0x0C6D` at octet 24
bit 6. The Intel test profile already responds with the captured values for
all three commands. The generic profile intentionally does not claim the newer
LE commands, so the next live attach must use the capture-backed Intel HCI
profile to continue beyond `0x0C6D`.

The matrix report now breaks out the `0x0C6D`, `0x2060`, and `0x202F` USB/IP
command packets and full Command Complete events, including status bytes. It
also logs whether the three capability bits were present in the exact
Supported Commands response used by that test. This is emulator-side USB/IP
evidence; correlate with daemon lifecycle logs before attributing a submission
to `bluetoothd`.

The 2026-12-14 22:07–22:08 Intel-profile run now confirms three attempts each
at `0x0C6D`, `0x2060`, and `0x202F`, with the exact captured Intel response
bytes and status 0 every time. Each attempt continued through LE setup and
reached `0x0C5B` (`Write Default Erroneous Data Reporting`, parameter `01`).
The emulator returned `0E 04 01 5B 0C 01` (Unknown HCI Command); the daemon
then logged `Write Erroneous Data Reporting failed STATUS 701`,
`initCmdWriteErroneousDataReportingCB failed`, and `HCI initialization failed`.
This is the next concrete blocker after `0x0C6D`; `STATUS 408` from
`ReadLocalVersionInformation` was explicitly logged as “but we move forward”
and was not the stopping error. The handler now implements the spec-defined
one-byte enable value, rejects reserved values, stores the setting, and returns
Command Complete status 0. The associated read command `0x0C5A` shares the
stored state. Both supported-command bits (octet 18, bits 2 and 3) are now
advertised. A rerun must confirm the new `0x0C5B` zero-status event and reveal
the following init command/error.

The 2026-12-14 21:28–21:32 Broadcom fallback rerun used the corrected
`E0/01/01` device/interface class and IAD descriptor. All four candidate
devices configured, but each still had zero `BTDeviceOpen` markers and no HCI
traffic. During each capture the physical Intel `8087:0032` stayed enumerated
at `0x14C00000`; the capture process held it, while the matrix marked
`bluetoothd_selected_internal_while_capture_active=true` and
`internal-path-selected`. This explains why changing Broadcom IDs did not
reach HCI. Also, `FoundBluetoothInterfaces() = false` appeared for the real
Intel controller in the same scan, so that message by itself does not prove
the virtual interface is malformed. The Broadcom candidates have not yet
passed controller selection, and this run does not exercise the newly added
`0x0C6D` support bit.

Public AppleBluetooth `IOBluetoothFamily` source has an error-string helper
with two separate namespaces: IOReturn 46 maps to `kIOReturnNoCompletion`,
while HCI error byte 46 maps to `kBluetoothHCIErrorChannelClassificationNotSupported`.
That does not prove which namespace the private `bluetoothd` log's `STATUS 46`
uses. Since Set Event Mask is not a channel-classification command, NoCompletion
is a useful transport/dispatcher lead, not a confirmed mapping. Next live run:
verify the current emulator's `0x1002` Write Simple Pairing Mode bit, then
correlate its result with whether `0x0C56` appears at USB/IP and the exact
daemon callback log.
The focused bitmap unit tests pass; the full Go suite cannot bind loopback
listeners in this restricted environment (`operation not permitted`).

## 2026-12-14: correlate transport status 1205 with the controller lifecycle

Re-analysis of the private 13:56 built-in Intel capture separates a very large
transport-error burst from actual HCI command replies. The persisted Unified
Log contains 21,304 records with status `1205` (`OI_HCITRANS_IO_ERROR`); all
21,304 fall after `[bm3_usb] Bluetooth device removed` and before the next
`[BTDeviceOpen] called`. There are zero such records before removal or after
that subsequent open. The later open was followed by `Stack initialization
complete`, and the separately decoded PacketLogger trace contains 79 commands
paired with 79 completions. This is strong lifecycle correlation that those
1205 records describe the intentional physical-controller capture/re-attach
gap, not malformed HCI response bytes from the virtual emulator. It still
does not reveal the underlying failed transport callback, since PacketLogger
does not tag each HCI record with its process or USB location.

The built-in capture's four excess Command Complete events are now identified
as one extra `0x2001` and three extra `0x2035` completions. The capture-backed
fixture deliberately preserves paired command responses and records only the
opcode/count of these unpaired events; it does not invent a response pairing
or copy their privacy-sensitive payloads. The 8-byte masks sent in the live
Intel capture (`0C01 = FF FF FF FF FF FF FF 3F`; `0C63 = 00 00 00 02 00 00 00
00`) are applied from the command parameters in the emulator. They must not be
replaced with the different mask literals recovered from static daemon code.

`Analyze-Builtin-Bluetooth-Capture.py` now reports status-1205 counts in three
lifecycle windows (`before-remove`, `removed-to-next-open`, `after-next-open`)
when those markers exist, and labels this as lifecycle correlation rather than
HCI-response attribution. This prevents a raw error count from being mistaken
for a controller-reply failure.

## 2026-12-14: installed `bluetoothd` UHE callback disassembly

I inspected the installed x86_64 slice of `/usr/sbin/bluetoothd` (macOS
26.7.4, build 25G424; Darwin 25.6.0) read-only. The strings reference
`initVSCmdReadFWInfoCurrentUHEModeCB`; the callback is at `0x100172396`, and
the nearby `_BCM_ReadFWInfoParser` code reads two bytes from its `ByteStream`
and passes them as callback arguments before leaving the remaining bytes in
the stream. The callback checks status, requires the first byte to equal info
type `0x04`, validates that the stream is in read mode and has at least one
byte remaining, then consumes one byte. **The control-flow result was
previously described backwards:** if the consumed byte equals `0x02`, the
callback goes through the common completion path with status 0. If it is any
other value, it logs `Bluetooth Controller in UHE mode` and completes with
internal status `0x277` (decimal 631). The second byte consumed by
`_BCM_ReadFWInfoParser` is not read again by this callback. This establishes a
minimum return layout of status + info type `04` + one parser-consumed byte +
mode byte `02` for the success branch; it does not establish that this is the
actual raw response emitted by a Broadcom controller.

Thus the smallest parser-derived Command Complete return-parameter candidate
is `00 04 00 02` (success, info type 04, currently unknown middle byte, mode
02), encoded in the event as `0E 07 01 FE FC 00 04 00 02`. The `00` middle
byte is only a placeholder because the callback ignores that parsed argument;
it is not a hardware-captured value. This is a **host-parser acceptance
candidate**, not verified firmware behavior. The callback does not enforce one
exact overall response length or a bitmask.

The associated `_BCM_ReadFWInfoParser` path also contains a distinct
`wrong infoType` failure. This explains why a response with the wrong first
information byte is rejected before the mode decision. It does not establish
whether the low-level VSC parser has additional framing/status checks, nor
whether the current USB/IP event is being decoded into the callback byte stream
as intended. Our prior virtual responses that asserted are therefore still
unresolved; don't infer that their byte values were accepted by this callback
just because the same values appear in the raw event.

The installed system firmware directory includes Broadcom artifacts such as
`20702_828D.dfu` and `BCM4364B0/B3` updater HEX files. Searches found byte
sequences matching `FCFE`/`FC79` in executable or patch data, but no readable
response table or independently identifiable response constant. Those hits
are not evidence of the response payload: these files contain firmware
machine-code/patch bytes, and locating an opcode byte pattern alone cannot
identify a command handler or its return structure. The firmware does not yet
answer the wire-format question. A matched real Broadcom USB controller trace
or a validated end-to-end host-parser experiment is still needed.

## 2026-12-14: narrow VSC reply work; USB attach setup frozen

The current Intel-reference HCI capture accounts for all 79 observed command/reply pairs. The internal product string makes Apple's virtual-device path additionally issue FC79, which is absent from the real Intel capture; that mixed path now has a dedicated local-only response switch. Its FC79 response uses the documented Broadcom seven-byte return-parameter shape and BCM20702A1 chip-ID fixture, not an Intel capture value. The FCFE selector-04 experiment returns parameters `00 04 00 00`; the 17:01 live result shows that this candidate still fails initialization.

Local disassembly corrects earlier source attribution: the `ByteStream_NumReadBytesAvail(*pBs) >= 1` assertion belongs to `initVSCmdReadFWInfoCurrentUHEModeCB` in `hciapi.c:1825`, not the Broadcom parser at `bcm_vsc.c:1185`. A follow-up control-flow trace also corrects the earlier mode interpretation: the callback's success branch is reached when the byte it reads equals `0x02`; other values log `Bluetooth Controller in UHE mode` and dispatch internal error `0x277`. `_BCM_ReadFWInfoParser` consumes two bytes before calling it, so `00 04 00 02` is the smallest return-parameter candidate for the success branch. The middle `00` is unverified and only fills a byte the callback does not inspect. This is derived from the host parser, not captured from a Broadcom device.

## 2026-12-14 16:47: FCFE reply reaches callback but has wrong infoType

The fixed capture-first test rebuilt the server from current source and again reached the virtual device at `0x83100000`: Reset and FC79 received successful Command Complete events, then FCFE selector `04` received `0E 07 01 FE FC 00 00 00 00` (status plus three zero bytes). The daemon logged `VSC ReadFWInfo failed : wrong infoType 0x00000000 (status=65535)` followed by `HCI initialization failed`. This supported trying selector echo `04`, but did not establish the rest of the response layout.

## 2026-12-14 17:01: FCFE selector echo no longer reports wrong infoType, initialization still fails

The saved timestamps do not support the earlier causal wording: `bluetoothd` logged `Bluetooth Controller in UHE mode (status=65535)` at 17:01:20.302 and `HCI initialization failed` at .308, while the USB/IP server's first recorded Reset arrived at .353 and its FCFE request/reply at .356. The clocks may have different buffering/observation points, but the available artifacts do not establish FCFE as the cause of the UHE status or the failure. Keep the existing wire observation (FCFE was sent and the server returned its candidate) separate from the daemon's failure record; a shared-clock PacketLogger + USB/IP capture is needed to order the actual host command/event path.

A deeper parse of the saved 13:56 built-in Intel PacketLogger source also resolved the four previously unclassified unpaired completions: one is opcode `0x2001` (LE Set Event Mask), and three are `0x2035` (LE Set Advertising Set Random Address). Their bytes remain excluded from the sanitized archive. None is a Broadcom vendor opcode, so there is no hidden FC79/FCFE reply in those events. The sanitizer and sanitized capture index now preserve these opcode counts without storing response payloads.

New public reverse-engineering evidence further narrows interpretation. [BrcmPatchRAM PR #39](https://github.com/acidanthera/BrcmPatchRAM/pull/39) says `bluetoothd` distinguishes internal versus external USB controllers by comparing the product string with the literal `Bluetooth USB Host Controller`; the internal path then identifies chipset from HCI VSCs, while its Apple-only UHE query is rejected by stock Broadcom adapters and the project bypasses that error. This matches the emulator's product-name experiment entering an internal-name VSC path, but does not supply an accepted FCFE wire response. It also means the generic name-spoof route is a classification experiment, not evidence that the device has become equivalent to the built-in controller.

A broader search found no public raw FCFE response. [Asahi's Broadcom VSC notes](https://github.com/AsahiLinux/docs/issues/85) provide byte-level examples for other Apple/Broadcom opcodes and later Continuity/AWDL/A2DP activity, but contain neither FC79 nor FCFE. A separate [Apple N1 analysis](https://almamatertech.com/notes/n1-1-meet-n1/) documents Apple-specific commands before Reset on a non-USB controller; it is a separate chipset/transport and is not copied into the USB emulator. Linux `btbcm.c` confirms only FC79's response length and chip-ID offset, not the machine-specific values.

The same report's privacy-safe NVRAM snapshot says `bluetoothInternalControllerInfo` is present but all 14 bytes are zero, `bluetoothExternalDongleFailed=00`, and switch behavior is `always`. The daemon logs `External Bluetooth dongle was not found -- setting chipset to default BCM_4350C2`. A similar message in [OpenIntelWireless issue #513](https://github.com/OpenIntelWireless/IntelBluetoothFirmware/issues/513) is associated with a missing/stale internal-controller-info path. Treat `BCM_4350C2` here as a fallback label, not evidence that the virtual device should return a BCM4350C2 FC79/FCFE payload. This host-state condition may affect the internal-controller branch independently of the USB descriptor and HCI bytes.

## 2026-12-14 16:52: restart request made while bluetoothd had no PID

The next run stopped at the explicit daemon restart before producing a complete matrix summary. `launchctl print system/com.apple.bluetoothd` already showed `active count = 0`, `state = spawn scheduled`, `runs = 40`, and `last exit code = 1` before the runner called `kickstart -k`. The command timed out; afterward the launchd log said `launch already in progress`. The attach log contains USB enumeration traffic but no HCI Reset/FC79/FCFE sequence for this run, so it did not test the updated FCFE candidate. During cleanup, the UserHCI service logged an unrecoverable `IOUSBHostCIExceptionTypeTerminated` after the client shut down. The runner now uses plain `kickstart` when no daemon PID exists, keeps `kickstart -k` only for an active PID, and waits up to 30 seconds for launchd to publish a new PID. This changes restart recovery only; USB/HCI profiles remain fixed. The next run must still verify that the candidate FCFE response gets sent and that `bluetoothd` proceeds beyond it.

## 2026-12-14 16:12: Internal-name capture-first run reaches HCI, then asserts

The user's latest `Run-Internal-Name-Capture-Hold-Clean.command --internal-name-restart` run is a confirmed reproduction of the `BTDeviceOpen` milestone with the known setup held fixed: generic VID/PID `CAFE:4011`, captured Intel configuration, exact product string `Bluetooth USB Host Controller`, capture-first ordering, daemon restart, automatic USB configuration, and no interface probes. The fresh daemon identified the candidate as an internal Bluetooth USB controller, called `BTDeviceOpen`, configured virtual LocationID `0x80100000`, and sent Reset → FC79 → FCFE. The USB/IP server completed every EP0 command and returned each event on interrupt-IN `0x81` with status 0.

Exact virtual responses were Reset `0E 04 01 03 0C 00`, FC79 `0E 0A 01 79 FC 00 3F 00 00 00 00 00`, and FCFE selector `04` `0E 05 01 FE FC 00 00`. `bluetoothd` then logged `bcm_vsc.c:1185 : ByteStream_NumReadBytesAvail(*pBs) >= 1` 26 ms after the FCFE response. The close timing makes FCFE the leading suspect, but does not prove which response triggered the assertion. This demonstrates transport/open/Reset progress, not stable Bluetooth controller adoption.

The packet sequence differs from the sanitized physical Intel `8087:0032` capture: that capture reports manufacturer `0x0002`, then proceeds from Reset to standard Intel HCI reads and contains no FC79 or FCFE. The virtual run's generic profile advertises Broadcom manufacturer `0x000F` and returns synthetic Broadcom VSC data. The one-factor Intel-HCI follow-up and its result are recorded below; it kept identity, descriptors, capture/restart ordering, and probe policy fixed. Do not guess an FCFE payload from the Intel capture, because that capture has no FCFE response.

## 2026-12-14 16:26: Intel HCI profile preserves open but rejects FC79

The requested one-factor follow-up ran the existing `generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s` case. It preserved generic `CAFE:4011`, the captured Intel USB configuration, the internal product string, capture-first order, fresh-daemon restart, automatic configuration, and no interface probes; only the HCI response profile changed to the capture-backed Intel profile. `bluetoothd` again called `BTDeviceOpen` at `0x80100000`, configured the virtual interface, and sent Reset. The emulator returned the capture-matched Reset Complete `0E 04 02 03 0C 00`. It then sent FC79; the Intel profile correctly treated this unobserved Intel opcode as unsupported and returned `0E 04 01 79 FC 01`. `bluetoothd` logged `VSC Read Verbose Config Version Info failed STATUS 701` and `HCI initialization failed`. No FCFE was issued and no parser assertion occurred.

This isolates the next issue: the exact internal product string still steers the virtual USB candidate into Apple's Broadcom VSC initialization path even while the HCI profile reports Intel. Replaying only the physical Intel capture cannot complete that path because the capture contains no FC79 reply. The generic profile's structurally valid but synthetic FC79 reply advances to FCFE, where the previous run asserted after a synthetic FCFE response. Thus `BTDeviceOpen` and Reset are repeatable, but there is no verified FC79/FCFE payload for this mixed identity/profile path. Keep USB descriptors and attach order frozen; the next useful evidence is a raw Broadcom USB controller PacketLogger capture from hardware accepted by this macOS build, or authoritative response-format/source evidence. Do not label another guessed byte sequence as an internal Intel response.

## 2026-12-14 15:25: internal-name capture-hold replay

The clean wrapper rebuilt the Go server and signed client from current source,
then repeated the historical capture-first setup (generic `CAFE:4011`, captured
Intel configuration, exact product string `Bluetooth USB Host Controller`,
automatic configuration, no forced `bluetoothd` restart, and no interface
probes). The virtual node enumerated and reached `BTDeviceOpen` at UserHCI
LocationID `0x80100000`; the daemon configured it and sent three EP0 HCI
commands. The wire replies were Reset Complete
`0E 04 01 03 0C 00`, FC79 Complete
`0E 0A 01 79 FC 00 3F 00 00 00 00 00`, and FCFE Complete
`0E 05 01 FE FC 00 00`. Interrupt-IN `0x81` delivered all three events.

The run reproduces the important historical milestone—virtual `BTDeviceOpen`
plus a completed HCI Reset—and also shows the next observed sequence is `FC79`
then `FCFE`. The daemon log contains `bcm_vsc.c:1185`
(`ByteStream_NumReadBytesAvail(*pBs) >= 1`) in the same millisecond window.
Because the daemon log has millisecond resolution while the USB/IP trace has
microsecond resolution, this capture does **not** prove which response
triggered the assertion. The FCFE bytes are synthetic, not a capture of the
internal Intel controller; do not call them correct.

The enabling sequence is now clear in the same capture. The old daemon process
logged `DeviceRequestAsync Error ... reason=1205`, then
`USBDeviceReEnumerate() returned 0xE00002C0` and exited. Launchd started a new
`bluetoothd` PID while the physical controller was still captured. That fresh
process found the virtual device by its internal product string, called
`BTDeviceOpen`, configured it, then sent Reset → FC79 → FCFE. The 16:04 replay
did not have that daemon transition: no 1205/re-enumerate event or virtual scan
occurred, and it stayed at configuration 0. So the fixed baseline is the
original identity/descriptors/HCI profile plus the daemon re-enumeration/restart
transition; do not vary USB descriptors to address this difference.

The trace also captured one post-shutdown unrecoverable UserHCI exception,
attributed by the runner to `AppleUSBUserHCI@80000000` after the client logged
clean shutdown. It was not observed during active traffic. The physical Intel
controller was reclaimed by `bluetoothd` after the run. `BlueToolFixup 2.7.3`
and `IntelBluetoothFirmware 2.5.0` were loaded, so this is not an unmodified
macOS baseline.

Added and ran a strict product-string A/B case. It preserved generic VID/PID,
the exact captured Intel descriptors, generic HCI response profile,
capture-first order, automatic configuration, and no daemon restart; only
`iProduct` changed to `USB Bluetooth Adapter`. The candidate enumerated and
the product string was read, but the device remained at configuration 0;
`bluetoothd` did not find/open it, and no HCI command reached USB/IP. This
shows that the neutral name does not reach the Intel standard-HCI path on this
host. Combined with the internal-name run, it supports (but does not prove
across macOS versions) that the exact internal product string is part of the
candidate-selection path here. The remaining live path still enters Broadcom
VSC handling, where the synthetic FCFE reply is not validated. Matching the
physical Intel HCI capture alone cannot resolve that mismatch: that capture
contains neither FC79 nor FCFE.

The fresh-daemon neutral-name run has now completed. The server configured the
virtual device and captured the string, but `bluetoothd` scanned it at
`0x80100000`, logged `FoundBluetoothInterfaces() = false`, set
`gUseInternalController`, and returned false. The daemon PID changed as
requested; it then logged that the external dongle was not found. There was no
`BTDeviceCreate`, `BTDeviceOpen`, or HCI command. The trace contains many
exclusive-open conflicts, including ChatGPT and Chrome attempts on the virtual
node. They make this run noisy, but the logs do not establish that they caused
the daemon's interface-scan rejection.

The 15:54 internal-name **restart** replay did not reproduce the known attach
milestone: its virtual device remained at configuration 0, the USB/IP trace
contains descriptor/string reads only, and no virtual `BTDeviceOpen`, HCI Reset,
FC79, or FCFE occurred before the restart attempt. `launchctl kickstart -k`
then exceeded the runner's 12-second CLI timeout while `bluetoothd` was logging
normal `Termination imminent` shutdown messages. The runner released capture
during cleanup, so this run says nothing about the HCI response path. The
restart handling now checks the daemon PID after a CLI timeout and continues
only if launchd demonstrably replaced the process; it preserves the timeout
diagnostic in the run folder.

The 16:04 rerun without a forced daemon restart confirms why that baseline did
not advance: the device enumerated with the exact 200-byte captured Intel
configuration and returned `Bluetooth USB Host Controller`, but it remained
at configuration 0 throughout capture. There was no virtual interface scan,
`BTDeviceOpen`, or HCI command. The only `BTDeviceCreate`/`BTDeviceClose`
lifecycle markers occurred after capture release during recovery. The analyzer
classifies this as `usb-configuration-not-proven`; it is not evidence against
the HCI replies. A competing USB open was also logged (ChatGPT request, Chrome
process/owner); the report does not establish that it caused the missing scan.
Together these runs show that the old `BTDeviceOpen` result has not yet been
reproduced under the current no-restart sequence, while the restart attempt was
cut short by the runner timeout. Neither run tested HCI response handling.
Repeat the internal-name capture-first run with a fresh daemon; the patched
runner will accept a CLI timeout only if its PID check confirms the restart:

```sh
bash "$HOME/Desktop/VirtualSerialPortCables/MacOS-Virtual-USB-Bluetooth-Controller-Dongle/Run-Internal-Name-Capture-Hold-Clean.command" --internal-name-restart
```

## Verified in local experiments

1. A physical built-in Intel USB Bluetooth controller was observed as VID/PID `8087:0032` on the test iMac. A capture/release operation can make `bluetoothd` close/reopen it; this is a diagnostic ownership operation and can briefly disrupt Bluetooth.
2. A generic virtual candidate using VID/PID `CAFE:4011`, a test product label, and the captured Intel interface layout reached `BTDeviceOpen` at virtual LocationID `0x80100000` in the 2026-12-13 capture-first experiment.
3. The 21:19 experiment showed an EP0 class/interface request (`bmRequestType=0x21`) after open. Two implementation defects were fixed: a long-held read lock during a pending interrupt-IN network poll blocked EP0 forwarding, and the emulator rejected interface-recipient class requests. Focused regression tests covered both.
4. In the 21:41 run the server received HCI Reset bytes `03 0C 00`; the emulator returned Command Complete `0E 04 01 03 0C 00` over interrupt IN, with successful USB/IP completion.
5. The next command was Broadcom vendor opcode `0xFC79`, parameterless. The old response returned status `0x01`; logs showed the daemon's verbose-config query failed and HCI initialization stopped/retried.
6. In the 22:23 capture-first run, `bluetoothd` identified `CAFE:4011` at virtual LocationID `0x80100000`, called `BTDeviceOpen`, and issued `SET_CONFIGURATION(1)`. The runner issued no configuration command and launched no interface probes. The HCI sequence reached `0x0C03 → 0xFC79 → 0xFCFE` twice, confirming that the synthetic `0xFC79` reply lets this startup path advance.
7. The Broadcom-identity test requested `0xFCFE` selector `0x04`. In the 23:51 fresh-daemon run the emulator replied with status 0 and bytes `04 00`; `bluetoothd` immediately logged `hciapi.c:1825` asserting that another byte was available, then retried the same sequence in a new daemon process. Public PacketLogger traces identify selector `04` as “Read Current Bluetooth Mode” and show the host continuing with “Not in UHE Mode” plus further `FCE9` commands, but contain no raw event bytes. Subsequent hardware replays tested status-plus-mode `00` and status-plus-mode `01`; both also assert in `bcm_vsc.c:1185`. The exact response is still unknown. These Broadcom experiments are separate from the captured built-in Intel startup profile.
8. A new PacketLogger capture on 2026-12-13 recorded the built-in `8087:0032` controller after it was reclaimed by `bluetoothd`. It contains a successful HCI Reset and a longer Intel startup sequence (standard BR/EDR and LE queries, policy setup, advertising and scanning). The capture-backed replay found one byte-level mismatch: `LE Set Extended Scan Enable` (`0x2042`) returned two command credits on the built-in controller, while the Intel emulator profile returned one. The Intel profile now returns two for that opcode. One regression test compares all 42 byte-comparable command/response pairs; a second replays all 99 captured command records in order, using synthetic neutral values only for redacted input fields and checking the captured response bytes or redacted-response shape. A sanitized packet-level derivative is in `captures/intel-8087-0032-startup-2026-12-13-sanitized.json`. The capture does not establish that the virtual device was selected, and its later payloads include transient data deliberately removed from the derivative.
9. In the 23:10 Intel-clone run on 2026-12-13, the configured virtual `8087:0032` device received EP0 commands `FC05 FF` and `FC52 87 0C 00 00 00 00 00 00`, followed by two interrupt-IN events. The trace records no standard HCI Reset. `IntelBluetoothFirmware` selected configuration 1, while `bluetoothd` did not own the virtual USB node; its only `BTDeviceOpen` marker was in recovery after the capture window and is not attributed to the virtual node. The host had both `IntelBluetoothFirmware` and `BlueToolFixup` loaded, so this is evidence about that modified host, not stock macOS. A second launcher was accidentally started while the first capture still held the physical controller; its `IOUSBHostErrorDomain -536870183` (“exclusive open”) result is a capture collision and must not be interpreted as a descriptor or entitlement failure. The detailed root-run report is local-only under `.mac-toolchain/` because it contains host diagnostics.
10. The 23:31 A/B changed the virtual identity to generic `CAFE:4011` while keeping the Intel-reference descriptor profile but omitting strings. The virtual node enumerated and was explicitly configured, but `bluetoothd` did not call `BTDeviceCreate`/`BTDeviceOpen` or send HCI; it set `gUseInternalController=TRUE` and found no external dongle. `IntelBluetoothFirmware` did not select the virtual node (zero virtual configuration matches); its one selection occurred on the physical device after capture release. A stale analyzer path initially hid the descriptor comparison; after correcting it, the virtual 200-byte configuration and 12-byte BOS are exact matches for the sanitized physical reference. The 18-byte device descriptor differs in the VID/PID bytes and in `iProduct=0` (no string). In the saved 21:40 run, the same generic identity and same configuration/BOS, but `iProduct=1` plus `Bluetooth USB Host Controller`, reached `BTDeviceOpen` at the virtual LocationID; HCI Reset and `FC79` followed within milliseconds. The 23:43 repeat with that product string did not reach `BTDeviceOpen` while the original `bluetoothd` process remained alive, so the string alone is not sufficient; the earlier result also coincided with a fresh daemon process during capture. The capture still leaves the physical node in IORegistry and exclusive, so it is not a true single-controller state. Full comparison and exact replay command are recorded in `docs/BLUETOOTH-VIRTUAL-ATTACH-RETHINK.md`.

11. The 23:43 replay used that product string, exact reference configuration/BOS, and explicit configuration, but the original `bluetoothd` PID stayed alive throughout the physical capture. No virtual scan, open, or HCI packet occurred. Only after capture release did the daemon log remove/destroy/close and a new `DeviceFoundCB`/`BTDeviceCreate` without `BTDeviceOpen`; these recovery markers were not location-attributed to the virtual node. This corrects the earlier inference: product string alone is not sufficient. The earlier 21:40 attach also had a fresh daemon process during capture after a `DeviceRequestAsync`/re-enumeration failure. A new launcher mode now keeps the product-name profile and explicitly restarts `bluetoothd` after virtual configuration while physical capture is still active, isolating the fresh-scan factor. The unrelated `usbaudiod` exclusive-open errors in this run were on the MOTU M4, not the Bluetooth controller. See `docs/BLUETOOTH-VIRTUAL-ATTACH-RETHINK.md`.
12. The 23:51 fresh-daemon run now directly attributed `BTDeviceOpen`, configuration, and HCI traffic to the generic virtual node at UserHCI location `0x81100000`: after successful Reset and FC79 replies, the host queried FCFE selector 04. The synthetic FCFE reply was followed within milliseconds by the HCI parser assertion `ByteStream_NumReadBytesAvail(*pBs) >= 1`. The same sequence repeated three times; after physical capture release, `bluetoothd` opened the physical Intel device. Thus virtual attach is established through the first vendor-specific initialization command, but stable controller adoption is not. See the sanitized excerpt and analysis in `docs/BLUETOOTH-VIRTUAL-ATTACH-RETHINK.md`.
13. In the 2026-12-14 13:34 run, the wrapper did not report building a server and the wire trace still carried the stale FCFE response `0E 06 01 FE FC 00 04 00`; it could not test the then-current source candidate. The wrapper was changed to rebuild the server from `./src` every run. The follow-up 13:39 run confirmed that fix: the newly built emulator sent `0E 05 01 FE FC 00 00` on three FCFE attempts, yet `bluetoothd` still asserted at `bcm_vsc.c:1185` (`ByteStream_NumReadBytesAvail(*pBs) >= 1`) after each response and retried with a new daemon process. Thus the one-byte candidate was tested and failed; the unknown requirement is the proprietary response format/content, not a stale binary. The HCI/USB trace and daemon marker align in time, but the report's sampled exclusive owner was null and identifies concurrent exclusive-open conflicts, so process attribution remains correlated rather than proven by ownership alone.
14. The next 2026-12-14 run set `VCOM_BROADCOM_FCFE_RET_HEX=00:01`; the freshly built server confirms it returned `0E 05 01 FE FC 00 01`. `bluetoothd` again asserted at `bcm_vsc.c:1185` and retried. This is a second failed Broadcom response guess. It is not a replay of the built-in controller: the saved `8087:0032` PacketLogger capture identifies the manufacturer as Intel (`0x0002`) and shows a standard Intel startup sequence beginning Reset → Read Local Version → Read Supported Commands → Read BD_ADDR → Features/LE/Buffer queries, with no `FC79` or `FCFE`. A new wrapper mode selects the existing capture-derived Intel response profile with the generic Intel-reference USB descriptors and internal product string. This tests matching captured Intel answers without spoofing a Broadcom chipset response.
15. In the 2026-12-14 14:15 capture-first run (`generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s`), `bluetoothd` logged `BTDeviceOpen` and configured `Bluetooth USB Host Controller` at the virtual location `0x80100000`. The USB/IP trace then recorded Reset (`0x0C03`), Broadcom `FC79`, and Broadcom `FCFE` selector `04`. The `FCFE` success response was `0E 05 01 FE FC 00 00`; immediately afterward `bluetoothd` asserted in `bcm_vsc.c:1185` while parsing the unobserved Broadcom response. The run did not show a durable exclusive owner, so it establishes that the virtual candidate reached open/configuration and HCI initialization, not stable active-controller adoption. The Intel reference capture contains neither Broadcom command. The Intel-only emulator profile now returns HCI `Unknown HCI Command` for `FC79` and `FCFE` instead of advertising synthetic Broadcom success; this is a crash-avoidance/interoperability experiment, not a byte-for-byte capture-derived answer. A live rerun is still needed to see whether `bluetoothd` exits the Broadcom parser cleanly or rejects the candidate.
16. The 2026-12-14 14:31 run used the capture-backed Intel HCI profile but still reported the exact product name `Bluetooth USB Host Controller`. It opened the virtual candidate, completed Reset, then sent `FC79`; the emulator returned Unknown HCI Command and `bluetoothd` stopped initialization. The Intel hardware capture has no `FC79`. BrcmPatchRAM PR #39's reverse-engineering notes indicate that this exact product name selects the internal-controller classification path, where `bluetoothd` performs `FC79` chipset detection. The subsequent controlled neutral-name A/B is recorded below.
16. The 13:56 PacketLogger run on 2026-12-14 captured 79 HCI commands after `bluetoothd` reclaimed the physical Intel `8087:0032` controller. FIFO pairing by opcode produced 79 matching Command Complete/Status events across 48 opcodes; four unpaired Command Complete events were excluded because their source was not established. The sanitized fixture redacts the physical BD_ADDR, local name, random LE addresses, and identifying advertising payloads. `TestIntelReattachCaptureResponses` compared all 79 emulator replies against captured events, masking only the six BD_ADDR bytes. The targeted replay and full `go test ./src` suite passed. The Intel response profile remains behind local test-only flags. This establishes parity for this recorded exchange, not every request possible in other host states, and does not prove that the virtual device was selected.
17. The same capture separates the physical reattach failure from the successful reference trace: before the script's forced daemon restart, the existing `bluetoothd` process repeatedly logged status `1205` for LE Extended Advertising Parameters (`0x2036`) and Enable (`0x2039`), then reported that advertising failed. After the restart, the new daemon process produced the PacketLogger sequence and the recovered snapshot showed `bluetoothd` owning the physical controller. Therefore the 79-command fixture is a fresh-daemon startup/recovery reference; the `1205` storm belongs to the prior failed reattach phase and is not an emulator response to copy.
18. In the 2026-12-14 15:34 neutral-name capture-first run, USB enumeration and descriptor/string reads succeeded, but the virtual node stayed at configuration 0. `bluetoothd` did not scan/register/open it; USB/IP observed 11 setup/descriptor submissions and zero HCI commands. The clean shutdown produced one UserHCI exception after the client shutdown marker, none during active traffic. This A/B does not test HCI response correctness because the transport never opened.
19. In the 2026-12-14 15:50 fresh-daemon neutral-name rerun, macOS configured the generic virtual node and `bluetoothd` explicitly scanned `CAFE:4011` at location `0x80100000`. It logged `FoundBluetoothInterfaces() = false`, set `gUseInternalController=TRUE`, returned false, and reported no external dongle. The forced `bluetoothd` restart changed PID as expected, but did not change selection. The node had no daemon owner, `BTDeviceOpen`/`BTDeviceCreate` markers, or HCI traffic. ChatGPT/Chrome and other processes generated exclusive-open contention against the virtual and physical USB nodes; the correlation is recorded as noise, not causal proof. The internal-name capture-first baseline with the same descriptors did reach `BTDeviceOpen` and HCI Reset, so a same-restart internal-name A/B is now prepared.

The raw local USB/IP log excerpt is sanitized and included in `captures/`. Host Unified Logs, IORegistry dumps, full PacketLogger sessions, actual BD_ADDR values, machine names, and process IDs are excluded.

## New test profiles added after the 21:41 run

The matrix includes capture-first generic-ID cases using the Intel response profile. The profile now reproduces the 79 paired responses in the 2026-12-14 physical-controller capture; outside that recorded window it remains partial. `FC05`/`FC52` firmware-version replies remain synthetic because the reattach capture does not contain those commands.

Three additional Broadcom-family rows vary only the USB VID/PID on the existing BCM20702 descriptor/HCI fixture (`0B05:17CB`, `0A5C:6417`, `0A5C:217D`). They are identity-routing tests, not complete emulations. Their known limitations and source references are in `NATIVE-CHIPSETS.md`.

The synthetic Intel response profile now uses a synthetic locally administered BD_ADDR. The test machine's physical controller address has been removed from the public-prep source tree.

The control run on macOS 26.7.4 used the Intel response profile and the internal-controller product string. The fresh client configured the virtual device explicitly, logged 15 USB/IP submissions and shut down cleanly. The run did not observe a daemon open or HCI Reset. The earlier capture-first run that reached Reset also used explicit configuration. An automatic-configuration run therefore measures whether the OS configures the device as well as whether the daemon selects it.

The Go test suite covers USB/IP ACL through SBC decoding to PCM, AVDTP negotiation, sample input/output through the SCO bridge, and HFP service initialization. These tests run against the emulator and use synthetic host traffic.

### 2026-12-14 14:55: External-product Intel-reference attach run

The capture-first run used VID/PID `CAFE:4011`, the captured Intel USB metadata, the non-internal product name `USB Bluetooth Adapter`, the Intel HCI response profile, and automatic USB configuration. Enumeration and `SET_CONFIGURATION(1)` succeeded. `bluetoothd` discovered the candidate and then restarted, but no virtual `BTDeviceOpen` was attributed, no HCI command reached USB/IP, and no interrupt-IN request reached endpoint `0x81`. The run therefore stops before testing any Intel HCI response or firmware behavior. `FoundBluetoothInterfaces=false` was logged for the virtual candidate and other candidates; that marker alone is not treated as the cause.

The byte comparison exposed one actual descriptor defect: the virtual configuration was 223 bytes while the captured Intel configuration is 200 bytes. The virtual descriptor had an extra interface-0 alternate setting 1 containing two bulk endpoints (`0x02`/`0x82`). Removing exactly that 23-byte alternate setting makes the remaining captured configuration descriptor bytes match, apart from the updated total-length field. The cause was in `main.go`: enabling the Intel HCI response profile implicitly enabled the optional Bulk Serialization alternate. That coupling is removed; the alternate is now present only in the explicit `--intel-usb-bulk-alt-test-profile` case. The separate captured Intel reference function already describes the 200-byte topology.

The trace also shows successful `SET_INTERFACE(0)` requests for interface 1 during discovery. They are control requests, not HCI traffic. During the capture window, the physical Intel device was exclusively held by the capture process, so `bluetoothd`'s failed opens of that physical node are expected for this test and do not diagnose the virtual candidate. The follow-up run after fixing the extra HCI alternate is recorded below.

### 2026-12-14 15:06: Exact configuration, but competing USB client

The rerun after the descriptor fix served the captured 200-byte Intel configuration and 12-byte BOS exactly; only the intended USB identity/product-string bytes differ. Automatic configuration and the repeated `SET_INTERFACE(0)` requests for interface 1 succeeded. `bluetoothd` discovered the virtual candidate but did not open it or send HCI; it continued its internal-controller path. The familiar `FoundBluetoothInterfaces=false` scan marker remains non-decisive by itself.

This run is not a clean selection test: the kernel log says the virtual node was already held exclusively by PID 806 (`ChatGPT`) while **Google Chrome** was the process whose open attempts were rejected. Separate attempts to open the physical Intel controller were rejected because the capture helper owned that device. The log does not show that `bluetoothd` itself made those rejected open attempts, so the ChatGPT/Chrome conflict is a concrete competing-client condition, not proof of the reason `bluetoothd` did not select the candidate. The analyzer now records the requesting process separately from the existing exclusive owner to preserve that distinction. Repeat the attach with ChatGPT and Chrome fully quit during the capture window before drawing a conclusion about descriptor matching or HCI initialization.

## Not established

- Whether a generic USB/IP-backed device can become the active system Bluetooth controller on current macOS in a stable, supported way.
- What exact `0xFCFE` return format/content Apple expects. Three tested success responses (`04 00`, one `00` mode byte, and one `01` mode byte after status) are followed by the same parser assertion. Public traces identify selector `04` as “Read Current Bluetooth Mode” and show subsequent `FCE9` requests after a valid response, but omit raw return bytes. This path is not the built-in Intel controller's captured startup path.
- Whether this emulated controller can complete pairing, ACL/L2CAP, A2DP, HFP/SCO, or expose CoreAudio devices through the native stack.
- Whether the built-in Intel firmware preflight proceeds past the synthetic `FC05` reply on this host. The 23:10 run reached `FC05`/`FC52`, but does not attribute those packets to `bluetoothd`, and the reply TLV is deliberately synthetic.
- Whether DriverKit is necessary for specific features, whether the current entitlement allows every needed transfer, or whether Apple would grant the required entitlement for App Store distribution.
- Any broad claim that `AppleUSBUserHCI` categorically blocks all isochronous transfer use. Earlier claims based only on absence of a command were hypotheses, not proof.
- The assertion that `FoundBluetoothInterfaces=false` by itself indicates failure; it appeared in some unrelated/internal scan logs and needs context.

## Corrections to earlier working assumptions

- `BTDeviceOpen` is an important transport milestone, not proof of successful HCI initialization or active-controller selection.
- An observed HCI Reset must be attributed by matching the USB/IP trace, virtual LocationID, daemon logs, and ownership snapshot. A separate diagnostic probe's Reset is not daemon adoption.
- Advertising a Broadcom manufacturer ID or returning a Broadcom-shaped test response is compatibility experimentation, not a valid hardware clone.
- USB configuration/endpoint presence does not establish that the HCI driver selected or successfully used those endpoints.
- Audio-over-Bluetooth requires more than controller attach: the relevant profiles, codec negotiation, data transport, routing, and system audio integration must all succeed.

## Host environment and privacy

The tests were run on an Intel iMac reported as macOS 26.7.4 in a terminal transcript. Host identifiers and personal addresses are intentionally not repeated here. Other logs in the historical corpus may reflect different dates, configurations, or daemon states; compare their metadata before drawing conclusions.

### 2026-12-14: local FCFE/UHE control-flow disassembly

Read-only disassembly of the x86_64 `bluetoothd` slice locates `_BCM_ReadFWInfoParser` and `initVSCmdReadFWInfoCurrentUHEModeCB` in the daemon's embedded MobileBluetooth stack, not in the local `IOBluetoothFamily.kext` image. The callback rejects nonzero OI status, requires the first parsed byte to be selector `0x04`, then requires and consumes one more byte from the remaining read stream. That final byte is compared with `0x02`; equality takes the normal success completion path, while other values enter the “Bluetooth Controller in UHE mode” logging/error path with internal status `0x277` (decimal 631). The callback ignores its second parsed-byte argument. This explains why a reply that ends immediately after `status, selector, second-field` can assert for one remaining byte, while `status, 04, second-field, one-byte-value` has the minimum shape needed by this callback. It does not settle the meaning of the ignored field or prove which bytes the USB event layer passes to the parser.

The 18:31 capture's `FCFE` return parameters `00 04 00 02` provide that minimum shape. If the event is decoded into the inspected callback as expected, final byte `02` selects its success path. The daemon then sent `0x1001`; no FCFE-specific failure, `wrong infoType`, UHE error, or parser assertion appears in that run. This is the strongest local parser-derived success candidate so far, but not a hardware-captured FCFE value. The next standard command had a separate `ReadLocalVersionInformation` status failure. Its 9-byte HCI return structure was present on USB/IP with status zero, so investigate its parser/semantic expectations separately. The following `SetEventMask` error has no corresponding `0x0C01` request in the server trace; changing an emulator reply for a command that was never observed would be unjustified.

The current Intel host's Boot KC contains the `IOBluetoothFamily` fileset. Intel-host `kmutil emit-macho` does not support extracting it, so it was extracted read-only with a temporary local script. It contains generic HCI parser/USB-transport symbols but none of the FCFE/UHE strings found in `bluetoothd`. The extracted binary and full disassembly are intentionally excluded from the repo. A matching KDK was not installed locally; Apple distributes build-specific KDK packages from the Developer downloads portal, and no exact-build package was available through the public source checkout. The public [AppleBluetooth/IOBluetoothFamily](https://github.com/AppleBluetooth/IOBluetoothFamily) checkout is partial macOS 10.15.7 code and is used only as historical reference; its README warns it is incomplete and unsuitable for commercial use.

The same read-only Kext analysis found a separate HCI event/result parser: Command Complete (`0x0E`) routes vendor OGF `0x3F` results to `_ParseVendorSpecificCommand`. Its FC79 branch unpacks `bbbWW` (seven bytes), independently confirming the FC79 result length. Its FCFE branch selects a typed parser from result-buffer byte offset `+2`; type `0x04` uses `bbbW` and reports a six-byte decoded-result size. The standard Read Local Version branch uses `bbHbHH` (nine bytes including status). These are Kext-local parser layouts; their offsets have not been reconciled with `bluetoothd`'s callback stream, so they are recorded as constraints for further analysis rather than used to lengthen/change the emulator's FCFE response. See `docs/HCI-VENDOR-RESPONSE-RESEARCH.md`.

Further control-flow tracing found that the `SetEventMask` initializer checks an internal controller-state byte before invoking command scheduler ID `0x36`; its send branches are guarded by state values (`(state & 0xFE) == 0x04` or `state >= 0x06`). A nonzero scheduler result produces the log, so a `SetEventMask` error without a corresponding USB/IP `0x0C01` packet can arise before wire submission. Follow-up shows the version callback stores callback-buffer byte `+4` at state offset `+8`, the same byte used by the gate. Under the standard HCI Read Local Version return layout, byte `+4` is LMP Version; the recorded response would store `0x0C`, which passes the `>= 0x06` branch. If the callback sees that standard byte alignment, “state too low” is unlikely and the missing USB/IP submit instead points to scheduler rejection before transport submission. That alignment is not yet proven, and status `46` remains unmapped. The callback success path checks HCI version >= `0x02`, then copies fields at offsets 2, 4, and 8; it does not expose a manufacturer-ID check there. The captured `0x1001` response has the nine-byte length required by both the Kext's `bbHbHH` parser and the standard response structure. Public Open Interface status definitions map 408 to `OI_STATUS_INVALID_STATE`, and an independent macOS 26.7.3 Intel-controller trace logs this status with “but we move forward” before continuing HCI initialization. So 408 alone is not necessarily fatal. See `HCI-VENDOR-RESPONSE-RESEARCH.md` for evidence and caveats.

Address-level follow-up: in this `bluetoothd` slice the state-gated routine is at `0x1001711E4`; its RIP-relative load resolves to `0x100B53088`, and the tested state byte is at `0x100B53090`. The nearby Page-2 Event Mask initializer at `0x100171304` uses the same byte and only schedules command ID `0x7E` for states `>= 0x0C`. An initializer at `0x10015D244` clears a 16-byte region beginning at `0x100B53088`. These are private addresses/state, not USB descriptor fields or HCI payload bytes; without a runtime snapshot the attach's actual state and its transition source remain unknown. See the expanded trace in `HCI-VENDOR-RESPONSE-RESEARCH.md`.

The shared dispatcher at `0x100173498` resolves IDs via the descriptor table and inserts command records into an internal HCI queue; a separate queue pump handles credits, expected-event bookkeeping, dark-sleep state and transport readiness before calling the HCI interface sender. It explicitly allows scheduler ID `0x36` through its small-ID branch, and `0x0C01` is on the queue's dark-sleep bypass list. Thus the absence of USB/IP `0x0C01` is consistent with a host-side queue/readiness failure before USB, but the currently observed status `46` is not mapped to any one guard. No HCI reply change is justified by this disassembly. See `HCI-VENDOR-RESPONSE-RESEARCH.md` for addresses and evidence limits.

For descriptor ID `0x36`, the local record's `+0x10` selector is zero, so this path calls `genericCommandFormatter` at `0x10017A544`. The visible formatter and dispatcher error constants (`0x68`, `0x267`, `0x67`, `0x268`, `0x273`, `0x274`, `0x28F`) and queue returns (`0x263`, `0xE7C`) do not include decimal `46` (`0x2E`). This rules out those literal branches as direct explanations, but not a dynamic lower-layer return or a different runtime call path. The source of `46` remains unresolved.

Resolved the scheduler mapping from the local descriptor table: ID `0x36` maps to opcode `0x0C01` (Set Event Mask), and ID `0x7E` maps to `0x0C63` (Set Event Mask Page 2). The descriptor uses 24-byte entries at `0x100B1C230 + id*24`; the opcode field at bytes 2–3 of ID `0x36` is `01 0C`. The no-submit observation therefore concerns the actual Set Event Mask command, but the error still occurs before a USB/IP transfer is logged. This does not identify which internal gate/queue condition returned the reported status.

Further x86_64 control-flow analysis now resolves the command payload too. The first call passes the eight-byte event mask `FF FF FF FF FF FF FF 1F` from `0x100A74B21`; the Page 2 call passes `FF FF FF FF FF FF FF 3F` from `0x100A74B29`. The `e` format branch in `genericCommandFormatter` dereferences the variadic pointer and copies a full 64-bit value, so this path does not truncate the mask. Corrected the RIP-relative target addresses by calculating from each instruction's end address. This is host-side command construction evidence only: neither command reached the virtual USB/IP server in the failed attach trace. The nearby literal `0x2E` is also used as a logging category selector; it must not be confused with the `%!`-formatted nonzero return from the scheduler. See `HCI-VENDOR-RESPONSE-RESEARCH.md` for the address derivation and remaining unknowns.

Continued tracing the sender boundary: queue-pump call `0x10017FD2A` invokes wrapper `0x1001701E7`, which dispatches through the HCI interface function-table slot at offset `+0x30` via `0x10014C13E`. A nonzero callback result propagates into the queue error path and the `OI_HCIIfc_SendHciCommand failed` log; the concrete callback implementation is runtime-selected and not resolved by this image. Separately, status `1205` is named `OI_HCITRANS_IO_ERROR` in the Open Interface status header. This maps the status domain, not the underlying transport operation. No emulator response bytes were changed because the relevant failed commands were not observed on USB/IP.

## 2026-12-15 02:41: A2DP and HFP profiles reach CoreAudio; media is still unproven

The live run `generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s.j3jrtqez` reused the known headset-visible USB/HCI profile. The 200-byte configuration descriptor hash matched the captured Intel reference. `bluetoothd` opened the virtual candidate twice at UserHCI location `0x80100000`; the runner observed the virtual USB device configured and owned by `bluetoothd`. The emulator recorded 166 HCI commands and 226 interrupt events. Its analyzer observed `Stack initialization complete` twice during the capture and no HCI-initialization-failed marker. This is strong evidence that the attach/HCI path is working on this host, which had `BlueToolFixup 2.7.3` and `IntelBluetoothFirmware 2.5.0` loaded; it is not a stock-macOS result.

The first native `IOBluetoothDevice.openConnection()` attempt timed out after 30 seconds; the retry connected and completed SDP. macOS reported both A2DP Sink (`0x110B`, AVDTP PSM `0x0019`) and HFP Hands-Free (RFCOMM channel 1) records. The AVDTP trace progressed through Discover (`0x01`), Get All Capabilities (`0x0C`), Set Configuration (`0x03`) and Open (`0x06`). The HFP RFCOMM service-level exchange completed through `AT+BRSF`, `AT+CIND`, and `AT+CMER`. CoreAudio then listed `Virtual Bluetooth Headset` as a default Bluetooth output (2 channels, 44.1 kHz) and input (mono, 8 kHz), and the helper selected it as output.

This establishes profile negotiation and CoreAudio endpoint publication, not audible speaker playback or microphone capture. No AVDTP Start (`0x07`) or RTP/SBC media packet was observed in the server trace. The HFP service-level connection likewise does not prove that an SCO/eSCO link or microphone PCM arrived. The run log explicitly says the bundled CoreAudio HFP/A2DP bridge helper was unavailable. Several vendor commands returned nonzero statuses (`0xFD3C`, `0xFC3B`, `0xFD47`, `0xFCE9`) while stack initialization and the profiles still progressed; do not convert these into unconditional successes without a protocol-specific reason. One retry and status `0x408`/Read-Local-Version log entries were nonfatal in this trace.

Added an opt-in follow-up probe that waits for the native helper's successful CoreAudio output-selection marker, writes a quiet three-second 440 Hz stereo WAV, and plays it with `/usr/bin/afplay`. It records the player result, whether AVDTP Start appeared, and the received SBC media-capture byte count. The known USB/HCI profile and the ordinary auto-connect mode are unchanged. Run from Terminal with:

```sh
bash Run-Internal-Name-Capture-Hold-Clean.command --internal-name-a2dp-probe
```

The probe only attempts playback after the named virtual output was selected. A successful `afplay` process plus AVDTP Start and nonzero SBC bytes proves media-channel activity; require a non-silent decoded PCM level and the expected 440 Hz tone to claim that the probe audio reached the emulated speaker. Microphone testing remains separate: the CoreAudio helper must be available, HFP must request SCO/eSCO, and the USB/IP/UserHCI isochronous path must actually carry packets before claiming microphone audio.

The December 15 `--internal-name-a2dp-probe` run established a further milestone: virtual USB ownership by `bluetoothd`, HCI command traffic, AVDTP discovery/configuration/open/start, CoreAudio selecting `Virtual Bluetooth Headset`, and the A2DP bridge reporting active. `afplay` completed successfully. The first JSON report incorrectly said the SBC capture was absent because it looked in the server-output root; the media is written under `server-output/Cable-1/`. The captured RTP/SBC file is 294,984 bytes and the decoded stereo WAV is 308,480 frames at 44.1 kHz (6.995 seconds). Its measured RMS is only 2.3 PCM units and the 440 Hz probe component is absent, so this proves encoded A2DP media reached the emulator's decoder but does **not** prove the tone reached it or that audible output works. The first summary bug is fixed; new matrix and CLI reports include the real `Cable-*` paths and decoded-PCM level/tone metrics to distinguish media traffic from actual audio samples.

`Bluetooth-Lab.command` and `tools/Bluetooth-Lab.py` provide a persistent interactive test bench. The known USB/IP server runs independently of the bounded physical-controller capture; CLI commands can adopt, connect/query SDP, route CoreAudio, play a probe, inspect redacted live logs, and stop components separately. The `exit` command intentionally leaves the USB/IP server running; `server stop` stops it explicitly. Raw logs remain local under the ignored `.mac-toolchain/Bluetooth-Lab/` folder.

## 2026-12-16 18:11: Capture-first internal-name rerun

The run `generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s.179buq7w` used VID/PID `CAFE:4011`, the captured Intel USB descriptor set, the internal product string, and the Intel HCI emulation profile. USB configuration succeeded. `bluetoothd` logged two `BTDeviceOpen` events attributed to virtual LocationID `0x80100000`; the active snapshot showed configuration 1 and `bluetoothd` as exclusive owner. USB/IP observed HCI Reset, 235 control-side HCI commands, and 297 interrupt-IN events. The log analyzer counted two `Stack initialization complete` markers and zero HCI-initialization-failed markers. However, the controller-selection result remained `internal-path-selected`, with two `External Bluetooth dongle was not found` markers. This is evidence of a virtual open and HCI initialization attempt, not durable selection as the Mac's primary controller.

The virtual headset did connect: `bluetoothd` configured SBC at 44.1 kHz, opened the A2DP streaming channel, and published the audio device. The during-capture System Profiler snapshot listed `Virtual Bluetooth Headset` as the default output. However, the opt-in A2DP probe timed out waiting 35 seconds for its CoreAudio output-selection marker, so `afplay` did not run. No AVDTP Start, RTP/SBC media packets, or decoded PCM were captured. Thus profile setup and output publication succeeded, but this run contains no actual A2DP media transfer. The output-inventory/marker mismatch identified a test-harness gap. The runner now allows a verified System Profiler default-Bluetooth-output record for the exact target name as an alternate playback gate; the new unit tests verify this fallback and reject non-default or non-Bluetooth outputs. The fix is not yet validated by a new live run.

Non-success HCI command responses included `0xFD3C` (status `0x0C`), `0xFD47` (status `0x01`), repeated `0xFCE9` (status `0x11`), and `0x1408` (status `0x01`); stack-init log markers do not establish that these vendor commands were accepted. The USB/IP trace alone cannot name the sender, so HCI traffic is correlated with the daemon's exact-location `BTDeviceOpen` and exclusive-owner snapshot rather than treated as self-attributing.

The USB/IP client logged clean shutdown. One AppleUSBUserHCI exception was attributed to after clean client shutdown, with none during active traffic. The report's recovered snapshot did not contain the virtual device. Case logs and `summary.json` are local-only under the ignored `.mac-toolchain/bluetooth-adoption-matrix/` directory.

## 2026-12-16 18:58: repeated four-identity capture-first matrix

The index `four-identity-matrix-20261216-185827/index.tsv` records four
sequential cases, all exit status 0. `CAFE:4011` had two virtual-location
`BTDeviceOpen` events, 229 USB/IP HCI commands, 233 interrupt events, and two
stack-init-complete markers. Broadcom `0A5C:21E8` had 1 / 159 / 163 / 1;
ASUS `0B05:17CB` had 1 / 184 / 188 / 1; CSR-style `0A12:0001` had 1 / 137 /
141 / 1. All four configured successfully, showed `bluetoothd` as owner of
the virtual USB device during capture, received HCI Reset, and had zero
HCI-initialization-failed markers.

This verifies that each identity reached the virtual open/HCI-start path
sequentially on this host. It does not show simultaneous controllers or
selection as a normal external dongle: all four still reported
`internal-path-selected` and `External Bluetooth dongle was not found`. Each
also had `status_408` and `read_local_version_failed` markers despite the
stack-init-complete marker. The host had `BlueToolFixup 2.7.3` and
`IntelBluetoothFirmware 2.5.0` loaded. The internal physical Intel controller
reappeared after every capture. Each clean client shutdown was followed by one
AppleUSBUserHCI exception, with none during active traffic. The per-case logs
and reports remain local under the ignored `.mac-toolchain/` directory.
