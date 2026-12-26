#!/usr/bin/env python3
"""List CoreAudio Bluetooth endpoints; optionally run a bounded device probe."""
import argparse
import json
from pathlib import Path
import subprocess
import sys


def bluetooth_endpoints(report):
    return [
        {"name": item.get("_name"), "input_channels": item.get("coreaudio_device_input", 0),
         "output_channels": item.get("coreaudio_device_output", 0),
         "sample_rate": item.get("coreaudio_device_srate")}
        for group in report.get("SPAudioDataType", [])
        for item in group.get("_items", [])
        if "bluetooth" in str(item.get("coreaudio_device_transport", "")).lower()
        and item.get("_name")
    ]


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--probe", help="Path to BluetoothCableProbe; plays 440 Hz and tests for acoustic loopback into the headset microphone")
    parser.add_argument("--name", help="Exact Bluetooth device name to test")
    args = parser.parse_args()
    if bool(args.probe) != bool(args.name):
        parser.error("--probe and --name must be supplied together")
    try:
        raw = subprocess.check_output(
            ["/usr/sbin/system_profiler", "SPAudioDataType", "-json"], timeout=30)
        endpoints = bluetooth_endpoints(json.loads(raw))
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        print(json.dumps({"error": str(exc)}))
        return 2
    print(json.dumps({"bluetooth_endpoints": endpoints}, indent=2), flush=True)
    if not args.probe:
        return 0
    selected = [e for e in endpoints if e["name"] == args.name]
    if (sum(e["input_channels"] > 0 for e in selected) != 1 or
            sum(e["output_channels"] > 0 for e in selected) != 1):
        print(json.dumps({"passed": False, "error": "unique_bluetooth_input_and_output_required"}))
        return 1
    runner = Path(__file__).with_name("Run-CoreAudio-Probe.py")
    return subprocess.call([
        sys.executable, str(runner), "--probe", args.probe,
        "--output", "name:" + args.name, "--input", "name:" + args.name,
        "--timeout", "20"
    ])


if __name__ == "__main__":
    raise SystemExit(main())
