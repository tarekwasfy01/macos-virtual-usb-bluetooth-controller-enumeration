# Audio controller matrix, 2026-12-25

Four sequential live cases imported the virtual USB/IP server on the development Mac. The cases used the default, CSR identity, Broadcom minimal, and Intel reference profiles. These are emulator profiles and do not represent complete chipset firmware implementations.


- **Profile** Default · **USB/IP import** observed · **Daemon open marker** not observed · **A2DP/HFP markers** not observed · **Audio payload** unverified
- **Profile** CSR · **USB/IP import** observed · **Daemon open marker** not observed · **A2DP/HFP markers** not observed · **Audio payload** unverified
- **Profile** Broadcom · **USB/IP import** observed · **Daemon open marker** not observed · **A2DP/HFP markers** not observed · **Audio payload** unverified
- **Profile** Intel reference · **USB/IP import** observed · **Daemon open marker** not observed · **A2DP/HFP markers** not observed · **Audio payload** unverified


The initial run lacked the Bluetooth-Connect helper. It was built and the cases were repeated with a 20-second observation window. The runner's inventory and marker counts do not establish controller ownership or audio connection. Its USB name check only recognizes the default identity. The physical controller was not captured by this runner. The existing capture-first procedure is needed to reproduce the previously reported takeover on this host.

Raw logs and host identifiers remain local. The offline Go suite passed. No playback or microphone measurement was performed in this matrix.

## Capture-first follow-up

The new `tools/Run-Capture-Audio-Matrix.py` runs the bounded physical capture,
requests a fresh daemon selection after import, connects the two audio peers,
and measures the CoreAudio loop. It requires the signed host client and locally
built capture, connection and audio probe helpers. The administrator broker
releases the physical capture and requests daemon recovery after each case.

On the development Mac, the Intel reference reached HCI readiness, published
both CoreAudio routes, and received A2DP media. In a separate diagnostic run
with a synthetic HFP input tone, decoded A2DP measured RMS 0.0697 and a 440 Hz
tone fraction of 0.985 over five seconds. The host input probe returned silence,
so the full cable loop remains unverified. The synthetic input tone is not
evidence of a working microphone path.

CSR imported but did not reach HCI readiness in the observation window.
Broadcom and default imported in the full-speed follow-up but did not reach
the readiness marker. Earlier attempts also encountered descriptor validation
errors. These results are specific to the tested host and configurations.

## HFP follow-up

The Intel bulk-alternate and reference runs both selected interface 1 alt 2
and immediately selected alt 0 again. Neither recorded an isochronous IN
request or a non-silent HFP input probe. The reference run did receive A2DP
audio. The bulk-alternate experiment did not establish bulk-serialized SCO.

The additional no-bulk-alternate run at 03:39 imported and reached HCI
readiness. Its A2DP capture measured RMS 0.0758 and 440 Hz tone fraction
0.789 over five seconds. The input probe measured zero peak. The Intel
reference configuration retains the captured zero-bandwidth alt 0 endpoints;
this run did not test a configuration with those descriptors removed.

The Bluetooth Core USB transport specification describes alt 2 as the
16-bit 8 kHz voice setting and specifies separate isochronous endpoints.
See [Core 6.1, USB transport, Table 2.1](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core-61/out/en/host-controller-interface/usb-transport-layer.html).
The reason macOS resets the alternate setting remains unconfirmed. HFP
audio is still unverified. A2DP success and an HFP connection marker alone
do not establish working HFP audio.

The matrix now reports observed isochronous input requests and measured
SCO WAV tone separately. The tone test uses synthetic input and does not
verify a physical microphone. Raw traces remain local.

## SCO transport follow-up

The native adapter forwards one isochronous service opportunity per USB/IP
request. The server now retains the remainder of an incoming HCI SCO packet
across opportunities and reassembles outgoing fragments before decoding.
Partial packets are discarded on alternate-setting changes and reset.
Regression tests cover split headers, packet payloads and reset.

The Intel live retest at 03:46 reached HCI readiness and measured A2DP
(440 Hz tone fraction 0.999), but observed no isochronous IN requests.
The host input probe failed. The transport change therefore remains
unverified on a live HFP link.

Further references

