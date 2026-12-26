#!/usr/bin/env python3
"""Interactive persistent USB/IP + Bluetooth diagnostic controller (macOS)."""
from __future__ import annotations

import argparse
import atexit
import hashlib
import json
import math
import os
import pathlib
import re
import select
import signal
import shutil
import socket
import struct
import subprocess
import sys
import threading
import tempfile
import time
import wave


ROOT = pathlib.Path(__file__).resolve().parents[1]
WORK = ROOT / ".mac-toolchain" / "Bluetooth-Lab"
STATE = WORK / "state.json"
SERVER_BIN = WORK / "usbip-server"
SERVER_LOG = WORK / "server.log"
SERVER_SOURCE_FILES = tuple(sorted((ROOT / "src").glob("*.go"))) + tuple(
    path for path in (ROOT / "go.mod", ROOT / "go.sum") if path.exists())
AUDIO_CABLE_ADDRESS_BASE = 0x1100


def drain_rotating_log(stream, path, limit=8 * 1024 * 1024):
    """Drain diagnostics without allowing an unattended stream to fill the disk."""
    try:
        with path.open("ab", buffering=0) as output:
            while True:
                chunk = stream.read1(65536)
                if not chunk:
                    break
                if output.tell() + len(chunk) > limit:
                    output.close()
                    os.replace(path, path.with_suffix(path.suffix + ".1"))
                    output = path.open("ab", buffering=0)
                output.write(chunk)
            output.close()
    finally:
        stream.close()

def find_go():
    """Find Go from an explicit override, PATH, or a nearby local toolchain."""
    candidates = []
    if os.environ.get("VBT_GO"):
        candidates.append(pathlib.Path(os.environ["VBT_GO"]).expanduser())
    found = shutil.which("go")
    if found:
        candidates.append(pathlib.Path(found))
    candidates.extend((pathlib.Path("/opt/homebrew/bin/go"), pathlib.Path("/usr/local/go/bin/go")))
    for toolchain_root in (ROOT.parent / ".mac-toolchain", ROOT / ".mac-toolchain"):
        candidates.extend(sorted(toolchain_root.glob("go-*/bin/go"), reverse=True))
    for path in candidates:
        if path.is_file() and os.access(path, os.X_OK):
            return path
    raise RuntimeError("Go toolchain not found; install Go or set VBT_GO, then run `start` again")


def load_state():
    try:
        return json.loads(STATE.read_text())
    except (OSError, ValueError):
        return {}


def wait_for_cable_profiles(log_path, offset, cable, capture):
    """Wait for fresh peer negotiation, or let the operator continue with Enter."""
    print(f"Pair Cable {cable} Input and Cable {cable} Output in Bluetooth settings. "
          "Continuing automatically when both profiles negotiate; Enter also continues.")
    seen_a2dp = seen_hfp = False
    pending = ""
    expired = False
    while True:
        try:
            with pathlib.Path(log_path).open("r", errors="replace") as log:
                log.seek(offset)
                chunk = log.read()
                offset = log.tell()
            lines = (pending + chunk).split("\n")
            pending = lines.pop()
            for line in lines:
                if f"AVDTP[Cable {cable} Input] command signal=0x06" in line:
                    seen_a2dp = True
                if f"RFCOMM[Cable {cable} Output] HFP service-level connection established" in line:
                    seen_hfp = True
            if seen_a2dp and seen_hfp and not expired:
                print("Fresh A2DP Open and HFP service-level negotiation observed. Checking audio routes…")
                return
        except FileNotFoundError:
            pass
        if capture is not None and capture.poll() is not None and not expired:
            expired = True
            print("Capture window ended. Press Enter to reopen it and check the audio routes.")
        if select.select([sys.stdin], [], [], 0.5)[0]:
            if not sys.stdin.readline():
                raise EOFError
            return


def alive(pid):
    try:
        os.kill(int(pid), 0)
        return True
    except PermissionError:
        return True
    except (OSError, ValueError, TypeError):
        return False


def server_socket_state(pid):
    """Return (listener, active_client) from the server PID's TCP sockets."""
    result = subprocess.run(["/usr/sbin/lsof", "-nP", "-a", "-p", str(pid), "-iTCP"],
                            text=True, capture_output=True, check=False)
    diagnostic = (result.stdout + result.stderr).lower()
    if "permission denied" in diagnostic or "not permitted" in diagnostic:
        raise RuntimeError(f"cannot inspect USB/IP server PID {pid}: {result.stderr.strip() or result.stdout.strip()}")
    rows = result.stdout.splitlines()[1:]
    listener = any("127.0.0.1:43393" in row and "(LISTEN)" in row for row in rows)
    active_client = any(any(marker in row for marker in ("(ESTABLISHED)", "(SYN_SENT)", "(CLOSE_WAIT)"))
                        and ("127.0.0.1:43393" in row) for row in rows)
    return listener, active_client


