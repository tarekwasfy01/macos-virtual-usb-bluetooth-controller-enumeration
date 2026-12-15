#!/usr/bin/env python3
"""Bounded developer handoff for the Virtual Cables GUI. Requires a local sudo prompt."""
import argparse
import concurrent.futures
import datetime
import json
import os
from pathlib import Path
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parents[1]
APP = ROOT.parent / "Virtual Cables/build/Virtual Cables Bluetooth Preview.app"
DEVELOPER_APP = ROOT.parent / "Virtual Cables/build/Virtual Cables Developer Preview.app"
CAPTURE = ROOT / ".mac-toolchain/intel-bt-capture"
CACHE = (Path.home() / "Library/Containers/com.tarekwasfy.virtualcables/Data"
         / "Library/Caches/BluetoothCableSessions")


def run(args, timeout=30):
    return subprocess.run(args, check=True, timeout=timeout, text=True)


def quit_app():
    run(["/usr/bin/osascript", "-e",
         'if application id "com.tarekwasfy.virtualcables" is running then tell application id "com.tarekwasfy.virtualcables" to quit'], 20)
    time.sleep(2)


def build_direct_probes(folder):
    root = ROOT.parent
    connect = folder / "Bluetooth-Connect-test"
    probe = folder / "BluetoothCableProbe-test"
    run(["/usr/bin/xcrun", "clang", "-fobjc-arc", str(ROOT / "tools/Bluetooth-Connect.m"),
         "-framework", "Foundation", "-framework", "IOBluetooth", "-framework", "CoreAudio", "-o", str(connect)], 60)
    run(["/usr/bin/xcrun", "swiftc", str(root / "Virtual Cables/Mac/BluetoothCableProbe.swift"),
         "-framework", "AudioToolbox", "-framework", "CoreAudio", "-o", str(probe)], 90)
    return connect, probe


