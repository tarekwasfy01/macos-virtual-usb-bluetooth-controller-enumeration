#!/usr/bin/env python3
"""Summarize HFP boundaries from a capture-matrix case directory."""
import argparse
import json
from pathlib import Path
import re
from datetime import datetime


def transport_timeline(lines):
    """Report observed events in log order without inferring the cause."""
    markers = (
        ("sco_complete", "HCI Synchronous Connection Complete"),
        ("sco_disconnect", "HCI Disconnect requested"),
        ("usb_alternate", "USB SET_INTERFACE"),
        ("iso_in", "USB SCO first isochronous IN request"),
        ("iso_out", "USB SCO first isochronous OUT request"),
        ("bulk_in_completed", "HFP bulk SCO IN first transfer completed"),
        ("bulk_out", "HFP bulk SCO OUT first packet"),
    )
    events = []
    first_time = None
    for line in lines:
        for kind, marker in markers:
            if marker not in line:
                continue
            stamp = re.match(r"(\d{4}/\d\d/\d\d \d\d:\d\d:\d\d\.\d{6})", line)
            elapsed = None
            if stamp:
                moment = datetime.strptime(stamp.group(1), "%Y/%m/%d %H:%M:%S.%f")
                if first_time is None:
                    first_time = moment
                elapsed = round((moment - first_time).total_seconds() * 1000, 3)
            events.append({"event": kind, "elapsed_ms": elapsed, "detail": line.split(marker, 1)[1].strip()})
            break
    return events


def voice_alternate_durations(lines):
    """Measure successful voice alternate selections until their next change."""
    pattern = re.compile(
        r"^(\d{4}/\d\d/\d\d \d\d:\d\d:\d\d\.\d{6}).*"
        r"USB SET_INTERFACE seq=\d+ interface=(\d+) oldAlt=(\d+) "
        r"requestedAlt=(\d+) status=(-?\d+)"
    )
    active = {}
    durations = []
    for line in lines:
        match = pattern.search(line)
        if not match:
            continue
        stamp, interface, old, new, status = match.groups()
        if interface != "1" or int(status) != 0:
            continue
        moment = datetime.strptime(stamp, "%Y/%m/%d %H:%M:%S.%f")
        previous = active.pop(interface, None)
        if previous and int(old) == previous[0]:
            durations.append({
                "interface": int(interface), "alternate": previous[0],
                "next_alternate": int(new),
                "duration_ms": round((moment - previous[1]).total_seconds() * 1000, 3),
            })
        if int(new) != 0:
            active[interface] = (int(new), moment)
    return durations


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


def audio_probe_reports(folder):
    reports = []
    for path in sorted(folder.glob("cable-*-to-*-smoke.log")):
        try:
            lines = path.read_text(errors="replace").splitlines()
        except OSError:
            continue
        for line in lines:
            if not line.startswith("{"):
                continue
            try:
                report = json.loads(line)
            except json.JSONDecodeError:
                continue
            if "passed" not in report or "rms_dbfs" not in report:
                continue
            reports.append({
                "file": path.name,
                "passed": bool(report["passed"]),
                "peak": report.get("peak"),
                "rms_dbfs": report.get("rms_dbfs"),
                "tone_fraction": report.get("tone_fraction"),
                "tone_hz": report.get("tone_hz"),
                "samples": report.get("samples"),
            })
    return reports