- [HFPilot Skywalk codec](https://github.com/maratsarbasov/HFPilot/blob/master/macos/Skywalk/sco_codec.c)
  illustrates mSBC frame reassembly and PCM concealment. Its Skywalk
  transport targets a physical controller and is not used by this USB emulator.
- [Bumble HFP audio discussion](https://github.com/google/bumble/discussions/560)
  explains why SCO over HCI requires explicit transport support.
- [hfp_sco_relay](https://github.com/hakanjansson/hfp_sco_relay) provides
  Linux SCO relay and PCM test examples.

At this stage the emulator advertised mandatory CVSD HFP only. The later
implementation adds optional mSBC negotiation and framing; the December 25
live host selected CVSD. The macOS alternate-setting reset remains the
observed blocker for live audio.

## Native trace follow-up

The signed client was rebuilt with targeted CI transfer and doorbell tracing.
Run the matrix with `--trace-native-sco` for SCO and SET_INTERFACE messages,
or `--trace-native-ci` for the full native command and ring trace. The latter
can generate large logs and affect timing.

The 04:05 Intel run recorded SET_INTERFACE(1,2) and SET_INTERFACE(1,0) in
the native client, about 0.8 ms apart. No SCO EndpointCreate or ISO request
was observed. A2DP measured a 440 Hz tone fraction of 0.999. The host
requested voice setting 0x0060, 8000-byte/s TX and RX, maximum latency
26 and retransmission effort 2. This does not identify the host driver's
reason for switching back to alt 0.

The SDK specifies that transfer messages with NoResponse set should not
receive a TransferComplete message. The current native queue rejects
these messages. Supporting them needs a way to advance the state machine
without sending an unwanted completion; the public header does not expose
a separate advance operation. This remains an implementation question,
and no evidence yet connects it to the observed missing SCO endpoint.

The [usbip-macos PR](https://github.com/karstx/usbip-macos/pull/1) reports
isochronous limitations on its tested system. Its observations do not
establish a universal limitation for all macOS releases.

## 2026-12-25: live controller, HFP/SCO control, and Bulk Serialization

The newer local macOS host client was used for three bounded live runs on the
development iMac. The first run (`.mac-toolchain/capture-audio-matrix/20261225-063402/intel`)
imported the virtual controller and reached HCI Ready. The host completed
HFP service-level signaling, advertised codecs `1,2`, selected CVSD (`+BCS:1`),
and established SCO handle `0x0042` using voice setting `0x0060`. This is a
working live controller/HFP control path through SCO setup, not an audio-frame
pass: macOS selected interface 1 alt 2 and returned to alt 0 about 1.3 ms
later. No native SCO endpoint was created, no isochronous request arrived, and
the Core Audio probe measured 216,864 input samples at digital silence. Its
997-Hz output queue also had no receiving SCO path.

Two follow-up runs isolated the USB descriptor and transport choices:

- `20261225-063542/intel-no-idle-sco` omitted the zero-bandwidth endpoints
  from interface 1 alt 0. The host still selected alt 2 then alt 0; no SCO
  endpoint or audio samples followed.
- `20261225-064142/intel-bulk` advertised interface 0 alt 1 for Bulk
  Serialization. macOS still selected interface 1 alt 2 then alt 0 and did not
  select Bulk Serialization. There were no SCO data packets or live HFP audio.

Separately, a fresh local USB/IP duplex smoke at
`.mac-toolchain/bulk-sco-duplex-20261225/duplex` selected interface 0 alt 1
explicitly and passed both synthetic directions: the client received and
decoded 80 SCO packets / 2,400 PCM samples at 440 Hz; it sent 80 generated
440-Hz microphone packets back, and the server recorded 2,400 samples at
440 Hz. This proves the emulator's USB/IP Bulk Serialization framing, HCI SCO
handling, and PCM paths end to end over localhost. It does not involve
IOUSBHost or `bluetoothd`, and does not prove macOS will select Bulk
Serialization for the virtual controller.

The Bluetooth SIG specifies Bulk Serialization as optional: the host selects
interface 0 alt 1 to carry synchronous HCI packets over bulk endpoints. When
selected, the isochronous second interface is not used. The live Mac runs did
not select it, so the remaining boundary is host transport selection/native
endpoint setup, not the emulator's application-level bulk PCM loop. See the
[Bluetooth Core 7.0 HCI-USB specification](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v7.0/out/en/host-controller-interface/usbtransport-layer-hci-usb--specification.html).

## Later GUI Test Audio probe, 11:03–11:05

A later run from the standalone Bluetooth audio app explicitly opened the
A2DP output and HFP input. The USB/IP server received 315 A2DP media packets;
the decoded PCM file measured approximately 440.6 Hz at -23.1 dBFS. At
11:05:12 the host issued HCI synchronous setup and the virtual controller
reported SCO connection complete. In this bulk-only run, the trace contained
no `SET_INTERFACE(interface=0, alt=1)` and no bulk SCO packets. The HFP input
probe measured digital silence (`peak=0`, `rms_dbfs=-160`, 216,864 samples).

This run establishes that opening the audio devices triggered HCI SCO setup;
it rules out a missing client audio-stream trigger for this attempt. It does
not establish live HFP audio. The first unobserved boundary is still macOS's
selection of the optional USB Bulk Serialization alternate. Earlier legacy
mode runs that selected interface 1 alt 2 and reset to alt 0 are separate
observations and should not be conflated with this bulk-only run.

The complete Go suite passed after these runs. Host-specific traces remain in
the ignored `.mac-toolchain/` directory; only the run identifiers and
measurements above are intended for public reporting.
The December 25 runs used the local development build, including HFP codec
negotiation and diagnostic changes. The published source may differ from that
build; the run results are not a claim that every change is in this revision.
