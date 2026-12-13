# Capture archive policy

This folder contains reviewable, sanitized evidence. It omits raw PacketLogger `.pklg`, full Unified Logs, complete IORegistry snapshots, host serials, real BD_ADDR values, absolute home-directory paths, signing material, and unrelated machine state.

## `virtual-btdeviceopen-hci-reset-fc79-2026-12-13-server-trace.txt`

Full USB/IP server trace for the 21:41 run, with local filesystem paths and any address-shaped values redacted. This is the complete server-side trace for that case, not a complete host HCI capture. It shows `bluetoothd` opening the virtual candidate, two Reset attempts, successful Reset Command Complete responses, then two `0xFC79` requests and the initial error responses that caused HCI initialization retries. The daemon-log interpretation is summarized in `../FINDINGS.md`.

## `intel-8087-0032-hci-reference-sanitized.json`

Sanitized derivative of the project’s historical Intel-controller evidence ledger. Address values and local source paths are removed. It records provenance and limitations: several values came from profiler metadata, not raw HCI responses, and some capture sessions did not contain HCI packets. Do not treat every field as wire-verified.

The repository intentionally does not contain raw logs or full machine dumps. They remain in the private local workspace and can be reprocessed into a sanitized archive if a specific research question requires additional evidence.