def test_direct_audio(folder, binaries, deadline, count=1, simultaneous=False):
    connect, probe = binaries
    passed = True
    ready = []
    for cable in range(1, count + 1):
        value = 0x1100 + cable * 2
        output = f"02:00:00:CA:{value >> 8:02X}:{value & 255:02X}"
        input_ = f"02:00:00:CA:{(value + 1) >> 8:02X}:{(value + 1) & 255:02X}"
        if deadline - time.monotonic() < 15:
            print(f"Cable {cable}: capture window exhausted.", flush=True)
            return False
        jobs = []
        try:
            peers = [("--select-output", "Input", output), ("--select-input", "Output", input_)]
            for direction, suffix, address in peers:
                name = f"Cable {cable} {suffix}"
                path = folder / f"direct-{name.replace(' ', '-')}.log"
                with path.open("w") as log:
                    job = subprocess.Popen([str(connect), "--verify-only", "--unity-cable-volume", "--pair-after-connect", direction, name, address],
                                           stdout=log, stderr=subprocess.STDOUT)
                jobs.append(job)
                if suffix == "Input":
                    page_deadline = min(deadline, time.monotonic() + 15)
                    while job.poll() is None and time.monotonic() < page_deadline:
                        if "BASEBAND connected=" in path.read_text(errors="replace"):
                            break
                        time.sleep(.1)
            statuses = [job.wait(timeout=max(1, min(40, deadline - time.monotonic()))) for job in jobs]
        finally:
            for job in jobs:
                if job.poll() is None:
                    job.terminate()
                    try:
                        job.wait(timeout=2)
                    except subprocess.TimeoutExpired:
                        job.kill()
                        job.wait()
        if any(statuses):
            print(f"Cable {cable}: connection failed {statuses}. See {folder}.", flush=True)
            passed = False
            continue
        ready.append((cable, output, input_))
        if simultaneous:
            continue
        remaining = deadline - time.monotonic()
        if remaining < 10:
            print(f"Cable {cable}: insufficient capture time.", flush=True)
            return False
        report = folder / f"direct-audio-smoke-cable-{cable}.log"
        with report.open("w") as log:
            input_token = input_.replace(":", "-")
            result = subprocess.run([str(probe), output.replace(":", "-"), input_token,
                                     str(440 + (cable - 1) * 37)], stdout=log, stderr=subprocess.STDOUT,
                                    timeout=min(25, remaining))
        print(f"Cable {cable}: audio smoke exit={result.returncode}; report: {report}", flush=True)
        passed = passed and result.returncode == 0
    if simultaneous:
        def measure(item):
            cable, output, input_ = item
            remaining = deadline - time.monotonic()
            if remaining < 10:
                return False
            token = input_.replace(":", "-")
            report = folder / f"simultaneous-audio-smoke-cable-{cable}.log"
            with report.open("w") as log:
                result = subprocess.run([str(probe), output.replace(":", "-"), token,
                                         str(440 + (cable - 1) * 37)],
                                        stdout=log, stderr=subprocess.STDOUT, timeout=min(25, remaining))
            print(f"Cable {cable}: simultaneous smoke exit={result.returncode}; report: {report}", flush=True)
            return result.returncode == 0
        with concurrent.futures.ThreadPoolExecutor(max_workers=count) as pool:
            results = list(pool.map(measure, ready))
        passed = passed and len(results) == count and all(results)
    return passed


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--seconds", type=int, default=120, choices=range(30, 121), metavar="30..120")
    parser.add_argument("--developer", action="store_true", help="Test the separate unsandboxed developer build")
    parser.add_argument("--direct-audio-test", action="store_true", help="Also measure Cable 1 using local diagnostic helpers")
    args = parser.parse_args()
    app = DEVELOPER_APP if args.developer else APP
    cache = Path.home() / "Library/Caches/BluetoothCableSessions" if args.developer else CACHE
    if not app.is_dir() or not os.access(CAPTURE, os.X_OK):
        raise RuntimeError("Build the app and the local Intel capture helper first.")
    run(["/usr/bin/codesign", "--verify", "--deep", "--strict", str(app)])
    print("Developer test: Bluetooth may disconnect temporarily. The internal controller is released after at most "
          f"{args.seconds} seconds. The GUI will restart.", flush=True)
    run(["/usr/bin/sudo", "-v"], 180)
    folder = ROOT / ".mac-toolchain/bluetooth-handoff" / datetime.datetime.now().strftime("%Y%m%d-%H%M%S-%f")
    folder.mkdir(parents=True, mode=0o700)
    print(f"Logs: {folder}", flush=True)
    binaries = build_direct_probes(folder) if args.direct_audio_test else None
    capture = None
    previous = set(cache.iterdir()) if cache.exists() else set()
    try:
        quit_app()
        with (folder / "capture.log").open("w") as log:
            capture_started = time.monotonic()
            capture = subprocess.Popen(["/usr/bin/sudo", "-n", str(CAPTURE), "--capture", "--seconds", str(args.seconds)],
                                       stdout=log, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL)
            deadline = time.monotonic() + 15
            while time.monotonic() < deadline:
                if capture.poll() is not None:
                    raise RuntimeError("Capture exited before opening; see capture.log.")
                if "Capture opened." in (folder / "capture.log").read_text(errors="replace"):
                    break
                time.sleep(.2)
            else:
                raise RuntimeError("Capture did not open; see capture.log.")
            run(["/usr/bin/open", "-a", str(app)])
            session = None
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline and capture.poll() is None:
                if cache.exists():
                    candidates = [p for p in cache.iterdir() if p.is_dir() and p not in previous
                                  and (p / "server.log").exists()]
                    for p in sorted(candidates, key=lambda x: x.stat().st_mtime, reverse=True):
                        if "1-1 imported by " in (p / "server.log").read_text(errors="replace"):
                            session = p
                            break
                if session:
                    break
                time.sleep(.25)
            if session is None:
                raise RuntimeError("The GUI did not import its controller during capture.")
            (folder / "session.txt").write_text(str(session) + "\n")
            # Match the recorded test: request a fresh selection only after
            # the virtual USB device has been imported.
            with (folder / "restart.log").open("w") as restart:
                subprocess.run(["/usr/bin/sudo", "-n", "/bin/launchctl", "kickstart", "-k",
                                "system/com.apple.bluetoothd"], stdout=restart, stderr=subprocess.STDOUT,
                               check=True, timeout=20)
            print("Controller imported; bluetoothd selection restarted. Observing the GUI session…", flush=True)
            deadline = capture_started + args.seconds - 5
            marker = session / "audio/controller-hci-ready"
            announced = False
            while time.monotonic() < deadline and capture.poll() is None:
                if marker.exists() and not announced:
                    print("HCI initialization observed. Waiting for audio routes…", flush=True)
                    announced = True
                    if binaries:
                        test_direct_audio(folder, binaries, deadline)
                try:
                    count = json.loads((session / "routes.json").read_text())["count"]
                    logs = [session / f"cable-{n}-{direction}.log"
                            for n in range(1, count + 1) for direction in ("Input", "Output")]
                    if announced and all(p.exists() and "COREAUDIO available" in p.read_text(errors="replace") for p in logs):
                        print("Both audio routes were published for every cable.", flush=True)
                        break
                except (OSError, ValueError, KeyError):
                    pass
                time.sleep(.5)
            if not announced:
                print("HCI initialization was not confirmed. See the GUI session logs.", flush=True)
    finally:
        if capture is not None and capture.poll() is None:
            subprocess.run(["/usr/bin/sudo", "-n", "/bin/kill", "-TERM", str(capture.pid)],
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=5)
            try:
                capture.wait(timeout=8)
            except subprocess.TimeoutExpired:
                print("Capture will expire automatically at its configured deadline.", file=sys.stderr)
        print("Physical capture release requested. The GUI remains open.", flush=True)
        print(f"Logs: {folder}", flush=True)


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, subprocess.SubprocessError) as error:
        print(f"ERROR: {error}", file=sys.stderr)
        sys.exit(1)
