# Diagnostic tools

> Controller status — The Intel-reference virtual USB Bluetooth controller initialized on the tested Mac and connected virtual audio profiles. Live HFP PCM remains unverified. See [findings](../docs/FINDINGS.md).

## Controller identity/profile matrix

To compare the best-known generic attach profile against generic-name,
Broadcom-family, and CSR-style candidates, run
`./tools/Run-Intel-Clone-Attach-Once.command --controller-profile-matrix` from
Terminal. This is a sequential, capture-first diagnostic on the dedicated test
Mac; it temporarily makes the physical Bluetooth controller unavailable and
requires the matching development entitlement/profile. Case outputs and JSON
reports are saved below `.mac-toolchain/bluetooth-adoption-matrix/`. See
[`docs/CONTROLLER-PROFILE-MATRIX.md`](../docs/CONTROLLER-PROFILE-MATRIX.md)
for prerequisites, case definitions, and result interpretation.

For the focused four-case run from the latest live test (`CAFE:4011`,
Broadcom `0A5C:21E8`, ASUS `0B05:17CB`, CSR `0A12:0001`), use
`./tools/Run-Intel-Clone-Attach-Once.command --four-identity-matrix`. For the
separate baseband/SDP/A2DP playback probe, use
`./Run-Internal-Name-Capture-Hold-Clean.command --internal-name-a2dp-probe`.
Both commands must run in a logged-in user's Terminal so local signing and
sudo prompts stay in that session. The focused run's evidence and limits are
recorded in [`docs/LIVE-TESTING.md`](../docs/LIVE-TESTING.md).

The matrix tests emulator profiles, not real Apple/Broadcom silicon. In
particular, changing a VID/PID does not supply a chipset's firmware or prove
that stock macOS supports that USB device.

## Persistent interactive Bluetooth lab

Run `./Bluetooth-Lab.command` from Terminal. It builds and starts the known
Intel-reference USB/IP server if it is not already running; when needed, it
also builds/signs a fresh USB/IP host client and asks you to choose its
temporary keychain password. It then leaves the server running while the CLI
accepts independent commands. `exit` closes any active capture/attach and
leaves the server alive; `server stop` shuts it down. Pass
`--client /path/to/usbip-client-host` if the automatically selected local
USB/IP host client is not the correctly signed build for this Mac.

Useful commands inside the prompt:

```text
client build
adopt 120
bluetooth
bluetooth outputs
probe 3
logs server 80
logs bluetoothd 100
attach stop
server stop
```

`adopt` starts Unified Log collection, captures the internal Intel USB
controller, attaches virtual USB/IP radio `1-1`, and restarts `bluetoothd`
for a fresh selection pass. Capture is bounded to 120 seconds maximum; use
`capture stop` to release earlier. The server persists beyond capture, so the
same process can be observed through Bluetooth connection and audio tests.
`bluetooth` requests a baseband connection plus SDP and selects the named
CoreAudio A2DP output only if SDP reports an A2DP Sink. `probe` plays a quiet
tone and reports the SBC bytes received by the emulator; successful local
playback alone is not treated as proof of Bluetooth audio.

Run output and logs stay under the ignored
`.mac-toolchain/Bluetooth-Lab/` directory. ACL payload bytes are omitted by
the CLI log viewer; full local server logs remain available for analysis.
`client build` uses the project's local Apple Development signing identity via
the macOS signing tools, prompts you to set a fresh temporary keychain password
in Terminal, and stores the signed host client under the ignored lab folder.
The CLI accepts only a client with the local build checksum marker by default;
stale intermediate matrix clients are not automatically used.

## Split audio cable peers and quality capture

The normal headset profile stays a single Bluetooth identity. To test whether
macOS behaves better with separate routes, stop the persistent server after
the current attach/capture finishes, then start the lab with:

```sh
./Bluetooth-Lab.command --audio-cables 1 --sco-input-test-tone
```

This diagnostic profile advertises two distinct peers: `Cable 1 Input`
(A2DP Sink, shown as a macOS Sound output) and `Cable 1 Output` (HFP
Hands-Free unit, shown as a macOS Sound input). The emulator sends the HFP
AT-command sequence as the Hands-Free unit (`0x111E`); macOS is the Audio
Gateway. Pair both in macOS Bluetooth
settings, then run `bluetooth cable 1`. The command performs baseband + SDP,
selects the A2DP CoreAudio output and HFP CoreAudio input by peer address
first, then by a unique display-name match. This avoids selecting a stale
same-name CoreAudio route if macOS retained an old peer. If the name fallback
is ambiguous, the helper reports the candidates and leaves the current route
alone. Remove old Cable pairings before pairing the new `Cable 1 Input` and
`Cable 1 Output` identities.
`bluetooth outputs` and `bluetooth inputs` list the host routes separately.
The current profile uses a fresh peer-address generation so macOS does not
reuse the old HFP/CoreAudio name cached for the earlier address. Remove any
old Cable pairings before pairing the new `Cable 1 Input` and `Cable 1 Output`
identities.

