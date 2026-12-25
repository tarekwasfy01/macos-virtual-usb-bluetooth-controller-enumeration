# USB Bluetooth chipset candidates

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

The project treats chipset support, firmware readiness, and macOS controller adoption as separate claims.

## Candidates to test


- **Test identity** `0A5C:21E8` · **Reported target** Broadcom BCM20702A1 USB dongle reference · **What the local experiment changes** BCM20702 HCI fixture with standard E0/01/01 class/IAD descriptors · **Limits** Reference descriptor is not a byte-exact capture of every retail device; no RF or firmware emulation.
- **Test identity** `0B05:17CB` · **Reported target** ASUS BT-400 / BCM20702 family · **What the local experiment changes** VID/PID variation, shared E0/01/01 class/IAD and 21E8 HCI fixture · **Limits** Does not model ASUS-specific firmware or prove this identity is accepted by stock macOS.
- **Test identity** `0A5C:6417` · **Reported target** BCM20702-family combo module reference · **What the local experiment changes** VID/PID variation, shared E0/01/01 class/IAD and 21E8 HCI fixture · **Limits** Real module may need firmware upload and has different strings/interface details.
- **Test identity** `0A5C:217D` · **Reported target** BCM2070-family reference reported by BrcmPatchRAM · **What the local experiment changes** VID/PID variation, shared E0/01/01 class/IAD and 20702 HCI fixture · **Limits** **Identity/descriptor experiment**, not a BCM2070 HCI implementation.
- **Test identity** `8087:0032` · **Reported target** Test iMac's built-in Intel controller · **What the local experiment changes** Used only as a captured USB-descriptor/HCI-response reference · **Limits** Physical HCI address is never included; the emulator reports a synthetic local address.


