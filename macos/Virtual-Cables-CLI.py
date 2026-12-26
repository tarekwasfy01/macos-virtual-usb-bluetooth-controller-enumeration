#!/usr/bin/env python3
"""Control the running Virtual Cables app through its local request directory."""
import argparse
import json
import os
from pathlib import Path
import tempfile
import time
import uuid

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("command", choices=["status", "attach", "detach", "diagnose", "test", "logs", "add", "remove", "microphone"])
parser.add_argument("count", nargs="?", type=int)
parser.add_argument("--timeout", type=float, default=None)
parser.add_argument("--sandboxed", action="store_true", help="use the sandboxed build’s request directory")
args = parser.parse_args()
if args.timeout is None:
    args.timeout = 240
if args.command == "add":
    if args.count is None or not 1 <= args.count <= 32:
        parser.error("add requires a count from 1 to 32")
elif args.count is not None:
    parser.error("count is only valid for add")

app_home = Path.home()
if args.sandboxed:
    app_home /= "Library/Containers/com.tarekwasfy.virtualaudiocables.bluetooth/Data"
folder = app_home / "Library/Application Support/VirtualCablesBluetoothCLI"
folder.mkdir(mode=0o700, parents=True, exist_ok=True)
stem = uuid.uuid4().hex
request = folder / (stem + ".request")
reply = folder / (stem + ".reply")
command = args.command if args.count is None else f"add {args.count}"
fd, temporary = tempfile.mkstemp(dir=folder)
try:
    with os.fdopen(fd, "w") as stream:
        stream.write(command)
    os.replace(temporary, request)
    deadline = time.monotonic() + args.timeout
    while time.monotonic() < deadline:
        if reply.exists():
            result = json.loads(reply.read_text())
            print(json.dumps(result, indent=2, ensure_ascii=False))
            raise SystemExit(1 if result.get("error") else 0)
        time.sleep(0.2)
    raise SystemExit("Timed out. Open Virtual Cables and check its status.")
finally:
    for path in (Path(temporary), request, reply):
        try:
            path.unlink()
        except FileNotFoundError:
            pass
