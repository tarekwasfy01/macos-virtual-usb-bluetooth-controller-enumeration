# Findings (as of 2026-12-13)

This is an evidence ledger, not a claim that macOS's private Bluetooth transport implementation is fully understood.

## Verified in local experiments

1. A physical built-in Intel USB Bluetooth controller was observed as VID/PID `8087:0032` on the test iMac. A capture/release operation can make `bluetoothd` close/reopen it; this is a diagnostic ownership operation and can briefly disrupt Bluetooth.
2. A generic virtual candidate using VID/PID `CAFE:4011`, a test product label, and the captured Intel interface layout reached `BTDeviceOpen` at virtual LocationID `0x80100000` in the 2026-12-13 capture-first experiment.
3. The 21:19 experiment showed an EP0 class/interface request (`bmRequestType=0x21`) after open. Two implementation defects were fixed: a long-held read lock during a pending interrupt-IN network poll blocked EP0 forwarding, and the emulator rejected interface-recipient class requests. Focused regression tests covered both.
4. In the 21:41 run the server received HCI Reset bytes `03 0C 00`; the emulator returned Command Complete `0E 04 01 03 0C 00` over interrupt IN, with successful USB/IP completion.
5. The next command was Broadcom vendor opcode `0xFC79`, parameterless. The old response returned status `0x01`; logs showed the daemon's verbose-config query failed and HCI initialization stopped/retried.
6. A compatibility response for `0xFC79` was then implemented and unit-tested. It reports success and uses a local BCM20702-style fixture payload. This payload is not known to be the correct response for the built-in Intel controller. No live post-fix capture is recorded here, so progression beyond `0xFC79` remains unverified.

The raw local USB/IP log excerpt is sanitized and included in `captures/`. Host Unified Logs, IORegistry dumps, full PacketLogger sessions, actual BD_ADDR values, machine names, and process IDs are excluded.

## Not established

- Whether a generic USB/IP-backed device can become the active system Bluetooth controller on current macOS in a stable, supported way.
- Whether `bluetoothd` accepts the new `0xFC79` response or which command is next.
- Whether this emulated controller can complete pairing, ACL/L2CAP, A2DP, HFP/SCO, or expose CoreAudio devices through the native stack.
- Whether DriverKit is necessary for specific features, whether the current entitlement allows every needed transfer, or whether Apple would grant the required entitlement for App Store distribution.
- Any broad claim that `AppleUSBUserHCI` categorically blocks all isochronous transfer use. Earlier claims based only on absence of a command were hypotheses, not proof.
- The assertion that `FoundBluetoothInterfaces=false` by itself indicates failure; it appeared in some unrelated/internal scan logs and needs context.

## Corrections to earlier working assumptions

- `BTDeviceOpen` is an important transport milestone, not proof of successful HCI initialization or active-controller selection.
- An observed HCI Reset must be attributed by matching the USB/IP trace, virtual LocationID, daemon logs, and ownership snapshot. A separate diagnostic probe's Reset is not daemon adoption.
- Advertising a Broadcom manufacturer ID or returning a Broadcom-shaped test response is compatibility experimentation, not a valid hardware clone.
- USB configuration/endpoint presence does not establish that the HCI driver selected or successfully used those endpoints.
- Audio-over-Bluetooth requires more than controller attach: the relevant profiles, codec negotiation, data transport, routing, and system audio integration must all succeed.

## Host environment and privacy

The tests were run on an Intel iMac reported as macOS 26.7.4 in a terminal transcript. Host identifiers and personal addresses are intentionally not repeated here. Other logs in the historical corpus may reflect different dates, configurations, or daemon states; compare their metadata before drawing conclusions.