`probe 5` plays a quiet 440 Hz tone through CoreAudio and reports SBC bytes,
decoded PCM duration/RMS/peak/clipping/near-silence/stereo balance, and the
440 Hz tone-to-residual score. With `--sco-input-test-tone`, the emulator sends
a deterministic 440 Hz PCM signal on SCO-IN (the simulated headset-to-Mac mic
direction), and records the exact PCM sent under
`Cable-1/Input/Received-SCO-PCM.wav`. The folder identifies the host input
route; its Bluetooth accessory is named `Cable 1 Output`. That WAV measures the generated transport
signal; it does not prove that an application successfully captured the
CoreAudio input route. The separate `Sent-SCO-PCM.wav` records the opposite
Mac-to-accessory direction in split mode.

Run `record-input 5 1` from the lab prompt after selecting the HFP input route.
The helper records that CoreAudio route to `Cable-1/Input/CoreAudio-input.wav`
and reports RMS, peak, clipping, near-silence, and 440 Hz tone-to-residual
metrics. macOS may show its microphone permission prompt the first time.

These are Bluetooth peers and host-created Bluetooth audio routes. Creating
independent system-wide virtual CoreAudio devices outside Bluetooth requires a
Core Audio driver plug-in; the AVAudioEngine bridge is only an audio client.

`Bluetooth-Lab-Audio-Cable.command` starts the one-cable profile and runs
`adopt 120`, pauses in the same Terminal while both Cable peers are paired in
Bluetooth settings, and then runs `bluetooth cable 1`. If pairing outlasts the
bounded capture window, it opens a fresh selection window before routing. The
launcher presents any administrator prompt in Terminal and saves no password.

## Native macOS Bluetooth connect/SDP CLI

`Bluetooth-Connect.m` is a small host-side CLI using Apple's public
`IOBluetoothDevice` API. Build and run it with:

```sh
bash tools/Bluetooth-Connect.command --list
bash tools/Bluetooth-Connect.command --list-outputs
bash tools/Bluetooth-Connect.command 02:00:00:CA:00:21
bash tools/Bluetooth-Connect.command --select-output "Virtual Bluetooth Headset" 02:00:00:CA:00:21
bash tools/Bluetooth-Connect.command --connect-only 02:00:00:CA:00:21
```

