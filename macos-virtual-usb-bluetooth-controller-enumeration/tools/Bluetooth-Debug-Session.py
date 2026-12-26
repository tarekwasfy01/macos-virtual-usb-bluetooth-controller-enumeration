#!/usr/bin/env python3
"""Local, allow-listed controller for a persistent Bluetooth diagnostic session."""

import argparse
from collections import deque
from datetime import datetime
import importlib.util
import json
import os
from pathlib import Path
import queue
import re
import signal
import socket
import socketserver
import subprocess
import sys
import threading
import time
import uuid


TOOLS = Path(__file__).resolve().parent
MATRIX = TOOLS / "Run-Bluetooth-Switch-Matrix.py"
ROOT = TOOLS.parents[2]
DEFAULT_SOCKET = Path(f"/private/tmp/vcom-bt-debug-{os.getuid()}.sock")
ACTIVE_MARKER = TOOLS.parent / ".mac-toolchain/bluetooth-adoption-matrix/active-debug-session.json"
ALLOWED_PARAMETERS = {
    "usb_speed", "attach_order", "configuration", "settle_seconds",
    "event_packet_size", "bcd_usb", "bcd_device", "omit_device_strings",
    "omit_idle_sco", "iad", "omit_hci_alt1", "legacy_device_protocol",
    "restart_bluetoothd_after_capture", "probe_sco_alternates",
    "probe_bulk_serialization", "probe_hci_init_command_matrix",
    "observe_seconds", "quick", "skip_interface_probes",
    "configure_before_snapshot",
}


def load_matrix():
    sys.dont_write_bytecode = True
    spec = importlib.util.spec_from_file_location("bluetooth_switch_matrix", MATRIX)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def extract_matrix_result(output):
    """Find the full summary object in mixed console output."""
    decoder = json.JSONDecoder()
    for offset, char in enumerate(output):
        if char != "{":
            continue
        try:
            value, _ = decoder.raw_decode(output[offset:])
        except json.JSONDecodeError:
            continue
        if isinstance(value, dict) and "case" in value and "hci_reset_observed" in value:
            return value
    return None


def validate_request(payload, cases):
    if not isinstance(payload, dict):
        raise ValueError("request must be an object")
    case = payload.get("case")
    if case not in cases:
        raise ValueError("unknown case; use the cases command to list valid cases")
    params = payload.get("parameters", {})
    if not isinstance(params, dict):
        raise ValueError("parameters must be an object")
    unknown = set(params) - ALLOWED_PARAMETERS
    if unknown:
        raise ValueError("unknown parameters: " + ", ".join(sorted(unknown)))
    for key in ("usb_speed", "attach_order", "configuration"):
        if key in params:
            allowed = {
                "usb_speed": {"full", "high"},
                "attach_order": {"virtual-first", "capture-first", "control"},
                "configuration": {"automatic", "explicit"},
            }[key]
            if params[key] not in allowed:
                raise ValueError(f"{key} must be one of {sorted(allowed)}")
    if "settle_seconds" in params and (type(params["settle_seconds"]) is not int or not 0 <= params["settle_seconds"] <= 60):
        raise ValueError("settle_seconds must be an integer from 0 to 60")
    if "event_packet_size" in params and params["event_packet_size"] not in (16, 64):
        raise ValueError("event_packet_size must be 16 or 64")
    for key in ("bcd_usb", "bcd_device"):
        if key in params and (type(params[key]) is not int or not 0 <= params[key] <= 0xFFFF):
            raise ValueError(f"{key} must be an integer from 0 to 65535")
    for key in ALLOWED_PARAMETERS - {"usb_speed", "attach_order", "configuration", "settle_seconds", "event_packet_size", "bcd_usb", "bcd_device", "observe_seconds"}:
        if key in params and type(params[key]) is not bool:
            raise ValueError(f"{key} must be true or false")
    if "observe_seconds" in params and (type(params["observe_seconds"]) not in (int, float) or not 0 <= params["observe_seconds"] <= 60):
        raise ValueError("observe_seconds must be from 0 to 60")
    row = cases[case]
    order = params.get("attach_order", row[3])
    if params.get("restart_bluetoothd_after_capture") and order != "capture-first":
        raise ValueError("restart_bluetoothd_after_capture requires capture-first order")
    active_probe = any(params.get(k) for k in ("probe_sco_alternates", "probe_bulk_serialization", "probe_hci_init_command_matrix"))
    if active_probe and order != "control":
        raise ValueError("active endpoint probes are limited to control cases; do not combine them with controller capture")
    if params.get("observe_seconds", 0) and order != "control":
        raise ValueError("long observation is limited to control cases")
    return {"case": case, "parameters": params}