The BrcmPatchRAM project lists many BCM20702 USB products and says it supports BCM20702-based devices, but its macOS instructions describe loading unsigned kernel extensions and firmware. That is evidence about the Hackintosh/community firmware path, not proof that arbitrary external USB dongles are accepted by unmodified stock macOS. Its device table and firmware compatibility notes are in the [upstream README](https://github.com/acidanthera/BrcmPatchRAM) and [macOS-specific README](https://github.com/acidanthera/BrcmPatchRAM/blob/master/README-Mac.md).

The [OpenCore Legacy Patcher issue](https://github.com/dortania/OpenCore-Legacy-Patcher/issues/364) lists BCM2070, BCM20702, and BCM20703 as chipset families with macOS support in that community context. It also notes the post-Monterey userspace Bluetooth stack and legacy firmware caveats. This does not establish a current stock-Mac USB identity allow-list.

A recent [BrcmPatchRAM pull request](https://github.com/acidanthera/BrcmPatchRAM/pull/39) describes product-name based chipset classification and a vendor-command error bypass for a BCM20702 device. It is an experimental Kext/Lilu patch path and a one-machine test report; this project does not use or include that patch. It supports the key distinction in our evidence: matching a USB identity/product string can reach `BTDeviceOpen` while subsequent HCI vendor-command handling still fails.

All three VID/PID aliases passed a loopback check. The USB/IP import response and the 18-byte USB device descriptor returned the same requested identity in each case. The check did not run through the macOS Bluetooth transport.

### First live fallback run and corrected descriptor gate

The 2026-12-14 21:19–21:22 fallback matrix enumerated all four candidates, but
none reached `BTDeviceOpen` or HCI. The USB device and interface descriptors
used class `0xFF/0x01/0x01`; this run did not test Broadcom HCI/firmware
acceptance. The runner was changed to use its standard Bluetooth class/IAD
fixture (`0xE0/0x01/0x01`) for every candidate while varying only VID/PID.

The rerun at 21:28–21:32 confirms the virtual device descriptor is now
`E0/01/01`, has interface 0 class `E0/01/01`, and carries the IAD; all four
devices configured successfully. Still, each report has zero
`BTDeviceOpen` markers and an empty HCI timeline. During each capture the
physical `8087:0032` remained enumerated at `0x14C00000`, its capture owner was
`intel-bt-capture`, and the selection result was `internal-path-selected` /
`bluetoothd_selected_internal_while_capture_active=true`. Thus the daemon kept
choosing the existing internal path while the capture helper merely held its
USB access; it did not remove the Intel device from the bus. The same daemon
logged `FoundBluetoothInterfaces() = false` for the physical Intel device,
so that line alone is not a discriminating failure signal here. The four
Broadcom identities remain untested past controller selection; these runs do
not establish that their HCI responses were accepted or rejected.

The same reports show `BlueToolFixup.kext` and
`IntelBluetoothFirmware.kext` loaded on the test host. This is a modified
Hackintosh Bluetooth environment; results cannot be generalized to stock
macOS or attributed solely to AppleUSBUserHCI until compared on an unmodified
Mac. Those extensions were observed, not changed by the matrix.

### Next isolation step: temporarily unconfigure the built-in controller

The current capture helper has an opt-in `--unconfigure-during-capture` mode.
After exclusive capture opens, it sends `SET_CONFIGURATION(0)` to the built-in
Intel USB device, holds that state during the virtual-candidate scan, then
restores configuration 1 before releasing capture. The USB device remains
enumerated throughout; this tests whether an active USB configuration, rather
than mere device presence or the daemon's controller policy, keeps the internal
path selected. The matrix records whether deconfiguration and restoration were
observed in `capture.log` and `summary.json`.

The native Broadcom fallback wrapper enables this mode for each candidate and
still runs the four identities sequentially with recovery between them. The
test is bounded and reversible, but Bluetooth may briefly disconnect. If the
helper cannot confirm restoration, stop further cases and inspect its capture
log before retrying.

## Planned sequence

1. Run the generic captured-Intel descriptor case with the **Intel** HCI response profile and a nonmatching product name. In the 2026-12-14 run, using the exact internal product name correlated with `FC79` chipset detection, which is absent from the captured built-in Intel startup. The new external-name case is a controlled classification A/B, not proof that this generic name corresponds to a real dongle.
2. Compare the same Intel HCI response profile with the exact internal product string and with no product string. Record whether each name changes the `bluetoothd` branch before interpreting any HCI reply failure.
3. Rerun the Broadcom fallback matrix with the standard E0/01/01 class/IAD fixture while the captured Intel controller is temporarily at configuration 0. Record whether a transport is matched/opened, whether the firmware layer sends requests, and which HCI commands arrive. Do not call an alias a successful chip emulation unless descriptor, firmware, HCI, and audio/profile behavior all match evidence for that actual product.
4. Only after HCI initialization succeeds, test ACL/L2CAP, A2DP profile negotiation, and SCO/HFP separately.

## No DriverKit/Kext constraint

All local profiles are USB/IP test personalities. The intended app path remains the existing entitled user-space host-controller client. The community references above do not establish that the approach can be distributed through the Mac App Store; nor do they authorize installing kernel extensions in this project.
# Native USB identity fallback matrix

The attach runner now has an optional sequential fallback mode:

```bash
bash "$HOME/Desktop/VirtualSerialPortCables/MacOS-Virtual-USB-Bluetooth-Controller-Dongle/tools/Run-Intel-Clone-Attach-Once.command" --native-broadcom-fallback-matrix
```

It reuses the established local signing flow, then runs four bounded
capture-first candidates one at a time with the standard Bluetooth USB class
and IAD descriptor fixture: Broadcom `0A5C:21E8`, ASUS BT400
`0B05:17CB`, `0A5C:6417`, and `0A5C:217D`. For each candidate it records the
case log and `summary.json` in a timestamped `native-broadcom-fallback-*`
folder, temporarily sets the captured internal controller to configuration 0,
and restarts `bluetoothd` during the capture window to request a fresh
selection pass. Configuration 1 is restored before the capture is released.
Recovery runs after each case before the next identity is tried.

These are USB identity matching experiments using the emulator's shared
Broadcom test HCI profile and the same E0/01/01 descriptor profile. They do **not** yet reproduce each device's exact
USB descriptor set, firmware, BD_ADDR, supported-command bitmap, or chipset
vendor-command behavior. A successful `BTDeviceOpen` or HCI Reset is useful
progress, but only a complete init and stable active-controller snapshot would
show adoption; this matrix does not claim that result in advance. The entries
are fallbacks to compare against the internal Intel clone, not verified native
support guarantees for this host's macOS build.
