#!/bin/bash
set -u

# Read-only preflight. It does not capture USB devices or restart bluetoothd.
echo "macOS $(/usr/bin/sw_vers -productVersion) ($( /usr/bin/sw_vers -buildVersion ))"
echo "Architecture $(/usr/bin/uname -m)"

if loaded="$(/usr/bin/kmutil showloaded 2>/dev/null)"; then
  for name in Lilu BlueToolFixup IntelBluetoothFirmware; do
    if /usr/bin/grep -qi "$name" <<< "$loaded"; then
      echo "$name loaded"
    else
      echo "$name not found in loaded extensions"
    fi
  done
else
  echo "Loaded extensions could not be inspected"
fi
unset loaded

for plugin in VirtualCablesMicrophones VirtualCablesLocalLoopback; do
  if [[ -d "/Library/Audio/Plug-Ins/HAL/$plugin.driver" ]]; then
    echo "$plugin HAL plug-in installed"
  else
    echo "$plugin HAL plug-in not found in system HAL directory"
  fi
done

if [[ $# -gt 0 ]]; then
  if [[ ! -d "$1/Contents" ]]; then
    echo "App bundle not found" >&2
    exit 2
  fi
  if /usr/bin/codesign --verify --deep --strict --all-architectures "$1" 2>/dev/null; then
    echo "App signature verification passed"
  else
    echo "App signature verification failed or could not be checked"
    exit 1
  fi
fi
echo "Preflight only. Controller adoption and audio still require a live test."