class DebugSession:
    def __init__(self, socket_path, session_dir, client, server, keychain):
        self.socket_path = Path(socket_path)
        self.session_dir = Path(session_dir)
        self.client = Path(client)
        self.server = Path(server)
        self.keychain = Path(keychain)
        self.matrix = load_matrix()
        self.cases = dict(self.matrix.cases())
        self.virtual_control_only = os.environ.get("VCOM_VIRTUAL_CONTROL_ONLY") == "1"
        self.jobs = {}
        self.job_queue = queue.Queue()
        self.lock = threading.Lock()
        self.active_process = None
        self.stopping = threading.Event()
        self.worker = threading.Thread(target=self._work, daemon=True)

    def start(self):
        if self.socket_path.exists():
            if not self.socket_path.is_socket():
                raise RuntimeError(f"refusing to replace non-socket path: {self.socket_path}")
            self.socket_path.unlink()
        self.session_dir.mkdir(parents=True, exist_ok=True)
        (self.session_dir / "control/inbox").mkdir(parents=True, exist_ok=True)
        (self.session_dir / "control/outbox").mkdir(parents=True, exist_ok=True)
        self.socket_path.parent.mkdir(parents=True, exist_ok=True)
        self.server_socket = socketserver.ThreadingUnixStreamServer(str(self.socket_path), self._handler_class())
        os.chmod(self.socket_path, 0o600)
        self.worker.start()
        threading.Thread(target=self.server_socket.serve_forever, kwargs={"poll_interval": 0.25}, daemon=True).start()
        self._write_state()
        try:
            while not self.stopping.is_set():
                self._consume_mailbox()
                self.stopping.wait(0.2)
        finally:
            if self.active_process and self.active_process.poll() is None:
                self.active_process.send_signal(signal.SIGINT)
                try:
                    self.active_process.wait(timeout=20)
                except subprocess.TimeoutExpired:
                    self.active_process.terminate()
            self.server_socket.shutdown()
            self.server_socket.server_close()
            try:
                self.socket_path.unlink()
            except FileNotFoundError:
                pass
            self._write_state(stopped=True)

    def _consume_mailbox(self):
        inbox = self.session_dir / "control/inbox"
        outbox = self.session_dir / "control/outbox"
        for request_path in sorted(inbox.glob("request-*.json")):
            request_id = request_path.stem.removeprefix("request-")
            try:
                request = json.loads(request_path.read_text())
                response = self.dispatch(request)
            except Exception as exc:
                response = {"ok": False, "error": str(exc)}
            response_path = outbox / f"response-{request_id}.json"
            temp_path = response_path.with_suffix(".tmp")
            temp_path.write_text(json.dumps(response, ensure_ascii=False) + "\n")
            os.replace(temp_path, response_path)
            request_path.unlink(missing_ok=True)

    def _handler_class(self):
        session = self

        class Handler(socketserver.StreamRequestHandler):
            def handle(self):
                raw = self.rfile.readline(65537)
                if len(raw) > 65536:
                    self._reply({"ok": False, "error": "request too large"})
                    return
                try:
                    request = json.loads(raw.decode("utf-8"))
                    response = session.dispatch(request)
                except Exception as exc:
                    response = {"ok": False, "error": str(exc)}
                self._reply(response)

            def _reply(self, response):
                self.wfile.write((json.dumps(response, ensure_ascii=False) + "\n").encode("utf-8"))

        return Handler

    def dispatch(self, request):
        if not isinstance(request, dict):
            raise ValueError("request must be an object")
        op = request.get("op")
        if op == "status":
            with self.lock:
                active = next((j for j in self.jobs.values() if j["status"] == "running"), None)
                pending = sum(1 for j in self.jobs.values() if j["status"] == "queued")
                recent = list(self.jobs.values())[-10:]
                return {"ok": True, "session_dir": str(self.session_dir), "active": active, "queued": pending,
                        "recent": recent, "stopping": self.stopping.is_set()}
        if op == "cases":
            return {"ok": True, "cases": [{"name": n, "profile": r[0], "speed": r[1], "order": r[3],
                                              "configuration": r[4], "broadcom": r[6]}
                                             for n, r in self.cases.items()]}
        if op == "run":
            req = validate_request(request.get("job"), self.cases)
            if self.virtual_control_only and self.cases[req["case"]][3] != "control":
                raise ValueError("this session permits virtual-only control cases; capture and daemon-restart cases are disabled")
            return {"ok": True, "job_id": self._enqueue(req)}
        if op == "batch":
            jobs = request.get("jobs")
            if not isinstance(jobs, list) or not jobs or len(jobs) > 50:
                raise ValueError("batch jobs must be a non-empty array with at most 50 entries")
            validated = [validate_request(job, self.cases) for job in jobs]
            if self.virtual_control_only and any(self.cases[job["case"]][3] != "control" for job in validated):
                raise ValueError("this session permits virtual-only control cases; capture and daemon-restart cases are disabled")
            ids = [self._enqueue(job) for job in validated]
            return {"ok": True, "job_ids": ids, "note": "live hardware jobs execute sequentially"}
        if op == "job":
            job_id = request.get("job_id")
            with self.lock:
                if job_id not in self.jobs:
                    raise ValueError("unknown job id")
                result = dict(self.jobs[job_id])
            result_path = self.session_dir / "jobs" / f"{job_id}.json"
            output_path = self.session_dir / "jobs" / f"{job_id}.log"
            if result_path.exists():
                try:
                    result.update(json.loads(result_path.read_text()))
                except (OSError, json.JSONDecodeError):
                    pass
            if output_path.exists():
                result["output_tail"] = output_path.read_text(errors="replace")[-16000:]
            return {"ok": True, "job": result}
        if op == "cancel":
            with self.lock:
                proc = self.active_process
            if proc and proc.poll() is None:
                proc.send_signal(signal.SIGINT)
                return {"ok": True, "message": "interrupt sent; matrix cleanup is running"}
            return {"ok": True, "message": "no active native test"}
        if op == "stop":
            self.stopping.set()
            with self.lock:
                for item in self.jobs.values():
                    if item["status"] == "queued":
                        item["status"] = "cancelled"
                        item["finished"] = datetime.now().astimezone().isoformat(timespec="seconds")
                        item["exit_code"] = 130
                        self._write_job(item)
            return {"ok": True, "message": "session stopping after the active test finishes its cleanup"}
        raise ValueError("supported operations: status, cases, run, batch, job, cancel, stop")

    def _enqueue(self, job):
        job_id = uuid.uuid4().hex[:12]
        now = datetime.now().astimezone().isoformat(timespec="seconds")
        item = {"job_id": job_id, "case": job["case"], "parameters": job["parameters"],
                "status": "queued", "created": now}
        with self.lock:
            self.jobs[job_id] = item
            self._write_job(item)
        self.job_queue.put(job_id)
        return job_id

    def _write_job(self, item, result=None):
        jobs_dir = self.session_dir / "jobs"
        jobs_dir.mkdir(parents=True, exist_ok=True)
        path = jobs_dir / f"{item['job_id']}.json"
        data = dict(item)
        if result is not None:
            data["result"] = result
        path.write_text(json.dumps(data, indent=2, ensure_ascii=False) + "\n")

    def _write_state(self, stopped=False):
        state = {"session_dir": str(self.session_dir), "socket": str(self.socket_path),
                 "pid": os.getpid(), "stopped": stopped, "updated": datetime.now().astimezone().isoformat(timespec="seconds")}
        (self.session_dir / "session.json").write_text(json.dumps(state, indent=2) + "\n")

    def _work(self):
        while not self.stopping.is_set():
            try:
                job_id = self.job_queue.get(timeout=0.25)
            except queue.Empty:
                continue
            if self.stopping.is_set():
                self.job_queue.task_done()
                break
            with self.lock:
                item = self.jobs[job_id]
                item["status"] = "running"
                item["started"] = datetime.now().astimezone().isoformat(timespec="seconds")
                self._write_job(item)
            result, exit_code = self._run(item)
            with self.lock:
                item["status"] = "completed" if exit_code == 0 else ("cancelled" if exit_code == 130 else "failed")
                item["finished"] = datetime.now().astimezone().isoformat(timespec="seconds")
                item["exit_code"] = exit_code
                self._write_job(item, result=result)
            self.job_queue.task_done()

    def _run(self, item):
        params = item["parameters"]
        cmd = [sys.executable, str(MATRIX), "--native", "--case", item["case"],
               "--client", str(self.client), "--server", str(self.server), "--keychain", str(self.keychain)]
        if params.get("quick", True):
            cmd.append("--quick")
        option_map = {
            "usb_speed": "--usb-speed", "attach_order": "--attach-order",
            "configuration": "--configuration", "settle_seconds": "--settle-seconds",
            "event_packet_size": "--event-packet-size", "bcd_usb": "--bcd-usb",
            "bcd_device": "--bcd-device",
        }
        for key, option in option_map.items():
            if key in params:
                value = params[key]
                cmd.extend([option, hex(value) if key in ("bcd_usb", "bcd_device") else str(value)])
        flag_map = {
            "omit_device_strings": "--omit-device-strings", "omit_idle_sco": "--omit-idle-sco",
            "iad": "--iad", "omit_hci_alt1": "--omit-hci-alt1",
            "legacy_device_protocol": "--legacy-device-protocol",
            "restart_bluetoothd_after_capture": "--restart-bluetoothd-after-capture",
            "probe_sco_alternates": "--probe-sco-alternates",
            "probe_bulk_serialization": "--probe-bulk-serialization",
            "probe_hci_init_command_matrix": "--probe-hci-init-command-matrix",
            "skip_interface_probes": "--skip-interface-probes",
            "configure_before_snapshot": "--configure-before-snapshot",
        }
        for key, option in flag_map.items():
            if params.get(key, False):
                cmd.append(option)
        if params.get("observe_seconds", 0):
            cmd.extend(["--observe-seconds", str(params["observe_seconds"]), "--observe-interval", "1"])
        env = dict(os.environ, PYTHONDONTWRITEBYTECODE="1")
        output_path = self.session_dir / "jobs" / f"{item['job_id']}.log"
        with output_path.open("w") as output:
            proc = subprocess.Popen(cmd, cwd=ROOT, env=env, stdout=output, stderr=subprocess.STDOUT)
            with self.lock:
                self.active_process = proc
            exit_code = proc.wait()
            with self.lock:
                self.active_process = None
        result = None
        try:
            result = extract_matrix_result(output_path.read_text(errors="replace"))
        except OSError:
            pass
        return result, exit_code