def latest_client():
    local = WORK / "usbip-client-host"
    marker = WORK / "client-ready.sha256"
    if local.is_file() and os.access(local, os.X_OK) and marker.is_file():
        expected = marker.read_text().strip()
        if expected and hashlib.sha256(local.read_bytes()).hexdigest() == expected:
            return local
    return None


def server_source_digest():
    digest = hashlib.sha256()
    for path in sorted(SERVER_SOURCE_FILES):
        digest.update(str(path.relative_to(ROOT)).encode("utf-8"))
        digest.update(b"\0")
        digest.update(path.read_bytes())
        digest.update(b"\0")
    return digest.hexdigest()


def build_server():
    WORK.mkdir(parents=True, exist_ok=True)
    bridge = ROOT / ".mac-toolchain" / "SCO-Audio-Bridge.app" / "Contents" / "MacOS" / "SCO-Audio-Bridge"
    subprocess.run(["/bin/bash", str(ROOT / "tools" / "Build-SCO-Audio-Bridge.sh")], check=True)
    env = dict(os.environ)
    cache_root = pathlib.Path(tempfile.gettempdir()) / "vbt-go-cache"
    env.setdefault("GOCACHE", str(cache_root / "build"))
    env.setdefault("GOMODCACHE", str(cache_root / "modules"))
    env["CGO_ENABLED"] = "1"
    build_path = SERVER_BIN.with_name(SERVER_BIN.name + ".new")
    subprocess.run([str(find_go()), "build", "-o", str(build_path), "./src"],
                   cwd=ROOT, env=env, check=True)
    os.replace(build_path, SERVER_BIN)
    return bridge


def start_server(bridge, audio_cables=0, input_tone=False):
    state = load_state()
    if alive(state.get("server_pid")):
        running_cables = int(state.get("audio_cables", 0))
        running_tone = bool(state.get("sco_input_test_tone", False))
        old_pid = int(state["server_pid"])
        owns_listener, active_client = server_socket_state(old_pid)
        source_digest = server_source_digest()
        source_matches = state.get("server_source_sha256") == source_digest
        profile_matches = running_cables == audio_cables and running_tone == input_tone
        if profile_matches and source_matches and owns_listener:
            print(f"Server läuft bereits (PID {old_pid}). Logs: {state.get('server_log', SERVER_LOG)}")
            return state
        if not owns_listener and active_client:
            raise RuntimeError(f"server PID {old_pid} has a connected USB/IP client but no listening socket; leave it untouched and inspect {state.get('server_log', SERVER_LOG)}")
        if owns_listener and active_client:
            reason = "source files changed" if not source_matches else "requested audio profile changed"
            raise RuntimeError(f"server PID {old_pid} has an active USB/IP client and {reason}; leaving it untouched. Run `attach stop` and retry the launcher after the client disconnects.")
        if owns_listener:
            reason = "source files changed" if not source_matches else f"audio profile {running_cables}/{running_tone} -> {audio_cables}/{input_tone}"
            print(f"No USB/IP client is connected. Replacing idle server PID {old_pid}: {reason}.")
            os.kill(old_pid, signal.SIGTERM)
            deadline = time.monotonic() + 8
            while time.monotonic() < deadline:
                listener, client = server_socket_state(old_pid)
                if not listener and not client:
                    break
                time.sleep(.1)
            listener, client = server_socket_state(old_pid)
            if listener or client:
                raise RuntimeError(f"idle USB/IP server PID {old_pid} did not stop; no replacement was started")
            state["server_pid"] = None
            STATE.write_text(json.dumps(state, indent=2) + "\n")
            if bridge is None:
                bridge = build_server()
        else:
            # A dead server may remain as a zombie child of the interactive CLI;
            # kill -0 alone reports that PID as alive. A missing listener with
            # no clients is the reliable stale-state signal.
            print(f"State PID {old_pid} has no USB/IP listener; replacing stale server state.")
            if alive(old_pid):
                try:
                    os.kill(old_pid, signal.SIGTERM)
                except ProcessLookupError:
                    pass
                deadline = time.monotonic() + 2
                while time.monotonic() < deadline:
                    listener, client = server_socket_state(old_pid)
                    if not listener and not client:
                        break
                    time.sleep(.1)
            state["server_pid"] = None
            STATE.write_text(json.dumps(state, indent=2) + "\n")
            if bridge is None:
                bridge = build_server()
    run_dir = WORK / time.strftime("run-%Y%m%d-%H%M%S")
    run_dir.mkdir(parents=True, exist_ok=True)
    out_dir = run_dir / "server-output"
    server_log = run_dir / "server.log"
    args = [str(SERVER_BIN), "--listen", "127.0.0.1:43393", "--console", "--verbose",
            "--usb-speed", "full", "--output", str(out_dir),
            "--intel-reference-descriptors-test-profile", "--intel-hci-response-test-profile",
            "--usb-internal-bt-product-name-test-profile", "--audio-only",
            "--sco-audio-helper", str(bridge)]
    if audio_cables:
        args += ["--audio-cable-pairs", str(audio_cables)]
    if input_tone:
        args.append("--sco-input-test-tone")
    log = server_log.open("ab", buffering=0)
    proc = subprocess.Popen(args, cwd=ROOT, stdin=subprocess.DEVNULL, stdout=log,
                            stderr=subprocess.STDOUT, start_new_session=True)
    state = {"server_pid": proc.pid, "server_log": str(server_log), "output_dir": str(out_dir),
             "listen": "127.0.0.1:43393", "audio_cables": audio_cables,
             "sco_input_test_tone": input_tone,
             "server_source_sha256": server_source_digest(),
             "profile": "generic CAFE:4011 + captured Intel descriptors/HCI + internal product name" +
                        (f" + {audio_cables} split A2DP/HFP cable pair(s)" if audio_cables else "")}
    STATE.write_text(json.dumps(state, indent=2) + "\n")
    for _ in range(50):
        if not alive(proc.pid):
            state["server_pid"] = None
            STATE.write_text(json.dumps(state, indent=2) + "\n")
            raise RuntimeError(f"USB/IP server exited during startup. Inspect {server_log}")
        if socket_connectable("127.0.0.1", 43393):
            print(f"Persistent USB/IP server läuft (PID {proc.pid}).")
            print(f"Profile: {state['profile']}")
            print(f"Server log: {server_log}")
            print(f"Media output: {out_dir}/Cable-1/")
            return state
        time.sleep(0.1)
    if not alive(proc.pid):
        state["server_pid"] = None
        STATE.write_text(json.dumps(state, indent=2) + "\n")
    raise RuntimeError(f"Server PID {proc.pid} läuft, aber Port 43393 antwortet nicht; siehe {server_log}")


