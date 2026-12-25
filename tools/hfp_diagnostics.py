#!/usr/bin/env python3
"""Summarize HFP boundaries from a capture-matrix case directory."""
import argparse
import json
from pathlib import Path
import re


def count_markers(path, markers):
    counts = dict.fromkeys(markers, 0)
    if not path.is_file():
        return None
    with path.open(errors="replace") as stream:
        for line in stream:
            for key, pattern in markers.items():
                if pattern.search(line):
                    counts[key] += 1
    return counts


def interface_transitions(path):
    transitions = []
    pattern = re.compile(
        r"USB SET_INTERFACE seq=(\d+) interface=(\d+) oldAlt=(\d+) "
        r"requestedAlt=(\d+) status=(-?\d+) bulkSerialized=(true|false)"
    )
    if path.is_file():
        with path.open(errors="replace") as stream:
            for line in stream:
                match = pattern.search(line)
                if match:
                    seq, interface, old_alt, new_alt, status, bulk = match.groups()
                    transitions.append({
                        "seq": int(seq), "interface": int(interface),
                        "old_alt": int(old_alt), "requested_alt": int(new_alt),
                        "status": int(status), "bulk_serialized": bulk == "true",
                    })
    return transitions


def summarize(folder, native_trace=False):
    folder = Path(folder)
    server_path = folder / "server.log"
    server = count_markers(server_path, {
        "slc": re.compile(r"HFP service-level connection established"),
        "setup": re.compile(r"HCI (?:Enhanced )?Setup Synchronous Connection"),
        "sco_complete": re.compile(r"Cable SCO\[.*\] established"),
        "iso_in": re.compile(r"USB SCO first isochronous IN request"),
        "iso_out": re.compile(r"USB SCO first isochronous OUT request"),
        "sco_out": re.compile(r"\bSCO OUT \d+ bytes"),
        "queue_drop": re.compile(r"SCO audio queue dropping stale packets"),
        "msbc_confirmed": re.compile(r"HFP codec confirmation codec=2 accepted=true"),
        "decode_error": re.compile(r"SCO packet not captured|SCO mSBC decode failed|SCO (?:input )?WAV capture (?:write failed|failed|could not start)"),
    })
    native = count_markers(folder / "attach.log", {
        # IOUSBHostCI EndpointCreate is 0x28. Type 0x2b is EndpointPause.
        # The endpoint address is carried in data0 and is checked separately.
        "raw_endpoint_create": re.compile(r"HCI CMD RAW type=0x28\b"),
        "raw_sco_endpoint_create": re.compile(
            r"HCI CMD RAW type=0x28\b.*data0=0x0000(?:03|83)[0-9a-f]{2}\b", re.I
        ),
        "raw_endpoint_destroy": re.compile(r"HCI CMD RAW type=0x29\b"),
        "endpoint_command_failed": re.compile(r"VCOM host command failed:"),
        "endpoint_command_begin": re.compile(r"VCOM endpoint command begin .* endpoint=(?:3|131) "),
        "create_requested": re.compile(r"VCOM SCO endpoint create requested"),
        "created": re.compile(r"VCOM SCO endpoint created"),
        "create_failed": re.compile(r"VCOM SCO endpoint create (?:failed|rejected)"),
        "iso_request": re.compile(r"VCOM ISO request"),
        "iso_completion": re.compile(r"VCOM ISO completion"),
        "completion_failed": re.compile(r"VCOM ISO completion.*completed=0"),
        # macOS can leave the virtual controller enumerated while refusing
        # further interrupt resources after a previous attach.  This is a
        # host-session failure, not an HFP/SCO protocol failure.
        "interrupt_resource_error": re.compile(
            r"Not enough space for interrupts|Failed to send interrupts"
        ),
        "command_timeout": re.compile(r"VCOM USB host controller exception type=5 "),
    }) if native_trace else None
    transitions = interface_transitions(server_path)
    bulk_selected = any(t["interface"] == 0 and t["requested_alt"] == 1 and t["status"] == 0
                        for t in transitions)
    sco_alt_selected = any(t["interface"] == 1 and t["requested_alt"] > 0 and t["status"] == 0
                           for t in transitions)
    if native is not None and native["command_timeout"]:
        boundary = "native_controller_command_timeout"
    elif native is not None and native["interrupt_resource_error"]:
        boundary = "native_interrupt_resource_exhausted"
    elif server is None:
        boundary = "server_log_missing"
    elif not server["slc"]:
        boundary = "rfcomm_service_connection_not_observed"
    elif not server["setup"]:
        boundary = "synchronous_setup_not_observed"
    elif not server["sco_complete"]:
        boundary = "synchronous_completion_not_observed"
    elif native_trace and native is not None and native["raw_sco_endpoint_create"] == 0 and sco_alt_selected:
        boundary = "native_endpoint_create_not_observed"
    elif native_trace and native is not None and native["raw_sco_endpoint_create"] > 0 and native["created"] == 0:
        boundary = "native_endpoint_create_rejected"
    elif not server["iso_in"] and not server["iso_out"]:
        boundary = "usb_iso_transfer_not_observed"
    elif not server["iso_in"] or not server["iso_out"]:
        boundary = "one_usb_iso_direction_not_observed"
    elif server["decode_error"]:
        boundary = "audio_decode_or_capture_error"
    else:
        boundary = "transport_observed_verify_pcm"
    return {"first_unobserved_boundary": boundary, "server_log_counts": server,
            "usb_interface_transitions": transitions,
            "bulk_serialization_selected": bulk_selected,
            "legacy_sco_alt_selected": sco_alt_selected,
            "native_trace_counts": native,
            "note": "Counts reflect log markers, not packet totals. Missing markers can also mean tracing was disabled."}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("case", type=Path)
    parser.add_argument("--native-trace", action="store_true")
    args = parser.parse_args()
    print(json.dumps(summarize(args.case, args.native_trace), indent=2))