def control(socket_path, request):
    try:
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as client:
            client.settimeout(4)
            client.connect(str(socket_path))
            client.sendall((json.dumps(request) + "\n").encode())
            data = b""
            while not data.endswith(b"\n"):
                part = client.recv(65536)
                if not part:
                    break
                data += part
        if data:
            return json.loads(data.decode())
    except OSError:
        pass
    try:
        marker = json.loads(ACTIVE_MARKER.read_text())
    except FileNotFoundError as exc:
        raise RuntimeError(
            "no active Bluetooth debug session; start it with "
            "tools/Start-Bluetooth-Debug-Session.sh and keep that Terminal open"
        ) from exc
    except (OSError, json.JSONDecodeError) as exc:
        raise RuntimeError(f"cannot read active Bluetooth debug session marker: {exc}") from exc
    session_dir = Path(marker.get("session_dir", ""))
    if marker.get("stopped"):
        raise RuntimeError("the Bluetooth debug session is stopped; start a fresh session")
    try:
        state = json.loads((session_dir / "session.json").read_text())
    except (OSError, json.JSONDecodeError):
        state = {}
    if state.get("stopped"):
        raise RuntimeError("the Bluetooth debug session is stopped; start a fresh session")
    control_dir = session_dir / "control"
    request_id = uuid.uuid4().hex
    request_path = control_dir / "inbox" / f"request-{request_id}.json"
    response_path = control_dir / "outbox" / f"response-{request_id}.json"
    temp_path = request_path.with_suffix(".tmp")
    temp_path.write_text(json.dumps(request, ensure_ascii=False) + "\n")
    os.chmod(temp_path, 0o600)
    os.replace(temp_path, request_path)
    deadline = time.monotonic() + 45
    while time.monotonic() < deadline:
        if response_path.exists():
            response = json.loads(response_path.read_text())
            response_path.unlink(missing_ok=True)
            return response
        time.sleep(0.1)
    raise TimeoutError("debug service did not respond within 45 seconds")


