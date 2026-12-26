# macOS USB/IP Bluetooth debugging

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

Run the signed local HCI client against the USB/IP test server with:

```sh
tools/Run-Mac-USBIP-Debug.sh
```

The script rebuilds and race-tests the server, attaches bus ID `1-1`, configures
the virtual USB device, exercises HCI Reset + interrupt-IN + ACL bulk-OUT, and
probes all five SCO alternate settings (9, 17, 25, 33, and 49 byte packets). It stores USB/IP requests and
responses, raw `IOUSBHostControllerInterface` command-ring messages, macOS
`IOUSBHost`/`AppleUSBUserHCI` logs, IORegistry snapshots, and System Profiler
output below `.mac-toolchain/debug-results/run-*`. It expects a profile-backed
development app containing `usbip-client-host`. Set `VBT_DEBUG_APP` to use a
different signed app bundle.

## Latest diagnostic result

The profile-backed Intel debug client successfully creates
`IOUSBHostControllerInterface`; the USB device appears as an
`IOUSBHostDevice` at 480 Mb/s. The USB/IP server returns the device descriptor
(18/18 bytes), configuration header (9/9), full configuration descriptor
(186/186), and all manufacturer/product/serial/language strings completely.

Without an explicit configure call, macOS reads the descriptors but does not
select the configuration. The public `IOUSBHostDevice.configureWithValue(1,
matchInterfaces:YES)` diagnostic succeeds, the server receives
`SET_CONFIGURATION(1)`, and IORegistry then contains both interfaces.

Opening interface 0 through public `IOUSBHostInterface` and requesting its pipes
succeeds for interrupt IN `0x81` (16 bytes), bulk IN `0x82` (512 bytes), and bulk
OUT `0x02` (512 bytes). The raw HCI command ring records `EndpointCreate` (type
`0x28`) for all three addresses. The diagnostic sends HCI Reset (`03 0C 00`) over
USB/IP control endpoint 0, receives Command Complete (`0E 04 01 03 0C 00`) over
USB/IP interrupt IN `0x81`, and sends a four-byte ACL packet over USB/IP bulk OUT
`0x02`. The server log confirms each stage. This proves the non-iso USB/IP HCI
control, interrupt, and bulk paths work through macOS public USB host APIs.

The SCO test explicitly selects interface 1 alternate settings 1 through 5; the server
accepts each `SET_INTERFACE`. `copyPipeWithAddress` returns local pipe objects for
isochronous IN `0x83` and OUT `0x03`, but neither exposes an endpoint descriptor
and the raw controller ring contains no `EndpointCreate` for either address.
The diagnostic then attempts one aligned zero SCO packet for each setting
(9, 17, 25, 33, and 49 bytes). Public
`IOUSBHostPipe.enqueueIORequestWithData` rejects it immediately with
`IOUSBHostErrorDomain`, code `-536870160` (`0xE00002D0`,
`kIOReturnNotAligned`); no isochronous CI command or USB/IP submit reaches the
client/server path. The probe schedules on an 8-frame boundary and the transaction
structure is 16-byte aligned, but the error persists. The result localizes the
failure before USB/IP and suggests a host-HCI scheduling/alignment constraint;
it does not by itself prove a documented Apple ban.

This same failure reproduces at both USB High-Speed and Full-Speed. Full-Speed
uses legal 64-byte bulk endpoints while retaining the SCO alternate-setting
descriptors. Therefore changing the remote USB speed alone does not clear the
isochronous enqueue error.

Even after configuration, System Profiler lists only the machine's existing
physical Bluetooth controller. `bluetoothd` does not claim the generic virtual
controller. The saved Mac run therefore demonstrated two issues: its then-built
SCO isochronous path did not reach USB/IP, and macOS did not bind its native
Bluetooth stack to the generic virtual USB identity. The SCO source path has
since been corrected but is still awaiting a fresh signed Mac run. HCI control,
interrupt, and ACL bulk transport worked in the earlier explicit app-owned
probe, but this is not yet a Bluetooth controller integrated with CoreBluetooth
or a working Bluetooth audio device.

