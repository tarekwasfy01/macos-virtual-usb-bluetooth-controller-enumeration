#!/bin/bash
set -uo pipefail

ROOT="$(cd "$(dirname "$0")" && pwd)"
RUNNER="$ROOT/tools/Run-Intel-Clone-Attach-Once.command"
RUN_MODE="--internal-name-capture-hold"
SUDO_REFRESH_PID=""

cleanup() {
    if [[ -n "$SUDO_REFRESH_PID" ]]; then
        /bin/kill "$SUDO_REFRESH_PID" >/dev/null 2>&1 || true
        wait "$SUDO_REFRESH_PID" 2>/dev/null || true
    fi
}
trap cleanup EXIT INT TERM

case "${1:-}" in
    "") ;;
    --internal-name-restart)
        RUN_MODE="--internal-name-capture-hold-restart"
        ;;
    --internal-name-auto-connect)
        RUN_MODE="--internal-name-audio-auto-connect"
        ;;
    --internal-name-a2dp-probe)
        RUN_MODE="--internal-name-audio-a2dp-probe"
        ;;
    --external-name)
        RUN_MODE="--external-name-capture-hold"
        ;;
    --external-name-restart)
        RUN_MODE="--external-name-capture-hold-restart"
        ;;
    --internal-name-generic-hci)
        RUN_MODE="--internal-name-generic-hci"
        ;;
    *)
        echo "Usage: $0 [--internal-name-restart | --internal-name-auto-connect | --internal-name-a2dp-probe | --internal-name-generic-hci | --external-name | --external-name-restart]" >&2
        exit 2
        ;;
esac

echo "Authenticate sudo in this Terminal before the capture window starts."
if ! /usr/bin/sudo -v; then
    echo "Could not authenticate sudo; no test was started." >&2
    exit 1
fi

(
    while /usr/bin/sudo -n -v >/dev/null 2>&1; do
        /bin/sleep 45
    done
) >/dev/null 2>&1 &
SUDO_REFRESH_PID=$!

export VCOM_SKIP_INTERFACE_PROBES=1
echo
echo "ChatGPT and Chrome are left running; this script does not inspect or close them."
echo "Running the capture-first path with current source and descriptors:"
if [[ "$RUN_MODE" == "--internal-name-capture-hold" ]]; then
    echo "known headset-visible profile: generic CAFE:4011 + captured Intel descriptors/HCI replies + internal product name"
elif [[ "$RUN_MODE" == "--internal-name-capture-hold-restart" ]]; then
    echo "known headset-visible profile: generic CAFE:4011 + captured Intel descriptors/HCI replies + internal product name"
elif [[ "$RUN_MODE" == "--internal-name-generic-hci" ]]; then
    echo "generic CAFE:4011 + captured Intel descriptors + experimental generic HCI replies + internal product name"
elif [[ "$RUN_MODE" == "--internal-name-audio-auto-connect" ]]; then
    echo "known headset-visible profile + automatic IOBluetooth baseband/SDP + CoreAudio route selection after A2DP SDP success"
elif [[ "$RUN_MODE" == "--internal-name-audio-a2dp-probe" ]]; then
    echo "known headset-visible profile + automatic baseband/SDP + CoreAudio route selection + quiet A2DP playback probe"
else
    echo "generic CAFE:4011 + same Intel configuration/HCI profile + neutral product name"
fi
if [[ "$RUN_MODE" == "--external-name-capture-hold-restart" || "$RUN_MODE" == "--internal-name-capture-hold-restart" || "$RUN_MODE" == "--internal-name-audio-auto-connect" || "$RUN_MODE" == "--internal-name-audio-a2dp-probe" || "$RUN_MODE" == "--internal-name-capture-hold" ]]; then
    echo "automatic configuration + fresh bluetoothd scan during capture + no interface probes"
else
    echo "automatic configuration + no forced bluetoothd restart + no interface probes"
fi
echo "The temporary signing keychain password is entered by you in this Terminal."
/bin/bash "$RUNNER" "$RUN_MODE"
exit "$?"
