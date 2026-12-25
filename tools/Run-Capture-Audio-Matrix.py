#!/usr/bin/env python3
"""Run bounded capture-first controller tests and measure the paired audio cable."""
import argparse
import datetime
import importlib.util
import json
import math
import os
from pathlib import Path
import shlex
import subprocess
import struct
import tempfile
import time
import wave

from hfp_diagnostics import summarize as summarize_hfp

ROOT = Path(__file__).resolve().parents[1]
WORK = ROOT / ".mac-toolchain"
PROFILES = {
    "intel": ["--intel-reference-descriptors-test-profile", "--intel-hci-response-test-profile",
              "--usb-internal-bt-product-name-test-profile"],
    "intel-no-idle-sco": ["--intel-reference-descriptors-test-profile", "--intel-hci-response-test-profile",
                         "--usb-internal-bt-product-name-test-profile", "--usb-omit-idle-sco-endpoints"],
    "intel-bulk": ["--intel-reference-descriptors-test-profile", "--intel-hci-response-test-profile",
                   "--usb-internal-bt-product-name-test-profile", "--intel-usb-bulk-alt-test-profile"],
    "intel-bulk-16": ["--intel-reference-descriptors-test-profile", "--intel-hci-response-test-profile",
                      "--usb-internal-bt-product-name-test-profile", "--intel-usb-bulk-alt-test-profile",
                      "--intel-hci-16-event-test-profile"],
    "csr": ["--csr-usb-hci-test-profile"],
    "broadcom": ["--broadcom-bcm20702-test-profile", "--broadcom-standard-device-class",
                 "--broadcom-minimal-e0-hci"],
    "default": [],
}


def wait_for(predicate, seconds, processes=()):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        if any(p.poll() is not None for p in processes):
            raise RuntimeError("A test process exited early")
        if predicate():
            return
        time.sleep(.25)
    raise TimeoutError("Observation deadline exceeded")


def hci_ready_or_host_failed(marker, attach_log):
    with attach_log.open(errors="replace") as log:
        log.seek(max(0, attach_log.stat().st_size - 32768))
        tail = log.read()
    if "VCOM USB host controller exception type=5 " in tail:
        raise RuntimeError("AppleUSBUserHCI reported a fatal command timeout before HCI ready")
    if "VCOM USB host controller exception type=" in tail:
        raise RuntimeError("AppleUSBUserHCI reported a fatal controller exception before HCI ready")
    return marker.exists()


def connect_and_measure(folder, deadline, probe_binary, hfp_duplex=False):
    helper = WORK / "Bluetooth-Connect"
    peers = [("--select-input", "Cable 1 Output", "02:00:00:CA:11:03"),
             ("--select-output", "Cable 1 Input", "02:00:00:CA:11:02")]
    if hfp_duplex:
        peers = peers[:1]
    for direction, name, address in peers:
        for attempt in range(3):
            remaining = deadline - time.monotonic()
            if remaining < 15:
                return False
            with (folder / f"{name.replace(' ', '-')}-{attempt}.log").open("w") as log:
                status = subprocess.run([str(helper), "--verify-only", "--pair-after-connect",
                    direction, name, address], stdout=log, stderr=subprocess.STDOUT,
                    timeout=min(40, remaining)).returncode
            if status == 0:
                break
            time.sleep(2)
        else:
            return False
    if hfp_duplex:
        return measure_hfp_duplex(folder, deadline, probe_binary)
    with (folder / "audio-probe.json").open("w") as log:
        return subprocess.run([str(probe_binary), "02-00-00-CA-11-02",
            "02-00-00-CA-11-03", "440"], stdout=log, stderr=subprocess.STDOUT,
            timeout=max(1, min(25, deadline - time.monotonic()))).returncode == 0


def measure_hfp_duplex(folder, deadline, probe_binary):
    # Bind both queues to the same Hands-Free peer. Use 997 Hz in the
    # host-to-peer direction and the existing 440 Hz fixture in reverse.
    hfp_peer = "02-00-00-CA-11-03"
    with (folder / "hfp-duplex-probe.log").open("w") as log:
        return subprocess.run([str(probe_binary), hfp_peer,
            hfp_peer, "997", "440"], stdout=log, stderr=subprocess.STDOUT,
            timeout=max(1, min(25, deadline - time.monotonic()))).returncode == 0


def measure_a2dp(folder):
    return measure_pcm(folder, "Cable-*/Output/a2dp-decoded-*.wav")


