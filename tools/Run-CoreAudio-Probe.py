#!/usr/bin/env python3
"""Run the device-specific CoreAudio probe with a hard process deadline."""
import argparse
import json
import os
import signal
import subprocess
import time


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--probe", required=True, help="Path to BluetoothCableProbe")
    parser.add_argument("--output", required=True, help="Exact name:name or UID token")
    parser.add_argument("--input", required=True, help="Exact name:name or UID token")
    parser.add_argument("--hz", default="440")
    parser.add_argument("--timeout", type=float, default=15)
    args = parser.parse_args()
    if args.timeout <= 0:
        parser.error("--timeout must be positive")
    started = time.monotonic()
    try:
        process = subprocess.Popen(
            [args.probe, args.output, args.input, args.hz],
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
    except OSError as exc:
        print(json.dumps({"passed": False, "error": str(exc)}))
        return 2
    timed_out = False
    try:
        stdout, stderr = process.communicate(timeout=args.timeout)
    except subprocess.TimeoutExpired:
        timed_out = True
        os.killpg(process.pid, signal.SIGTERM)
        try:
            stdout, stderr = process.communicate(timeout=2)
        except subprocess.TimeoutExpired:
            os.killpg(process.pid, signal.SIGKILL)
            stdout, stderr = process.communicate()
    if timed_out:
        print(json.dumps({
            "passed": False, "error": "probe_timeout",
            "elapsed_seconds": round(time.monotonic() - started, 2),
            "last_stage": stderr.decode(errors="replace").strip().splitlines()[-1:]
        }))
        return 1
    if stderr:
        os.write(2, stderr)
    if stdout:
        os.write(1, stdout)
    return process.returncode if process.returncode >= 0 else 1


if __name__ == "__main__":
    raise SystemExit(main())
