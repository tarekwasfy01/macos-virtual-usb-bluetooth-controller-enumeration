# Live controller adoption and A2DP test

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

This document records the macOS test workflow and dated live observations for
the USB/IP Bluetooth controller. It separates USB enumeration,
`bluetoothd` ownership, HCI initialization, profile/device connection, and
actual decoded audio.

## Latest successful live result

The maintainer reports a successful session on the development iMac in which
the emulated USB Bluetooth controller became active and emulated Bluetooth
audio devices connected. This supersedes the earlier capture-first-only
status as the project's latest outcome. The detailed sanitized run report and
correlated daemon/USB-IP logs for that session still need to be attached to
this guide; until then, preserve this as a maintainer-reported result and do
not use the older failed runs below to describe the current project state.

The reported audio-device connection confirms profile/device attachment, not
necessarily audible playback or microphone input. Verify those separately by
capturing AVDTP Start plus non-silent decoded PCM, and received SCO/eSCO PCM
for microphone input. Prior test runs and their specific host/configuration
conditions are retained below as historical context.

## Safety and prerequisites

- Run only on a development Mac where temporarily capturing the built-in USB
  Bluetooth controller is acceptable. Keep a wired keyboard and mouse
  available.
- Run from Terminal as the logged-in user, never by launching the whole
  runner under `sudo`. The runner asks locally for the temporary signing
  keychain password and for the short privileged capture. Do not put either
  password in arguments, scripts, repository files, or chat.
- The host-client needs Apple's USB host-controller development entitlement
  and a matching development profile. The script imports the local signing
  identity into a temporary keychain and removes that keychain afterward.
- Go, Xcode command-line tools, and the local USB/IP client source must be
  available. The runner defaults to the companion `../cmd/usbip-client`
  source and `../Package/mac/USBHostController.entitlements`; use
  `VCOM_CLIENT_SOURCE`, `VCOM_CLIENT_ENTITLEMENTS`, or `VBT_GO` to override
  those paths.
- These runs temporarily capture the built-in controller and restart
  `bluetoothd`. Wait for each recovery phase to finish before unplugging,
  closing Terminal, or starting another case.

## Focused four-identity adoption matrix

Run the four sequential profiles from this repository's root:

```sh
./tools/Run-Intel-Clone-Attach-Once.command --four-identity-matrix
```

The sequence keeps the Intel-reference descriptors and HCI response profile
fixed while varying the USB identity after the generic control:


- **Case** Generic control · **USB identity** `CAFE:4011` · **Configuration** Automatic
- **Case** Broadcom-family identity · **USB identity** `0A5C:21E8` · **Configuration** Explicit configuration 1
- **Case** ASUS BT400 identity · **USB identity** `0B05:17CB` · **Configuration** Explicit configuration 1
- **Case** CSR-style identity · **USB identity** `0A12:0001` · **Configuration** Explicit configuration 1


The index and per-case reports are written under
`.mac-toolchain/bluetooth-adoption-matrix/four-identity-matrix-*`. Judge each
case by the structured report and logs, in this order:

1. USB device present and configuration 1 succeeds.
2. `bluetoothd` discovers and opens the exact virtual device LocationID; the
   IORegistry owner sample during capture names `bluetoothd`.
3. HCI Reset and command/event traffic traverse USB/IP.
4. `Stack initialization complete` appears and no HCI initialization failure
   is logged.
5. The built-in controller returns after the capture is released.

Enumeration, a product-name match, `BTDeviceOpen`, or HCI Reset alone does not
prove the entire sequence. The Broadcom/ASUS/CSR rows only vary VID/PID on the
shared emulated profile; they are not chipset or firmware emulations.

### Recorded result: 2026-12-16

The focused four-case run completed with all four devices configured, opened
by `bluetoothd`, observed as owned by `bluetoothd` during capture, and sent
through HCI Reset to stack initialization. Each report recorded no HCI
initialization failure. This demonstrates that the virtual device was opened
and initialized through the internal-product-name compatibility path on that
host.

The same reports also recorded `External Bluetooth dongle was not found` and
the internal-controller fallback. Therefore these results do **not** show
that macOS selected the emulated VID/PID through its normal external-dongle
path. The tested host had `BlueToolFixup` and `IntelBluetoothFirmware` loaded;
this is not a stock-macOS or laptop-portability result.

After orderly client shutdown, each case logged an AppleUSBUserHCI termination
exception, then the physical Intel device re-enumerated. Treat that as a
teardown warning: if the host does not recover the built-in controller, stop
the matrix and do not proceed to later cases. The reports do not establish
that multiple primary Bluetooth controllers run concurrently; the matrix
tests candidates sequentially.

### Repeated four-profile run: 2026-12-16 18:58 (iMac)

The run indexed at
`.mac-toolchain/bluetooth-adoption-matrix/four-identity-matrix-20261216-185827/index.tsv`
completed all four cases with exit status 0. Each virtual device was configured,
opened by `bluetoothd` at its virtual location, observed with `bluetoothd` as
exclusive owner, and received HCI Reset. The analyzer counted a stack-init
completion in every case and zero HCI-initialization-failed markers:


- **Profile** `CAFE:4011` · **`BTDeviceOpen` count** 2 · **HCI commands** 229 · **Interrupt events** 233 · **Stack-init markers** 2
- **Profile** `0A5C:21E8` · **`BTDeviceOpen` count** 1 · **HCI commands** 159 · **Interrupt events** 163 · **Stack-init markers** 1
- **Profile** `0B05:17CB` · **`BTDeviceOpen` count** 1 · **HCI commands** 184 · **Interrupt events** 188 · **Stack-init markers** 1
- **Profile** `0A12:0001` · **`BTDeviceOpen` count** 1 · **HCI commands** 137 · **Interrupt events** 141 · **Stack-init markers** 1