def measure_pcm(folder, pattern, frequency=440):
    results = []
    for path in (folder / "audio").glob(pattern):
        try:
            with wave.open(str(path), "rb") as wav:
                rate, channels = wav.getframerate(), wav.getnchannels()
                if wav.getsampwidth() != 2 or channels not in (1, 2):
                    continue
                raw = wav.readframes(rate * 5)
            samples = struct.unpack("<" + "h" * (len(raw) // 2), raw)[::channels]
            energy = sum(x*x for x in samples)
            sine = sum(x*math.sin(2*math.pi*frequency*i/rate) for i, x in enumerate(samples))
            cosine = sum(x*math.cos(2*math.pi*frequency*i/rate) for i, x in enumerate(samples))
            rms = math.sqrt(energy / max(1, len(samples))) / 32768
            fraction = min(1, math.sqrt(2*(sine*sine+cosine*cosine) / max(1, len(samples)*energy)))
            results.append({"seconds": len(samples)/rate, "rms": rms, "tone_fraction": fraction,
                            "passed": rms >= .00316 and fraction >= .6})
        except (OSError, EOFError, wave.Error, struct.error):
            continue
    return results


def summarize_native_trace(path):
    counts = {"sco_create_requested": 0, "sco_created": 0, "sco_create_failed": 0,
              "sco_doorbells": 0, "iso_requests": 0, "set_interface_setups": 0}
    markers = {
        "VCOM SCO endpoint create requested": "sco_create_requested",
        "VCOM SCO endpoint created": "sco_created",
        "VCOM SCO endpoint create failed": "sco_create_failed",
        "VCOM ISO request": "iso_requests",
    }
    if path.exists():
        with path.open(errors="replace") as log:
            for line in log:
                for marker, key in markers.items():
                    if marker in line:
                        counts[key] += 1
                if "VCOM CI doorbell" in line and "endpoint=3 " in line:
                    counts["sco_doorbells"] += 1
                if "VCOM CI transfer endpoint=0x00" in line and "0b01" in line:
                    counts["set_interface_setups"] += 1
    return counts


def run_case(name, client, output, input_tone=False, trace_native_sco=False, trace_native_ci=False,
             server_binary=WORK / "VirtualBluetoothDeviceStudio", hfp_duplex=False,
             probe_binary=WORK / "BluetoothCableProbe"):
    folder = output / name
    folder.mkdir(mode=0o700, parents=True)
    control = Path(tempfile.mkdtemp(prefix="virtual-cables-admin-", dir="/private/tmp"))
    children = []
    result = {"profile": name, "imported": False, "hci_ready": False, "audio_pass": False}
    try:
        with (folder / "admin.log").open("w") as log:
            command = shlex.join(["/bin/bash", str(ROOT / "tools/bluetooth-test-admin-broker.sh"), str(control), "120"])
            apple = "do shell script " + json.dumps(command) + " with administrator privileges"
            admin = subprocess.Popen(["/usr/bin/osascript", "-e", apple], stdout=log, stderr=subprocess.STDOUT)
        capture_log = control / "capture.log"
        wait_for(lambda: capture_log.exists() and "Capture opened." in capture_log.read_text(errors="replace"), 180, [admin])
        deadline = time.monotonic() + 105
        server_log = folder / "server.log"
        with server_log.open("w") as log:
            server = subprocess.Popen([str(server_binary), "--listen", "127.0.0.1:43391",
                "--console", "--verbose", "--usb-speed", "full", "--output", str(folder / "audio"), "--audio-cable-pairs", "1",
                "--audio-only", "--cable-monitor-window-seconds", "10",
                *(["--sco-input-test-tone"] if input_tone else []), *PROFILES[name]], cwd=ROOT, stdout=log, stderr=subprocess.STDOUT)
            children.append(server)
        wait_for(lambda: "listening on" in server_log.read_text(errors="replace"), 8, [server])
        with (folder / "attach.log").open("w") as log:
            environment = os.environ.copy()
            environment.pop("VCOM_USBIP_TRACE_DEFAULT_INTERRUPT_RATE", None)
            environment["VCOM_USBIP_INTERRUPT_RATE_HZ"] = "1000"
            # Keep the runtime default interrupt rate (1000 Hz).  On this
            # Darwin build, interruptRateHz=0 reaches AppleUSBUserHCI's
            # processInterrupts() with a zero divisor and can panic the host.
            if trace_native_sco:
                environment["VCOM_USBIP_TRACE_AUDIO"] = "1"
            if trace_native_ci:
                environment["VCOM_USBIP_TRACE_CI"] = "1"
            attach = subprocess.Popen([str(client), "--server", "127.0.0.1:43391", "--attach", "1-1"],
                                      stdout=log, stderr=subprocess.STDOUT, env=environment)
            children.append(attach)
        wait_for(lambda: "1-1 imported by" in server_log.read_text(errors="replace"), 12, children)
        result["imported"] = True
        (control / "restart.request").touch()
        marker = folder / "audio/controller-hci-ready"
        wait_for(lambda: hci_ready_or_host_failed(marker, folder / "attach.log"),
                 max(1, min(30, deadline - time.monotonic())), children)
        result["hci_ready"] = True
        time.sleep(3)
        result["audio_pass"] = connect_and_measure(folder, deadline, probe_binary, hfp_duplex)
    except (OSError, RuntimeError, subprocess.SubprocessError) as error:
        result["error"] = str(error)
        # Preserve the actual native failure when HCI never reaches the
        # controller-ready marker.  Without this, an interrupt-resource
        # exhaustion looks like a generic observation timeout.
        attach_path = folder / "attach.log"
        if attach_path.exists():
            attach_text = attach_path.read_text(errors="replace")
            if "VCOM USB host controller exception type=5 " in attach_text:
                result["error"] = "AppleUSBUserHCI reported a fatal command timeout before HCI ready"
            elif "Not enough space for interrupts" in attach_text or "Failed to send interrupts" in attach_text:
                result["error"] = "macOS USB host interrupt resources exhausted before HCI ready"
    finally:
        (control / "release.request").touch()
        for child in reversed(children):
            if child.poll() is None:
                child.terminate()
                try:
                    child.wait(timeout=4)
                except subprocess.TimeoutExpired:
                    child.kill()
                    child.wait()
        if "admin" in locals():
            try:
                admin.wait(timeout=15)
            except subprocess.TimeoutExpired:
                admin.terminate()
        for filename in ("capture.log", "restart.log", "recovery.log"):
            source = control / filename
            if source.exists():
                (folder / filename).write_bytes(source.read_bytes())
        result["hfp_diagnostics"] = summarize_hfp(folder, trace_native_sco or trace_native_ci)
        result["a2dp_measurements"] = measure_a2dp(folder)
        if trace_native_sco or trace_native_ci:
            result["native_trace"] = summarize_native_trace(folder / "attach.log")
        # These files are produced only when SCO input is delivered to the
        # virtual USB endpoint. A connected HFP service alone is insufficient.
        result["sco_input_measurements"] = measure_pcm(folder, "Cable-*/Input/Received-SCO-PCM*.wav")
        result["sco_output_measurements"] = measure_pcm(
            folder, "Cable-*/Input/Sent-SCO-PCM*.wav", frequency=997 if hfp_duplex else 440)
        result["sco_iso_requests_observed"] = (
            server_log.exists() and "first isochronous IN request" in server_log.read_text(errors="replace")
        )
        result["hfp_tone_pass"] = result["sco_iso_requests_observed"] and any(
            item["passed"] for item in result["sco_input_measurements"]
        ) and result["audio_pass"]
        result["hfp_duplex_pass"] = (
            hfp_duplex and result["audio_pass"]
            and any(item["passed"] for item in result["sco_input_measurements"])
            and any(item["passed"] for item in result["sco_output_measurements"])
        )
        (folder / "result.json").write_text(json.dumps(result, indent=2) + "\n")
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--client", required=True, type=Path)
    parser.add_argument("--server-binary", type=Path, default=WORK / "VirtualBluetoothDeviceStudio")
    parser.add_argument("--probe-binary", type=Path, default=WORK / "BluetoothCableProbe")
    parser.add_argument("--profiles", nargs="+", choices=PROFILES, default=list(PROFILES))
    parser.add_argument("--input-tone", action="store_true", help="measure synthetic HFP input separately from the cable loop")
    parser.add_argument("--hfp-duplex", action="store_true", help="require measured audio in both directions on the same HFP peer")
    parser.add_argument("--trace-native-sco", action="store_true", help="record native SCO and frame diagnostics in attach.log")
    parser.add_argument("--trace-native-ci", action="store_true", help="record all native CI commands and transfers; can produce large logs")
    args = parser.parse_args()
    for path in (args.client, args.server_binary, WORK / "Bluetooth-Connect",
                 args.probe_binary, WORK / "intel-bt-capture"):
        if not os.access(path, os.X_OK):
            parser.error(f"Missing executable: {path}")
    output = WORK / "capture-audio-matrix" / datetime.datetime.now().strftime("%Y%m%d-%H%M%S")
    results = []
    for profile in args.profiles:
        print(f"Testing {profile}", flush=True)
        results.append(run_case(profile, args.client.resolve(), output, args.input_tone or args.hfp_duplex,
                                args.trace_native_sco, args.trace_native_ci, args.server_binary.resolve(),
                                args.hfp_duplex, args.probe_binary.resolve()))
        print(json.dumps(results[-1]), flush=True)
    (output / "summary.json").write_text(json.dumps(results, indent=2) + "\n")
    print(f"Results: {output}", flush=True)
    return 0 if all(r["audio_pass"] and (not args.input_tone or r["hfp_tone_pass"])
                    and (not args.hfp_duplex or r["hfp_duplex_pass"])
                    for r in results) and len(results) == len(args.profiles) else 1


if __name__ == "__main__":
    raise SystemExit(main())