The default action requests a baseband connection with Apple's
[`IOBluetoothDevice.openConnection()`](https://developer.apple.com/documentation/iobluetooth/iobluetoothdevice/openconnection()), then calls
[`performSDPQuery(_:)`](https://developer.apple.com/documentation/iobluetooth/iobluetoothdevice/performsdpquery(_:)) to ask for the peer's L2CAP-derived service records. Apple documents that the SDP method opens the baseband link if needed, opens the SDP L2CAP channel, and asynchronously queries the L2CAP-derived services. The
output identifies A2DP Sink (`0x110B`) and HFP (`0x111E`/`0x111F`) records and
prints their L2CAP PSM/RFCOMM channel when available. Optional
`--select-output NAME` waits up to 15 seconds for an exact case-insensitive
CoreAudio output name, then selects it only if SDP reported an A2DP Sink. It
does not pair devices or synthesize the system A2DP/HFP profile state. If
the peer needs pairing, complete that in macOS Bluetooth settings first.

The emulator has an opt-in auto-connect switch for later cable integration.
It is off by default. Set `"auto_connect": true` in
`~/Library/Application Support/VirtualBluetoothDeviceStudio/devices.json`, or
pass `--auto-connect` to the Go app. When USB/IP radio `1-1` is imported, the
app waits for the virtual controller to initialize, then launches the native
CLI against `auto_connect_address` (or the first enabled audio accessory).
Use `--manual-connect` to override the config and leave connection initiation
to the user. On macOS, build the helper first with
`bash tools/Build-Bluetooth-Connect.sh`; packaged builds should bundle the
result as `Contents/Helpers/Bluetooth-Connect`.

For a bounded native attach run, `Run-Bluetooth-Switch-Matrix.py` accepts
`--auto-connect-virtual-peer`. It builds the helper, starts the USB/IP server
with the opt-in auto-connect switch, requests baseband + SDP after radio 1-1
is imported, and selects the named Core Audio output only after SDP confirms
the A2DP Sink service. This does not change the default manual-connect mode or
the USB/HCI descriptor profile.

This operation triggers the host's normal baseband, SDP, and profile paths.
The December 15 live run completed SDP, AVDTP endpoint configuration/open,
and the HFP service-level exchange, then exposed CoreAudio endpoints. A
separate A2DP playback probe captured 215,424 SBC bytes and decoded 5.108
seconds of PCM containing a clean 440 Hz tone (64.58 dB tone-to-residual), so
A2DP media transfer is confirmed on that test host. The SCO/HFP microphone
route was enumerated and selected, but host-recorded microphone PCM has not
yet been verified end to end.

To test actual A2DP output after SDP succeeds, run
`bash Run-Internal-Name-Capture-Hold-Clean.command --internal-name-a2dp-probe`.
This keeps the known attach profile, asks the native helper to connect/query
SDP/select `Virtual Bluetooth Headset`, then plays a quiet three-second tone
through the selected default output. Playback is gated by the helper's
selection marker or, if that marker is missing, by System Profiler confirming
that the exact virtual Bluetooth output is the current default. It writes
`a2dp-playback-probe.json`,
`a2dp-playback-probe.log`, and a temporary WAV in that case's ignored
`.mac-toolchain/bluetooth-adoption-matrix/` directory. The report checks for
AVDTP Start and captured SBC bytes; process success alone does not establish
that the Bluetooth media channel carried audio. Playback is opt-in and does
not alter the normal auto-connect or USB/HCI descriptor behavior.

Auto-connect test runs build `tools/SCO-Audio-Bridge.swift` into the ignored
`.mac-toolchain/SCO-Audio-Bridge.app` before building the emulator. This
supplies the Core Audio process used by A2DP PCM output and HFP SCO microphone
capture; the helper's microphone path may trigger the normal macOS microphone
permission prompt the first time it is used. The runtime logs whether the
helper was found and whether Core Audio became ready.

The Python tools analyze Bluetooth logs and list cases for the test matrix. Use `--list-prefix generic-cafe-auto-enumeration` for the generic identity and product-name cases or `--list-prefix native-usb-broadcom-id-only` for three VID/PID comparisons. The controlled external-name run is `bash tools/Run-Intel-Clone-Attach-Once.command --external-intel-hci-restart`.

For the FCFE response smoke matrix, run
`bash tools/Run-Intel-Clone-Attach-Once.command --fcfe-response-matrix`.
It builds/signs the client once, then runs five bounded capture-first cases;
each case starts a fresh `bluetoothd` scan and varies only FCFE return
parameters (`01`, `00:04:00:00`, `00:04:00:01`, `00:04:00:02`,
`00:04:01:02`). It records each full runner report/log and an `index.tsv` under
`.mac-toolchain/bluetooth-adoption-matrix/fcfe-response-matrix-<timestamp>/`.
These are parser candidates, not claimed Broadcom firmware replies. Run from
Terminal as the logged-in user, not under `sudo`; authenticate sudo when
prompted and set the temporary signing-keychain password locally. Each case
briefly captures the physical controller while `bluetoothd` scans.

To repeat the historical path that reached virtual `BTDeviceOpen` and HCI
Reset, run `bash Run-Internal-Name-Capture-Hold-Clean.command` from Terminal.
It uses the generic VID/PID, captured Intel descriptors, exact internal
product string, automatic configuration, and capture-first order without
restarting `bluetoothd`. It waits for ChatGPT and Chrome to quit before
testing, then reopens any app that was running. Enter the temporary keychain
password yourself when Terminal asks. Interface probes are skipped during the
capture window; the report attributes HCI packets to the daemon only when the
location and ownership evidence support that attribution.

`Sanitize-Builtin-HCI-Capture.py` converts PacketLogger text into a safe,
machine-readable command/reply fixture. It strips host names, LE random
addresses, and advertising payloads, and masks the physical BD_ADDR in
`Read BD_ADDR` responses. Keep the original `.txt` and `.pklg` capture in the
git-ignored `.mac-toolchain/` directory.

`Analyze-Bluetooth-Attach.py <case-directory>` now labels known Open Interface
transport statuses (including `1205 = OI_HCITRANS_IO_ERROR`) and correlates
`SetEventMask`/Page-2 scheduler errors with actual `0x0C01`/`0x0C63` USB/IP
command packets. If the daemon logs a scheduler/send error but neither command
reached the emulator, the report explicitly says a controller response cannot
explain that error. This is diagnostic attribution only; it does not fabricate
an HCI reply or treat daemon status values as HCI status bytes.

`Analyze-Builtin-Bluetooth-Capture.py` also splits status-1205 records into
pre-removal, removal-to-next-open, and post-open lifecycle windows when the
Unified Log contains those markers. On the 2026-12-14 Intel reattach capture,
all 21,304 records fell between physical-controller removal and the subsequent
`BTDeviceOpen`, with none afterward. This supports a temporary transport-loss
interpretation; the count is not evidence of invalid HCI response bytes.

Native runs use a separately signed USB/IP client and the Go emulator built from `./src`. The runner builds the included interface probe with the macOS SDK. For capture cases it also builds the included Objective-C helper, which temporarily claims the internal Intel `8087:0032` USB controller. Capture cases require an authenticated Terminal session and may interrupt Bluetooth. Control cases leave the internal device alone. Test logs and local builds are stored in the repository's ignored `.mac-toolchain/bluetooth-adoption-matrix/` directory.
# Built-in controller capture

Run `bash tools/Capture-Builtin-Controller-Into-Project.sh [seconds]` from a
local Terminal to capture the built-in Intel USB Bluetooth controller. It asks
for administrator authentication in Terminal, temporarily enables Bluetooth
HCI diagnostics, records PacketLogger and Unified Logs around USB capture and
reattach, then restores the prior Bluetooth debug preferences. Bluetooth may
briefly disconnect during the capture.

Raw output is written to
`.mac-toolchain/builtin-controller-captures/<timestamp>/` inside this checkout.
That directory is git-ignored because captures contain private host details.
Only sanitized derivatives belong in `docs/captures/`.
