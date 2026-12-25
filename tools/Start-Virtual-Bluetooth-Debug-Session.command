#!/bin/bash
set -euo pipefail
umask 077

TOOLS_DIR="$(cd "$(dirname "$0")" && pwd)"
if ! PROMPTS="$(/usr/bin/osascript <<'APPLESCRIPT'
set firstAnswer to text returned of (display dialog "Choose a new password for the temporary Bluetooth signing keychain. It will be deleted when this diagnostic session ends." default answer "" with hidden answer buttons {"Cancel", "Continue"} default button "Continue")
set secondAnswer to text returned of (display dialog "Repeat the temporary keychain password." default answer "" with hidden answer buttons {"Cancel", "Continue"} default button "Continue")
return firstAnswer & linefeed & secondAnswer
APPLESCRIPT
)"; then
  /usr/bin/osascript -e 'display alert "The Bluetooth diagnostic setup was cancelled before creating a signing keychain." as warning' >/dev/null 2>&1 || true
  exit 130
fi

IFS=$'\n' read -r KEYCHAIN_PASSWORD KEYCHAIN_CONFIRM <<< "$PROMPTS"
unset PROMPTS
if [[ -z "$KEYCHAIN_PASSWORD" || "$KEYCHAIN_PASSWORD" != "$KEYCHAIN_CONFIRM" ]]; then
  unset KEYCHAIN_PASSWORD KEYCHAIN_CONFIRM
  /usr/bin/osascript -e 'display alert "The temporary keychain passwords were empty or did not match." as warning' >/dev/null 2>&1 || true
  exit 2
fi
unset KEYCHAIN_CONFIRM
export VCOM_SIGNING_PASSWORD="$KEYCHAIN_PASSWORD"
unset KEYCHAIN_PASSWORD
exec /bin/bash "$TOOLS_DIR/Start-Bluetooth-Debug-Session.sh" --virtual-control-only
