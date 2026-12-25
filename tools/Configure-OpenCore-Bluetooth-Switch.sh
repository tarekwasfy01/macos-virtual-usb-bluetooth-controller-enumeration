#!/bin/bash
set -euo pipefail

if [[ $# -ne 1 ]]; then
  echo "Usage: $0 /path/to/EFI/OC/config.plist" >&2
  echo "Adds the reversible-at-boot bluetoothHostControllerSwitchBehavior=always test." >&2
  exit 2
fi

CONFIG="$1"
if [[ ! -f "$CONFIG" ]]; then
  echo "OpenCore config not found: $CONFIG" >&2
  exit 2
fi

BACKUP="${CONFIG}.before-bt-switch.$(/bin/date -u +%Y%m%dT%H%M%SZ).bak"
/bin/cp -p "$CONFIG" "$BACKUP"

/usr/bin/python3 - "$CONFIG" <<'PY'
import os
import plistlib
import stat
import sys
import tempfile

path = sys.argv[1]
with open(path, "rb") as source:
    original = source.read()
config = plistlib.loads(original)
if not isinstance(config, dict):
    raise SystemExit("Not an OpenCore plist dictionary; no changes made.")
nvram = config.get("NVRAM")
if not isinstance(nvram, dict):
    raise SystemExit("NVRAM section missing or malformed; no changes made.")

guid = "7C436110-AB2A-4BBB-A880-FE41995C9F82"
name = "bluetoothHostControllerSwitchBehavior"
add = nvram.setdefault("Add", {})
delete = nvram.setdefault("Delete", {})
if not isinstance(add, dict) or not isinstance(delete, dict):
    raise SystemExit("NVRAM Add/Delete sections are malformed; no changes made.")
apple_add = add.setdefault(guid, {})
apple_delete = delete.setdefault(guid, [])
if not isinstance(apple_add, dict) or not isinstance(apple_delete, list):
    raise SystemExit("Apple NVRAM GUID entries are malformed; no changes made.")

previous = apple_add.get(name)
apple_add[name] = b"always"
if name not in apple_delete:
    apple_delete.append(name)

fmt = plistlib.FMT_BINARY if original.startswith(b"bplist00") else plistlib.FMT_XML
fd, temporary = tempfile.mkstemp(prefix=".config.plist.bt-switch.", dir=os.path.dirname(os.path.abspath(path)))
try:
    with os.fdopen(fd, "wb") as target:
        plistlib.dump(config, target, fmt=fmt, sort_keys=False)
        target.flush()
        os.fsync(target.fileno())
    os.chmod(temporary, stat.S_IMODE(os.stat(path).st_mode))
    os.replace(temporary, path)
finally:
    if os.path.exists(temporary):
        os.unlink(temporary)

with open(path, "rb") as result:
    verify = plistlib.load(result)
verify_nvram = verify["NVRAM"]
assert verify_nvram["Add"][guid][name] == b"always"
assert name in verify_nvram["Delete"][guid]
print("Configured OpenCore NVRAM test variable:")
print("  bluetoothHostControllerSwitchBehavior = always (Data)")
print("  Apple NVRAM GUID = " + guid)
print("  Variable is replaced during OpenCore boot via NVRAM -> Delete, then NVRAM -> Add.")
if previous is not None and previous != b"always":
    print("  Previous OpenCore Add value was replaced; the backup contains the original config.")
print("No current-session NVRAM value was written. Reboot through this OpenCore config to test.")
PY

/usr/bin/plutil -lint "$CONFIG"
echo "Backup: $BACKUP"