This means all four identities reached the virtual-open/HCI-start path
sequentially. It does **not** mean four controllers were active together or
that macOS selected them as normal external dongles: every report still said
`internal-path-selected` and `External Bluetooth dongle was not found`. The
reports also contained `status_408` and `read_local_version_failed` markers,
so `Stack initialization complete` is a milestone, not proof of a clean,
fully supported controller session. The host had `BlueToolFixup` and
`IntelBluetoothFirmware` loaded.

The physical Intel controller was present and returned after each capture.
Each case recorded one AppleUSBUserHCI exception after clean client shutdown
and none during active traffic. The virtual node was removed during cleanup.
This is the current reference run for repeating the same sequential test on a
second Mac; copy the repository and its companion USB/IP client source there,
provide that Mac's authorized development signing inputs/profile, then run the
same `--four-identity-matrix` command from Terminal. Compare each case's
configuration, daemon owner, HCI Reset, stack-init, selection, and recovery
fields rather than only the process exit code.

## A2DP connection and media test

Run the known attach profile, connect to the emulated A2DP sink, select the
CoreAudio output after SDP confirms A2DP, and play a quiet 440 Hz tone:

```sh
./Run-Internal-Name-Capture-Hold-Clean.command --internal-name-a2dp-probe
```

The probe saves `a2dp-playback-probe.json`, the player log, and its temporary
WAV in the case directory under
`.mac-toolchain/bluetooth-adoption-matrix/`. The report also includes the
RTP/SBC capture, decoded PCM metrics, and the actual `Cable-*` capture paths.

Interpret these separately:

- `playback_gate` records whether the native selection marker or a verified
  default-output inventory allowed playback; `afplay_exit_status == 0` means
  the local player ran.
- AVDTP Start plus nonzero SBC capture: media packets reached the emulator.
- Non-silent decoded PCM with a strong 440 Hz tone-to-residual score: the
  generated test tone reached the emulator's decoder. This still does not
  prove acoustic sound from a physical speaker.

Earlier runs vary: one recorded 215,424 SBC bytes and 5.108 seconds of decoded
PCM with a clean 440 Hz tone (64.58 dB tone-to-residual); another later run
recorded 294,984 SBC bytes but decoded near-silence and no 440 Hz component.
The A2DP path has therefore produced real test-tone media, but it has not
been shown repeatable across runs. Re-run the probe on the target Mac before
claiming portable, reliable audio.

### Latest live run: 2026-12-16 18:11 (iMac)

The capture-first run used `CAFE:4011`, the captured Intel USB descriptors,
the exact product string `Bluetooth USB Host Controller`, and the Intel HCI
emulation profile. USB configuration succeeded. `bluetoothd` logged two
`BTDeviceOpen` events attributed to the virtual LocationID; the during-capture
IORegistry snapshot showed configuration 1 and `bluetoothd` as exclusive
owner. The USB/IP trace recorded HCI Reset and 235 control-side HCI commands
plus 297 interrupt-IN events. The analyzer found two `Stack initialization
complete` markers and no HCI-initialization-failed marker. This supports a
successful virtual attach/HCI initialization attempt on this modified host,
but it does not mean macOS selected the virtual device as its lasting primary
controller: the selection analyzer still reported the internal path and
`External Bluetooth dongle was not found`.

Bluetooth established the virtual headset connection and configured/opened an
A2DP SBC streaming channel: `bluetoothd` published the headset audio device,
and the during-capture System Profiler snapshot listed `Virtual Bluetooth
Headset` as the default output. However, the opt-in playback probe waited for
its expected native-helper selection marker, did not see it within 35 seconds,
and therefore did **not** run `afplay`. There was no AVDTP Start, RTP/SBC media,
or decoded PCM. This run proves connection/profile setup and CoreAudio output
publication, but does not test actual audio transfer. The discrepancy exposes
a gap in the probe gate: the CoreAudio inventory showed the target output as
default even though the marker was missing. The runner now checks System
Profiler for that exact Bluetooth output and permits playback only if it is
the current default. Unit tests cover the fallback and reject non-default or
non-Bluetooth routes. This harness change has not yet been confirmed in a new
live A2DP run.

Several vendor HCI commands returned non-success statuses, including
`0xFD3C`, `0xFD47`, and repeated `0xFCE9`; do not treat the successful
stack-init markers as proof that every chipset-specific command was accepted.
USB/IP records the device-side packets but cannot alone identify the sending
process; the `BTDeviceOpen` location attribution and daemon owner snapshot
provide the corroborating evidence for this run.

The client shut down cleanly. The report counted one AppleUSBUserHCI exception
after clean shutdown and none during active traffic. The physical controller
recovery snapshot did not show the virtual node; confirm the host's built-in
Bluetooth is usable before starting another capture. The detailed report and
logs are local-only under the ignored case directory named
`generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s.*`.

## Current coverage and gaps

The Go test suite covers HCI/USB/IP command paths, AVDTP negotiation, SBC/RTP
decode to PCM, and USB/IP ACL through A2DP audio output. The Python matrix
tests cover report attribution and the opt-in A2DP probe. Passing these tests
validates the emulator's code paths and test analysis; only the live runs above
exercise Apple's Bluetooth daemon and CoreAudio on a real Mac.

HFP service discovery and CoreAudio input publication have been observed, but
host-recorded microphone PCM has not been verified end to end. Do not infer
microphone functionality from HFP discovery or SCO endpoint descriptors.