def parse_value(raw):
    if raw.lower() in ("true", "false"):
        return raw.lower() == "true"
    try:
        return int(raw, 0)
    except ValueError:
        return raw


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    serve = sub.add_parser("serve")
    serve.add_argument("--socket", type=Path, default=DEFAULT_SOCKET)
    serve.add_argument("--session-dir", type=Path, required=True)
    serve.add_argument("--client", type=Path, required=True)
    serve.add_argument("--server", type=Path, required=True)
    serve.add_argument("--keychain", type=Path, required=True)
    for name in ("status", "cases", "stop", "cancel"):
        c = sub.add_parser(name)
        c.add_argument("--socket", type=Path, default=DEFAULT_SOCKET)
    run = sub.add_parser("run")
    run.add_argument("case")
    run.add_argument("--set", action="append", default=[], metavar="NAME=VALUE")
    run.add_argument("--socket", type=Path, default=DEFAULT_SOCKET)
    batch = sub.add_parser("batch")
    batch.add_argument("json_file", type=Path)
    batch.add_argument("--socket", type=Path, default=DEFAULT_SOCKET)
    job = sub.add_parser("job")
    job.add_argument("job_id")
    job.add_argument("--socket", type=Path, default=DEFAULT_SOCKET)
    args = parser.parse_args()
    if args.command == "serve":
        session = DebugSession(args.socket, args.session_dir, args.client, args.server, args.keychain)
        session.start()
        return 0
    if args.command == "cases":
        cases = load_matrix().cases()
        print(json.dumps({"cases": [
            {"name": name, "profile": row[0], "speed": row[1], "order": row[3],
             "configuration": row[4], "broadcom": row[6]}
            for name, row in cases
        ]}, indent=2, ensure_ascii=False))
        return 0
    try:
        if args.command == "run":
            params = {}
            for item in args.set:
                if "=" not in item:
                    parser.error("--set expects NAME=VALUE")
                key, value = item.split("=", 1)
                params[key] = parse_value(value)
            response = control(args.socket, {"op": "run", "job": {"case": args.case, "parameters": params}})
        elif args.command == "batch":
            response = control(args.socket, {"op": "batch", "jobs": json.loads(args.json_file.read_text())})
        elif args.command == "job":
            response = control(args.socket, {"op": "job", "job_id": args.job_id})
        else:
            response = control(args.socket, {"op": args.command})
    except (RuntimeError, TimeoutError, FileNotFoundError, json.JSONDecodeError) as exc:
        parser.error(str(exc))
    if args.command == "job" and response.get("ok"):
        job_result = response.get("job", {})
        if "result" not in job_result:
            tail = job_result.get("output_tail", "")
            parsed = extract_matrix_result(tail)
            if parsed is None:
                try:
                    marker = json.loads(ACTIVE_MARKER.read_text())
                    full_log = Path(marker["session_dir"]) / "jobs" / f"{args.job_id}.log"
                    parsed = extract_matrix_result(full_log.read_text(errors="replace"))
                except (OSError, KeyError, json.JSONDecodeError):
                    pass
            if parsed is None:
                log_paths = re.findall(r'"logs"\s*:\s*"([^"]+)"', tail)
                if log_paths:
                    try:
                        parsed = extract_matrix_result(Path(log_paths[-1]).read_text(errors="replace"))
                    except OSError:
                        pass
            if parsed is not None:
                job_result["result"] = parsed
    print(json.dumps(response, indent=2, ensure_ascii=False))
    return 0 if response.get("ok") else 1


if __name__ == "__main__":
    raise SystemExit(main())
