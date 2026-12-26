#!/usr/bin/env python3
"""Read-only inventory of the HFPilot Skywalk prerequisites. Never opens channels."""
import ctypes
import json
import platform
import plistlib
import subprocess


def main():
    result = {"architecture": platform.machine(), "channel_open_attempted": False}
    try:
        lib = ctypes.CDLL(None)
        result["symbols"] = {
            name: hasattr(lib, "os_" + name) for name in
            ("channel_create", "channel_destroy", "channel_sync",
             "channel_get_next_slot", "packet_set_flow_uuid")
        }
    except OSError as exc:
        result["symbol_error"] = str(exc)
    try:
        raw = subprocess.check_output(
            ["/usr/sbin/ioreg", "-a", "-r", "-c", "AppleConvergedIPCRTIInterface"],
            stderr=subprocess.PIPE, timeout=15)
        roots = plistlib.loads(raw) if raw.strip() else []
        protocols = []

        def walk(node):
            if not isinstance(node, dict):
                return
            protocol = node.get("ACIPCInterfaceProtocol")
            if isinstance(protocol, str) and protocol in ("hci", "acl", "sco"):
                protocols.append(protocol)
            for child in node.get("IORegistryEntryChildren", []):
                walk(child)

        for root in roots:
            walk(root)
        result["matching_services"] = len(roots)
        result["protocol_counts"] = {p: protocols.count(p) for p in ("hci", "acl", "sco")}
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        result["registry_error"] = str(exc)
    print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()
