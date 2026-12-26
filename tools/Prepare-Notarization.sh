#!/bin/bash
# Validate an already Developer ID signed app and create a submission archive.
# This script never uploads or changes the input app.
set -euo pipefail
if [[ $# != 2 ]]; then
  echo "Usage: $0 '/path/App.app' '/path/unique-submission.zip'" >&2
  exit 2
fi
APP="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
ARCHIVE="$2"
[[ -d "$APP/Contents" && ! -e "$ARCHIVE" ]] || { echo "Missing app or archive already exists." >&2; exit 2; }
[[ ! -e "$APP/Contents/Helpers/MicrophonePermissionHelper" ]] || {
  echo "Remove the local-only TCC helper from the release build before signing." >&2; exit 2;
}
/usr/bin/codesign --verify --deep --strict --all-architectures "$APP"
/usr/bin/python3 - "$APP" <<'PY'
import os, plistlib, subprocess, sys
app = sys.argv[1]
def run(args):
    return subprocess.run(args, capture_output=True, check=True).stdout
for root, dirs, files in os.walk(app):
    for name in files:
        path = os.path.join(root, name)
        if os.path.islink(path):
            continue
        kind = run(['/usr/bin/file', '-b', path])
        if b'Mach-O' not in kind:
            continue
        detail = subprocess.run(['/usr/bin/codesign', '-d', '--verbose=4', path], capture_output=True)
        info = detail.stderr.decode(errors='replace')
        if detail.returncode or 'Authority=Developer ID Application:' not in info or 'runtime' not in info or 'Timestamp=' not in info:
            sys.exit('Developer ID signature, hardened runtime or timestamp missing: ' + os.path.relpath(path, app))
        raw = run(['/usr/bin/codesign', '-d', '--entitlements', ':-', path])
        if raw.strip():
            ent = plistlib.loads(raw)
            if ent.get('com.apple.security.get-task-allow') or ent.get('com.apple.developer.get-task-allow'):
                sys.exit('Debug entitlement present: ' + os.path.relpath(path, app))
print('All Mach-O signatures passed distribution preflight.')
PY
/usr/bin/ditto -c -k --sequesterRsrc --keepParent "$APP" "$ARCHIVE"
echo "Prepared archive: $ARCHIVE"
echo "No upload performed. Submit using notarytool with an authorized keychain profile."
