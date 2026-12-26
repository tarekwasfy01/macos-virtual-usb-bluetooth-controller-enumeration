#!/usr/bin/env python3
"""Run one bounded local Bluetooth attach and Cable 1 audio test."""
import datetime
import argparse
import importlib.util
import json
import math
import os
from pathlib import Path
import shlex
import shutil
import signal
import struct
import subprocess
import sys
import tempfile
import time
import wave

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("handoff", ROOT / "tools/Run-Virtual-Cables-Bluetooth-Handoff.py")
handoff = importlib.util.module_from_spec(spec)
spec.loader.exec_module(handoff)


def measure_playback(session, folder):
    """Measure the decoded A2DP test signal without copying audio into reports."""
    measurements = []
    for path in sorted((session / "audio").glob("Cable-*/Output/a2dp-decoded-*.wav")):
        try:
            with wave.open(str(path), "rb") as wav:
                rate, channels = wav.getframerate(), wav.getnchannels()
                if wav.getsampwidth() != 2 or channels not in (1, 2):
                    continue
                raw = wav.readframes(min(wav.getnframes(), rate * 5))
            samples = struct.unpack("<" + "h" * (len(raw) // 2), raw)
            cable = int(path.parent.parent.name.split("-")[-1])
            frequency = 440 + (cable - 1) * 37
            energy = sine = cosine = 0.0
            count = len(samples) // channels
            for i in range(count):
                value = sum(samples[i * channels:(i + 1) * channels]) / channels / 32768
                energy += value * value
                phase = 2 * math.pi * frequency * i / rate
                sine += value * math.sin(phase)
                cosine += value * math.cos(phase)
            rms = math.sqrt(energy / max(1, count))
            fraction = min(1.0, math.sqrt(2 * (sine*sine + cosine*cosine) /
                                           max(1e-20, count * energy)))
            measurements.append({"cable": cable, "rate": rate, "channels": channels,
                                 "seconds": count / rate, "tone_hz": frequency,
                                 "rms_dbfs": 20 * math.log10(rms) if rms else -160,
                                 "tone_fraction": fraction,
                                 "passed": rms >= 0.00316 and fraction >= 0.6})
        except (OSError, EOFError, ValueError, wave.Error) as error:
            measurements.append({"file": str(path), "error": str(error), "passed": False})
    (folder / "a2dp-quality.json").write_text(json.dumps(measurements, indent=2) + "\n")
    return measurements


def processes():
    return subprocess.check_output(["/bin/ps", "-axo", "pid=,command="], text=True).splitlines()


def daemon_pids():
    result = subprocess.run(["/usr/bin/pgrep", "-x", "bluetoothd"], capture_output=True, text=True)
    return set(result.stdout.split())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bulk-alt", action="store_true", help="test the optional Bluetooth USB bulk serialization alternate")
    parser.add_argument("--sco-test-tone", action="store_true", help="inject a diagnostic 440 Hz SCO tone before USB transport")
    parser.add_argument("--gui-smoke", action="store_true", help="exercise the app's automatic two-cable connection and audio probes")
    parser.add_argument("--developer", action="store_true", help="test the unsandboxed developer preview")
    parser.add_argument("--count", type=int, choices=range(1, 3), default=2, help="number of cable pairs to test")
    args = parser.parse_args()
    app = handoff.DEVELOPER_APP if args.developer else handoff.APP
    cache = Path.home() / "Library/Caches/BluetoothCableSessions" if args.developer else handoff.CACHE
    handoff.run(["/usr/bin/codesign", "--verify", "--deep", "--strict", str(app)])
    folder = ROOT / ".mac-toolchain/bluetooth-handoff" / datetime.datetime.now().strftime("audio-%Y%m%d-%H%M%S-%f")
    folder.mkdir(parents=True, mode=0o700)
    print(f"Test logs: {folder}", flush=True)
    binaries = handoff.build_direct_probes(folder)
    # Root cannot reliably traverse a user's Desktop under macOS privacy rules.
    # Only non-sensitive one-shot signals live in this temporary directory.
    control = Path(tempfile.mkdtemp(prefix="virtual-cables-admin-", dir="/private/tmp"))
    broker = ROOT / "tools/bluetooth-test-admin-broker.sh"
    command = " ".join(shlex.quote(str(x)) for x in ["/bin/bash", broker, control, "120"])
    apple = "do shell script " + json.dumps(command) + " with administrator privileges"
    admin = None
    app_replaced = False
    try:
        with (folder / "admin.log").open("w") as log:
            admin = subprocess.Popen(["/usr/bin/osascript", "-e", apple], stdout=log, stderr=subprocess.STDOUT)
            print("Waiting for the local administrator authorization dialog…", flush=True)
            deadline = time.monotonic() + 180
            while time.monotonic() < deadline and admin.poll() is None:
                capture_log = control / "capture.log"
                if capture_log.exists() and "Capture opened." in capture_log.read_text(errors="replace"):
                    break
                time.sleep(.5)
            else:
                raise RuntimeError("Administrator authorization or controller capture failed; see admin.log.")
            capture_started = time.monotonic()
            time.sleep(2)
            handoff.quit_app()
            app_replaced = True
            previous = set(cache.iterdir()) if cache.exists() else set()
            if args.gui_smoke:
                launch = ["/usr/bin/open", "-n", "-g", "-o", str(folder / "gui.stdout"),
                          "--stderr", str(folder / "gui.stderr"), "-a", str(app),
                          "--args", "--bluetooth-multi-smoke", str(args.count)]
            else:
                launch = ["/usr/bin/open", "-n", "-a", str(app), "--args", "--bluetooth-controller-hold", str(args.count)]
            if args.bulk_alt:
                launch.append("--bluetooth-bulk-alt-test")
            if args.sco_test_tone:
                launch.append("--bluetooth-sco-tone-test")
            handoff.run(launch)
            session = None
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline and admin.poll() is None:
                if cache.exists():
                    for p in cache.iterdir():
                        if p in previous or not (p / "server.log").exists():
                            continue
                        if "1-1 imported by " in (p / "server.log").read_text(errors="replace"):
                            session = p
                            break
                if session:
                    break
                time.sleep(.25)
            if not session:
                raise RuntimeError("Virtual controller was not imported.")
            (folder / "session.txt").write_text(str(session) + "\n")
            old_pids = daemon_pids()
            (control / "restart.request").touch()
            marker = session / "audio/controller-hci-ready"
            deadline = capture_started + 110
            restart_deadline = min(deadline, time.monotonic() + 30)
            while time.monotonic() < restart_deadline and admin.poll() is None:
                new_pids = daemon_pids()
                if new_pids and new_pids != old_pids and marker.exists():
                    break
                time.sleep(.25)
            else:
                raise RuntimeError("A fresh bluetoothd selection and HCI initialization were not observed.")
            time.sleep(8)
            print("HCI ready. Connecting and measuring both cables…", flush=True)
            if args.gui_smoke:
                report = folder / "gui.stdout"
                while time.monotonic() < deadline and admin.poll() is None:
                    output = report.read_text(errors="replace") if report.exists() else ""
                    if "Bluetooth smoke logs:" in output:
                        break
                    time.sleep(.5)
                else:
                    raise RuntimeError("GUI smoke timed out; inspect gui.stdout and gui.stderr.")
                audio_passed = all(f"Cable {n} routes=PASS audio=PASS " in output for n in range(1, args.count + 1))
            else:
                audio_passed = handoff.test_direct_audio(folder, binaries, deadline, count=args.count,
                                                        simultaneous=True)
            measurements = measure_playback(session, folder)
            print(f"A2DP quality: {folder / 'a2dp-quality.json'}", flush=True)
            if not audio_passed or len(measurements) < args.count or not all(m["passed"] for m in measurements):
                raise RuntimeError("A cable connection or audio measurement failed; inspect the test logs.")
    finally:
        (control / "release.request").touch()
        if admin is not None:
            try:
                admin.wait(timeout=15)
            except subprocess.TimeoutExpired:
                # The authorization dialog may still be open. Cancel the
                # requesting process; the broker also checks release.request
                # before capture in case authorization raced with cancellation.
                admin.terminate()
                try:
                    admin.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    admin.kill()
                    admin.wait()
                print("Authorization request stopped; capture is bounded to 120 seconds.", file=sys.stderr)
            else:
                shutil.rmtree(control, ignore_errors=True)
        hold = str(app / "Contents/MacOS/VirtualCables") + " --bluetooth-controller-hold"
        for line in processes():
            if hold in line:
                try:
                    os.kill(int(line.strip().split(None, 1)[0]), signal.SIGTERM)
                except (ProcessLookupError, PermissionError):
                    pass
        if app_replaced:
            subprocess.run(["/usr/bin/open", "-a", str(app)], check=False)
        print(f"Physical controller release requested. Logs: {folder}", flush=True)


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, subprocess.SubprocessError) as error:
        print(f"ERROR: {error}", file=sys.stderr)
        sys.exit(1)
