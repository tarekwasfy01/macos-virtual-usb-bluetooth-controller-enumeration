# Capture archive policy

This folder contains reviewable, sanitized evidence. It omits raw PacketLogger `.pklg`, full Unified Logs, complete IORegistry snapshots, host serials, real BD_ADDR values, absolute home-directory paths, signing material, and unrelated machine state.

To collect a fresh built-in Intel controller capture locally, run
`bash tools/Capture-Builtin-Controller-Into-Project.sh [seconds]`. Raw files
are placed in `.mac-toolchain/builtin-controller-captures/<timestamp>/` and
remain git-ignored; review and sanitize them before adding any evidence here.

## `virtual-btdeviceopen-hci-reset-fc79-2026-12-13-server-trace.txt`

Full USB/IP server trace for the 21:41 run, with local filesystem paths and any address-shaped values redacted. This is the complete server-side trace for that case, not a complete host HCI capture. It shows `bluetoothd` opening the virtual candidate, two Reset attempts, successful Reset Command Complete responses, then two `0xFC79` requests and the initial error responses that caused HCI initialization retries. The daemon-log interpretation is summarized in `../FINDINGS.md`.

## `intel-8087-0032-hci-reference-sanitized.json`

Sanitized derivative of the project’s historical Intel-controller evidence ledger. Address values and local source paths are removed. It records provenance and limitations: several values came from profiler metadata, not raw HCI responses, and some capture sessions did not contain HCI packets. Do not treat every field as wire-verified.

## `intel-8087-0032-startup-2026-12-13-sanitized.json`

Sanitized PacketLogger records from the built-in Intel controller after `bluetoothd` reclaimed it. This capture has raw HCI Command Complete bytes for its startup queries and shows Reset followed by Intel BR/EDR and LE initialization. It contains no `0xFCFE` command; that Broadcom vendor query was seen only in the separate virtual Broadcom-identity experiment. Address values, changing BLE addresses, identifying advertising/name payloads, and full local paths are omitted.

## `intel-8087-0032-reattach-2026-12-14-sanitized.json`

Sanitized PacketLogger capture from the 13:56 reattach run. It pairs 79 HCI commands with their next matching Command Complete or Command Status event across 48 opcodes. A follow-up parse identified the four unpaired Command Complete events as one `0x2001` (LE Set Event Mask) and three `0x2035` (LE Set Advertising Set Random Address); their response bytes remain excluded. None is a Broadcom vendor opcode, so these events do not supply FC79/FCFE data. BD_ADDR, local name, random LE addresses, and identifying advertising payloads are masked. `TestIntelReattachCaptureResponses` replays every paired command against the local Intel test profile and compares the full response bytes outside the explicitly masked BD_ADDR.

Rebuild this fixture from the private raw capture with:

```bash
python3 tools/Sanitize-Builtin-HCI-Capture.py \
  .mac-toolchain/builtin-controller-captures/20261214-135629/builtin-hci.txt \
  docs/captures/intel-8087-0032-reattach-2026-12-14-sanitized.json \
  --date 2026-12-14
```

This verifies the recorded exchange only; it is not an exhaustive catalogue of every command macOS may issue in other Bluetooth states. The Intel identity and response profiles remain local test flags and are not enabled in the normal build.

## `virtual-attach-restart-fcfe-assert-2026-12-13.txt`

Sanitized virtual USB/IP trace and `bluetoothd` assertion from the 23:51 fresh-daemon attach. It records Reset, FC79, FCFE, successful transport completions, and the parser assertion following the inferred FCFE response. It contains no host name, BD_ADDR, full IORegistry output, or process IDs.

`TestIntelStartupCaptureCommandResponses` checks the byte-complete unique responses against the Intel profile. `TestIntelStartupCaptureSequenceReplay` replays the full captured 99-command sequence to cover repeated commands and state transitions as well.

The associated private 2026-12-14 reattach log had 21,304 `OI_HCITRANS_IO_ERROR`
(status 1205) entries. All were between the logged physical-device removal and
the next `BTDeviceOpen`; none occurred after that open. The daemon then logged
stack initialization complete, while PacketLogger recorded 79 paired HCI
commands/completions. This is a transient lifecycle/transport outage signature,
not evidence that the emulator returned 21,304 invalid HCI replies. The full
private log is intentionally not archived. The analyzer summarizes these
counts by lifecycle phase without printing the raw records.

The repository intentionally does not contain raw logs or full machine dumps. They remain in the private local workspace and can be reprocessed into a sanitized archive if a specific research question requires additional evidence.
