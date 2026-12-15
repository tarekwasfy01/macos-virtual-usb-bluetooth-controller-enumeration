#!/usr/bin/env python3
"""Run one bounded cable test with local administrator authorization."""
import os
import atexit
import pathlib
import runpy
import shlex
import signal
import subprocess
import sys
import threading
import time

root = pathlib.Path(__file__).resolve().parents[1]
module = runpy.run_path(str(root / "tools/Bluetooth-Lab.py"))
work = module["WORK"]


def main():
    state = module["load_state"]()
    pid = state.get("server_pid")
    listener, active = module["server_socket_state"](pid) if pid else (False, False)
    if not listener:
        raise RuntimeError("Start the cable server first; no managed listener was found.")
    helper = root / ".mac-toolchain/intel-bt-capture"
    client = work / "usbip-client-host"
    if not helper.is_file() or not client.is_file():
        raise RuntimeError("The capture helper or signed USB/IP client is missing.")
    # Build before the bounded capture window starts. Replacing the binary
    # on disk leaves the currently running server process untouched.
    bridge = module["build_server"]()
    connect = root / ".mac-toolchain/Bluetooth-Connect"
    subprocess.run(["/bin/bash", str(root / "tools/Build-Bluetooth-Connect.sh"), str(connect)], check=True)
    audio_smoke = "--audio-smoke" in sys.argv[1:]
    probe = root / ".mac-toolchain/BluetoothCableProbe"
    if audio_smoke:
        source = root.parent / "Virtual Cables/Mac/BluetoothCableProbe.swift"
        subprocess.run(["/usr/bin/xcrun", "swiftc", "-module-cache-path", str(root / ".mac-toolchain/swift-cache"),
                        str(source), "-framework", "AudioToolbox", "-framework", "CoreAudio", "-o", str(probe)], check=True)
    session = work / time.strftime("cable-test-%Y%m%d-%H%M%S")
    session.mkdir(mode=0o700, parents=True)
    capture_log, restart_log = session / "capture.log", session / "restart.log"
    capture_log.touch()
    restart_log.touch()
    marker = session / "restart-ready"
    release = session / "release-capture"
    atexit.register(release.touch)
    q = shlex.quote
    # The privileged watcher only checks for a marker and runs a fixed command.
    watcher = (f"i=0; while [ ! -e {q(str(marker))} ] && [ \"$i\" -lt 45 ]; do "
               "sleep 1; i=$((i+1)); done; "
               f"if [ -e {q(str(marker))} ]; then "
               f"/bin/launchctl kickstart -k system/com.apple.bluetoothd; "
               f"echo restart_status=$?; else echo restart_cancelled; fi")
    release_watcher = (f"while kill -0 \"$1\" 2>/dev/null && [ ! -e {q(str(release))} ]; do sleep 1; done; "
                       'if kill -0 "$1" 2>/dev/null; then kill -TERM "$1" 2>/dev/null || true; fi')
    command = (f"{q(str(helper))} --capture --seconds 120 "
               f"> {q(str(capture_log))} 2>&1 < /dev/null & capture_pid=$!; "
               f"/bin/sh -c {q(release_watcher)} release-watcher \"$capture_pid\" "
               f"> /dev/null 2>&1 < /dev/null & "
               f"/bin/sh -c {q(watcher)} "
               f"> {q(str(restart_log))} 2>&1 < /dev/null &")
    apple = 'do shell script ' + '"' + command.replace("\\", "\\\\").replace('"', '\\"') + '" with administrator privileges'
    print("Requesting local administrator authorization for a bounded 120-second capture.", flush=True)
    subprocess.run(["/usr/bin/osascript", "-e", apple], check=True, timeout=180)
    deadline = time.monotonic() + 15
    while time.monotonic() < deadline and "Capture opened." not in capture_log.read_text(errors="replace"):
        time.sleep(.2)
    if "Capture opened." not in capture_log.read_text(errors="replace"):
        raise RuntimeError(f"Capture did not open; see {capture_log}")
    attached = None
    try:
        if active:
            rows = subprocess.check_output(["/bin/ps", "-axo", "pid=,command="], text=True).splitlines()
            candidates = []
            for row in rows:
                parts = row.strip().split(None, 1)
                if len(parts) == 2 and parts[1].startswith(str(client) + " --server ") and "--shutdown-on-stdin" in parts[1]:
                    candidates.append(int(parts[0]))
            if len(candidates) != 1:
                raise RuntimeError("Cannot uniquely identify the managed USB/IP client; leaving it untouched.")
            log = work / "attach.log"
            offset = log.stat().st_size
            os.kill(candidates[0], signal.SIGTERM)
            deadline = time.monotonic() + 45
            while time.monotonic() < deadline:
                with log.open() as f:
                    f.seek(offset)
                    tail = f.read()
                if "closed cleanly" in tail and not module["server_socket_state"](pid)[1]:
                    break
                time.sleep(.2)
            else:
                raise RuntimeError("Previous USB/IP teardown was not confirmed; stopping the test.")
        module["start_server"](bridge, 1, False)
        server_log = pathlib.Path(module["load_state"]()["server_log"])
        log_offset = server_log.stat().st_size
        with (session / "attach.log").open("w") as out:
            attached = subprocess.Popen([str(client), "--server", "127.0.0.1:43393", "--attach", "1-1", "--shutdown-on-stdin"],
                                        stdin=subprocess.PIPE, stdout=out, stderr=subprocess.STDOUT)
            time.sleep(2)
            if attached.poll() is not None:
                raise RuntimeError("New USB/IP client exited; inspect the session attach log.")
            marker.touch()
            deadline = time.monotonic() + 35
            while time.monotonic() < deadline and "restart_status=" not in restart_log.read_text():
                time.sleep(.25)
            if "restart_status=0" not in restart_log.read_text():
                raise RuntimeError(f"Bluetooth selection restart did not complete; see {restart_log}")
            # Wait for the host to finish controller initialization before
            # attempting to pair either audio peer.
            deadline = time.monotonic() + 20
            ready = False
            while time.monotonic() < deadline:
                with server_log.open(errors="replace") as f:
                    f.seek(log_offset)
                    recent = f.read()
                if "HCI COMMAND RX opcode=0x2042" in recent or "HCI COMMAND RX opcode=0x200C" in recent:
                    ready = True
                    break
                time.sleep(.5)
            if not ready:
                raise RuntimeError(f"Controller initialization was not confirmed; see {server_log}")
            if audio_smoke:
                failures = []
                for direction, name, address in [
                    ("--select-output", "Cable 1 Input", "02:00:00:CA:11:02"),
                    ("--select-input", "Cable 1 Output", "02:00:00:CA:11:03"),
                ]:
                    with (session / (name.replace(" ", "-") + ".log")).open("w") as out:
                        try:
                            result = subprocess.run([str(connect), "--pair-virtual", "--verify-only",
                                                     direction, name, address], stdout=out, stderr=subprocess.STDOUT,
                                                    timeout=35)
                            if result.returncode:
                                failures.append(name)
                        except subprocess.TimeoutExpired:
                            failures.append(name)
                if failures:
                    raise RuntimeError(f"CoreAudio routes unavailable: {', '.join(failures)}. See {session}")
                result = subprocess.run([str(probe), "02-00-00-CA-11-02", "02-00-00-CA-11-03"],
                                        capture_output=True, text=True, timeout=20)
                (session / "audio-smoke.log").write_text(result.stdout + result.stderr)
                print(result.stdout + result.stderr, flush=True)
                if result.returncode:
                    raise RuntimeError(f"End-to-end microphone tone test failed; see {session}")
            else:
                lab = module["Lab"]()
                if not lab.bluetooth(["cable", "1"]):
                    raise RuntimeError("Both cable routes were not confirmed; skipping audio recording.")
                recorder = threading.Thread(target=lab.record_input, args=(5, 1))
                recorder.start()
                lab.probe(5)
                recorder.join()
            print(f"Test completed. Logs: {session}", flush=True)
    finally:
        if attached and attached.poll() is None:
            attached.stdin.write(b"shutdown\n")
            attached.stdin.flush()
            try:
                attached.wait(timeout=45)
            except subprocess.TimeoutExpired:
                print("USB/IP teardown still pending; leaving client alive.", file=sys.stderr)
        release.touch()
        print(f"Physical capture release requested. Logs: {session}", flush=True)


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        sys.exit(1)
