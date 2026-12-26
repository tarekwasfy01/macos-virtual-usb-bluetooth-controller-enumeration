# Virtual Bluetooth Audio Cables

A macOS research app and virtual USB Bluetooth controller for experimenting
with Bluetooth audio cables. The app presents virtual Bluetooth audio peers
to the native macOS Bluetooth stack and records what the host actually does.

## Current test experiment

The current app is a **virtual Bluetooth speaker experiment**. The tested
audio path is A2DP playback from macOS to the emulated speaker. A live test
captured 315 A2DP media packets and decoded the test signal at about 440.6 Hz
and −23.1 dBFS.

The virtual USB Bluetooth controller also enumerated and initialized on the
development Mac. HFP service negotiation and SCO link setup were observed,
but live HFP microphone audio is not working: macOS has not requested the
SCO USB data transfers. The microphone is therefore experimental and is not
part of the verified speaker result. See
[`docs/RELEASE-EXPERIMENT.md`](docs/RELEASE-EXPERIMENT.md) and the detailed
[HFP transport measurements](docs/HFP-TRANSPORT-STATUS.md).

These are test-Mac results, not a claim of compatibility across Macs. This
repository is not an App Store product. Do not use the test descriptors as
real hardware identities.

## Repository layout

```text
macos/                                      SwiftUI app and macOS build tools
cmd/                                        Native macOS USB/IP host bridge
internal/machost/                           macOS USB host runtime
internal/usbipclient/                       USB/IP client and transfer handling
macos-virtual-usb-bluetooth-controller-enumeration/
                                            Original controller and Bluetooth test project
docs/                                       App architecture, release status and measurements
assets/                                     App artwork
```

The original controller-enumeration project is retained under
[`macos-virtual-usb-bluetooth-controller-enumeration/`](macos-virtual-usb-bluetooth-controller-enumeration/).
Its measurements and protocol tests remain useful evidence for the combined
app.

## Build and checks

Builds require macOS, Xcode Command Line Tools, Go 1.25 or newer, and a
matching Apple signing profile. Profiles and signing credentials are kept
outside the repository.

```sh
go test ./...
(cd macos-virtual-usb-bluetooth-controller-enumeration && go test ./...)
```

To build the universal development app, use
[`macos/Build-Mac-Virtual-Cables.sh`](macos/Build-Mac-Virtual-Cables.sh).
The script does not attach the virtual controller. Live attachment and audio
tests are separate steps; see the measurement notes before running them.

## Related projects

- [MacUSBIP](https://github.com/tarekwasfy01/MacUSBIP) — macOS USB/IP host work
- [Zero-Driver Virtual Audio Cable for Mac](https://github.com/tarekwasfy01/Zero-Driver-Virtual-Audio-Cable-for-Mac) — local Core Audio cable

## License

Original app and controller code in this repository is licensed under the
[BSD 2-Clause License](LICENSE). Vendored components retain their own
licenses; see [`THIRD-PARTY-NOTICES.md`](THIRD-PARTY-NOTICES.md) and
[`LICENSES/`](LICENSES/).