The saved IORegistry snapshot confirms the distinction: the virtual
`0xCAFE:0x4011` device is registered beneath `AppleUSBUserHCI`, but its
interfaces have no `bluetoothd` user client. The `bluetoothd` user clients in
the same snapshot belong to the separate physical `0x8087:0x0032` controller.
The accompanying System Profiler Bluetooth report also exposes only the
physical controller. This is evidence that the present virtual controller is
not adopted by macOS, even though its USB device and interface objects exist.

## Correlated attach capture (read-only)

Use the new observer for one clean virtual attach without detaching/capturing
the built-in controller:

```sh
python3 tools/Capture-Bluetooth-Attach-Diagnostics.py \
  --duration 45 --interval 0.5 \
  --server-log /path/to/server.log
```

While it runs, attach the virtual device once from a second Terminal. The
collector records the unified `bluetoothd`/USB-host log, every USB device's
VID/PID/location/configuration/ownership report, raw USB and interface
IORegistry trees, process state, and a tail of the USB/IP server log at each
sample. It does not configure devices, open USB interfaces, capture the
physical controller, restart `bluetoothd`, or write NVRAM. Analyze the result:

```sh
python3 tools/Analyze-Bluetooth-Attach.py /path/to/attach-<timestamp>
```

The report places each logged `BTDeviceCreate`/`BTDeviceOpen` beside the
nearest USB snapshot and counts registration/create/open/close/destroy
markers. That is a temporal association, not a private `BTDevice`→USB key:
macOS does not expose a public mapping API for these daemon internals, and its
logs may omit the USB registry ID and `locationID`. Treat a unique identity
present at that instant as strong correlation only when no competing
Bluetooth candidate exists; the USB/IP trace is the independent proof that
the virtual interface received HCI traffic.

For a parallel Apple-side trace, Apple's Bluetooth page currently provides
PacketLogger through **Additional Tools for Xcode**. Start a PacketLogger
capture before the attach and save its `.pklg` beside the diagnostic folder.
It may show activity on the controller macOS is using, but it cannot prove
that the virtual USB endpoint was opened; the server trace and IORegistry
ownership remain necessary. Do not restart `bluetoothd` just to provoke a
trace: that is a separate system perturbation and is unnecessary for the
read-only attach observation.

For a longer observation managed by the matrix runner itself, use only a
`control` case and its hold option. This keeps the Intel capture helper out of
the run and samples registry ownership every half-second:

```sh
python3 tools/Run-Bluetooth-Switch-Matrix.py \
  --native --case composite-full-developer-control-automatic-5s \
  --client /path/to/usbip-client-host \
  --server /path/to/vbt-emulator \
  --quick --observe-seconds 45 --observe-interval 0.5
```

The runner rejects `--observe-seconds` on any case that would capture the
built-in controller. It leaves the virtual client and server running through
the observation window, then writes `observe-*.json`, `observe-*.ioreg`, and
`observe-*.interfaces.ioreg` snapshots to the reported case directory. Feed
that directory to `Analyze-Bluetooth-Attach.py` to align `BTDevice*` events
with repeated USB identity and exclusive-owner samples.

The previous `vbt-emulator` binary was stale. Its USB/IP parser treated the
non-isochronous `number_of_packets = 0xffffffff` sentinel as an actual packet
count and blocked while waiting for nonexistent isochronous descriptors. The
current source normalizes this sentinel to zero; rebuilding the server fixes
the 10-second `GET_DESCRIPTOR` timeout. The regression test exercises import,
descriptor reads, `SET_CONFIGURATION`, HCI command submission, and mode reset.

## Local diagnostic commands

The signed development binary offers two USB operations restricted to the
virtual test VID/PID `cafe:4011`:

```sh
usbip-client-host --configure-usb-device cafe:4011:1
usbip-client-host --probe-usb-interface cafe:4011:1:0:0
usbip-client-host --probe-usb-interface cafe:4011:1:0:1
usbip-client-host --probe-usb-interface cafe:4011:1:1:1
```

