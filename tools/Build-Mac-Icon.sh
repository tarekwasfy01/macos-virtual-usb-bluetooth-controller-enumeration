#!/bin/bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SOURCE="${1:-$ROOT/assets/VirtualCables.png}"
OUTPUT="${2:-$ROOT/build/AppIcon.icns}"
WORK="${TMPDIR:-/tmp}/vspc-iconset.$$"

if [[ ! -f "$SOURCE" ]]; then
  echo "Missing icon source: $SOURCE" >&2
  exit 2
fi
mkdir -p "$(dirname "$OUTPUT")" "$WORK/AppIcon.iconset"
trap 'rm -rf "$WORK"' EXIT

for size in 16 32 64 128 256 512 1024; do
  /usr/bin/sips -s format png -z "$size" "$size" "$SOURCE" --out "$WORK/icon_${size}.png" >/dev/null
done
python3 - "$WORK" "$OUTPUT" <<'PY'
import pathlib
import struct
import sys

work = pathlib.Path(sys.argv[1])
output = pathlib.Path(sys.argv[2])
chunk_types = {
    16: b"icp4", 32: b"icp5", 64: b"icp6", 128: b"ic07",
    256: b"ic08", 512: b"ic09", 1024: b"ic10",
}
chunks = []
for size, kind in chunk_types.items():
    png = (work / f"icon_{size}.png").read_bytes()
    chunks.append(kind + struct.pack(">I", len(png) + 8) + png)
payload = b"".join(chunks)
output.write_bytes(b"icns" + struct.pack(">I", len(payload) + 8) + payload)
PY
echo "Built macOS app icon: $OUTPUT"