def socket_connectable(host, port):
    try:
        with socket.create_connection((host, port), timeout=.2):
            return True
    except OSError:
        return False


class Lab:
    def __init__(self, client_override=None):
        self.admin_ready = False
        self.admin_stop = threading.Event()
        self.admin_failed = threading.Event()
        atexit.register(self.admin_stop.set)
        self.state = load_state()
        self.client_path = pathlib.Path(client_override).expanduser() if client_override else latest_client()
        if self.client_path and self.client_path == WORK / "usbip-client-host" and not latest_client():
            self.client_path = None
        self.client = None
        self.capture = None
        self.capture_log = None
        self.daemon_log = WORK / "bluetoothd.log"
        self.daemon_stream = None
        self.helper = ROOT / ".mac-toolchain" / "intel-bt-capture"
        self.connect_helper = ROOT / ".mac-toolchain" / "Bluetooth-Connect"
        self.probe_wav = WORK / "a2dp-cli-probe.wav"

    def status(self):
        self.state = load_state()
        try:
            listener, _ = server_socket_state(self.state.get("server_pid")) if self.state.get("server_pid") else (False, False)
        except RuntimeError as exc:
            listener = False
            print(f"USB/IP server socket check: {exc}")
        print(f"USB/IP server: {'running' if listener else 'stopped or stale'} "
              f"PID={self.state.get('server_pid', '-')}, endpoint={self.state.get('listen', '127.0.0.1:43393')}")
        print(f"USB/IP TCP: {'open' if socket_connectable('127.0.0.1', 43393) else 'closed'}")
        print(f"USB/IP attach client: {'running' if self.client and self.client.poll() is None else 'not managed by this CLI'}")
        print(f"Physical capture: {'running' if self.capture and self.capture.poll() is None else 'not active'}")
        print(f"Client candidate: {self.client_path or '(none; pass --client PATH)'}")
        if self.state.get("server_log"):
            print(f"Log: {self.state['server_log']}")

    def ensure_admin(self):
        if self.admin_failed.is_set():
            raise RuntimeError("Administrator authorization expired. Restart the lab to authenticate again.")
        if self.admin_ready:
            return
        result = subprocess.run(["/usr/bin/sudo", "-v"], check=False)
        if result.returncode:
            raise RuntimeError("Administrator authentication failed. Restart the lab to try again.")
        self.admin_ready = True

        def refresh():
            while not self.admin_stop.wait(30):
                result = subprocess.run(["/usr/bin/sudo", "-n", "-v"],
                                        stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                        stderr=subprocess.DEVNULL, check=False)
                if result.returncode:
                    self.admin_failed.set()
                    return

        threading.Thread(target=refresh, daemon=True).start()

    def start_capture(self, seconds):
        if self.capture and self.capture.poll() is None:
            print("Physical-controller capture already running.")
            return
        if not 1 <= seconds <= 120:
            raise ValueError("capture duration must be from 1 to 120 seconds")
        subprocess.run(["/usr/bin/xcrun", "clang", "-fobjc-arc", "-Wall", "-Wextra", "-Werror",
                        "-framework", "Foundation", "-framework", "IOUSBHost", "-framework", "IOKit",
                        str(ROOT / "tools" / "Test-Intel-Bluetooth-Capture.m"), "-o", str(self.helper)], check=True)
        self.ensure_admin()
        self.capture_log = (WORK / "capture.log").open("w")
        self.capture = subprocess.Popen(["/usr/bin/sudo", "-n", str(self.helper), "--capture",
                                         "--seconds", str(seconds)], stdout=self.capture_log,
                                        stderr=subprocess.STDOUT)
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline:
            if self.capture.poll() is not None:
                raise RuntimeError(f"Capture helper exited; inspect {WORK / 'capture.log'}")
            if (WORK / "capture.log").exists() and "Capture opened." in (WORK / "capture.log").read_text(errors="replace"):
                print(f"Internal Intel controller captured for up to {seconds}s (PID {self.capture.pid}).")
                return
            time.sleep(.2)
        raise RuntimeError(f"Capture did not open; inspect {WORK / 'capture.log'}")

    def attach_start(self, busid="1-1"):
        if self.client and self.client.poll() is None:
            print("Virtual USB/IP attach is already active.")
            return
        if not self.client_path or not self.client_path.is_file():
            raise RuntimeError("No USB/IP host client found. Start with --client /path/to/signed/usbip-client-host")
        log_path = WORK / "attach.log"
        log = log_path.open("a")
        self.client = subprocess.Popen([str(self.client_path), "--server", "127.0.0.1:43393",
                                        "--attach", busid, "--shutdown-on-stdin"],
                                       stdin=subprocess.PIPE, stdout=log, stderr=subprocess.STDOUT)
        time.sleep(.8)
        if self.client.poll() is not None:
            raise RuntimeError(f"USB/IP client exited ({self.client.returncode}); see {log_path}")
        print(f"USB/IP attach running for {busid}; log: {log_path}")

    def attach_stop(self):
        if not self.client or self.client.poll() is not None:
            print("No CLI-managed USB/IP attach is active.")
            return True
        self.client.stdin.write(b"shutdown\n")
        self.client.stdin.flush()
        try:
            self.client.wait(timeout=45)
        except subprocess.TimeoutExpired:
            print("Client has not drained endpoints yet; leaving it alive for safe teardown.")
            return False
        print("USB/IP attach shut down cleanly.")
        return True

    def capture_stop(self):
        if not self.capture or self.capture.poll() is not None:
            print("No CLI-managed physical capture is active.")
            return True
        self.capture.send_signal(signal.SIGINT)
        try:
            self.capture.wait(timeout=15)
        except subprocess.TimeoutExpired:
            print("Capture helper did not release promptly; allowing its bounded timer to finish.")
            return False
        print(f"Physical controller released. Log: {WORK / 'capture.log'}")
        return True

    def restart_bluetoothd(self):
        self.ensure_admin()
        result = subprocess.run(["/usr/bin/sudo", "-n", "/bin/launchctl", "kickstart", "-k",
                                 "system/com.apple.bluetoothd"], capture_output=True, text=True, timeout=30)
        print(f"launchctl exit={result.returncode} stdout={result.stdout.strip()} stderr={result.stderr.strip()}")
        if result.returncode:
            raise RuntimeError("bluetoothd restart failed. See launchctl output above.")

    def adopt(self, seconds):
        if not self.daemon_stream or self.daemon_stream.poll() is not None:
            WORK.mkdir(parents=True, exist_ok=True)
            predicate = 'process == "bluetoothd" OR subsystem == "com.apple.bluetooth"'
            self.daemon_stream = subprocess.Popen(["/usr/bin/log", "stream", "--style", "compact",
                                                   "--level", "debug", "--predicate", predicate],
                                                  stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
            threading.Thread(target=drain_rotating_log,
                             args=(self.daemon_stream.stdout, self.daemon_log), daemon=True).start()
            time.sleep(.5)
        self.start_capture(seconds)
        try:
            self.attach_start("1-1")
            print("Starting a fresh bluetoothd selection pass…")
            self.restart_bluetoothd()
        except Exception:
            self.attach_stop()
            self.capture_stop()
            raise

    def bluetooth(self, args):
        helper_sources = (ROOT / "tools" / "Bluetooth-Connect.m",
                          ROOT / "tools" / "Build-Bluetooth-Connect.sh")
        helper_is_stale = not self.connect_helper.is_file()
        if not helper_is_stale:
            helper_mtime = self.connect_helper.stat().st_mtime_ns
            helper_is_stale = any(source.exists() and source.stat().st_mtime_ns > helper_mtime
                                  for source in helper_sources)
        if helper_is_stale:
            subprocess.run(["/bin/bash", str(ROOT / "tools" / "Build-Bluetooth-Connect.sh"),
                            str(self.connect_helper)], check=True)
        command = [str(self.connect_helper)]
        if args == ["outputs"]:
            command.append("--list-outputs")
        elif args == ["inputs"]:
            command.append("--list-inputs")
        elif args == ["paired"]:
            command.append("--list")
        elif len(args) == 2 and args[0] == "cable":
            cable = int(args[1])
            if not 1 <= cable <= 32:
                raise ValueError("cable number must be from 1 to 32")
            a2dp_value = AUDIO_CABLE_ADDRESS_BASE + cable * 2
            hfp_value = a2dp_value + 1
            a2dp_addr = f"02:00:00:CA:{(a2dp_value>>8)&0xff:02X}:{a2dp_value&0xff:02X}"
            hfp_addr = f"02:00:00:CA:{(hfp_value>>8)&0xff:02X}:{hfp_value&0xff:02X}"
            print(f"Connecting split audio peers: Cable {cable} Input A2DP speaker ({a2dp_addr}), then Cable {cable} Output HFP microphone ({hfp_addr}).")
            def connect_peer(options, name, address):
                try:
                    return subprocess.run([str(self.connect_helper), "--pair-virtual", *options, name, address],
                                          check=False, timeout=40)
                except subprocess.TimeoutExpired:
                    print(f"Bluetooth connection timed out for {name}.", file=sys.stderr)
                    return subprocess.CompletedProcess([], 124)
            output_result = connect_peer(["--unity-cable-volume", "--select-output"], f"Cable {cable} Input", a2dp_addr)
            input_result = connect_peer(["--select-input"], f"Cable {cable} Output", hfp_addr)
            print(f"Cable {cable} peer results: output_exit={output_result.returncode}, input_exit={input_result.returncode}; inspect each COREAUDIO pending/selected line above")
            return output_result.returncode == 0 and input_result.returncode == 0
        else:
            address = args[0] if args else "02:00:00:CA:00:21"
            output = " ".join(args[1:]) if len(args) > 1 else "Virtual Bluetooth Headset"
            command += ["--allow-output-pending", "--select-output", output, address]
        subprocess.run(command, check=False)

    def probe(self, seconds):
        if not 1 <= seconds <= 30:
            raise ValueError("probe duration must be from 1 to 30 seconds")
        output = WORK / "a2dp-cli-probe.json"
        rate = 44100
        count = rate * seconds
        WORK.mkdir(parents=True, exist_ok=True)
        state = load_state()
        media_before = sorted(pathlib.Path(state.get("output_dir", ".")).glob("Cable-*/**/a2dp-media.rtp-sbc"))
        bytes_before = sum(p.stat().st_size for p in media_before if p.is_file())
        decoded_before = {p: p.stat().st_size for p in pathlib.Path(state.get("output_dir", ".")).glob("Cable-*/**/a2dp-decoded-*.wav")}
        with wave.open(str(self.probe_wav), "wb") as w:
            w.setnchannels(2); w.setsampwidth(2); w.setframerate(rate)
            pcm = bytearray()
            for frame in range(count):
                sample = int(32767 * .10 * math.sin(2 * math.pi * 440 * frame / rate))
                pcm.extend(struct.pack("<hh", sample, sample))
            w.writeframes(pcm)
        print("Playing a quiet local tone through the current default CoreAudio output…")
        result = subprocess.run(["/usr/bin/afplay", "-v", "1", str(self.probe_wav)], check=False)
        time.sleep(.3)
        media = sorted(pathlib.Path(state.get("output_dir", ".")).glob("Cable-*/**/a2dp-media.rtp-sbc"))
        decoded = sorted(pathlib.Path(state.get("output_dir", ".")).glob("Cable-*/**/a2dp-decoded-*.wav"))
        bytes_after = sum(p.stat().st_size for p in media if p.is_file())
        report = {"played": result.returncode == 0, "afplay_exit_status": result.returncode,
                  "media_files": [str(p) for p in media],
                  "media_bytes_before": bytes_before, "media_bytes_after": bytes_after,
                  "media_bytes_delta": max(0, bytes_after - bytes_before),
                  "decoded_pcm": [capture_delta_metrics(p, decoded_before.get(p, 44), WORK) for p in decoded],
                  "sco_pcm": [wav_metrics(p) for p in sorted(pathlib.Path(state.get("output_dir", ".")).glob("Cable-*/**/Received-SCO-PCM.wav"))],
                  "note": "PCM metrics cover only bytes received during the probe. Check tone_440_rms and level; playback success alone does not prove transmission."}
        output.write_text(json.dumps(report, indent=2) + "\n")
        print(json.dumps(report, indent=2))

    def record_input(self, seconds=5, cable=1):
        if not 1 <= seconds <= 60:
            raise ValueError("input recording duration must be from 1 to 60 seconds")
        state = load_state()
        if int(state.get("audio_cables", 0)) < cable:
            raise RuntimeError("record-input requires a server started with --audio-cables N; stop the current lab server after its active attach finishes, then restart in split-audio mode")
        app = ROOT / ".mac-toolchain" / "Audio-Quality-Recorder.app"
        executable = app / "Contents" / "MacOS" / "Audio-Quality-Recorder"
        if not executable.is_file():
            subprocess.run(["/bin/bash", str(ROOT / "tools" / "Build-Audio-Quality-Recorder.sh"), str(app)], check=True)
        output = pathlib.Path(state.get("output_dir", ".")) / f"Cable-{cable}" / "Input" / "CoreAudio-input.wav"
        result = subprocess.run([str(executable), str(seconds), str(output)], check=False)
        report = {"recording_exit_status": result.returncode, "input_wav": str(output),
                  "coreaudio_input_pcm": wav_metrics(output) if output.is_file() else None,
                  "note": "A 440 Hz tone with nonzero RMS confirms SCO-IN reached the CoreAudio capture path; this is transport/input quality, not acoustic microphone quality."}
        print(json.dumps(report, indent=2))
        if result.returncode:
            raise RuntimeError("CoreAudio input recording failed; check the local microphone privacy prompt and bluetooth inputs")

    def logs(self, target="server", count=60):
        self.state = load_state()
        path = (pathlib.Path(self.state.get("server_log", SERVER_LOG)) if target == "server" else
                self.daemon_log if target == "bluetoothd" else
                WORK / ("attach.log" if target == "attach" else "capture.log"))
        if not path.is_file():
            print(f"No log yet: {path}"); return
        lines = path.read_text(errors="replace").splitlines()[-count:]
        for line in lines:
            # ACL media payloads can be hundreds of bytes; show metadata only.
            if "HCI ACL RX" in line:
                prefix = line.split("packet=", 1)[0].rstrip()
                print(prefix + " packet=<omitted>")
            else:
                print(line)

    def stop_server(self):
        self.state = load_state()
        pid = self.state.get("server_pid")
        if alive(pid):
            os.kill(int(pid), signal.SIGTERM)
            for _ in range(50):
                if not alive(pid): break
                time.sleep(.1)
        self.state["server_pid"] = None
        STATE.write_text(json.dumps(self.state, indent=2) + "\n")
        print("USB/IP server stopped.")

    def dispatch(self, line):
        words = line.strip().split()
        if not words: return True
        cmd, args = words[0], words[1:]
        if cmd in ("quit", "exit"):
            self.attach_stop(); self.capture_stop()
            if self.daemon_stream and self.daemon_stream.poll() is None:
                self.daemon_stream.terminate()
            return False
        if cmd == "help":
            print("""Commands:
  status                         server/client/capture state
  adopt [seconds]                capture Intel, attach virtual 1-1, restart bluetoothd
  capture start [seconds]        capture internal USB controller (1..120s)
  capture stop                   release internal controller early
  attach start [1-1|1-2]         import virtual USB HCI device
  attach stop                    graceful UserHCI shutdown
  client build                   build/sign a local HCI-entitled host client
  bluetooth [address [output]]   baseband + SDP; select named CoreAudio output
  bluetooth outputs|inputs|paired list CoreAudio routes / paired peers
  bluetooth cable N              connect Cable N Input (A2DP route) and Cable N Output (HFP route)
  bluetoothd restart             fresh daemon selection pass (sudo prompt)
  probe [seconds]                play quiet tone and report received SBC bytes
  record-input [seconds [cable]] record CoreAudio Bluetooth mic input and score PCM
  logs [server|attach|capture|bluetoothd] [N] tail a log (ACL payloads omitted)
  server stop                    stop persistent USB/IP server
  exit                           stop capture/attach, leave server running""")
        elif cmd == "status": self.status()
        elif cmd == "capture" and args and args[0] == "start": self.start_capture(int(args[1]) if len(args)>1 else 120)
        elif cmd == "capture" and args == ["stop"]: self.capture_stop()
        elif cmd == "attach" and args and args[0] == "start": self.attach_start(args[1] if len(args)>1 else "1-1")
        elif cmd == "attach" and args == ["stop"]: self.attach_stop()
        elif cmd == "client" and args == ["build"]:
            subprocess.run(["/bin/bash", str(ROOT / "tools" / "Build-Signed-Bluetooth-Lab-Client.sh")], check=True)
            self.client_path = WORK / "usbip-client-host"
            print(f"CLI will use {self.client_path}")
        elif cmd == "adopt": self.adopt(int(args[0]) if args else 120)
        elif cmd == "bluetooth": self.bluetooth(args)
        elif cmd == "bluetoothd" and args == ["restart"]: self.restart_bluetoothd()
        elif cmd == "probe": self.probe(int(args[0]) if args else 3)
        elif cmd == "record-input": self.record_input(int(args[0]) if args else 5, int(args[1]) if len(args) > 1 else 1)
        elif cmd == "logs": self.logs(args[0] if args else "server", int(args[1]) if len(args)>1 else 60)
        elif cmd == "server" and args == ["stop"]:
            if not self.attach_stop():
                print("Server remains running because USB/IP attach teardown is still pending.")
            elif not self.capture_stop():
                print("Server remains running because physical-controller capture has not released yet.")
            else:
                self.stop_server()
        else: print("Unknown command. Type `help`.")
        return True


def main():
    if sys.platform != "darwin":
        raise SystemExit("Bluetooth-Lab requires macOS")
    parser = argparse.ArgumentParser(description="Persistent local USB/IP Bluetooth test bench")
    parser.add_argument("--client", help="path to the signed usbip-client-host executable")
    parser.add_argument("--audio-cables", type=int, default=0, help="start an opt-in split audio profile with N separately named A2DP output and HFP input peers (1..32)")
    parser.add_argument("--sco-input-test-tone", action="store_true", help="emit a quiet 440 Hz fixture on the Bluetooth microphone input path")
    parser.add_argument("--adopt-seconds", type=int, help="on startup, capture the internal USB controller, attach the virtual controller, and ask bluetoothd to rescan (1..120s)")
    parser.add_argument("--connect-cable", type=int, help="after startup adoption, connect Cable N Input (A2DP output) and Cable N Output (HFP microphone input)")
    parser.add_argument("--pair-before-connect", action="store_true", help="pause after adoption so the new Cable peers can be paired in Bluetooth settings before CoreAudio routing")
    args = parser.parse_args()
    if not 0 <= args.audio_cables <= 32:
        raise SystemExit("--audio-cables must be between 0 and 32")
    if args.sco_input_test_tone and args.audio_cables == 0:
        raise SystemExit("--sco-input-test-tone requires --audio-cables N so the input/output captures stay separated")
    if args.adopt_seconds is not None and not 1 <= args.adopt_seconds <= 120:
        raise SystemExit("--adopt-seconds must be between 1 and 120")
    if args.connect_cable is not None and not 1 <= args.connect_cable <= args.audio_cables:
        raise SystemExit("--connect-cable must be between 1 and --audio-cables")
    if args.pair_before_connect and (args.connect_cable is None or args.adopt_seconds is None):
        raise SystemExit("--pair-before-connect requires both --connect-cable and --adopt-seconds")
    state = load_state()
    bridge = None if alive(state.get("server_pid")) else build_server()
    start_server(bridge, args.audio_cables, args.sco_input_test_tone)
    lab = Lab(args.client)
    if not args.client and not lab.client_path:
        print("No fresh signed USB/IP host client is available; building one now.")
        print("Set a new temporary signing keychain password at the local Terminal prompt.")
        subprocess.run(["/bin/bash", str(ROOT / "tools" / "Build-Signed-Bluetooth-Lab-Client.sh")], check=True)
        lab.client_path = latest_client()
        if not lab.client_path:
            raise RuntimeError("Signed client build finished without its checksum marker")
    lab.status()
    server_log = pathlib.Path(load_state().get("server_log", SERVER_LOG))
    pairing_log_offset = server_log.stat().st_size if server_log.exists() else 0
    if args.adopt_seconds is not None:
        lab.adopt(args.adopt_seconds)
    if args.connect_cable is not None:
        if args.pair_before_connect:
            try:
                wait_for_cable_profiles(server_log, pairing_log_offset, args.connect_cable, lab.capture)
            except (EOFError, KeyboardInterrupt):
                print("Pairing wait cancelled; releasing capture and USB/IP attach.")
                lab.attach_stop()
                lab.capture_stop()
                raise SystemExit(1)
            if lab.capture and lab.capture.poll() is not None:
                print("The bounded capture ended while pairing. Reopening its selection window before CoreAudio routing…")
                lab.adopt(args.adopt_seconds)
        lab.bluetooth(["cable", str(args.connect_cable)])
    print("Type `help` for CLI commands. USB/IP server remains running after `exit`.")
    while True:
        try:
            line = input("bt-lab> ")
        except (EOFError, KeyboardInterrupt):
            print()
            lab.attach_stop(); lab.capture_stop()
            if lab.daemon_stream and lab.daemon_stream.poll() is None:
                lab.daemon_stream.terminate()
            print("CLI closed; server left running. Use `server stop` to stop it later.")
            break
        try:
            if not lab.dispatch(line):
                print("CLI closed; USB/IP server left running.")
                break
        except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
            print(f"ERROR: {exc}", file=sys.stderr)


def capture_delta_metrics(path, start, directory):
    """Snapshot only newly received PCM, including legacy unfinished WAVs."""
    match = re.fullmatch(r"a2dp-decoded-(\d+)Hz-([12])ch\.wav", path.name)
    if not match:
        return {"file": str(path), "error": "unknown PCM format"}
    rate, channels = map(int, match.groups())
    frame_bytes = channels * 2
    try:
        with path.open("rb") as source:
            end = os.fstat(source.fileno()).st_size
            start = 44 + max(0, start - 44 + frame_bytes - 1) // frame_bytes * frame_bytes
            size = max(0, end - start) // frame_bytes * frame_bytes
            size = min(size, rate * frame_bytes * 32)
            source.seek(start)
            pcm = source.read(size)
        if not pcm:
            return {"file": str(path), "error": "no new PCM"}
        destination = directory / f"probe-{path.parent.parent.name}-{path.name}"
        with wave.open(str(destination), "wb") as target:
            target.setnchannels(channels)
            target.setsampwidth(2)
            target.setframerate(rate)
            target.writeframes(pcm[:len(pcm) // frame_bytes * frame_bytes])
        metrics = wav_metrics(destination)
        metrics["source"] = str(path)
        return metrics
    except (OSError, ValueError, wave.Error) as exc:
        return {"file": str(path), "error": str(exc)}


def wav_metrics(path):
    try:
        with wave.open(str(path), "rb") as audio:
            channels, rate, frames = audio.getnchannels(), audio.getframerate(), audio.getnframes()
            raw = audio.readframes(frames)
        total = len(raw) // 2
        if channels not in (1, 2) or not total:
            return {"file": str(path), "error": "empty/unsupported PCM"}
        samples = struct.unpack("<%dh" % total, raw[:total * 2])
        mono = [samples[i] if channels == 1 else (samples[i] + samples[i + 1]) / 2
                for i in range(0, total, channels)]
        rms = math.sqrt(sum(x * x for x in mono) / len(mono))
        peak = max(abs(x) for x in samples)
        clipped = sum(1 for x in samples if abs(x) >= 32760)
        silent = sum(1 for x in mono if abs(x) <= 32)
        per_channel_rms = []
        for channel in range(channels):
            values = samples[channel::channels]
            per_channel_rms.append(math.sqrt(sum(x * x for x in values) / len(values)) if values else 0)
        n = min(rate, len(mono)); start = max(0, (len(mono) - n) // 2)
        segment = mono[start:start + n]
        segment_rms = math.sqrt(sum(x * x for x in segment) / n) if n else 0
        k = round(440 * n / rate) if rate else 0
        c = 2 * math.cos(2 * math.pi * k / n) if n else 0
        q1 = q2 = 0.0
        for sample in segment:
            q0 = sample + c * q1 - q2
            q2, q1 = q1, q0
        power = max(0, q1 * q1 + q2 * q2 - c * q1 * q2)
        tone_rms = math.sqrt(2 * power) / n if n else 0
        residual_rms = math.sqrt(max(0.0, segment_rms * segment_rms - tone_rms * tone_rms))
        tone_snr_db = 20 * math.log10(tone_rms / residual_rms) if residual_rms > 0 and tone_rms > 0 else None
        return {"file": str(path), "frames": frames, "rate": rate, "channels": channels,
                "duration_seconds": round(frames / rate, 3) if rate else 0,
                "rms": round(rms, 2), "rms_dbfs": round(20 * math.log10(rms / 32768), 2) if rms > 0 else None,
                "peak": peak, "peak_dbfs": round(20 * math.log10(peak / 32768), 2) if peak > 0 else None,
                "clipped_samples": clipped, "clipped_percent": round(100 * clipped / total, 5),
                "near_silence_percent": round(100 * silent / len(mono), 3),
                "channel_rms": [round(x, 2) for x in per_channel_rms],
                "stereo_rms_imbalance_db": round(20 * math.log10(per_channel_rms[0] / per_channel_rms[1]), 2)
                    if channels == 2 and per_channel_rms[0] > 0 and per_channel_rms[1] > 0 else None,
                "tone_440_rms": round(tone_rms, 2),
                "tone_440_fraction": round(min(1.0, tone_rms / segment_rms), 3) if segment_rms else 0,
                "tone_440_to_residual_db": round(tone_snr_db, 2) if tone_snr_db is not None else None}
    except (OSError, EOFError, ValueError, wave.Error, struct.error) as exc:
        return {"file": str(path), "error": str(exc)}


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        raise SystemExit(1)
