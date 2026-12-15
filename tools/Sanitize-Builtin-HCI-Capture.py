#!/usr/bin/env python3
"""Convert PacketLogger text into a privacy-scrubbed HCI command/reply fixture."""

import argparse
from collections import Counter, defaultdict, deque
from datetime import date
import json
from pathlib import Path
import re
import sys


PACKET_RE = re.compile(r"\bHCI (Command|Event)\s+.*?\s{2}((?:[0-9A-Fa-f]{2} ?)+)$")
PRIVATE_COMMAND_PARAMETERS = {
    0x0C13: "host local name",
    0x0C52: "extended inquiry response may contain identifying data",
    0x2005: "host random LE address",
    0x2035: "advertising random LE address",
    0x2037: "manufacturer/service advertising payload",
}


def parse_capture(path: Path):
    pending = defaultdict(deque)
    records = []
    unpaired_events = Counter()
    command_count = 0

    for line_number, line in enumerate(path.read_text(errors="replace").splitlines(), 1):
        match = PACKET_RE.search(line.rstrip())
        if not match:
            continue
        kind, packet_hex = match.groups()
        try:
            packet = bytes.fromhex(packet_hex)
        except ValueError as exc:
            raise ValueError(f"invalid packet hex at line {line_number}: {exc}") from exc

        if kind == "Command":
            if len(packet) < 3 or packet[2] != len(packet) - 3:
                raise ValueError(f"malformed HCI command at line {line_number}")
            opcode = packet[0] | (packet[1] << 8)
            pending[opcode].append(packet)
            command_count += 1
            continue

        if len(packet) < 2 or packet[1] != len(packet) - 2:
            raise ValueError(f"malformed HCI event at line {line_number}")
        if packet[0] == 0x0E and len(packet) >= 5:
            opcode = packet[3] | (packet[4] << 8)
        elif packet[0] == 0x0F and len(packet) >= 6:
            opcode = packet[4] | (packet[5] << 8)
        else:
            continue

        if not pending[opcode]:
            unpaired_events[opcode] += 1
            continue
        command = pending[opcode].popleft()
        parameters = command[3:]
        record = {
            "order": len(records) + 1,
            "opcode": f"0x{opcode:04X}",
            "parameter_length": len(parameters),
            "parameters_hex": parameters.hex(" ").upper(),
            "response_event": f"0x{packet[0]:02X}",
            "response_hex": packet.hex(" ").upper(),
        }
        if opcode in PRIVATE_COMMAND_PARAMETERS:
            record["parameters_hex"] = ""
            record["parameters_redacted"] = PRIVATE_COMMAND_PARAMETERS[opcode]
        if opcode == 0x1009 and packet[0] == 0x0E:
            if len(packet) != 12:
                raise ValueError("unexpected Read BD_ADDR Command Complete length")
            packet = packet[:6] + bytes(6)
            record["response_hex"] = packet.hex(" ").upper()
            record["response_masked_ranges"] = [
                {"offset": 6, "length": 6, "reason": "physical BD_ADDR"}
            ]
        records.append(record)

    unpaired_commands = sum(len(queue) for queue in pending.values())
    return records, command_count, unpaired_events, unpaired_commands


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("capture_text", type=Path, help="PacketLogger `convert --format psr` text output")
    parser.add_argument("output_json", type=Path, help="sanitized fixture path")
    parser.add_argument("--date", required=True, type=date.fromisoformat, help="capture date (YYYY-MM-DD)")
    parser.add_argument("--vid", default="0x8087")
    parser.add_argument("--pid", default="0x0032")
    args = parser.parse_args()

    if not args.capture_text.is_file():
        parser.error(f"capture text does not exist: {args.capture_text}")
    records, commands, unpaired_events, unpaired_commands = parse_capture(args.capture_text)
    if not records:
        parser.error("no paired HCI Command Complete/Status records found")
    if unpaired_commands:
        print(f"warning: {unpaired_commands} commands had no matching completion/status event", file=sys.stderr)

    fixture = {
        "schema_version": 1,
        "capture_date": args.date.isoformat(),
        "device": {"vid": args.vid, "pid": args.pid, "transport": "USB HCI"},
        "source": "Sanitized PacketLogger capture after bluetoothd reclaimed the built-in Intel controller following USB capture/release. Raw source remains local; physical BD_ADDR, local name, random LE addresses, and identifying advertising payloads are omitted.",
        "capture_scope": "HCI commands paired FIFO by opcode with the next matching Command Complete or Command Status event. Unpaired events and commands are counted but not turned into synthetic replies.",
        "command_count": commands,
        "paired_command_count": len(records),
        "unpaired_event_count": sum(unpaired_events.values()),
        "unpaired_event_opcodes": [
            {"opcode": f"0x{opcode:04X}", "count": count}
            for opcode, count in sorted(unpaired_events.items())
        ],
        "unpaired_command_count": unpaired_commands,
        "unique_opcode_count": len({record["opcode"] for record in records}),
        "fc79_observed": any(record["opcode"] == "0xFC79" for record in records),
        "fcfe_observed": any(record["opcode"] == "0xFCFE" for record in records),
        "records": records,
    }
    args.output_json.parent.mkdir(parents=True, exist_ok=True)
    args.output_json.write_text(json.dumps(fixture, indent=2) + "\n")
    print(
        f"Wrote sanitized fixture: commands={commands}, paired={len(records)}, "
        f"opcodes={fixture['unique_opcode_count']}, unpaired_events={sum(unpaired_events.values())}, "
        f"unpaired_commands={unpaired_commands}"
    )


if __name__ == "__main__":
    main()
