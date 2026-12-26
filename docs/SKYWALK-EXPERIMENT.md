# Skywalk feasibility

HFPilot's transport opens AppleConvergedIPCRTIInterface services for hci,
acl and sco using IOSkywalkNexusUUID. It requires the system Bluetooth
controller to be released and runs its own BTstack. It does not expose a USB
controller to bluetoothd or provide a drop-in transport for our virtual USB
device. Its README lists Apple silicon and BCM4388 as tested.

On this Mac the read-only check on 2026-12-25 reported x86_64, no matching
AppleConvergedIPCRTIInterface services, and no hci/acl/sco protocols. The
os_channel symbols were present. Symbol presence alone does not establish a
usable controller. No channel was opened and no Bluetooth settings were changed.

Run `python3 tools/Inspect-Skywalk-Availability.py` to repeat the inventory.
The check can be affected by OS visibility restrictions. HFPilot's open path
requires all three channels and would fail with the observed inventory.
Even on supported hardware, direct ownership conflicts with the requirement to
keep native bluetoothd in control.

Source: [HFPilot transport](https://github.com/maratsarbasov/HFPilot/blob/master/macos/Skywalk/transport.c)
and [requirements](https://github.com/maratsarbasov/HFPilot#requirements-and-limitations).