The interface probe asks the host API for the requested endpoint objects and
reports separately whether each returned object exposes endpoint descriptors.
For interface 0/alternate 0 it also sends harmless Reset/event/ACL smoke
traffic. Set `VBT_USB_SPEED=full` when running the script to repeat the suite at
Full-Speed; the default is High-Speed. Do not remove the VID/PID guard or use
this diagnostic against physical USB hardware.

The emulator has an opt-in HFP diagnostic source. Start the server with
`--sco-test-tone` (or set `VBT_SCO_TEST_TONE=1` for the debug script) to emit a
440 Hz, 8-kHz tone after an eSCO link is established. The HCI `Voice Setting`
`0x0060` carries 16-bit linear PCM: each 3.75-ms EV3 interval is a 60-byte PCM
payload plus the 3-byte HCI header. CVSD is the negotiated over-air codec, not
the default HCI payload encoding. Enhanced Setup can separately request an
8-bit CVSD-coded HCI data path. The emulator decodes that path too. Received
host-to-device audio is recorded as `Cable-N/Received-SCO-PCM.wav`.

Interface 0/alternate 1 is the Bluetooth Bulk Serialization transport. The
current probe source opens bulk IN/OUT pipes, sends HCI Reset, establishes an
ACL link to the default virtual headset, requests CVSD/EV3 with 16-bit PCM on
HCI, checks the Synchronous Connection Complete event, receives 80 full 63-byte
HCI SCO packets on bulk IN, and sends a PCM SCO packet back on bulk OUT. Run with
`VBT_SCO_TEST_TONE=1`. The script requires every stage to report success; a
stale signed probe cannot pass by reporting only the legacy isochronous check.
The probe checks each HCI Command Status before reading its corresponding
connection event, records Create Connection and SCO Setup acceptance separately,
receives 80 consecutive SCO packets (300 ms), checks the 16-bit PCM samples,
and requires a measured pitch in the 350–530 Hz range around the 440 Hz test
tone. It also checks that the audio payload is nonzero and requires the complete
64-byte packet (Bulk Serialization type byte plus HCI packet) to be written in
the reverse direction. This separates pipe/write failures, HCI handshake
failures, packet loss, and silent or malformed audio.
A successful packet roundtrip proves the USB/IP HCI transport only; it does
not prove audible Core Audio output or make `bluetoothd` bind to this
controller.

## Source fixes after the last Mac run

The SCO payload format was wrong in the earlier implementation. The emulator
used to send 30 CVSD bytes inside the HCI packet while negotiating legacy
`Voice Setting 0x0060`. That setting means linear 16-bit two's-complement PCM
over HCI; CVSD is the over-air codec. The corrected legacy HCI packet contains
60 PCM bytes for each 3.75-ms EV3 interval (30 mono samples at 8 kHz). The
Synchronous Connection Complete event still reports the 30-byte over-air
CVSD frame. Enhanced Setup's separately selected 8-bit CVSD HCI path remains
supported and is decoded to PCM for recording.

The bulk `net.Pipe` test now reads 80 consecutive 440-Hz packets, sends a full
PCM packet back through the same endpoint, and verifies that the generated
WAV samples exactly match the incoming HCI PCM samples. Separate tests check
the Enhanced Setup CVSD decode and WAV capture.

The SCO isochronous descriptors now use a 1 ms service interval at both USB
speeds (`bInterval=1` at Full-Speed and `bInterval=4` at High-Speed). The
previous source used `bInterval=1` for High-Speed, which schedules every
125 microseconds and did not match the Bluetooth USB transport's 1 ms SCO
interval. SCO IN now carries the queued complete HCI synchronous packet across
the requested isochronous frame slots rather than fabricating a header and
silence for every request. SCO OUT reassembles the frame slots in order and
returns the packet count and per-frame completion descriptors. USB/IP
`actual_length` is the sum of per-frame actual lengths. Go regression tests
check IN payload bytes, OUT reassembly, frame splits, and reported lengths.
The emulator limits queued SCO audio to eight packets (30 ms) and drops stale
audio frames if the host stops polling; verbose mode reports drops at intervals.
The network-independent race suite now measures the 16-bit PCM tone directly
on the 80 packets received over `net.Pipe` at 440 Hz, exercises CVSD decode for
the Enhanced Setup path, verifies a valid PCM WAV recording, and checks the
bounded-queue behavior. The full localhost USB/IP server test passes when
run outside the restricted sandbox. The native macOS probe source also compiles
after being extended to receive/decode the 80-packet stream. Running that new
binary unsigned returns `kIOReturnNotOpen` (`-536870195`) while creating
`IOUSBHostControllerInterface`. The existing signed debug app fails strict
signature verification with `CSSMERR_TP_NOT_TRUSTED`, so it cannot be used to
run the updated native probe. No current Mac-side 80-packet result is available
until a trusted profile-backed development build is made.

