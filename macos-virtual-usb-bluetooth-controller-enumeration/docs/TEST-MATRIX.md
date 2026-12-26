# Test matrix methodology

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

The matrix varies one dimension at a time where possible and records evidence at each layer. Historical profiles include generic IDs, descriptor layouts, product strings, Full-Speed declarations, interface alternates, capture ordering, explicit/automatic configuration, and daemon restart timing.

For each case, preserve:

- case name and exact profile parameters;
- device presence, configuration value, location, and ownership snapshots;
- `bluetoothd` candidate/open/configuration markers;
- USB/IP setup and transfer bytes (sanitized before sharing);
- HCI command opcodes and event bytes;
- daemon retry/failure reason and timing;
- whether observations came from a live device, a local probe, or a test fixture.

Interpretation gates:

- `SET_CONFIGURATION` only proves USB configuration.
- `BTDeviceOpen` only proves a transport open attempt.
- HCI Reset request and successful event prove one HCI round trip.
- A later vendor command failure means initialization is incomplete.
- Active controller and audio functionality require separate system-level evidence.

The live matrix scripts in the original app project are privileged and machine-specific. This repository includes the analysis/matrix source for review, but no auto-running capture/restart wrapper. Run hardware tests only after reviewing their source and adapting them to a dedicated test host.
