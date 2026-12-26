#!/bin/bash
# Read-only diagnostics. Does not claim USB interfaces or restart bluetoothd.
set -euo pipefail
echo 'Bluetooth daemon'
/usr/bin/pgrep -x bluetoothd || true
echo 'Bluetooth HCI controller services'
/usr/sbin/ioreg -r -c IOBluetoothHCIController -d 1 -w 0 | /usr/bin/awk '/^\+-o|"BluetoothTransportConnected"|"Built-In"/ {print}'
echo 'Recent Bluetooth and USB host errors'
/usr/bin/log show --last 5m --style compact --info --predicate '(process == "bluetoothd" OR senderImagePath CONTAINS "IOBluetooth" OR senderImagePath CONTAINS "IOUSBHost") AND (messageType == error OR messageType == fault)' 2>/dev/null || true
