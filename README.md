# Virtual USB Bluetooth Controller

A USB/IP Bluetooth HCI controller emulator for macOS experiments. The main
project is the virtual USB Bluetooth dongle: it exports a USB Bluetooth
interface through USB/IP and implements the HCI/L2CAP/SDP/RFCOMM behavior used
by the host Bluetooth stack. Optional virtual accessories demonstrate what the
controller can expose; audio is an example, not the project's primary goal.

## Status

The virtual controller has been enumerated and opened by `bluetoothd` on the
development iMac. In that capture-first run, the configured USB device was
owned by `bluetoothd`, and the daemon exchanged HCI traffic with it. The audio
lab separately connected emulated headset profiles; its A2DP probe measured
SBC media and decoded a 440 Hz tone. These results are specific to the tested
machine and its configuration. The iMac had OpenCore Bluetooth components
loaded, so this does not establish compatibility with stock macOS or every
Mac. See [the findings ledger](docs/FINDINGS.md) for the evidence and limits.

This is a research/test project, not a signed consumer driver or an App Store
product. It does not install a DriverKit extension or kernel extension. The
macOS USB/IP host client needs the Apple-authorized development entitlement and
a matching profile; neither signing credentials nor profiles are included.

## Repository map

```text
src/                 USB/IP device, HCI, L2CAP, SDP and accessory logic
src/audio_profiles.go Optional split A2DP/HFP cable profile generation
src/sbcdecode/       SBC decoder used by the optional A2DP example
examples/audio/      Optional audio accessory example and smoke instructions
tools/               macOS attach, Bluetooth and diagnostic utilities
docs/                Architecture, findings, test plans and sanitized captures
third_party/         Vendored upstream components with their own licenses
LICENSES/            Third-party license texts and attribution
```

The `--audio-cable-pairs N` mode explicitly enables separate A2DP-output and
HFP-input peers. The controller and USB/IP path can be studied independently;
see [examples/audio](examples/audio/README.md) for the optional accessory
example.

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
