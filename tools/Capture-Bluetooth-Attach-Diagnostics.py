#!/usr/bin/env python3
"""Read-only time-correlated Bluetooth attach diagnostics for macOS.

Run this first, then perform exactly one virtual-device attach in another
Terminal. This tool does not detach/capture controllers, configure USB devices,
restart bluetoothd, or alter NVRAM. It records daemon logs, USB/IP server log
tail, device/location/ownership snapshots, and raw IORegistry trees.
"""

import argparse
from datetime import datetime
import json
from pathlib import Path
import signal
import subprocess
import sys
import time


TOOLS = Path(__file__).resolve().parent
REPORT = TOOLS / "Report-Bluetooth-Controllers.py"
PREDICATE = (
    'process == "bluetoothd" OR '
    'process == "BlueTool" OR '
    'process == "bluetoothuserd" OR '
    'process == "bluetoothaudiod" OR '
    'process == "bluetoothUIServer" OR '
    'process == "bluetoothuiservice" OR '
    '(senderImagePath CONTAINS[c] "IntelBluetoothFirmware") OR '
    '(senderImagePath CONTAINS[c] "IntelBTPatcher") OR '
    '(senderImagePath CONTAINS[c] "BlueToolFixup") OR '
    '(senderImagePath CONTAINS[c] "AppleUSBUserHCI") OR '
    '(senderImagePath CONTAINS[c] "IOUSBHostFamily") OR '
    '(subsystem CONTAINS[c] "com.apple.bluetooth") OR '
    '(eventMessage CONTAINS[c] "BTDeviceCreate") OR '
    '(eventMessage CONTAINS[c] "BTDeviceOpen") OR '
    '(eventMessage CONTAINS[c] "RegisterBTDevice") OR '
    '(((process == "kernel") OR (process == "launchd") OR '
    '(process == "usbd") OR (process == "tccd") OR '
    '(process == "taskgated")) AND '
    '((eventMessage CONTAINS[c] "Bluetooth") OR '
    '(eventMessage CONTAINS[c] "USB") OR '
    '(eventMessage CONTAINS[c] "IOUSBHost") OR '
    '(eventMessage CONTAINS[c] "0x8087") OR '
    '(eventMessage CONTAINS[c] "0x0A5C") OR '
    '(eventMessage CONTAINS[c] "0xCAFE")))'
)


def run_to_file(command, path, timeout=8):
    try:
        result = subprocess.run(command, capture_output=True, text=True,
                                timeout=timeout, check=False)
        path.write_text(result.stdout or "", errors="replace")
        if result.stderr:
            path.with_suffix(path.suffix + ".err").write_text(result.stderr, errors="replace")
    except (OSError, subprocess.TimeoutExpired) as exc:
        path.write_text(f"COLLECTION_ERROR {type(exc).__name__}: {exc}\n")


def capture_host_context(output, phase):
    """Capture driver inventory and full provider tree without changing state."""
    for label, command in (
        ("services.ioreg", ["/usr/sbin/ioreg", "-p", "IOService", "-l", "-w0"]),
        ("bluetooth-extensions.txt", ["/usr/bin/kmutil", "showloaded"]),
        ("systemextensions.txt", ["/usr/bin/systemextensionsctl", "list"]),
        ("launchd-jobs.txt", ["/bin/launchctl", "list"]),
        ("os-version.txt", ["/usr/bin/sw_vers"]),
    ):
        run_to_file(command, output / f"{phase}.{label}", timeout=12)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--duration", type=float, default=45,
                        help="capture window in seconds (default: 45)")
    parser.add_argument("--interval", type=float, default=1.0,
                        help="IORegistry snapshot interval in seconds (default: 1)")
    parser.add_argument("--out", type=Path,
                        help="output directory (default: .mac-toolchain/bluetooth-adoption-matrix/attach-<timestamp>)")
    parser.add_argument("--server-log", type=Path,
                        help="optional live USB/IP server log to copy alongside the capture")
    args = parser.parse_args()
    if sys.platform != "darwin":
        parser.error("run this read-only collector on macOS")
    if args.duration <= 0 or args.interval < 0.25:
        parser.error("duration must be positive and interval must be at least 0.25 seconds")

    stamp = datetime.now().astimezone().strftime("%Y%m%dT%H%M%S%z")
    output = args.out or (TOOLS.parents[2] / ".mac-toolchain/bluetooth-adoption-matrix" / f"attach-{stamp}")
    output.mkdir(parents=True, exist_ok=False)
    (output / "capture-metadata.json").write_text(json.dumps({
        "started_at": datetime.now().astimezone().isoformat(),
        "duration_seconds": args.duration,
        "snapshot_interval_seconds": args.interval,
        "host": subprocess.run(["/usr/sbin/sysctl", "-n", "kern.hostname"], capture_output=True, text=True).stdout.strip(),
        "note": "Read-only observer. BTDevice lifecycle to USB identity mapping is temporal unless the daemon log itself supplies an ID/location.",
    }, indent=2) + "\n")

    capture_host_context(output, "start")

    log_path = output / "bluetoothd-and-usbhost.log"
    with log_path.open("w") as log_file:
        process = subprocess.Popen(
            ["/usr/bin/log", "stream", "--style", "compact", "--level", "debug",
             "--predicate", PREDICATE],
            stdout=log_file, stderr=subprocess.STDOUT, text=True,
        )
        start = time.monotonic()
        deadline = start + args.duration
        index = 0
        try:
            while time.monotonic() < deadline:
                now = datetime.now().astimezone()
                stem = f"snapshot-{index:04d}-{now.strftime('%H%M%S')}"
                (output / f"{stem}.time").write_text(now.isoformat() + "\n")
                run_to_file([sys.executable, str(REPORT), "--fast"], output / f"{stem}.json", timeout=8)
                run_to_file(["/usr/sbin/ioreg", "-p", "IOUSB", "-l", "-w0"],
                            output / f"{stem}.ioreg", timeout=5)
                run_to_file(["/usr/sbin/ioreg", "-r", "-c", "IOUSBHostInterface", "-l", "-w0"],
                            output / f"{stem}.interfaces.ioreg", timeout=5)
                # Keep PID/command identity for owner correlation without
                # recording process arguments that may contain credentials.
                run_to_file(["/bin/ps", "-axo", "pid,ppid,stat,comm"],
                            output / f"{stem}.processes.txt", timeout=3)
                if args.server_log and args.server_log.exists():
                    try:
                        tail = subprocess.run(["/usr/bin/tail", "-c", "262144", str(args.server_log)],
                                              capture_output=True, timeout=3, check=False)
                        (output / f"{stem}.server-tail.log").write_bytes(tail.stdout)
                    except (OSError, subprocess.TimeoutExpired) as exc:
                        (output / f"{stem}.server-tail.log").write_text(f"TAIL_ERROR: {exc}\n")
                index += 1
                time.sleep(min(args.interval, max(0, deadline - time.monotonic())))
        except KeyboardInterrupt:
            (output / "capture-interrupted.txt").write_text("Stopped by Ctrl-C\n")
        finally:
            process.send_signal(signal.SIGTERM)
            try:
                process.wait(timeout=3)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
    capture_host_context(output, "end")
    print(f"Read-only diagnostic capture saved: {output}")
    print("Perform one virtual attach while this collector is running; do not capture/detach the built-in controller in this run.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