## Entitlement-free end-to-end audio check

The server includes a separate TCP USB/IP client smoke mode. It imports its
own test radio over localhost, selects Bulk Serialization, issues HCI Reset,
connects to the test accessory, negotiates legacy PCM SCO, receives 80 full
HCI synchronous packets, verifies the decoded tone is near 440 Hz, and writes
`Cable-1/Received-SCO-PCM.wav`:

```sh
go run ./src --sco-usbip-smoke --output /tmp/vbt-sco-smoke
```

On macOS, add `--sco-play` to play that captured WAV through the default audio
output with `afplay`. This validates TCP USB/IP framing, HCI event parsing,
SCO PCM transport, WAV generation, and ordinary Core Audio playback without
opening `IOUSBHostControllerInterface`. It is a transport/audio-output
diagnostic; it does not make `bluetoothd` adopt the virtual USB controller or
create a system Bluetooth device.

To run the same probe against a running Bulk Serialization-capable server:

```sh
go run ./src --sco-usbip-smoke \
  --sco-usbip-server 192.0.2.10:3240 \
  --sco-usbip-busid 1-1 \
  --sco-peer-address [REDACTED-BDADDR] \
  --sco-play --sco-send-test-tone --output /tmp/vbt-remote-sco
```

The remote radio must expose interface 0 alternate setting 1 with the two Bulk
Serialization endpoints and the selected peer must accept the requested legacy
PCM SCO connection. This probe sends HCI commands to that server; use only a
test server and a peer address you control. `--sco-send-test-tone` is opt-in;
it sends 80 synthetic 440-Hz PCM packets back to the remote radio after the
receive stream succeeds.

### Microphone-to-radio SCO uplink

Build the Core Audio capture helper on macOS:

```sh
tools/Build-SCO-Microphone-Capture.sh
```

First verify sample-rate conversion and USB/IP framing without microphone
access. The helper generates stereo Float32 audio at 48 kHz, sends it through
the same AVAudioConverter used by microphone capture, and transmits the resulting
mono Int16 8-kHz stream through the reverse SCO path:

```sh
go run ./src --sco-usbip-smoke --sco-mic-test-tone --output /tmp/vbt-mic-pipe
```

The server-side recording is written to
`/tmp/vbt-mic-pipe/usbip-server/Cable-1/Received-SCO-PCM.wav`. The smoke test
checks its 8-kHz PCM capture and confirms the converted uplink is approximately
440 Hz, as well as checking the radio-to-host stream.

For live microphone input, macOS requires microphone access for the helper.
Run against the local USB/IP fixture first:

```sh
go run ./src --sco-usbip-smoke --sco-capture-mic --output /tmp/vbt-live-mic
```

To stream to a remote radio, replace the local smoke flag with the USB/IP server
and bus ID options shown above, then add `--sco-capture-mic`. The client converts
the default Core Audio input to mono 16-bit 8-kHz PCM and sends 60-byte SCO
frames every 3.75 ms using USB Bulk Serialization. Only run this against a
server and Bluetooth peer you control; this transmits live microphone audio.

## HFP service-level setup

The virtual Hands-Free Unit advertises no optional HFP feature bits in SDP and
now sends `AT+BRSF=0` to match. It then performs the mandatory `AT+CIND=?`,
`AT+CIND?`, and `AT+CMER=3,0,0,1` exchange. It does not send `AT+BAC`, `AT+CHLD`,
or `AT+BIND` because it does not advertise codec negotiation, three-way calling,
or HF indicators. RFCOMM result lines are buffered across packet boundaries.
`TestHFPServiceLevelInitializationAdvertisesAndUsesSupportedFeatures` covers
the fragmented BRSF response and completes service-level setup at CMER.

