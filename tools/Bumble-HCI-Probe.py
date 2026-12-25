#!/usr/bin/env python3
"""Offline HCI command differential probe using Google's Bumble Controller.

Input is one JSON object per line: {"command":"030c00"}. The command bytes
exclude the USB transport packet type. Output is one JSON result per line.
This is a protocol test only; it does not expose a USB device or attach to
macOS bluetoothd.
"""

import asyncio
import json
import logging
import sys

if sys.version_info < (3, 11):
    raise SystemExit("Google Bumble current main requires Python 3.11+; use a project-local Python 3.11+ environment")

try:
    from bumble.controller import Controller
except ImportError as exc:
    raise SystemExit("Bumble is not installed. Use a project-local venv and install the optional dependency described in BUMBLE-HCI-PROTOTYPE.md") from exc


class EventSink:
    def __init__(self):
        self.packets = []

    def on_packet(self, packet):
        self.packets.append(bytes(packet))


async def main():
    logging.basicConfig(stream=sys.stderr, level=logging.WARNING)
    controller = Controller("Virtual Bluetooth USB/IP probe", public_address="02:00:00:BA:00:11")
    controller.manufacturer_company_identifier = 0x000F
    sink = EventSink()
    controller.host = sink

    while True:
        line = await asyncio.to_thread(sys.stdin.readline)
        if not line:
            break
        try:
            request = json.loads(line)
            command = bytes.fromhex(request["command"])
            if len(command) < 3 or command[2] != len(command) - 3:
                raise ValueError("command must be opcode(2), parameterLength(1), parameters")
            sink.packets.clear()
            # Bumble's packet parser expects the HCI packet type prefix.
            controller.on_packet(b"\x01" + command)
            # Bumble schedules HCI Command Complete/Status delivery on asyncio.
            await asyncio.sleep(0.01)
            events = []
            for packet in sink.packets:
                raw = packet.hex()
                if packet and packet[0] == 0x04:
                    raw = packet[1:].hex()  # Go server callback expects event bytes only.
                events.append(raw)
            print(json.dumps({"ok": True, "events": events}), flush=True)
        except Exception as exc:  # Keep the long-running probe usable after a bad row.
            print(json.dumps({"ok": False, "error": f"{type(exc).__name__}: {exc}"}), flush=True)


if __name__ == "__main__":
    asyncio.run(main())
