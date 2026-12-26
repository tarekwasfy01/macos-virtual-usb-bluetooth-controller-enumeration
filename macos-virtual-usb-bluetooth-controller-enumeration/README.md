# macOS Virtual USB Bluetooth Controller Enumeration

This is the original controller-enumeration and protocol-test project, now
kept as a subproject of [Virtual Bluetooth Audio Cables](../README.md). The
combined app and the latest speaker/HFP evidence live at the repository root.

A USB/IP Bluetooth HCI controller emulator for macOS experiments. The main
project is the virtual USB Bluetooth dongle: it exports a USB Bluetooth
interface through USB/IP and implements the HCI/L2CAP/SDP/RFCOMM behavior used
by the host Bluetooth stack. Optional virtual accessories demonstrate what the
controller can expose; audio is an example, not the project's primary goal.

## Status

**The virtual Bluetooth controller works in the live development-Mac setup.**
macOS imports and initializes it through UserHCI; the host exchanges HCI
commands with it, completes an HFP service-level connection, negotiates CVSD,
and establishes an HCI SCO handle with the virtual headset. The newest
run-correlated measurements are in the [December 25 audio matrix](docs/AUDIO-MATRIX-2026-12-25.md).
These runs used the local development build, which includes changes beyond
the published source revision.

Audio has two distinct results. The project's USB/IP Bulk Serialization SCO
path passes a duplex synthetic-tone smoke test (80 packets in each direction,
2,400 PCM samples measured at 440 Hz per direction). In the live macOS HFP
test, however, macOS selected legacy interface 1 alternate 2 and immediately
returned to alternate 0. It did not select the optional interface 0 alternate
1 Bulk Serialization mode, create SCO USB endpoints, or transfer HFP audio
samples. So controller attach, HCI, HFP signaling, SCO setup, and the
application-level bulk audio transport are demonstrated; audible live HFP
playback and microphone capture through `bluetoothd` are still open.

Earlier live work also connected emulated audio profiles on this host. These
results apply to the tested iMac and configuration. They do not establish
stock-macOS or cross-Mac compatibility. See the [findings ledger](docs/FINDINGS.md)
for evidence and limits.

This is a research/test project, not a signed consumer driver or an App Store
product. It does not install a DriverKit extension or kernel extension. The
macOS USB/IP host client needs the Apple-authorized development entitlement and
a matching profile; neither signing credentials nor profiles are included.

## Repository map

```text
src/                 USB/IP device, HCI, L2CAP, SDP and accessory logic
src/config.go         Optional split A2DP/HFP cable profile generation
src/avdtp.go          A2DP negotiation and media path
src/sco_audio*.go     HFP/SCO framing, queues, and PCM bridge
src/sbcdecode/       SBC decoder used by the optional A2DP example
examples/audio/      Optional audio accessory example and smoke instructions
tools/               macOS attach, Bluetooth and diagnostic utilities
docs/                Architecture, findings, test plans and sanitized captures
third_party/         Vendored upstream components with their own licenses
LICENSES/            Third-party license texts and attribution
```

The `--audio-cable-pairs N` mode explicitly enables separate A2DP-output and
HFP-input peers. The controller, HFP control plane, SCO link setup, and
application-level Bulk Serialization audio path are implemented and covered
by focused tests. See [examples/audio](examples/audio/README.md) for the
accessory example and [the audio matrix](docs/AUDIO-MATRIX-2026-12-25.md) for
the measured macOS boundary.

A later Test Audio run opened both virtual audio directions. It captured 315
A2DP media packets; decoded PCM contained a 440.6 Hz tone at about -23.1 dBFS.
The host then completed HCI SCO setup, but selected no USB audio alternate and
sent no SCO packets through Bulk Serialization. The HFP input probe measured
digital silence. This confirms the live audio trigger and controller SCO
setup, while live HFP audio remains unverified.

## Working controller on the test Mac

The demonstrated controller is the virtual USB Bluetooth HCI controller using
the Intel-reference USB/HCI profile. The generic `CAFE:4011` identity reached
live configuration, HCI initialization and accessory connections on the
development iMac. Other tested USB identities reused the same reference
profile and were tested sequentially. They do not represent independent
complete chipset emulations.

The test host used Bluetooth firmware/fixup components. The host opened the
virtual device through its internal compatibility path. HFP service-level
negotiation and SCO handle creation were observed. Live HFP PCM through
macOS remains unverified. Consult [the findings](docs/FINDINGS.md) for the
measurements and limitations.

## Build and checks

Requires Go 1.23.2 or newer. From the repository root:

```sh
go test ./...
go run ./src --selftest
```

The unit and protocol tests do not attach the virtual controller to macOS. A
live host test additionally needs the separately signed USB/IP host client,
the matching development profile, and local administrator authentication for
the bounded physical-controller capture. See [the macOS test guide](docs/MAC-USBIP-DEBUG.md)
and [tools/README.md](tools/README.md).

## License

Original project code is provided under the [BSD 2-Clause License](LICENSE).
Third-party code retains its own license; in particular, the SBC decoder is
Apache-2.0 and the included usbip-win2 components are BSD-2-Clause. See
[LICENSES/README.md](LICENSES/README.md) and the notices in `third_party/`.

## Safe test use

The Intel/Apple/Broadcom-looking descriptors and product names are local test
fixtures. Use them only on an isolated test system and network. Do not treat
the emulator as genuine hardware or publish raw host captures; sanitized
fixtures belong in `docs/captures/`.
