import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock


SCRIPT = Path(__file__).with_name("Bluetooth-Debug-Session.py")
spec = importlib.util.spec_from_file_location("bluetooth_debug_session", SCRIPT)
debug = importlib.util.module_from_spec(spec)
spec.loader.exec_module(debug)
CASES = dict(debug.load_matrix().cases())
CONTROL = "broadcom-e0-full-developer-control-explicit-1s"
CAPTURE = "broadcom-minimal-e0-full-developer-capture-first-explicit-restart-5s"


class DebugRequestValidationTests(unittest.TestCase):
    def test_virtual_only_session_accepts_control_and_rejects_capture(self):
        with tempfile.TemporaryDirectory(prefix="vcom-virtual-only-", dir="/private/tmp") as temp:
            root = Path(temp)
            with mock.patch.dict(os.environ, {"VCOM_VIRTUAL_CONTROL_ONLY": "1"}):
                session = debug.DebugSession(root / "sock", root / "session", root / "client", root / "server", root / "keychain")
            accepted = session.dispatch({"op": "run", "job": {"case": CONTROL, "parameters": {}}})
            self.assertTrue(accepted["ok"])
            with self.assertRaisesRegex(ValueError, "capture and daemon-restart cases are disabled"):
                session.dispatch({"op": "run", "job": {"case": CAPTURE, "parameters": {}}})

    def test_extracts_multiline_matrix_summary_from_console_output(self):
        summary = {"case": CAPTURE, "hci_reset_observed": False, "usb_submit_count": 9}
        output = "building...\nLogs: /tmp/run\n" + json.dumps(summary, indent=2) + "\n"
        self.assertEqual(debug.extract_matrix_result(output), summary)

    def test_accepts_descriptor_and_timing_overrides(self):
        request = debug.validate_request({
            "case": CAPTURE,
            "parameters": {
                "usb_speed": "full",
                "configuration": "explicit",
                "settle_seconds": 4,
                "event_packet_size": 64,
                "bcd_usb": 0x0201,
                "bcd_device": 0,
                "omit_device_strings": True,
                "restart_bluetoothd_after_capture": True,
            },
        }, CASES)
        self.assertEqual(request["case"], CAPTURE)
        self.assertEqual(request["parameters"]["event_packet_size"], 64)

    def test_rejects_unknown_server_parameters(self):
        with self.assertRaisesRegex(ValueError, "unknown parameters"):
            debug.validate_request({"case": CAPTURE, "parameters": {"shell": "rm -rf /"}}, CASES)

    def test_rejects_restart_without_capture_first(self):
        with self.assertRaisesRegex(ValueError, "requires capture-first"):
            debug.validate_request({"case": CONTROL, "parameters": {"restart_bluetoothd_after_capture": True}}, CASES)

    def test_rejects_active_probe_during_capture(self):
        with self.assertRaisesRegex(ValueError, "limited to control"):
            debug.validate_request({"case": CAPTURE, "parameters": {"probe_bulk_serialization": True}}, CASES)

    def test_rejects_bad_endpoint_packet_size(self):
        with self.assertRaisesRegex(ValueError, "must be 16 or 64"):
            debug.validate_request({"case": CAPTURE, "parameters": {"event_packet_size": 32}}, CASES)


class DebugSessionSocketTests(unittest.TestCase):
    def test_missing_active_session_has_actionable_error(self):
        with tempfile.TemporaryDirectory(prefix="vcom-debug-inactive-", dir="/private/tmp") as temp:
            missing_marker = Path(temp) / "active.json"
            with mock.patch.object(debug, "ACTIVE_MARKER", missing_marker):
                with self.assertRaisesRegex(RuntimeError, "no active Bluetooth debug session"):
                    debug.control(Path(temp) / "missing.sock", {"op": "status"})

    def test_stopped_session_marker_fails_immediately(self):
        with tempfile.TemporaryDirectory(prefix="vcom-debug-stopped-", dir="/private/tmp") as temp:
            root = Path(temp)
            session = root / "session"
            session.mkdir()
            (session / "session.json").write_text(json.dumps({"stopped": True}))
            marker = root / "active.json"
            marker.write_text(json.dumps({"session_dir": str(session)}))
            with mock.patch.object(debug, "ACTIVE_MARKER", marker):
                with self.assertRaisesRegex(RuntimeError, "session is stopped"):
                    debug.control(root / "missing.sock", {"op": "status"})

    def test_status_cases_and_stop_without_running_hardware(self):
        with tempfile.TemporaryDirectory(prefix="vcom-debug-test-", dir="/private/tmp") as temp:
            root = Path(temp)
            sock = root / "session.sock"
            proc = subprocess.Popen([
                sys.executable, str(SCRIPT), "serve", "--socket", str(sock),
                "--session-dir", str(root / "session"),
                "--client", str(root / "client"), "--server", str(root / "server"),
                "--keychain", str(root / "keychain"),
            ], stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, env=dict(os.environ, PYTHONDONTWRITEBYTECODE="1"))
            try:
                deadline = time.monotonic() + 5
                while time.monotonic() < deadline and not sock.exists() and proc.poll() is None:
                    time.sleep(0.05)
                if not sock.exists():
                    error = proc.stderr.read().decode(errors="replace") if proc.poll() is not None else "service still running without socket"
                    self.fail(f"debug control socket was not created; exit={proc.poll()} stderr={error}")
                status = debug.control(sock, {"op": "status"})
                self.assertTrue(status["ok"])
                cases = debug.control(sock, {"op": "cases"})
                self.assertIn(CAPTURE, {row["name"] for row in cases["cases"]})
                stopped = debug.control(sock, {"op": "stop"})
                self.assertTrue(stopped["ok"])
                self.assertEqual(proc.wait(timeout=5), 0)
            finally:
                if proc.poll() is None:
                    proc.terminate()
                    proc.wait(timeout=5)
                if proc.stderr:
                    proc.stderr.close()


if __name__ == "__main__":
    unittest.main()