def latest_hfp_attempt(path):
    if not path.is_file():
        return None
    lines = path.read_text(errors="replace").splitlines()
    slc_pattern = re.compile(r"HFP.*service-level connection established")
    slc_indices = [index for index, line in enumerate(lines) if slc_pattern.search(line)]
    if not slc_indices:
        return {"first_unobserved_boundary": "rfcomm_service_connection_not_observed"}

    slc_index = slc_indices[-1]
    after_slc = lines[slc_index + 1:]
    setup_pattern = re.compile(
        r"(?:HCI (?:Enhanced )?Setup Synchronous Connection|HFP HCI (?:enhanced )?setup)\b"
    )
    setup_indices = [index for index, line in enumerate(after_slc) if setup_pattern.search(line)]
    sco_indices = [index for index, line in enumerate(after_slc) if re.search(r"Cable SCO\[.*\] established", line)]
    transition_pattern = re.compile(
        r"USB SET_INTERFACE seq=\d+ interface=(\d+) oldAlt=(\d+) "
        r"requestedAlt=(\d+) status=(-?\d+) bulkSerialized=(true|false)"
    )
    transitions = []
    for line in after_slc:
        match = transition_pattern.search(line)
        if match:
            interface, old_alt, new_alt, status, bulk = match.groups()
            transitions.append({
                "interface": int(interface), "old_alt": int(old_alt),
                "requested_alt": int(new_alt), "status": int(status),
                "bulk_serialized": bulk == "true",
            })
    bulk_selected = any(
        item["interface"] == 0 and item["requested_alt"] == 1 and item["status"] == 0
        for item in transitions
    )
    bulk_only_requested = any(
        "EXPERIMENT: SCO streaming alternates removed" in line
        for line in lines[:slc_index + 1]
    )
    bulk_in = any("HFP bulk SCO IN first transfer completed" in line for line in after_slc)
    bulk_out = any("HFP bulk SCO OUT first packet" in line for line in after_slc)
    iso_in = any("USB SCO first isochronous IN request" in line for line in after_slc)
    iso_out = any("USB SCO first isochronous OUT request" in line for line in after_slc)

    if not setup_indices:
        boundary = "hfp_slc_without_synchronous_setup"
    elif not sco_indices:
        boundary = "synchronous_setup_without_completion"
    elif bulk_only_requested and not bulk_selected:
        boundary = "host_did_not_select_bulk_serialization"
    elif bulk_selected and not bulk_in and not bulk_out:
        boundary = "bulk_selected_but_sco_packets_not_observed"
    elif bulk_selected and not bulk_in:
        boundary = "bulk_sco_device_to_host_not_observed"
    elif bulk_selected and not bulk_out:
        boundary = "bulk_sco_host_to_device_not_observed"
    elif not bulk_only_requested and not iso_in and not iso_out:
        boundary = "usb_iso_transfer_not_observed"
    elif not bulk_only_requested and (not iso_in or not iso_out):
        boundary = "one_usb_iso_direction_not_observed"
    else:
        boundary = "transport_observed_verify_pcm"

    return {
        "service_level_line": lines[slc_index],
        "transport_timeline": transport_timeline(after_slc),
        "voice_alternate_durations": voice_alternate_durations(after_slc),
        "hci_setup_observed": bool(setup_indices),
        "sco_complete_observed": bool(sco_indices),
        "bulk_only_requested": bulk_only_requested,
        "bulk_serialization_selected": bulk_selected,
        "bulk_sco_in_observed": bulk_in,
        "bulk_sco_out_observed": bulk_out,
        "iso_in_observed": iso_in,
        "iso_out_observed": iso_out,
        "first_unobserved_boundary": boundary,
    }


def summarize(folder, native_trace=False):
    folder = Path(folder)
    server_path = folder / "server.log"
    server = count_markers(server_path, {
        "bulk_only_requested": re.compile(r"EXPERIMENT: SCO streaming alternates removed"),
        "bulk_sco_in": re.compile(r"HFP bulk SCO IN first transfer completed"),
        "bulk_sco_out": re.compile(r"HFP bulk SCO OUT first packet"),
        "bulk_summary": re.compile(r"HFP bulk SCO summary queued_in=\d+ received_out=\d+"),
        "slc": re.compile(r"HFP.*service-level connection established"),
        "setup": re.compile(
            r"(?:HCI (?:Enhanced )?Setup Synchronous Connection|HFP HCI (?:enhanced )?setup)\b"
        ),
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
    latest_attempt = latest_hfp_attempt(server_path)
    audio_probes = audio_probe_reports(folder)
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
    elif server["bulk_only_requested"] and not bulk_selected:
        boundary = "host_did_not_select_bulk_serialization"
    elif bulk_selected and not server["bulk_sco_in"] and not server["bulk_sco_out"]:
        boundary = "bulk_selected_but_sco_packets_not_observed"
    elif bulk_selected and not server["bulk_sco_in"]:
        boundary = "bulk_sco_device_to_host_not_observed"
    elif bulk_selected and not server["bulk_sco_out"]:
        boundary = "bulk_sco_host_to_device_not_observed"
    elif bulk_selected:
        boundary = "bulk_sco_transport_observed_verify_pcm"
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
            "latest_hfp_attempt": latest_attempt,
            "audio_probe_reports": audio_probes,
            "native_trace_counts": native,
            "note": "Counts reflect log markers, not packet totals. Missing markers can also mean tracing was disabled."}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("case", type=Path)
    parser.add_argument("--native-trace", action="store_true")
    args = parser.parse_args()
    print(json.dumps(summarize(args.case, args.native_trace), indent=2))