## Relevant files

- `src/usbip.go`: verbose USB/IP control replies, configuration changes, and
  HCI packet logs.
- `src/usbip_server_test.go`: Bluetooth descriptor topology and USB/IP
  round-trip regression checks.
- `src/sco_usbip_smoke.go`: entitlement-free live TCP USB/IP-to-PCM WAV check.
- `tools/Run-Mac-USBIP-Debug.sh`: reproducible macOS test and log capture.
- `.mac-toolchain/debug-results/`: retained raw output from local runs; these
  are generated diagnostics, not release files.
# macOS Bluetooth audio playback path (A2DP/HFP)

The macOS console server now has a Core Audio helper for both Bluetooth audio
profiles. A2DP media is parsed as RTP, SBC frames are decoded with the bundled
Apache-2.0 Google libsbc implementation, then signed PCM16 blocks are sent to
the helper. HFP SCO uses the same helper's mono 8-kHz path for speaker audio
and microphone capture. The helper uses a framed stdin protocol:

```text
sample rate: uint32 little-endian
channels:    uint8 (1 or 2)
frame count: uint16 little-endian
PCM:         interleaved signed PCM16 little-endian
```

Build the universal Core Audio helper with:

```sh
bash tools/Build-SCO-Audio-Bridge.sh
```

Build the universal macOS command-line server (Intel + Apple Silicon) and the
helper in one step with:

```sh
bash tools/Build-Mac-Universal.sh
```

For source runs, the server discovers
`.mac-toolchain/SCO-Audio-Bridge.app/Contents/MacOS/SCO-Audio-Bridge`.
Packaged macOS apps should place the nested helper app at
`Contents/Helpers/SCO-Audio-Bridge.app` and sign it as part of the app bundle.
The Go server also accepts an explicit `--sco-audio-helper` path.

The SBC decoder and RTP parser have automated fixture tests. End-to-end USB/IP
loopback tests validate HCI/SCO serialization and the A2DP ACL-to-PCM route.
Decoded A2DP PCM is also saved to `Cable-N/a2dp-decoded-<rate>Hz-<channels>ch.wav`
so the received SBC stream can be checked even when Core Audio has no output.
The Core Audio helper is exercised with sustained PCM, but physical playback
is currently blocked on this test host: `system_profiler SPAudioDataType` shows
an empty `Devices` list, `kAudioHardwarePropertyDefaultOutputDevice` returns
device ID 0, and the helper reports that the default output Audio Unit is not
registered. The USB/IP-to-PCM tests therefore establish transport and decode,
not audible output. Repeat the playback check on a Mac with a working output
device before claiming end-to-end audible playback.

Third-party licensing for the bundled SBC codec is documented in
`LICENSES/README.txt` and `LICENSES/libsbc-Apache-2.0.txt`.

## CSR allowlist and bluetoothd handoff probe (2026-12-05)

A temporary test build used the CSR-style VID/PID `0x0A12:0x0001`; the source
constants were restored to `0xCAFE:0x4011` / `0x4012` immediately after the
build. A small Objective-C probe using Apple's public `IOUSBHostDevice` API
successfully selected configuration 1. IORegistry showed the expected device
class `0xE0/0x01/0x01`, two registered interfaces, and an
`IOUserClientCreator` of `bluetoothd` on the virtual device. This confirms that
the descriptor was enumerated and that `bluetoothd` opened a device client; it
does not establish that the HCI transport was started or selected as the active
controller.

No HCI command reached the USB/IP server after configuration: the server saw
`SET_CONFIGURATION(1)`, but no interrupt-IN or bulk HCI submissions. The
Bluetooth System Profiler continued to report the internal Apple controller.
Thus this run narrows the remaining handoff issue to controller selection or
transport matching/startup, before HCI Reset; it does not support a claim that
the CSR VID/PID alone makes the virtual controller usable.

