#!/usr/bin/env python3
"""Summarize a Capture-Builtin-Bluetooth-HCI.sh output prefix without leaking addresses."""

import json
from collections import Counter, defaultdict
from pathlib import Path
import re
import sys


PACKETS = {
    "HCI Command": re.compile(r"\bHCI Command\b"),
    "HCI Event": re.compile(r"\bHCI Event\b"),
    "ACL Data": re.compile(r"\bACL Data\b"),
    "SCO Data": re.compile(r"\bSCO Data\b"),
    "ISO Data": re.compile(r"\bISO Data\b"),
}
EVENTS = (
    "BTDeviceRemoved", "BTDeviceDestroy", "BTDeviceClose", "DeviceFoundCB",
    "RegisterBTDevice", "BTDeviceCreate", "BTDeviceOpen", "OI_HciIfc_Init_USB",
)


def read(path):
    try:
        return path.read_text(errors="replace")
    except OSError:
        return ""


def main(prefix):
    prefix = Path(prefix).expanduser()
    log_path = Path(sys.argv[2]).expanduser() if len(sys.argv) > 2 else Path(str(prefix) + "-unified-persisted.log")
    if not log_path.is_file() or log_path.stat().st_size == 0:
        log_path = Path(str(prefix) + "-unified.log")
    packet_text = read(Path(str(prefix) + ".txt"))
    log_text = read(log_path)
    capture_text = read(Path(str(prefix) + "-device-capture.log"))
    metadata = read(Path(str(prefix) + "-meta.txt"))

    print(f"CAPTURE_PREFIX={prefix}")
    print(f"LOG_SOURCE={log_path if log_text else 'missing'}")
    counts = {name: sum(1 for line in packet_text.splitlines() if pattern.search(line))
              for name, pattern in PACKETS.items()}
    print("PACKETLOGGER_HCI=" + " ".join(f"{name.replace(' ', '_').lower()}={count}"
                                         for name, count in counts.items()))
    command_opcodes = Counter()
    response_opcodes = Counter()
    response_credits = defaultdict(Counter)
    for line in packet_text.splitlines():
        match = re.search(r"((?:[0-9A-Fa-f]{2} ){2,}[0-9A-Fa-f]{2})\s*$", line)
        if not match:
            continue
        packet = bytes.fromhex(match.group(1))
        if "HCI Command" in line and len(packet) >= 3 and packet[2] == len(packet) - 3:
            opcode = packet[0] | packet[1] << 8
            command_opcodes[opcode] += 1
        elif "HCI Event" in line and len(packet) >= 6 and packet[1] == len(packet) - 2:
            if packet[0] == 0x0E:  # Command Complete
                opcode = packet[3] | packet[4] << 8
                response_opcodes[opcode] += 1
                response_credits[opcode][packet[2]] += 1
            elif packet[0] == 0x0F:  # Command Status
                opcode = packet[4] | packet[5] << 8
                response_opcodes[opcode] += 1
                response_credits[opcode][packet[3]] += 1
    if command_opcodes:
        rendered = " ".join(f"0x{opcode:04X}:{count}"
                            for opcode, count in sorted(command_opcodes.items()))
        print("HCI_COMMAND_OPCODES=" + rendered)
        response_summary = " ".join(
            f"0x{opcode:04X}:cmd={count}/rsp={response_opcodes[opcode]}"
            for opcode, count in sorted(command_opcodes.items())
        )
        print("HCI_OPCODE_RESPONSE_COUNTS=" + response_summary)
        mismatches = [opcode for opcode, count in command_opcodes.items()
                      if response_opcodes[opcode] != count]
        if mismatches:
            print("HCI_RESPONSE_COUNT_ANOMALIES=" + " ".join(
                f"0x{opcode:04X}:cmd={command_opcodes[opcode]}/rsp={response_opcodes[opcode]}"
                for opcode in sorted(mismatches)
            ))
        credits = " ".join(
            f"0x{opcode:04X}:" + ",".join(
                f"{value}x{count}" for value, count in sorted(response_credits[opcode].items())
            )
            for opcode in sorted(response_credits)
        )
        if credits:
            print("HCI_COMMAND_CREDITS=" + credits)
    notes = sum("Note" in line for line in packet_text.splitlines())
    print(f"PACKETLOGGER_NOTES={notes}")

    device = re.search(r"^device length=18 hex=([0-9A-Fa-f ]+)$", capture_text, re.M)
    if device:
        raw = bytes.fromhex(device.group(1))
        if len(raw) >= 18 and raw[1] == 1:
            print("USB_DEVICE_DESCRIPTOR=" +
                  f"vid={int.from_bytes(raw[8:10], 'little'):04X} " +
                  f"pid={int.from_bytes(raw[10:12], 'little'):04X} " +
                  f"class={raw[4]:02X}/{raw[5]:02X}/{raw[6]:02X} " +
                  f"bcdUSB=0x{int.from_bytes(raw[2:4], 'little'):04X} " +
                  f"bcdDevice=0x{int.from_bytes(raw[12:14], 'little'):04X}")
    endpoints = re.findall(r"^endpoint interface=(\d+) alt=(\d+) address=(0x[0-9A-Fa-f]+) "
                           r"transferType=(\d+) maxPacket=(\d+) interval=(\d+)",
                           capture_text, re.M)
    if endpoints:
        print(f"USB_ENDPOINTS={len(endpoints)} (cached descriptor snapshot; not live HCI traffic)")

    lines = log_text.splitlines()
    device_open_count = sum("[BTDeviceOpen] called" in line for line in lines)
    transport_1205_count = sum("status=1205" in line or "STATUS 1205" in line for line in lines)
    print(f"BLUETOOTHD_DEVICE_OPEN={device_open_count}")
    print(f"BLUETOOTHD_STATUS_1205_LOG_RECORDS={transport_1205_count}")
    # 1205 is OI_HCITRANS_IO_ERROR, a transport-layer result. In a capture /
    # reattach run it may mean the physical controller was temporarily
    # unavailable, not that a virtual controller returned a bad HCI response.
    # Split by lifecycle markers so the headline total is not misread as an
    # HCI-command response failure.
    removed_index = next((i for i, line in enumerate(lines)
                          if "Bluetooth device removed" in line), None)
    reopened_index = (next((i for i in range(removed_index + 1, len(lines))
                            if "[BTDeviceOpen] called" in lines[i]), None)
                      if removed_index is not None else None)
    if removed_index is not None and reopened_index is not None:
        before_remove = sum(
            "status=1205" in line or "STATUS 1205" in line
            for line in lines[:removed_index]
        )
        removal_to_reopen = sum(
            "status=1205" in line or "STATUS 1205" in line
            for line in lines[removed_index + 1:reopened_index]
        )
        after_reopen = sum(
            "status=1205" in line or "STATUS 1205" in line
            for line in lines[reopened_index + 1:]
        )
        print("BLUETOOTHD_STATUS_1205_PHASES="
              f"before-remove:{before_remove},"
              f"removed-to-next-open:{removal_to_reopen},"
              f"after-next-open:{after_reopen} "
              "(OI_HCITRANS_IO_ERROR; lifecycle correlation, not HCI reply attribution)")
    else:
        print("BLUETOOTHD_STATUS_1205_PHASES=unavailable "
              "(requires Bluetooth device removed and subsequent BTDeviceOpen markers)")
    for event in EVENTS:
        matching = [line for line in lines if f"[{event}] called" in line]
        print(f"LIFECYCLE_{event.upper()}={len(matching)}")
    for marker, label in (("IntelBluetoothFirmware selected configuration", "INTEL_FW_CONFIG"),
                          ("enumerated 0x8087/0032", "PHYSICAL_REENUMERATED")):
        print(f"{label}={int(marker in log_text)}")

    recovered_physical_owner = False
    for phase in ("before", "during", "after", "recovered"):
        try:
            data = json.loads(Path(str(prefix) + f"-{phase}.json").read_text())
        except (OSError, json.JSONDecodeError):
            continue
        devices = [d for d in data.get("usb_devices", [])
                   if str(d.get("id", "")).upper() == "8087:0032"]
        if devices:
            d = devices[0]
            if phase == "recovered" and d.get("bluetoothd_exclusive_owner"):
                recovered_physical_owner = True
            print(f"USB_{phase.upper()}=present config={d.get('configuration')} "
                  f"owner={'bluetoothd' if d.get('bluetoothd_exclusive_owner') else 'none'} "
                  f"location={d.get('location_id_hex', 'unknown')}")
        else:
            print(f"USB_{phase.upper()}=device-absent-from-snapshot")

    packet_count = sum(counts.values())
    if device_open_count and packet_count and recovered_physical_owner:
        interpretation = ("bluetoothd opened and reclaimed the physical 8087:0032 controller; the HCI startup trace "
                          "is strongly correlated with it, though PacketLogger records are not process-tagged")
    elif device_open_count and packet_count:
        interpretation = ("bluetoothd opened a controller and PacketLogger captured HCI packets in the same window; "
                          "correlate USB ownership/location before attributing every packet")
    elif device_open_count and transport_1205_count:
        interpretation = ("bluetoothd opened a controller and attempted HCI commands, but OI_HCIIfc_SendHciCommand "
                          "logged status 1205; raw HCI attribution still requires decoded packet records")
    elif device_open_count:
        interpretation = ("bluetoothd opened a controller; attribute its HCI traffic using the matching USB location "
                          "and decoded PacketLogger records")
    else:
        interpretation = "USB enumeration/registration alone does not prove that bluetoothd opened or initialized HCI"
    print(f"INTERPRETATION={interpretation}")
    print("METADATA=" + (metadata.strip().replace("\n", "; ") if metadata else "missing"))


if __name__ == "__main__":
    if len(sys.argv) not in (2, 3):
        raise SystemExit(f"usage: {Path(sys.argv[0]).name} CAPTURE_PREFIX [PERSISTED_UNIFIED_LOG]")
    main(sys.argv[1])