The host initially had no `bluetoothHostControllerSwitchBehavior` NVRAM value.
The user later ran `sudo nvram bluetoothHostControllerSwitchBehavior=always`;
`nvram` printed `Error creating CFTypeRef for value IONVRAM-SYNCNOW-PROPERTY`.
The machine was restarted, and the value was absent afterward. This does not
establish that the switch flag works or that macOS will select an external
controller. Do not promise that setting this undocumented flag will switch
controllers.

The installed public `IOBluetoothHostController` header exposes a
`defaultController` accessor and controller properties, but no public API for
registering or selecting an arbitrary HCI controller from an application.

A second temporary test used the suggested Broadcom-family ID `0x0B05:0x17CB`
with the same USB descriptors and configuration procedure. It produced the
same result: `SET_CONFIGURATION(1)` succeeded, but there was no subsequent
HCI class control transfer (`bmRequestType=0x20`, `bRequest=0x00`), no payload
containing `03 0C 00` (HCI Reset), and no interrupt/bulk HCI traffic. The
Bluetooth System Profiler still showed the pre-existing active controller.
Thus switching the emulated VID/PID from CSR to this Broadcom-family ID did not
change the observed startup path on this host.

The server already logs every EP0 setup packet before dispatch, and its control
handler routes class-type host-to-device requests (`bmRequestType & 0x60 ==
0x20`) carrying an OUT payload to the HCI command handler. The log therefore
would have exposed the first HCI command even if no interrupt/bulk pipe had
opened; none was sent. The suggestion that commands use EP0 is correct, and
the EP0 trace rules that path out for these two runs.

The switch-flag attempt remains inconclusive: the command emitted an error,
the machine was restarted, and the value did not persist. A proposed
`defaults` preference key is not documented by Apple and was not used.

## Review of the user-supplied Apple descriptor set (2026-12-05)

The pasted descriptor bytes are a hypothesis, not a verified dump from an
Apple device. The Bluetooth SIG HCI-USB specification requires device class
`E0/01/01` for a USB HCI Bluetooth controller; the proposed device descriptor
uses `FF/01/01`, so it is not compliant with that requirement. The standard
controller function uses two interfaces: interface 0 for HCI events and ACL,
interface 1 for scalable SCO isochronous bandwidth. Additional composite
functions are possible, but they need a valid composite layout and do not
become Bluetooth requirements merely by adding vendor-diagnostic and DFU
interfaces. DFU is explicitly optional in the Bluetooth spec.

The proposed configuration length is 209 bytes (`0x00D1`) after the pasted
author's correction; `0x00B1` is inconsistent with the bytes. Its SCO settings
also stop at alternate setting 5. The Bluetooth Core HCI-USB table assigns
alternate setting 6 to 63-byte mSBC packets, so the pasted claim that alt 5 is
the mSBC setting is wrong. The HCI Reset command and Command Complete byte
sequences shown are valid for the standard USB HCI transport, but macOS only
sends them if its Bluetooth stack has actually matched, selected, and started
that USB transport. Merely completing `SET_CONFIGURATION` does not prove that
it will do so.

The suggested exact product-name comparison comes from an experimental
BrcmPatchRAM pull request, not Apple documentation. That report describes how
one patched `bluetoothd` path classifies a physical Broadcom adapter; it also
requires chipset discovery and workarounds for Apple-specific vendor commands.
It does not prove that spoofing an Apple VID/PID or product string makes an
unmodified macOS installation adopt a virtual USB/IP device. In our earlier
temporary Broadcom-ID run with the exact product name `Bluetooth USB Host
Controller`, configuration succeeded but no HCI command or endpoint traffic
followed, and System Profiler continued to show the existing controller.

No `05AC:828D` spoof build was put into the product source or tested. The
current production/test defaults remain the development-only `CAFE:4011` and
`CAFE:4012`. An Apple VID/PID impersonation is not an acceptable release
identity. The next valid no-kext path must be judged by a reproducible host
handoff test using an authorized identity or by a documented public API; the
descriptor text alone is not evidence that such a path works.
