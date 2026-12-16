#!/usr/bin/env python3
"""List planned switch tests or run one bounded, fully-recorded native case."""

import argparse
from datetime import datetime
import fcntl
import hashlib
import itertools
import json
import math
import os
from pathlib import Path
import re
import signal
import struct
import subprocess
import sys
import tempfile
import time
import wave


TOOLS = Path(__file__).resolve().parent
ROOT = TOOLS.parent
WORK = Path(os.environ.get(
    "VCOM_MATRIX_WORK", str(ROOT / ".mac-toolchain/bluetooth-adoption-matrix"),
)).expanduser().resolve()
REPORT = TOOLS / "Report-Bluetooth-Controllers.py"
HELPER = WORK / "intel-bt-capture"
MATRIX_ADDRESS = os.environ.get("VCOM_MATRIX_ADDRESS", "127.0.0.1:43393")
if not re.fullmatch(r"127\.0\.0\.1:[0-9]{1,5}", MATRIX_ADDRESS) or not 1 <= int(MATRIX_ADDRESS.rsplit(":", 1)[1]) <= 65535:
    raise ValueError("VCOM_MATRIX_ADDRESS must be a loopback address with a valid port")
# The server is launched from removable media on the test laptop; its log may
# become visible several seconds after the process has opened the listener.
SERVER_STARTUP_TIMEOUT_SECONDS = 20
# Capture complete daemon and Bluetooth-subsystem streams separately during
# the bounded matrix interval. Filter only after collection so new messages do
# not disappear and daemon-specific counters stay correctly attributed.
BLUETOOTHD_LOG_PREDICATE = '(process == "bluetoothd")'
BLUETOOTH_SUBSYSTEM_LOG_PREDICATE = '(subsystem CONTAINS[c] "bluetooth")'
BLUETOOTH_SERVICE_LOG_PREDICATE = (
    '(process == "BlueTool") OR '
    '(process == "bluetoothuserd") OR '
    '(process == "bluetoothaudiod") OR '
    '(process == "bluetoothUIServer") OR '
    '(process == "bluetoothuiservice")'
)
ATTACH_ENVIRONMENT_LOG_PREDICATE = (
    '((process == "kernel") OR (process == "launchd") OR '
    '(process == "usbd") OR (process == "tccd") OR '
    '(process == "taskgated") OR '
    '(process == "usbip-client-host") OR '
    '(senderImagePath CONTAINS[c] "Local Bluetooth HCI Matrix Signed.app") OR '
    '(senderImagePath CONTAINS[c] "AppleUSBUserHCI") OR '
    '(senderImagePath CONTAINS[c] "IOUSBHostFamily")) AND '
    '((eventMessage CONTAINS[c] "Bluetooth") OR '
    '(eventMessage CONTAINS[c] "USB") OR '
    '(eventMessage CONTAINS[c] "IOUSBHost") OR '
    '(eventMessage CONTAINS[c] "VCOM") OR '
    '(eventMessage CONTAINS[c] "0x8087") OR '
    '(eventMessage CONTAINS[c] "0x0A5C") OR '
    '(eventMessage CONTAINS[c] "0xCAFE"))'
)
USBHOST_LOG_PREDICATE = (
    '(senderImagePath CONTAINS[c] "AppleUSBUserHCI") OR '
    '(senderImagePath CONTAINS[c] "IOUSBHostFamily") OR '
    '(subsystem CONTAINS[c] "usbhost")'
)
FIRMWARE_LOG_PREDICATE = (
    '(senderImagePath CONTAINS[c] "IntelBluetoothFirmware") OR '
    '(senderImagePath CONTAINS[c] "IntelBTPatcher") OR '
    '(senderImagePath CONTAINS[c] "BlueToolFixup") OR '
    '(eventMessage CONTAINS[c] "IntelBluetoothFirmware") OR '
    '(eventMessage CONTAINS[c] "FirmwareLoaded")'
)
PROFILES = (
    # These profiles map to real server flags. "standard" preserves the
    # captured zero-bandwidth SCO endpoints in alt 0; "omit-idle-sco" tests
    # the Bluetooth SIG description of the default second interface as empty.
    ("standard", "full"), ("composite", "full"), ("legacy", "full"),
    ("omit-idle-sco", "full"), ("standard", "high"),
    ("composite", "high"), ("legacy", "high"),
)


def hci_interrupt_event_packet_count(lines):
    """Count interrupt-IN HCI events in current and legacy server logs."""
    legacy = re.compile(r"\bHCI EVENT TX ep1\b", re.I)
    current = re.compile(r"\bHCI TX type=0x04\s+endpoint=0x81\b", re.I)
    return sum(bool(legacy.search(line) or current.search(line)) for line in lines)


def hci_interrupt_event_observations(lines):
    """Count event codes and LE Meta subevents from logged interrupt-IN bytes."""
    packet_pattern = re.compile(
        r"\bHCI TX type=0x04\s+endpoint=0x81\b[^\n]*?\bpacket=([0-9a-fA-F ]+)$",
        re.I,
    )
    event_codes = {}
    le_subevents = {}
    for line in lines:
        match = packet_pattern.search(line)
        if not match:
            continue
        try:
            packet = bytes.fromhex(match.group(1))
        except ValueError:
            continue
        if len(packet) < 2 or packet[1] != len(packet) - 2:
            continue
        code = packet[0]
        event_codes[f"0x{code:02X}"] = event_codes.get(f"0x{code:02X}", 0) + 1
        if code == 0x3E and len(packet) >= 3:
            subevent = packet[2]
            key = f"0x{subevent:02X}"
            le_subevents[key] = le_subevents.get(key, 0) + 1
    return {
        "event_code_counts": event_codes,
        "le_meta_subevent_counts": le_subevents,
        "le_extended_advertising_report_count": le_subevents.get("0x0D", 0),
    }


def hci_non_success_command_responses(lines):
    """Return non-success HCI Command Status/Complete events from endpoint 0x81."""
    packet_pattern = re.compile(
        r"^(.*?)\bHCI TX type=0x04\s+endpoint=0x81\b[^\n]*?\bpacket=([0-9a-fA-F ]+)$",
        re.I,
    )
    failures = []
    for line in lines:
        match = packet_pattern.search(line)
        if not match:
            continue
        try:
            packet = bytes.fromhex(match.group(2))
        except ValueError:
            continue
        if len(packet) < 2 or packet[1] != len(packet) - 2:
            continue
        if packet[0] == 0x0F and len(packet) >= 6:
            status = packet[2]
            opcode = packet[4] | (packet[5] << 8)
            event_name = "Command Status"
        elif packet[0] == 0x0E and len(packet) >= 6:
            # HCI Event bytes do not include the USB packet-type byte. For
            # Command Complete, indexes are: event, length, credits, opcode
            # LSB/MSB, then return parameters (whose first byte is status).
            # The shortest valid response is therefore six bytes total.
            status = packet[5]
            opcode = packet[3] | (packet[4] << 8)
            event_name = "Command Complete"
        else:
            continue
        if status:
            failures.append({
                "timestamp": match.group(1).strip(),
                "event": event_name,
                "opcode": f"0x{opcode:04X}",
                "status": status,
                "packet": packet.hex(" ").upper(),
            })
    return failures


def usb_identity_for_profile(profile, broadcom=False):
    """Return the USB VID/PID actually requested for a controller profile."""
    identities = {
        "csr-e0": (0x0A12, 0x0001),
        "broadcom-asus-bt400": (0x0B05, 0x17CB),
        "broadcom-module-6417": (0x0A5C, 0x6417),
        "broadcom-bcm2070-217d": (0x0A5C, 0x217D),
        "intel-reference-generic-identity-broadcom-0a5c-21e8": (0x0A5C, 0x21E8),
        "intel-reference-generic-identity-asus-0b05-17cb": (0x0B05, 0x17CB),
        "intel-reference-generic-identity-csr-0a12-0001": (0x0A12, 0x0001),
    }
    if profile in identities:
        return identities[profile]
    if profile in (
        "intel-clone", "intel-clone-internal-connector",
        "intel-clone-bulk-alt", "intel-clone-product-name",
    ):
        return 0x8087, 0x0032
    if broadcom:
        return 0x0A5C, 0x21E8
    return 0xCAFE, 0x4012 if profile == "intel-reference-generic-product-name-pid4012" else 0x4011


def identity_profile_for_usb_profile(profile, broadcom=False):
    """Human-readable identity label for reports, using the same profile map as the runner."""
    labels = {
        "intel-clone": "intel-8087-0032-local-test-clone",
        "intel-clone-internal-connector": "intel-8087-0032-local-test-clone",
        "intel-clone-bulk-alt": "intel-8087-0032-local-test-clone",
        "intel-clone-product-name": "intel-8087-0032-local-test-clone",
        "csr-e0": "csr-0a12-0001-identity-probe",
        "broadcom-asus-bt400": "broadcom-bcm20702-asus-0b05-17cb-test",
        "broadcom-module-6417": "broadcom-bcm20702-module-0a5c-6417-test",
        "broadcom-bcm2070-217d": "broadcom-bcm2070-0a5c-217d-id-only-test",
        "intel-reference-generic-identity-broadcom-0a5c-21e8": "identity-only-broadcom-0a5c-21e8-with-intel-reference-descriptors",
        "intel-reference-generic-identity-asus-0b05-17cb": "identity-only-asus-0b05-17cb-with-intel-reference-descriptors",
        "intel-reference-generic-identity-csr-0a12-0001": "identity-only-csr-0a12-0001-with-intel-reference-descriptors",
    }
    if profile in labels:
        return labels[profile]
    if profile in (
        "intel-reference-generic", "intel-reference-generic-bulk-alt",
        "intel-reference-generic-product-name", "intel-reference-generic-intel-hci",
        "intel-reference-generic-product-name-intel-hci",
        "intel-reference-generic-external-product-name-intel-hci",
        "intel-reference-generic-external-product-name",
        "intel-reference-generic-product-name-pid4012",
    ):
        vendor, product = usb_identity_for_profile(profile, broadcom)
        return f"project-cafe-{product:04x}-with-captured-intel-descriptors"
    if broadcom:
        return "broadcom-bcm20702-test"
    return "project-default"


def cases():
    # Sandbox is not a valid native-run axis until the exact signed sandbox
    # build has passed its attach preflight.  Repeating 0/1/2-second waits also
    # did not add evidence; each run now gets a fixed observation window.
    for (profile, speed), order, config in itertools.product(
        PROFILES, ("virtual-first", "capture-first", "control"),
        ("automatic", "explicit"),
    ):
        name = f"{profile}-{speed}-developer-{order}-{config}-5s"
        yield name, (profile, speed, "developer", order, config, 5, False)


    # Focused identity discriminator for the exact capture-first question.
    # Keep this to two settle times instead of multiplying the full descriptor
    # matrix by another identity. This is a local Broadcom test identity only.
    for settle in (1, 2):
        name = f"broadcom-full-developer-capture-first-automatic-{settle}s"
        yield name, ("composite", "full", "developer", "capture-first",
                     "automatic", settle, True)

    # After the CAFE profile was scanned and rejected even following a fresh
    # daemon launch, repeat that exact capture-first/restart ordering with a
    # known Broadcom USB identity to isolate the VID/PID allowlist axis.
    name = "broadcom-standard-full-developer-capture-first-explicit-restart-5s"
    yield name, ("standard", "full", "developer", "capture-first",
                 "explicit", 5, True)

    # CSR identity A/B: keep the common USB Bluetooth HCI class and standard
    # endpoint layout, first as a no-capture control and then while the
    # physical controller is captured. This separates CSR VID/PID discovery
    # from the Broadcom-specific profile without claiming CSR firmware parity.
    yield "csr-e0-full-developer-control-explicit-1s", (
        "csr-e0", "full", "developer", "control", "explicit", 1, False,
    )
    yield "csr-e0-full-developer-capture-first-explicit-restart-5s", (
        "csr-e0", "full", "developer", "capture-first", "explicit", 5, False,
    )

    # Hold the Broadcom VID/PID, strings, endpoint layout and restart order
    # fixed while changing only the device-level Bluetooth class tuple from
    # the vendor-specific reference (FF/01/01) to the USB Bluetooth class
    # (E0/01/01). This directly follows bluetoothd's foundInterfaces=false.
    name = "broadcom-e0-full-developer-capture-first-explicit-restart-5s"
    yield name, ("broadcom-e0", "full", "developer", "capture-first",
                 "explicit", 5, True)

    # Isolate the HCI/SCO function from the four-interface reference topology:
    # same Broadcom test identity and E0 class tuple, but no IAD, diagnostic,
    # or DFU interface. A positive scan here would identify composite topology
    # as the missing condition; another negative scan points below descriptors.
    name = "broadcom-minimal-e0-full-developer-capture-first-explicit-restart-5s"
    yield name, ("broadcom-minimal-e0", "full", "developer", "capture-first",
                 "explicit", 5, True)

    # Match the built-in Intel controller's 64-byte HCI event endpoint while
    # keeping the Broadcom identity and minimal E0/E0 topology fixed. A third
    # case also matches its captured USB BCD values and zero string indices.
    yield "broadcom-minimal-e0-event64-full-developer-capture-first-explicit-restart-5s", (
        "broadcom-minimal-e0-event64", "full", "developer", "capture-first", "explicit", 5, True,
    )
    yield "broadcom-minimal-e0-internal-metadata-full-developer-capture-first-explicit-restart-5s", (
        "broadcom-minimal-e0-internal-metadata", "full", "developer", "capture-first", "explicit", 5, True,
    )

    # Control run for the spec-class Broadcom fixture. Unlike the adoption
    # case above, keep the internal controller untouched and directly ask
    # IOUSBLib to open interface 0 and enumerate its three HCI pipes. This
    # separates virtual-host interface availability from bluetoothd policy.
    name = "broadcom-e0-full-developer-control-explicit-1s"
    yield name, ("broadcom-e0", "full", "developer", "control",
                 "explicit", 1, True)

    # Compare the event endpoint packet size against the physical Intel
    # controller's 64-byte descriptor, holding all other attach factors fixed.
    name = "event64-full-developer-capture-first-explicit-5s"
    yield name, ("event64", "full", "developer", "capture-first",
                 "explicit", 5, False)

    # Compare remaining visible Intel USB identity metadata while retaining our
    # own VID/PID so the experiment doesn't impersonate another manufacturer.
    for profile in ("bcdusb201", "bcddevice0", "no-strings", "intel-metadata", "no-hci-alt"):
        name = f"{profile}-full-developer-capture-first-explicit-5s"
        yield name, (profile, "full", "developer", "capture-first",
                     "explicit", 5, False)

    # Exact local USB identity A/B. The physical controller must be captured
    # before the virtual clone is attached; the server profile also applies the
    # measured Intel descriptor metadata and omits the optional HCI alt 1.
    yield "intel-8087-0032-clone-full-capture-first-automatic-restart-5s", (
        "intel-clone", "full", "developer", "capture-first", "automatic", 5, False,
    )

    # The earlier restart case terminated bluetoothd about four seconds after
    # its virtual BTDeviceCreate. Keep the physical controller captured and
    # the virtual Intel clone attached for a longer observation window, with
    # no daemon restart, to see whether the same process proceeds to BTDeviceOpen
    # and standard HCI initialization on its own.
    yield "intel-8087-0032-clone-capture-first-no-restart-hold-20s", (
        "intel-clone", "full", "developer", "capture-first", "automatic", 5, False,
    )

    # A/B against the default Intel clone: keep identity, capture ordering,
    # firmware path, and hold time identical; add only optional USB Bulk
    # Serialization alt 1 to interface 0.
    yield "intel-8087-0032-clone-bulk-alt-capture-first-no-restart-hold-20s", (
        "intel-clone-bulk-alt", "full", "developer", "capture-first", "automatic", 5, False,
    )

    # Hold the exact captured Intel USB identity/descriptors constant and vary
    # only the UserHCI root-port InternalConnector capability bit.
    yield "intel-8087-0032-clone-internal-connector-full-capture-first-automatic-restart-5s", (
        "intel-clone-internal-connector", "full", "developer", "capture-first", "automatic", 5, False,
    )

    # Test the internal product-name classifier with the exact physical VID/PID
    # and captured Intel descriptor set. Capture-first is required because the
    # physical controller has the same USB identity. This is diagnostic only.
    yield "intel-8087-0032-clone-internal-product-name-capture-first-no-restart-hold-20s", (
        "intel-clone-product-name", "full", "developer", "capture-first", "automatic", 5, False,
    )

    # Keep the captured Intel class/endpoint descriptors but use CAFE:4011 so
    # the IntelBluetoothFirmware VID/PID personality should not claim the clone.
    # This virtual-only control avoids capturing or restarting the built-in BT.
    yield "intel-reference-descriptors-generic-id-control-automatic-5s", (
        "intel-reference-generic", "full", "developer", "control", "automatic", 5, False,
    )

    # Same descriptor-only clone, but explicitly request SET_CONFIGURATION
    # through IOUSBLib. The automatic case stops after BOS for the generic
    # VID/PID because no class driver claims it; this case separates that
    # matching behavior from bluetoothd's later interface scan. It never
    # captures or restarts the physical controller.
    yield "intel-reference-descriptors-generic-id-control-explicit-5s", (
        "intel-reference-generic", "full", "developer", "control", "explicit", 5, False,
    )

    # Exact captured Intel device/configuration/BOS descriptors with our
    # generic VID/PID, now tested capture-first with a fresh bluetoothd scan.
    # This isolates UserHCI/registry eligibility from Intel VID/PID matching.
    yield "intel-reference-descriptors-generic-id-capture-first-explicit-restart-5s", (
        "intel-reference-generic", "full", "developer", "capture-first", "explicit", 5, False,
    )

    # Same descriptor-only clone, with project VID/PID so the Intel firmware
    # personality should not claim it. Hold capture and observe for 20 seconds
    # without restarting bluetoothd, separating its native USB attach path
    # from the Intel firmware driver's FC05/FC52 preflight.
    yield "intel-reference-descriptors-generic-id-capture-first-no-restart-hold-20s", (
        "intel-reference-generic", "full", "developer", "capture-first", "explicit", 5, False,
    )

    # A/B the optional interface-0 Bulk Serialization alternate while keeping
    # the generic VID/PID and captured Intel descriptors. This avoids the
    # Intel firmware-provider path seen with 8087:0032 and tests whether the
    # native stack itself chooses alt 1 after the physical controller is held.
    yield "intel-reference-descriptors-generic-id-bulk-alt-capture-first-no-restart-hold-20s", (
        "intel-reference-generic-bulk-alt", "full", "developer", "capture-first", "explicit", 5, False,
    )

    # Change only iProduct/string descriptor from the generic Intel reference
    # case. The captured device has no USB strings; this tests the exact name
    # that community reverse-engineering reports bluetoothd compares when it
    # classifies an internal Bluetooth USB controller.
    yield "intel-reference-descriptors-generic-id-internal-product-name-capture-first-no-restart-hold-20s", (
        "intel-reference-generic-product-name", "full", "developer", "capture-first", "explicit", 5, False,
    )

    # Compare the exact internal product name against a neutral external name.
    # The internal string can route bluetoothd into FC79 chipset detection,
    # which was not present in the captured Intel startup. Keep descriptors,
    # VID/PID, and capture-first timing fixed for this A/B.
    yield "generic-cafe-auto-enumeration-external-product-string-intel-hci-capture-first-hold-20s", (
        "intel-reference-generic-external-product-name-intel-hci", "full", "developer", "capture-first", "automatic", 5, False,
    )

    # Controlled counterpart to the internal-name generic-HCI case above.
    # Keep VID/PID, descriptors, generic HCI replies, capture order, and daemon
    # lifecycle fixed; change only iProduct so bluetoothd is not steered into
    # the internal-name Broadcom VSC detection path.
    yield "generic-cafe-auto-enumeration-external-product-string-generic-hci-capture-first-hold-20s", (
        "intel-reference-generic-external-product-name", "full", "developer", "capture-first", "automatic", 5, False,
    )
    yield "generic-cafe-auto-enumeration-external-product-string-generic-hci-capture-first-restart-hold-20s", (
        "intel-reference-generic-external-product-name", "full", "developer", "capture-first", "automatic", 5, False,
    )
    yield "generic-cafe-auto-enumeration-internal-product-string-generic-hci-capture-first-restart-hold-20s", (
        "intel-reference-generic-product-name", "full", "developer", "capture-first", "automatic", 5, False,
    )

    # Native auto-enumeration matrix for generic CAFE:4011 with captured Intel
    # descriptors. Unlike the prior hold test, do not issue explicit
    # SET_CONFIGURATION: record whether macOS configures it on its own and
    # whether bluetoothd advances through the now-fixed HCI response path.
    for suffix, profile in (
        ("no-product-string", "intel-reference-generic"),
        ("internal-product-string", "intel-reference-generic-product-name"),
        ("internal-product-string-bulk-alt", "intel-reference-generic-bulk-alt"),
        ("internal-product-string-pid4012", "intel-reference-generic-product-name-pid4012"),
    ):
        yield f"generic-cafe-auto-enumeration-{suffix}-capture-first-hold-20s", (
            profile, "full", "developer", "capture-first", "automatic", 5, False,
        )
    # Repeat the attach test with the capture-backed Intel HCI response profile.
    # It matches the recorded 2026-12-14 reattach exchange; it is still not a
    # complete controller implementation. The
    # previous successful Reset run used generic HCI replies that advertised
    # Broadcom manufacturer 0x000F, causing bluetoothd to ask FC79. This A/B
    # instead reports the observed Intel manufacturer and exercises FC05/FC52.
    for suffix in ("no-product-string", "internal-product-string"):
        profile = "intel-reference-generic-intel-hci"
        if suffix == "internal-product-string":
            profile = "intel-reference-generic-product-name-intel-hci"
        yield f"generic-cafe-auto-enumeration-intel-hci-{suffix}-capture-first-hold-20s", (
            profile, "full", "developer", "capture-first", "automatic", 5, False,
        )

    # Identity-only A/B against the best-known generic attach path. Keep the
    # captured Intel USB topology, internal product string, Intel HCI replies,
    # speed and capture order fixed; only change VID/PID. These are identity
    # probes, not claims that the emulator reproduces the named chip firmware.
    for suffix in ("broadcom-0a5c-21e8", "asus-0b05-17cb", "csr-0a12-0001"):
        profile = f"intel-reference-generic-identity-{suffix}"
        yield f"identity-{suffix}-intel-reference-descriptors-internal-name-intel-hci-capture-first-20s", (
            profile, "full", "developer", "capture-first", "explicit", 5, False,
        )

    # Native USB HCI class/IAD descriptor fixture with known Broadcom USB
    # identities. The emulated firmware remains a shared BCM20702 test profile;
    # these rows do not claim exact per-device firmware emulation.
    yield "native-usb-broadcom-reference-0a5c-21e8-capture-first-hold-20s", (
        "broadcom", "full", "developer", "capture-first", "automatic", 5, True,
    )
    for suffix, profile in (
        ("asus-bt400-0b05-17cb", "broadcom-asus-bt400"),
        ("bcm20702-module-0a5c-6417", "broadcom-module-6417"),
        ("bcm2070-0a5c-217d", "broadcom-bcm2070-217d"),
    ):
        yield f"native-usb-broadcom-id-only-{suffix}-capture-first-hold-20s", (
            profile, "full", "developer", "capture-first", "automatic", 5, True,
        )

    # A non-capture control for the no-HCI-alt profile separates descriptor
    # matching from the built-in controller handoff and requires no privileged
    # USB capture helper.
    yield "no-hci-alt-full-developer-control-explicit-5s", (
        "no-hci-alt", "full", "developer", "control", "explicit", 5, False,
    )

    # IOUSBHostControllerInterface exposes an InternalConnector port-capability
    # bit. This read-only control case varies that declared topology only; it
    # never captures the machine's physical controller.
    yield "internal-connector-full-developer-control-explicit-5s", (
        "internal-connector", "full", "developer", "control", "explicit", 5, False,
    )
    yield "internal-connector-full-developer-capture-first-explicit-5s", (
        "internal-connector", "full", "developer", "capture-first", "explicit", 5, False,
    )

    # Control cases do not capture the built-in controller. They still test
    # whether identity, USB speed, or idle SCO descriptors alter OS adoption.
    for profile, speed, config in (
        ("composite", "full", "automatic"),
        ("composite", "full", "explicit"),
        ("composite", "high", "explicit"),
        ("idle-sco", "full", "explicit"),
    ):
        name = f"broadcom-{profile}-{speed}-developer-control-{config}-1s"
        yield name, (profile, speed, "developer", "control", config, 1, True)

    # Portable cross-Mac tests stay on the virtual UserHCI controller. Add
    # control-only versions of the historical descriptor variants so a
    # laptop run can compare them without capturing the built-in controller.
    portable_profiles = (
        "standard", "composite", "legacy", "omit-idle-sco", "event64",
        "bcdusb201", "bcddevice0", "no-strings", "intel-metadata", "no-hci-alt",
    )
    for profile, speed in itertools.product(portable_profiles, ("full", "high")):
        name = f"portable-cafe-{profile}-{speed}-developer-control-explicit-1s"
        yield name, (profile, speed, "developer", "control", "explicit", 1, False)
    for profile in ("standard", "composite", "legacy", "broadcom-e0"):
        suffix = profile.removeprefix("broadcom-")
        name = f"portable-broadcom-{suffix}-full-developer-control-explicit-1s"
        yield name, (profile, "full", "developer", "control", "explicit", 1, True)


def summarize_usb_submits(usb_submits):
    """Count USB/IP endpoint traffic using endpoint number + direction.

    The USB/IP URB endpoint field is the endpoint number (0..15); direction
    is carried separately. It is not the USB descriptor's full address, so
    comparing endpoint 1 to 0x81 silently reported zero interrupt-IN polls.
    Each tuple is (sequence, endpoint_number, direction, length, packets).
    """
    def count(endpoint, direction):
        return sum(ep == endpoint and dr == direction
                   for _, ep, dr, _, _ in usb_submits)

    isoch_in = count(3, 1)
    isoch_out = count(3, 0)
    return {
        "usb_submit_count": len(usb_submits),
        "interrupt_in_endpoint_0x81_submits": count(1, 1),
        "bulk_in_endpoint_0x82_submits": count(2, 1),
        "bulk_out_endpoint_2_submits": count(2, 0),
        "isochronous_in_endpoint_0x83_submits": isoch_in,
        "isochronous_out_endpoint_0x03_submits": isoch_out,
        # Retain this legacy aggregate for existing report consumers.
        "isochronous_endpoint_0x83_or_0x03_submits": isoch_in + isoch_out,
    }


def parse_usb_submits(wire_log):
    """Parse current and legacy USB/IP submit records into endpoint tuples."""
    pattern = re.compile(
        r"USB SUBMIT seq=(\d+) (?:endpoint=0x[0-9a-fA-F]+\s+)?"
        r"ep=(\d+) dir=(\d+) len=(\d+) packets=(\d+)"
    )
    return [tuple(map(int, match)) for match in pattern.findall(wire_log)]


def parse_usb_control_timeline(wire_log):
    """Join USB/IP EP0 setup/payload records with their completion status."""
    submitted = {}
    submit_pattern = re.compile(
        r"^(\d{4}/\d\d/\d\d \d\d:\d\d:\d\d\.\d+) USB CONTROL seq=(\d+) "
        r"dir=(\d+) setup=([0-9A-Fa-f ]*) payload=([0-9A-Fa-f ]*)$",
        re.M,
    )
    for match in submit_pattern.finditer(wire_log):
        try:
            setup = bytes.fromhex(match.group(4))
            payload = bytes.fromhex(match.group(5))
        except ValueError:
            setup, payload = b"", b""
        row = {
            "timestamp": match.group(1),
            "sequence": int(match.group(2)),
            "direction": int(match.group(3)),
            "setup_hex": setup.hex().upper(),
            "payload_hex": payload[:1024].hex().upper(),
            "payload_length": len(payload),
            "payload_truncated": len(payload) > 1024,
        }
        if len(setup) == 8:
            row.update({
                "bm_request_type": f"0x{setup[0]:02X}",
                "request": f"0x{setup[1]:02X}",
                "value": f"0x{int.from_bytes(setup[2:4], 'little'):04X}",
                "index": f"0x{int.from_bytes(setup[4:6], 'little'):04X}",
                "requested_length": int.from_bytes(setup[6:8], "little"),
            })
        submitted[row["sequence"]] = row

    done_pattern = re.compile(
        r"^(\d{4}/\d\d/\d\d \d\d:\d\d:\d\d\.\d+) USB CONTROL DONE seq=(\d+) "
        r"bmRequestType=0x([0-9a-fA-F]{2}) bRequest=0x([0-9a-fA-F]{2}) "
        r"value=0x([0-9a-fA-F]{4}) index=0x([0-9a-fA-F]{4}) "
        r"status=(-?\d+) actual=(\d+) requested=(\d+) config=(\d+) "
        r"alt0=(\d+) alt1=(\d+) bulkSerialized=(true|false) data=([0-9A-Fa-f ]*)$",
        re.M,
    )
    rows = []
    counts = {}
    for match in done_pattern.finditer(wire_log):
        timestamp, sequence = match.group(1), int(match.group(2))
        setup_key = (match.group(3).upper(), match.group(4).upper(),
                     match.group(5).upper(), match.group(6).upper())
        try:
            data = bytes.fromhex(match.group(14))
        except ValueError:
            data = b""
        row = submitted.get(sequence, {}).copy()
        duration_us = None
        if row.get("timestamp"):
            try:
                started = datetime.strptime(row["timestamp"], "%Y/%m/%d %H:%M:%S.%f")
                completed = datetime.strptime(timestamp, "%Y/%m/%d %H:%M:%S.%f")
                duration_us = int((completed - started).total_seconds() * 1_000_000)
            except ValueError:
                pass
        try:
            command_payload = bytes.fromhex(row.get("payload_hex", ""))
        except ValueError:
            command_payload = b""
        status = int(match.group(7))
        row.update({
            "completion_timestamp": timestamp,
            "sequence": sequence,
            "duration_us": duration_us,
            "bm_request_type": f"0x{setup_key[0]}",
            "request": f"0x{setup_key[1]}",
            "value": f"0x{setup_key[2]}",
            "index": f"0x{setup_key[3]}",
            "status": status,
            "actual_length": int(match.group(8)),
            "requested_length": int(match.group(9)),
            "configuration": int(match.group(10)),
            "alternate_settings": {"0": int(match.group(11)), "1": int(match.group(12))},
            "bulk_serialized": match.group(13) == "true",
            "response_hex": data[:1024].hex().upper(),
            "response_length": len(data),
            "response_truncated": len(data) > 1024,
            "hci_opcode": (
                f"0x{int.from_bytes(command_payload[:2], 'little'):04X}"
                if setup_key[0] == "20" and setup_key[1] == "00" and len(command_payload) >= 2 else None
            ),
        })
        # A malformed or unpaired setup record is still useful as completion
        # evidence, but make that absence explicit.
        row["setup_observed"] = sequence in submitted
        rows.append(row)
        key = "/".join(f"0x{part}" for part in setup_key)
        item = counts.setdefault(key, {"request_count": 0, "status_counts": {}})
        item["request_count"] += 1
        item["status_counts"][str(status)] = item["status_counts"].get(str(status), 0) + 1
    rows.sort(key=lambda row: row["sequence"])
    return {"transfers": rows, "request_summary": counts}


def parse_interface_scan_results(daemon_log):
    """Parse interface decisions and attach LocationID only from a matching USB log block."""
    rows = []
    lines = daemon_log.splitlines()
    discoveries = parse_bluetooth_usb_discovery(daemon_log)
    pattern = re.compile(
        r"FoundBluetoothInterfaces\(\).*?deviceClass\s*\((\d+)\).*?"
        r"idVendor\s*=\s*0x([0-9a-fA-F]+).*?"
        r"idProduct\s*=\s*0x([0-9a-fA-F]+).*?returned\s+(true|false)",
        re.I,
    )
    for line_number, line in enumerate(lines, 1):
        match = pattern.search(line)
        if not match:
            continue
        device_class = int(match.group(1))
        vendor_id = int(match.group(2), 16)
        product_id = int(match.group(3), 16)
        location_id = None
        # Unified logs interleave unrelated daemon/keychain messages between
        # the properties and result. Match against parsed complete USB blocks,
        # then use the nearest preceding record with the same VID/PID/class.
        # Keep a generous but bounded window so a stale scan cannot be assigned
        # to a later enumeration of an identical physical/virtual identity.
        candidates = [item for item in discoveries
                      if item["line"] < line_number
                      and line_number - item["line"] <= 256
                      and item["vendor_id"] == vendor_id
                      and item["product_id"] == product_id
                      and item["device_class"] == device_class
                      and item["location_id"]]
        if candidates:
            location_id = max(candidates, key=lambda item: item["line"])["location_id"]
        rows.append({
            "line": line_number,
            "timestamp": line[:23] if re.match(r"^\d{4}-\d\d-\d\d ", line) else None,
            "device_class": device_class,
            "vendor_id": vendor_id,
            "product_id": product_id,
            "location_id": location_id,
            "location_attribution": "matching-usb-device-log-block" if location_id else "unattributed",
            "interfaces_found": match.group(4).lower() == "true",
        })
    return rows


def parse_bluetooth_usb_discovery(daemon_log):
    """Keep the USB identities and locations bluetoothd actually inspected."""
    lines = daemon_log.splitlines()
    discoveries = []
    for index, line in enumerate(lines):
        if "Found USB Device" not in line:
            continue
        block = "\n".join(lines[index:min(index + 10, len(lines))])

        def hex_value(pattern):
            match = re.search(pattern, block, re.I)
            return int(match.group(1), 16) if match else None

        def text_value(pattern):
            match = re.search(pattern, block, re.I)
            return match.group(1).strip() if match else None

        record = {
            "line": index + 1,
            "timestamp": line[:23] if re.match(r"^\d{4}-\d\d-\d\d ", line) else None,
            "source": (
                "Found_USB_Dongle" if "Found_USB_Dongle" in line else
                "GetProductAndVendorID" if "GetProductAndVendorID" in line else
                "other"
            ),
            "vendor_id": hex_value(r"idVendor\s*=\s*0x([0-9a-f]+)"),
            "product_id": hex_value(r"idProduct\s*=\s*0x([0-9a-f]+)"),
            "device_class": hex_value(r"deviceClass\s*=\s*0x([0-9a-f]+)"),
            "location_id": text_value(r"locationID\s*=\s*(0x[0-9a-f]+)"),
            "product_name": text_value(r"USB Product Name\s*=\s*(.*)"),
            "vendor_name": text_value(r"USB Vendor Name\s*=\s*(.*)"),
        }
        if record["vendor_id"] is not None or record["product_id"] is not None:
            discoveries.append(record)
    return discoveries


def location_from_bluetooth_discovery(discoveries, vendor, product):
    """Use bluetoothd's identity/location block if the device vanished before ioreg."""
    matches = [row for row in discoveries
               if row.get("vendor_id") == vendor
               and row.get("product_id") == product
               and row.get("location_id")]
    if not matches:
        return None
    # Repeated scans should resolve to the same USB location. If they do not,
    # prefer the earliest Found_USB_Dongle observation, which is closest to
    # device discovery and least likely to describe recovery/re-enumeration.
    locations = {str(row["location_id"]).lower() for row in matches}
    if len(locations) == 1:
        raw = next(iter(locations))
    else:
        first = next((row for row in matches if row.get("source") == "Found_USB_Dongle"), matches[0])
        raw = str(first["location_id"])
    try:
        return f"0x{int(raw, 0) & 0xFFFFFFFF:016X}"
    except ValueError:
        return None


def count_bluetooth_usb_identity_retries(daemon_log):
    """Count the transport retry branch after bluetoothd cannot read identity."""
    return len(re.findall(
        r"Can't obtain vendorID and productID -- try again",
        daemon_log,
        re.I,
    ))


def run_snapshot_command(folder, phase, label, command, timeout):
    """Run one diagnostic command without letting a hung tool abort a case."""
    output_path = folder / f"{phase}.{label}"
    error_path = folder / f"{phase}.{label}.err"
    try:
        with output_path.open("w") as out, error_path.open("w") as err:
            result = subprocess.run(command, stdout=out, stderr=err,
                                    check=False, timeout=timeout)
        if result.returncode:
            with error_path.open("a") as err:
                err.write(f"\nSNAPSHOT_COMMAND_EXIT_STATUS={result.returncode}\n")
            return False
        error_path.unlink(missing_ok=True)
        return True
    except (OSError, subprocess.TimeoutExpired) as exc:
        with error_path.open("a") as err:
            err.write(f"SNAPSHOT_COMMAND_FAILED={type(exc).__name__}: {exc}\n")
        if output_path.suffix == ".json" and output_path.stat().st_size == 0:
            output_path.write_text("{}\n")
        return False


def snapshot(folder, phase, full=True, audio=False):
    (folder / f"{phase}.time").write_text(time.strftime("%Y-%m-%dT%H:%M:%S%z") + "\n")
    run_snapshot_command(folder, phase, "json",
                         [sys.executable, str(REPORT), "--fast"], 10)
    # Preserve the complete USB tree and interface clients, not just device
    # nodes: bluetoothd may own an interface without owning the device node.
    run_snapshot_command(folder, phase, "ioreg",
                         ["/usr/sbin/ioreg", "-p", "IOUSB", "-l", "-w0"], 8)
    run_snapshot_command(folder, phase, "interfaces.ioreg",
                         ["/usr/sbin/ioreg", "-r", "-c", "IOUSBHostInterface", "-l", "-w0"], 8)
    if phase in ("virtual-attached", "during", "after-bluetoothd-restart",
                 "after-second-bluetoothd-restart", "recovered"):
        # Preserve provider ancestry both before capture (a stable comparison
        # with the physical controller) and during capture (the switch state).
        # The USB plane and interface-only dump do not contain this full chain.
        # IOService enumeration can hang while UserHCI drains a virtual device.
        # Keep the query bounded and save the timeout separately from the case.
        run_snapshot_command(folder, phase, "services.ioreg",
                             ["/usr/sbin/ioreg", "-p", "IOService", "-l", "-w0"], 8)
    if phase in ("before", "virtual-attached", "during", "after-bluetoothd-restart",
                 "after-second-bluetoothd-restart", "recovered"):
        capture_driver_inventory(folder, phase)
    # Full System Profiler calls can take many seconds. Avoid them during a
    # short capture sample, but collect them at stable observation boundaries.
    if full or audio:
        data_types = []
        if full:
            data_types.extend((("SPBluetoothDataType", "bluetooth"),
                               ("SPUSBDataType", "usb")))
        data_types.append(("SPAudioDataType", "audio"))
        for data_type, suffix in data_types:
            output_path = folder / f"{phase}.{suffix}.json"
            error_path = folder / f"{phase}.{suffix}.err"
            try:
                result = subprocess.run(
                    ["/usr/sbin/system_profiler", data_type, "-json", "-timeout", "8"],
                    capture_output=True, text=True, timeout=12,
                )
                output_path.write_text(result.stdout or "{}")
                if result.stderr:
                    error_path.write_text(result.stderr)
                elif result.returncode == 0:
                    error_path.unlink(missing_ok=True)
                else:
                    error_path.write_text(f"SNAPSHOT_COMMAND_EXIT_STATUS={result.returncode}\n")
            except (OSError, subprocess.TimeoutExpired) as exc:
                output_path.write_text("{}\n")
                error_path.write_text(f"SNAPSHOT_COMMAND_FAILED={type(exc).__name__}: {exc}\n")


def capture_driver_inventory(folder, phase):
    """Record loaded Bluetooth extensions and OS build without changing host state."""
    commands = (
        ("kmutil-showloaded", ["/usr/bin/kmutil", "showloaded"]),
        ("systemextensions", ["/usr/bin/systemextensionsctl", "list"]),
        ("os-version", ["/usr/bin/sw_vers"]),
    )
    for label, command in commands:
        try:
            result = subprocess.run(command, capture_output=True, text=True,
                                    check=False, timeout=8)
            content = result.stdout or ""
            if result.stderr:
                content += "\n[stderr]\n" + result.stderr
            (folder / f"{phase}.{label}.txt").write_text(content)
        except (OSError, subprocess.TimeoutExpired) as exc:
            (folder / f"{phase}.{label}.txt").write_text(
                f"COLLECTION_ERROR {type(exc).__name__}: {exc}\n"
            )


def classify_userhci_exceptions(usbhost_log, attach_log, ioreg_path=None,
                               virtual_location_id=None):
    """Attribute UserHCI faults to this run's controller before timing them.

    A host can have stale UserHCI user clients from another app. Their kernel
    exceptions are unrelated to the USB/IP controller under test, even when
    they happen during the same wall-clock window. When the IORegistry snapshot
    is available, scope the counts to the UserHCI ancestor of this run's
    virtual USB device and report other roots separately.
    """
    exception_pattern = re.compile(
        r"^(?P<timestamp>\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(?:\.\d+)?)"
        r".*AppleUSBUserHCI@[^:]+:.*hardwareExceptionThreadCallGated: unrecoverable",
        re.I,
    )
    shutdown_pattern = re.compile(
        r"^(?P<timestamp>\d{4}/\d\d/\d\d \d\d:\d\d:\d\d)"
        r".*USB/IP attach shutdown: runtime .* closed cleanly"
    )
    shutdown_at = None
    for line in attach_log.splitlines():
        match = shutdown_pattern.search(line)
        if match:
            try:
                shutdown_at = datetime.strptime(match.group("timestamp"), "%Y/%m/%d %H:%M:%S")
            except ValueError:
                pass
    target_root = None
    if ioreg_path and virtual_location_id:
        try:
            low_location = f"0x{int(str(virtual_location_id), 0) & 0xFFFFFFFF:08X}"
            ancestry = parse_usb_device_ancestry(ioreg_path)
            node = ancestry.get(low_location, {})
            target_root = next(
                (parent.split(" <class", 1)[0].split()[0]
                 for parent in reversed(node.get("parent_path", []))
                 if "AppleUSBUserHCI@" in parent),
                None,
            )
        except (TypeError, ValueError, OSError):
            target_root = None

    during_run = after_shutdown = unattributed = other_controller = 0
    for line in usbhost_log.splitlines():
        match = exception_pattern.search(line)
        if not match:
            continue
        root_match = re.search(r"(AppleUSBUserHCI@[^:]+):", line)
        if target_root and root_match and root_match.group(1) != target_root:
            other_controller += 1
            continue
        try:
            timestamp = datetime.strptime(match.group("timestamp").split(".")[0], "%Y-%m-%d %H:%M:%S")
        except ValueError:
            unattributed += 1
            continue
        if shutdown_at is None:
            unattributed += 1
        elif timestamp >= shutdown_at:
            after_shutdown += 1
        else:
            during_run += 1
    return {
        "during_active_run": during_run,
        "after_clean_client_shutdown": after_shutdown,
        "unattributed": unattributed,
        "other_controller": other_controller,
        "target_controller": target_root,
        "shutdown_marker_found": shutdown_at is not None,
    }


def classify_bluetooth_lifecycle_window(daemon_log, attach_log, capture_handoff_path):
    """Separate daemon lifecycle markers during capture from host recovery."""
    handoff_at = None
    release_at = None
    try:
        handoff = json.loads(capture_handoff_path.read_text())
        value = handoff.get("observed_at")
        if value:
            try:
                handoff_at = datetime.strptime(value, "%Y-%m-%dT%H:%M:%S%z").replace(tzinfo=None)
            except ValueError:
                handoff_at = datetime.fromisoformat(value).replace(tzinfo=None)
        value = handoff.get("released_at")
        if value:
            release_at = datetime.fromisoformat(value).replace(tzinfo=None)
    except (OSError, ValueError, json.JSONDecodeError):
        pass

    shutdown_at = None
    shutdown_pattern = re.compile(
        r"(?P<timestamp>\d{4}/\d\d/\d\d \d\d:\d\d:\d\d)"
        r".*USB/IP attach shutdown: runtime .* closed cleanly"
    )
    for line in attach_log.splitlines():
        match = shutdown_pattern.search(line)
        if match:
            try:
                shutdown_at = datetime.strptime(match.group("timestamp"), "%Y/%m/%d %H:%M:%S")
            except ValueError:
                pass

    markers = (
        ("device_found_callback", "DeviceFoundCB] called"),
        ("register_bt_device", "RegisterBTDevice] called"),
        ("device_create", "BTDeviceCreate] called"),
        ("device_configure", "BTDeviceConfigure] called"),
        ("device_open", "BTDeviceOpen] called"),
        ("device_close", "BTDeviceClose] called"),
        ("device_destroy", "BTDeviceDestroy] called"),
        ("device_removed", "BTDeviceRemoved] called"),
    )
    during_capture = []
    after_capture_release = []
    after_shutdown = []
    unattributed = []
    timestamp_pattern = re.compile(r"^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d)")
    for line_number, line in enumerate(daemon_log.splitlines(), 1):
        event = next((name for name, marker in markers if marker in line), None)
        if event is None:
            continue
        match = timestamp_pattern.match(line)
        try:
            timestamp = datetime.strptime(match.group(1), "%Y-%m-%d %H:%M:%S") if match else None
        except ValueError:
            timestamp = None
        entry = {"line": line_number, "event": event,
                 "timestamp": timestamp.isoformat(sep=" ") if timestamp else None}
        if timestamp is None or handoff_at is None:
            unattributed.append(entry)
        elif release_at is not None and timestamp >= release_at:
            after_capture_release.append(entry)
        # The Go teardown marker has second precision. Assign the entire
        # boundary second to recovery so a sub-second physical reattach cannot
        # be counted as activity during the virtual-candidate hold.
        elif timestamp >= handoff_at and (
            (release_at is not None) or shutdown_at is None or timestamp < shutdown_at
        ):
            during_capture.append(entry)
        elif shutdown_at is not None and timestamp >= shutdown_at:
            after_shutdown.append(entry)
        else:
            unattributed.append(entry)
    return {
        "capture_handoff_at": handoff_at.isoformat(sep=" ") if handoff_at else None,
        "capture_release_observed": release_at is not None,
        "capture_released_at": release_at.isoformat(sep=" ") if release_at else None,
        "clean_client_shutdown_at": shutdown_at.isoformat(sep=" ") if shutdown_at else None,
        "events_during_capture": during_capture,
        "events_after_capture_release": after_capture_release,
        "events_after_clean_shutdown": after_shutdown,
        "events_unattributed_to_window": unattributed,
        "shutdown_boundary_resolution": "whole shutdown-marker second is assigned to recovery",
        "device_create_during_capture_count": sum(e["event"] == "device_create" for e in during_capture),
        "device_open_during_capture_count": sum(e["event"] == "device_open" for e in during_capture),
        "device_create_after_capture_release_count": sum(e["event"] == "device_create" for e in after_capture_release),
        "device_open_after_capture_release_count": sum(e["event"] == "device_open" for e in after_capture_release),
        "device_create_after_shutdown_count": sum(e["event"] == "device_create" for e in after_shutdown),
        "device_open_after_shutdown_count": sum(e["event"] == "device_open" for e in after_shutdown),
    }


def summarize_daemon_capture_markers(daemon_log, lifecycle_window):
    """Count daemon outcome markers during virtual capture separately from recovery."""
    def parse_boundary(key):
        value = lifecycle_window.get(key)
        if not value:
            return None
        try:
            return datetime.fromisoformat(value)
        except (TypeError, ValueError):
            return None

    start = parse_boundary("capture_handoff_at")
    end = parse_boundary("capture_released_at") or parse_boundary("clean_client_shutdown_at")
    timestamp_pattern = re.compile(r"^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d)")
    markers = {
        "stack_initialization_complete": "Stack initialization complete",
        "hci_initialization_failed": "HCI initialization failed",
        "status_408": "STATUS 408",
        "status_46": "STATUS 46",
        "uhe_mode": "Bluetooth Controller in UHE mode",
        "read_local_version_failed": "OI_HCICMD_ReadLocalVersionInformation failed",
        "set_event_mask_failed": "OI_HCICMD_SetEventMask returned",
    }
    counts = {scope: {name: 0 for name in markers}
              for scope in ("during_capture", "after_capture_release", "anywhere")}
    for line in daemon_log.splitlines():
        matched = [name for name, marker in markers.items() if marker in line]
        if not matched:
            continue
        counts["anywhere"].update({name: counts["anywhere"][name] + 1 for name in matched})
        match = timestamp_pattern.match(line)
        try:
            timestamp = datetime.strptime(match.group(1), "%Y-%m-%d %H:%M:%S") if match else None
        except ValueError:
            timestamp = None
        if timestamp is None or start is None:
            continue
        if timestamp >= start and (end is None or timestamp < end):
            counts["during_capture"].update(
                {name: counts["during_capture"][name] + 1 for name in matched}
            )
        elif end is not None and timestamp >= end:
            counts["after_capture_release"].update(
                {name: counts["after_capture_release"][name] + 1 for name in matched}
            )
    return {
        "scope_definition": "daemon timestamps in [capture handoff, capture release); recovery is counted separately",
        "capture_window_available": start is not None,
        "capture_end_available": end is not None,
        **counts,
    }


def deferred_no_worker_ack_summary(attach_log):
    """Count serialized endpoint teardown acknowledgements in the client log."""
    return {
        "deferred_no_worker_endpoint_commands": len(re.findall(
            r"disposition=deferred-no-worker", attach_log,
        )),
        "deferred_no_worker_endpoint_acks": len(re.findall(
            r"deferred-no-worker acknowledged", attach_log,
        )),
        "deferred_no_worker_endpoint_ack_failures": len(re.findall(
            r"deferred no-worker endpoint acknowledgement failed", attach_log,
        )),
    }
    for label, command in commands:
        try:
            result = subprocess.run(command, capture_output=True, text=True,
                                    check=False, timeout=8)
            content = result.stdout or ""
            if result.stderr:
                content += "\n[stderr]\n" + result.stderr
            (folder / f"{phase}.{label}.txt").write_text(content)
        except (OSError, subprocess.TimeoutExpired) as exc:
            (folder / f"{phase}.{label}.txt").write_text(
                f"COLLECTION_ERROR {type(exc).__name__}: {exc}\n"
            )


def parse_bluetooth_device_open_events(daemon_log):
    """Associate BTDeviceOpen calls with the location configured by bluetoothd."""
    lines = daemon_log.splitlines()
    events = []
    for index, line in enumerate(lines):
        if "BTDeviceOpen] called" not in line:
            continue
        pid_match = re.search(r"bluetoothd\[(\d+):", line)
        caller_pid = pid_match.group(1) if pid_match else None
        configured_line = next((candidate for candidate in lines[index + 1:index + 13]
                                if "Configuring bluetooth device:" in candidate
                                and (not caller_pid or f"bluetoothd[{caller_pid}:" in candidate)), None)
        configured_match = re.search(
            r"Configuring bluetooth device:\s*(.*?)\s*\[(0x[0-9a-fA-F]+)\]",
            configured_line or "",
        )
        events.append({
            "line": index + 1,
            "timestamp": line[:23] if re.match(r"^\d{4}-\d\d-\d\d ", line) else None,
            "pid": int(caller_pid) if caller_pid else None,
            "configured_device": configured_match.group(1) if configured_match else None,
            "location_id": configured_match.group(2) if configured_match else None,
            "location_attribution": "configured-device-log" if configured_match else "unattributed",
        })
    return events


def classify_bluetooth_open_locations(events, virtual_location_id, internal_location_id):
    """Count daemon opens only when the nearby configured USB location is known."""
    def normalized(value):
        if not value:
            return None
        try:
            return int(str(value), 0) & 0xFFFFFFFF
        except ValueError:
            return None

    virtual = normalized(virtual_location_id)
    internal = normalized(internal_location_id)
    virtual_count = 0
    internal_count = 0
    unknown_count = 0
    for event in events:
        location = normalized(event.get("location_id"))
        if location is not None and location == virtual:
            event["target"] = "virtual-candidate"
            virtual_count += 1
        elif location is not None and location == internal:
            event["target"] = "physical-internal-controller"
            internal_count += 1
        else:
            event["target"] = "unknown-location"
            unknown_count += 1
    return {
        "virtual_candidate_open_count": virtual_count,
        "physical_internal_open_count": internal_count,
        "unknown_location_open_count": unknown_count,
        "events": events,
    }


def build_virtual_candidate_timeline(discoveries, scans, open_attribution,
                                     vendor_id, product_id, virtual_location_id):
    """Build a location-scoped daemon timeline; leave global lifecycle markers separate."""
    events = []
    for row in discoveries:
        if row.get("vendor_id") == vendor_id and row.get("product_id") == product_id:
            events.append({
                "line": row.get("line"),
                "timestamp": row.get("timestamp"),
                "event": "usb_candidate_discovered",
                "attribution": "matching-vid-pid",
                "details": {key: row.get(key) for key in (
                    "source", "location_id", "device_class", "product_name", "vendor_name",
                )},
            })
    for row in scans:
        if row.get("vendor_id") == vendor_id and row.get("product_id") == product_id:
            exact_location = bool(
                virtual_location_id
                and same_usb_location(row.get("location_id"), virtual_location_id)
            )
            events.append({
                "line": row.get("line"),
                "timestamp": row.get("timestamp"),
                "event": "found_bluetooth_interfaces",
                "attribution": "exact-virtual-location" if exact_location else "identity-only-location-unresolved",
                "details": {
                    "location_id": row.get("location_id"),
                    "interfaces_found": row.get("interfaces_found"),
                },
            })
    for row in open_attribution.get("events", []):
        if row.get("target") == "virtual-candidate":
            events.append({
                "line": row.get("line"),
                "timestamp": row.get("timestamp"),
                "event": "btdevice_open",
                "attribution": "exact-virtual-location",
                "details": {
                    "location_id": row.get("location_id"),
                    "configured_device": row.get("configured_device"),
                },
            })
    return sorted(events, key=lambda row: row.get("line") or 0)


def parse_usb_host_interfaces(path):
    """Extract the published IOUSBHostInterface properties from an ioreg dump."""
    if not path.is_file():
        return []
    rows = []
    current = None

    def finish():
        if not current:
            return
        try:
            vendor = int(current.get("idVendor", ""), 0)
            product = int(current.get("idProduct", ""), 0)
            row = {
                "service": current.get("service"),
                "vendor_id": vendor,
                "product_id": product,
                "location_id": current.get("locationID"),
            }
            for key, prop in (
                ("interface_number", "bInterfaceNumber"),
                ("alternate_setting", "bAlternateSetting"),
                ("interface_class", "bInterfaceClass"),
                ("interface_subclass", "bInterfaceSubClass"),
                ("interface_protocol", "bInterfaceProtocol"),
                ("endpoint_count", "bNumEndpoints"),
                ("configuration", "bConfigurationValue"),
                ("usb_port_type", "USBPortType"),
            ):
                if prop in current:
                    row[key] = int(current[prop], 0)
            if "built-in" in current:
                row["built_in"] = current["built-in"]
            rows.append(row)
        except ValueError:
            return

    for line in path.read_text(errors="replace").splitlines():
        if "<class IOUSBHostInterface," in line:
            finish()
            service = re.search(r"\+-o\s+(.*?)\s+<class IOUSBHostInterface,", line)
            current = {"service": service.group(1) if service else None}
            continue
        if current is None:
            continue
        if "<class " in line:
            finish()
            current = None
            continue
        prop = re.search(r'"([^"\n]+)"\s*=\s*(.+?)\s*$', line)
        if prop:
            current[prop.group(1)] = prop.group(2).strip().strip('"')
    finish()
    return rows


def parse_usb_device_ancestry(path):
    """Map USB device location IDs to IOUSB-plane parent paths."""
    if not path.is_file():
        return {}
    rows = []
    stack = []
    current = None

    def finish():
        if current and current.get("location_id") is not None:
            rows.append(current.copy())

    for line in path.read_text(errors="replace").splitlines():
        marker = line.find("+-o ")
        if marker >= 0:
            finish()
            prefix = line[:marker]
            indent = len(prefix.replace("|", " "))
            while stack and stack[-1][0] >= indent:
                stack.pop()
            title = line[marker + 4:].split("<class", 1)[0].strip()
            class_match = re.search(r"<class\s+([^,>]+)", line[marker + 4:])
            current = {
                "registry_name": title,
                "class_name": class_match.group(1) if class_match else "",
                "parents": [name for _, name in stack],
            }
            stack.append((indent, title))
            continue
        if current:
            match = re.search(r'"locationID"\s*=\s*(\d+)', line)
            if match:
                current["location_id"] = int(match.group(1))
    finish()
    return {
        f"0x{row['location_id'] & 0xFFFFFFFF:08X}": {
            "device": row["registry_name"],
            "parent_path": row["parents"],
        }
        for row in rows if row.get("class_name") == "IOUSBHostDevice"
    }


def usb_device_user_clients(path, location_id):
    """List USB device user clients under one exact IORegistry LocationID."""
    if not path.is_file() or location_id is None:
        return []
    try:
        target = int(str(location_id), 0) & 0xFFFFFFFF
    except (TypeError, ValueError):
        return []
    lines = path.read_text(errors="replace").splitlines()
    service_re = re.compile(r"^([ |]*)\+-o\s+(.*?)\s+<class\s+([^,>]+),")
    def tree_indent(prefix):
        return len(prefix.replace("|", " "))

    clients = []
    for index, line in enumerate(lines):
        match = service_re.search(line)
        if not match or match.group(3) != "IOUSBHostDevice":
            continue
        location_match = re.search(r"@([0-9a-fA-F]{8})\s*$", match.group(2))
        if not location_match or int(location_match.group(1), 16) != target:
            continue
        device_indent = tree_indent(match.group(1))
        for child_index in range(index + 1, len(lines)):
            child = service_re.search(lines[child_index])
            if not child:
                continue
            child_indent = tree_indent(child.group(1))
            if child_indent <= device_indent:
                break
            if child.group(3) != "AppleUSBHostDeviceUserClient":
                continue
            creator = None
            for property_index in range(child_index + 1, len(lines)):
                prop_line = service_re.search(lines[property_index])
                if prop_line and tree_indent(prop_line.group(1)) <= child_indent:
                    break
                prop_match = re.search(r'"IOUserClientCreator"\s*=\s*"([^"]+)"',
                                       lines[property_index])
                if prop_match:
                    creator = prop_match.group(1)
                    break
            clients.append({
                "service": child.group(2),
                "creator": creator,
            })
    return clients


def is_userhci_location(value):
    """UserHCI virtual ports use a 64-bit location with an FFFFFFFF prefix."""
    try:
        parsed = int(str(value), 0) if isinstance(value, str) else int(value)
    except (TypeError, ValueError):
        return False
    return parsed >> 32 == 0xFFFFFFFF


def same_usb_location(left, right):
    """Compare USB LocationIDs, ignoring UserHCI's synthetic high 32 bits."""
    try:
        left_value = int(str(left), 0) & 0xFFFFFFFF
        right_value = int(str(right), 0) & 0xFFFFFFFF
    except (TypeError, ValueError):
        return False
    return left_value == right_value


def select_virtual_interface_scan_results(rows, virtual_location_id):
    """Keep only scan rows attributable to the virtual USB LocationID."""
    if not virtual_location_id:
        return []
    return [row for row in rows
            if same_usb_location(row.get("location_id"), virtual_location_id)]


def select_usb_identity_node(devices, vendor, product, prefer_virtual=True):
    """Select only a node whose LocationID proves the requested bus kind."""
    identity = f"{vendor:04x}:{product:04x}"
    matches = [item for item in devices
               if str(item.get("id", "")).lower() == identity]
    virtual = [item for item in matches if is_userhci_location(item.get("location_id"))]
    physical = [item for item in matches
                if item.get("location_id") is not None
                and not is_userhci_location(item.get("location_id"))]
    if prefer_virtual and virtual:
        return virtual[0]
    if not prefer_virtual and physical:
        return physical[0]
    return {}


def select_usb_interface_row(rows, vendor, product, prefer_virtual=True):
    matches = [row for row in rows
               if row.get("vendor_id") == vendor and row.get("product_id") == product]
    if prefer_virtual:
        virtual = [row for row in matches if is_userhci_location(row.get("location_id"))]
        if virtual:
            return virtual[0]
    elif matches:
        physical = [row for row in matches
                    if row.get("location_id") is not None
                    and not is_userhci_location(row.get("location_id"))]
        if physical:
            return physical[0]
    return None


def interface_zero_alt_zero_layout(rows, vendor, product, prefer_virtual=True):
    """Return the standard HCI interface-0/alt-0 shape for one USB identity."""
    candidates = [row for row in rows
                  if row.get("interface_number") == 0
                  and row.get("alternate_setting") == 0]
    selected = select_usb_interface_row(candidates, vendor, product, prefer_virtual)
    if selected is None:
        return None
    return {
        key: row.get(key)
        for key in ("interface_class", "interface_subclass", "interface_protocol", "endpoint_count")
        for row in (selected,)
    }


def interface_layouts(rows, vendor, product, prefer_virtual=True):
    """Return every interface/alternate-setting shape for one USB node."""
    matches = [row for row in rows
               if row.get("vendor_id") == vendor and row.get("product_id") == product]
    selected = [row for row in matches
                if row.get("location_id") is not None
                and is_userhci_location(row.get("location_id")) == prefer_virtual]
    if not selected:
        return []
    keys = ("interface_number", "alternate_setting", "interface_class",
            "interface_subclass", "interface_protocol", "endpoint_count", "configuration")
    return sorted(
        [{key: row.get(key) for key in keys} for row in selected],
        key=lambda row: (row.get("interface_number", -1), row.get("alternate_setting", -1)),
    )


def location_id_hex(rows, vendor, product, prefer_virtual=True):
    """Preserve and format a selected USB location, distinguishing same-ID nodes."""
    row = select_usb_interface_row(rows, vendor, product, prefer_virtual)
    if not row or row.get("location_id") is None:
        return None
    try:
        return f"0x{int(str(row['location_id']), 0):016X}"
    except ValueError:
        return None


def firmware_configuration_lines_for_location(usbhost_log, location_id):
    """Return Intel firmware matches for one USB node, not the whole host."""
    if not location_id:
        return []
    try:
        low_location = int(str(location_id), 0) & 0xFFFFFFFF
    except ValueError:
        return []
    marker = re.compile(
        # IOUSBHostDevice's log label can be either the class name or the
        # USB product name followed by @LocationID. Match the location token
        # itself so named devices are attributed just like unnamed ones.
        rf"@(?:0x)?{low_location:08x}:.*"
        r"IntelBluetoothFirmware selected configuration",
        re.I,
    )
    return [line for line in usbhost_log.splitlines() if marker.search(line)]


def usb_reenumerate_statuses(daemon_log):
    """Decode the status returned by bluetoothd's USBDeviceReEnumerate log."""
    known_codes = {"0xe00002c0": "kIOReturnNoDevice"}
    statuses = []
    for line in daemon_log.splitlines():
        match = re.search(
            r"USBDeviceReEnumerate\(\) returned (0x[0-9a-fA-F]+)", line,
        )
        if match:
            code = match.group(1).lower()
            statuses.append({
                "code": code,
                "symbol": known_codes.get(code, "unknown-IOReturn"),
                "log_line": line.strip()[:500],
            })
    return statuses


def bluetoothd_supported_list_events(daemon_log):
    """Keep the explicit USB controller-list decisions from bm3_usb logs."""
    markers = ("in BAM supported list", "Not in supported list")
    return [
        line.strip()[:500]
        for line in daemon_log.splitlines()
        if any(marker in line for marker in markers)
    ]


def parse_hci_command_timeline(wire_log):
    """Return time-stamped command packets seen by the emulated USB device."""
    rows = []
    pattern = re.compile(
        r"^(\d{4}/\d\d/\d\d \d\d:\d\d:\d\d\.\d+) "
        r"HCI COMMAND RX opcode=0x([0-9a-fA-F]{4}) len=(\d+) packet=([0-9a-fA-F ]+)$",
        re.M,
    )
    for match in pattern.finditer(wire_log):
        rows.append({
            "timestamp": match.group(1),
            "opcode": f"0x{match.group(2).upper()}",
            "parameter_length": int(match.group(3)),
            "packet": match.group(4).strip(),
            "transport_record": "USB/IP device-side observation; sender process is not encoded",
        })
    return rows


def parse_intel_init_exchange_progress(wire_log):
    """Report device-side command and completion evidence for Intel init gates."""
    focus = (0x0C6D, 0x2060, 0x202F, 0x0C5B, 0x0C5A)
    commands = {opcode: [] for opcode in focus}
    completions = {opcode: [] for opcode in focus}
    command_pattern = re.compile(
        r"^(\d{4}/\d\d/\d\d \d\d:\d\d:\d\d\.\d+) "
        r"HCI COMMAND RX opcode=0x([0-9a-fA-F]{4}) len=(\d+) packet=([0-9a-fA-F ]+)$",
        re.M,
    )
    for match in command_pattern.finditer(wire_log):
        opcode = int(match.group(2), 16)
        if opcode in commands:
            commands[opcode].append({
                "timestamp": match.group(1),
                "parameter_length": int(match.group(3)),
                "packet": match.group(4).strip(),
            })

    tx_pattern = re.compile(
        r"^(\d{4}/\d\d/\d\d \d\d:\d\d:\d\d\.\d+) "
        r"HCI TX type=0x04 endpoint=0x[0-9a-fA-F]{2}[^\n]*?"
        r"packet=([0-9a-fA-F ]+)$",
        re.M,
    )
    for match in tx_pattern.finditer(wire_log):
        try:
            packet = bytes.fromhex(match.group(2))
        except ValueError:
            continue
        if len(packet) < 6 or packet[0] != 0x0E or packet[1] != len(packet) - 2:
            continue
        opcode = int.from_bytes(packet[3:5], "little")
        if opcode not in completions or opcode not in commands:
            continue
        completions[opcode].append({
            "timestamp": match.group(1),
            "status": packet[5],
            "event": packet.hex(" ").upper(),
        })

    result = {}
    for opcode in focus:
        result[f"0x{opcode:04X}"] = {
            "command_count": len(commands[opcode]),
            "commands": commands[opcode],
            "command_complete_count": len(completions[opcode]),
            "command_completes": completions[opcode],
            "all_completions_successful": (
                all(row["status"] == 0 for row in completions[opcode])
                if commands[opcode] and len(completions[opcode]) == len(commands[opcode])
                else None
            ),
            "evidence_scope": "USB/IP device-side emulator trace; does not identify the host process",
        }
    return result


def parse_hci_supported_command_observations(wire_log):
    """Capture focused supported-command bits that gate host initialization."""
    pattern = re.compile(
        r"HCI SUPPORTED COMMANDS TX set_event_mask=(true|false) "
        r"set_event_mask_page2=(true|false) le_set_event_mask=(true|false) "
        r"write_simple_pairing_mode=(true|false) write_le_host_support=(true|false) "
        r"le_read_maximum_data_length=(true|false) le_read_buffer_size_v2=(true|false) "
        r"read_erroneous_data_reporting=(true|false) write_erroneous_data_reporting=(true|false)"
    )
    matches = pattern.findall(wire_log)
    return {
        "response_count": len(matches),
        "set_event_mask": matches[-1][0] == "true" if matches else None,
        "set_event_mask_page2": matches[-1][1] == "true" if matches else None,
        "le_set_event_mask": matches[-1][2] == "true" if matches else None,
        "write_simple_pairing_mode": matches[-1][3] == "true" if matches else None,
        "write_le_host_support": matches[-1][4] == "true" if matches else None,
        "le_read_maximum_data_length": matches[-1][5] == "true" if matches else None,
        "le_read_buffer_size_v2": matches[-1][6] == "true" if matches else None,
        "read_erroneous_data_reporting": matches[-1][7] == "true" if matches else None,
        "write_erroneous_data_reporting": matches[-1][8] == "true" if matches else None,
        "source": "emulator Read Local Supported Commands response; focused initialization capability bits only",
    }


def parse_configuration_descriptor(wire_log):
    """Decode the full configuration descriptor returned by the virtual USB device."""
    candidates = []
    pattern = re.compile(
        r"USB CONTROL DONE[^\n]*bRequest=0x06 value=0x0200[^\n]*"
        r"actual=(\d+)[^\n]*data=((?:[0-9A-Fa-f]{2}[ \t]*)*)"
    )
    for match in pattern.finditer(wire_log):
        try:
            data = bytes.fromhex(match.group(2))
        except ValueError:
            continue
        if len(data) >= 9 and data[1] == 0x02 and len(data) == int(match.group(1)):
            candidates.append(data)
    if not candidates:
        return None
    raw = max(candidates, key=len)
    total_length = int.from_bytes(raw[2:4], "little")
    interfaces, iads, descriptor_types = [], [], {}
    current_interface = None
    offset = 0
    malformed = []
    endpoint_types = {0: "control", 1: "isochronous", 2: "bulk", 3: "interrupt"}
    while offset < min(len(raw), total_length):
        if offset + 2 > len(raw):
            malformed.append(f"truncated descriptor header at {offset}")
            break
        length, dtype = raw[offset], raw[offset + 1]
        if length < 2 or offset + length > len(raw):
            malformed.append(f"invalid descriptor length={length} type=0x{dtype:02X} at {offset}")
            break
        payload = raw[offset:offset + length]
        descriptor_types[f"0x{dtype:02X}"] = descriptor_types.get(f"0x{dtype:02X}", 0) + 1
        if dtype == 0x04 and length >= 9:
            current_interface = {
                "number": payload[2], "alternate": payload[3],
                "declared_endpoint_count": payload[4],
                "class": payload[5], "subclass": payload[6],
                "protocol": payload[7], "endpoints": [],
            }
            interfaces.append(current_interface)
        elif dtype == 0x05 and length >= 7:
            endpoint = {
                "address": f"0x{payload[2]:02X}",
                "direction": "IN" if payload[2] & 0x80 else "OUT",
                "number": payload[2] & 0x0F,
                "transfer_type": endpoint_types[payload[3] & 0x03],
                "attributes": f"0x{payload[3]:02X}",
                "max_packet_size_raw": int.from_bytes(payload[4:6], "little"),
                "interval": payload[6],
            }
            endpoint["max_packet_size_bytes"] = endpoint["max_packet_size_raw"] & 0x07FF
            endpoint["w_max_packet_size_multiplier_bits"] = (
                (endpoint["max_packet_size_raw"] >> 11) & 0x03
            )
            if current_interface is None:
                malformed.append(f"endpoint descriptor outside interface at {offset}")
            else:
                current_interface["endpoints"].append(endpoint)
        elif dtype == 0x0B and length >= 8:
            iads.append({
                "first_interface": payload[2], "interface_count": payload[3],
                "class": payload[4], "subclass": payload[5], "protocol": payload[6],
            })
        offset += length
    for interface in interfaces:
        interface["observed_endpoint_count"] = len(interface["endpoints"])
        interface["endpoint_count_matches"] = (
            interface["declared_endpoint_count"] == len(interface["endpoints"])
        )
    return {
        "sha256": hashlib.sha256(raw).hexdigest(),
        "length_bytes": len(raw),
        "declared_total_length": total_length,
        "descriptor_length_matches_total": len(raw) == total_length,
        "configuration_value": raw[5], "interface_count": raw[4],
        "attributes": f"0x{raw[7]:02X}", "max_power_units_2ma": raw[8],
        "descriptor_type_counts": descriptor_types,
        "interfaces": interfaces, "iads": iads, "malformed": malformed,
    }


def parse_usb_product_string_descriptors(wire_log):
    """Report successful GET_DESCRIPTOR(String, iProduct) responses from USB/IP."""
    rows = []
    pattern = re.compile(
        r"USB CONTROL DONE[^\n]*bmRequestType=0x([0-9a-fA-F]{2}) "
        r"bRequest=0x([0-9a-fA-F]{2}) value=0x([0-9a-fA-F]{4}) "
        r"index=0x([0-9a-fA-F]{4})[^\n]*status=(-?\d+)[^\n]*actual=(\d+)"
        r"[^\n]*data=((?:[0-9A-Fa-f]{2}[ \t]*)*)"
    )
    for match in pattern.finditer(wire_log):
        request_type, request, value, langid = (
            int(match.group(i), 16) for i in (1, 2, 3, 4)
        )
        status = int(match.group(5))
        actual = int(match.group(6))
        # Standard device-to-host GET_DESCRIPTOR for string descriptor index 1.
        if request_type != 0x80 or request != 0x06 or value != 0x0301:
            continue
        try:
            raw = bytes.fromhex(match.group(7))
        except ValueError:
            raw = b""
        name = None
        valid = status == 0 and actual == len(raw) and len(raw) >= 2 and raw[1] == 0x03
        if valid:
            declared_length = raw[0]
            valid = declared_length >= 2 and declared_length <= len(raw) and declared_length % 2 == 0
            if valid:
                try:
                    name = raw[2:declared_length].decode("utf-16le").rstrip("\\x00")
                except UnicodeDecodeError:
                    valid = False
        rows.append({
            "language_id": f"0x{langid:04X}",
            "status": status,
            "actual_length": actual,
            "data_length": len(raw),
            "descriptor_valid": valid,
            "product_name": name,
        })
    names = [row["product_name"] for row in rows if row["descriptor_valid"]]
    target = "Bluetooth USB Host Controller"
    return {
        "usb_product_string_request_count": len(rows),
        "usb_product_string_success_count": sum(row["descriptor_valid"] for row in rows),
        "usb_product_string_names_returned": names,
        "usb_product_string_exact_internal_name_seen": target in names,
        "usb_product_string_responses": rows[:50],
    }


def captured_intel_configuration_sha256():
    """Load the locally captured configuration descriptor used as a control."""
    reference = captured_intel_usb_descriptor_reference()
    configuration = reference.get("configuration") if reference else None
    return hashlib.sha256(configuration).hexdigest() if configuration else None


def captured_intel_usb_descriptor_reference():
    """Return captured device/configuration/BOS bytes without inventing fields."""
    reference = TOOLS.parent / "docs/captures/intel-8087-0032-hci-reference-sanitized.json"
    try:
        value = json.loads(reference.read_text())
        descriptors = value["usb_descriptor_reference"]
        return {
            name: bytes.fromhex(descriptors[name]["bytes_hex"])
            for name in ("device", "configuration", "bos")
        }
    except (OSError, KeyError, ValueError, json.JSONDecodeError):
        return {}


def descriptor_byte_differences(expected, actual, limit=128):
    """List byte offsets that differ, including descriptor length differences."""
    if expected is None or actual is None:
        return []
    return [
        {
            "offset": offset,
            "expected": f"0x{expected[offset]:02X}" if offset < len(expected) else None,
            "actual": f"0x{actual[offset]:02X}" if offset < len(actual) else None,
        }
        for offset in range(max(len(expected), len(actual)))
        if offset >= len(expected) or offset >= len(actual) or expected[offset] != actual[offset]
    ][:limit]


def parse_usb_descriptor_transfers(wire_log, reference=None):
    """Decode complete standard GET_DESCRIPTOR responses and compare exact bytes."""
    reference = reference or captured_intel_usb_descriptor_reference()
    pattern = re.compile(
        r"USB CONTROL DONE[^\n]*bmRequestType=0x([0-9a-fA-F]{2}) "
        r"bRequest=0x([0-9a-fA-F]{2}) value=0x([0-9a-fA-F]{4}) "
        r"index=0x([0-9a-fA-F]{4})[^\n]*status=(-?\d+)[^\n]*actual=(\d+)"
        r"[^\n]*data=((?:[0-9A-Fa-f]{2}[ \t]*)*)"
    )
    grouped = {}
    for match in pattern.finditer(wire_log):
        request_type, request, value = (int(match.group(i), 16) for i in (1, 2, 3))
        if request_type != 0x80 or request != 0x06:
            continue
        descriptor_type, descriptor_index = value >> 8, value & 0xFF
        if descriptor_type not in (1, 2, 3, 0x0F):
            continue
        try:
            raw = bytes.fromhex(match.group(7))
        except ValueError:
            raw = b""
        status, actual_length = int(match.group(5)), int(match.group(6))
        # A response is complete only if the USB transfer succeeded, its byte
        # count agrees, and the descriptor's own declared size is satisfied.
        structurally_complete = len(raw) >= 2 and raw[1] == descriptor_type
        if structurally_complete:
            if descriptor_type == 2:
                structurally_complete = len(raw) >= 9 and int.from_bytes(raw[2:4], "little") == len(raw)
            elif descriptor_type == 0x0F:
                structurally_complete = len(raw) >= 5 and int.from_bytes(raw[2:4], "little") == len(raw)
            else:
                structurally_complete = raw[0] >= 2 and raw[0] == len(raw)
        key = (descriptor_type, descriptor_index)
        grouped.setdefault(key, []).append({
            "status": status,
            "actual_length": actual_length,
            "data_length": len(raw),
            "structurally_complete": structurally_complete,
            "bytes": raw,
        })

    result = []
    reference_by_type = {1: "device", 2: "configuration", 0x0F: "bos"}
    for (descriptor_type, descriptor_index), rows in sorted(grouped.items()):
        complete_rows = [row for row in rows if row["status"] == 0
                         and row["actual_length"] == row["data_length"]
                         and row["structurally_complete"]]
        actual = max(complete_rows, key=lambda row: len(row["bytes"]))["bytes"] if complete_rows else None
        ref_name = reference_by_type.get(descriptor_type)
        expected = reference.get(ref_name) if ref_name else None
        # Captured built-in string indices are all zero. Any returned string
        # has no matching reference transfer and is reported as an intentional
        # or unexplained addition, not compared against fabricated bytes.
        if descriptor_type == 3:
            comparison = "not-in-captured-reference"
            differences = []
        elif actual is None:
            comparison = "no-complete-successful-response"
            differences = []
        elif expected is None:
            comparison = "reference-unavailable"
            differences = []
        else:
            comparison = "exact-match" if actual == expected else "byte-difference"
            differences = descriptor_byte_differences(expected, actual)
        result.append({
            "descriptor_type": f"0x{descriptor_type:02X}",
            "descriptor_index": descriptor_index,
            "request_count": len(rows),
            "successful_complete_response_count": len(complete_rows),
            "actual_length": len(actual) if actual is not None else None,
            "reference_name": ref_name,
            "comparison": comparison,
            "actual_hex": actual.hex().upper() if actual is not None else None,
            "reference_hex": expected.hex().upper() if expected is not None else None,
            "byte_differences": differences,
            "responses": [{key: value for key, value in row.items() if key != "bytes"}
                          for row in rows[:20]],
        })
    return {
        "reference_identity": "8087:0032",
        "reference_source": "captured iMac20,1 descriptor bytes; cached descriptor snapshot, not a live transfer capture",
        "results": result,
    }


def driver_inventory_matches(folder, phase):
    """Extract only Bluetooth-related extension lines from read-only snapshots."""
    result = {}
    terms = ("bluetooth", "bluetool", "broadcom")
    for suffix in ("kmutil-showloaded", "systemextensions"):
        path = folder / f"{phase}.{suffix}.txt"
        if not path.is_file():
            result[suffix] = {"captured": False, "matches": []}
            continue
        lines = path.read_text(errors="replace").splitlines()
        matches = [line.strip() for line in lines
                   if any(term in line.lower() for term in terms)]
        result[suffix] = {"captured": True, "matches": matches[:100]}
    return result


def classify_bluetooth_stack_modifiers(inventory):
    """Flag known non-Apple Bluetooth kernel components as a test variable."""
    lines = inventory.get("kmutil-showloaded", {}).get("matches", [])
    third_party = [line for line in lines if any(term in line.lower() for term in (
        "bluetoolfixup", "intelbluetoothfirmware", "intelbtpatcher",
        "intelbluetoothfamily", "broadcombluetooth",
    ))]
    return {
        "third_party_or_patch_components_loaded": bool(third_party),
        "matching_loaded_components": third_party,
        "interpretation": (
            "host Bluetooth path is modified; compare results on an unmodified macOS host before attributing behavior to UserHCI or descriptors"
            if third_party else
            "no known third-party Bluetooth kernel component was found in the captured kmutil inventory"
        ),
    }


def probe_usb_interfaces(folder, phase, executable):
    """Record the legacy IOUSBLib view without opening/seizing an interface."""
    result = subprocess.run([str(executable)], capture_output=True, text=True,
                            check=False, timeout=15)
    (folder / f"{phase}.iousblib-probe.txt").write_text(
        f"exit={result.returncode}\nstdout:\n{result.stdout}\nstderr:\n{result.stderr}"
    )


def probe_exact_bluetooth_interface(folder, phase, executable, vendor, product):
    """Check only HCI pipes; keep SCO alternate changes out of adoption runs."""
    result = subprocess.run(
        [str(executable), "--vendor", hex(vendor), "--product", hex(product), "--exact-check"],
        capture_output=True, text=True, check=False, timeout=15,
    )
    (folder / f"{phase}.iousblib-exact-check.txt").write_text(
        f"exit={result.returncode}\nstdout:\n{result.stdout}\nstderr:\n{result.stderr}"
    )


def probe_sco_alternate_matrix(folder, phase, executable, vendor, product):
    """Intrusively select SCO alternates in a dedicated diagnostic case."""
    result = subprocess.run(
        [str(executable), "--vendor", hex(vendor), "--product", hex(product), "--sco-alt-matrix"],
        capture_output=True, text=True, check=False, timeout=30,
    )
    (folder / f"{phase}.iousblib-sco-alt-matrix.txt").write_text(
        f"exit={result.returncode}\nstdout:\n{result.stdout}\nstderr:\n{result.stderr}"
    )


def probe_bulk_serialization(folder, phase, executable, vendor, product,
                             init_command_matrix=False):
    """Select interface-0 alt 1 and probe HCI command/event traffic over bulk."""
    probe_flag = ("--hci-init-command-matrix" if init_command_matrix
                  else "--bulk-serialization-probe")
    result = subprocess.run(
        [str(executable), "--vendor", hex(vendor), "--product", hex(product), probe_flag],
        capture_output=True, text=True, check=False, timeout=30,
    )
    (folder / f"{phase}.iousblib-bulk-serialization.txt").write_text(
        f"exit={result.returncode}\nstdout:\n{result.stdout}\nstderr:\n{result.stderr}"
    )


def classify_hci_reset(attach_order, diagnostic_probe_ran, legacy_reset, bulk_reset):
    """Keep transport evidence distinct from evidence of daemon adoption."""
    observed = legacy_reset or bulk_reset
    from_probe = attach_order == "control" and diagnostic_probe_ran and bulk_reset
    if not observed:
        attribution = "no-hci-reset-observed"
    elif from_probe:
        attribution = "iousblib-diagnostic-probe"
    elif attach_order == "capture-first":
        attribution = "capture-first-system-traffic-unattributed; correlate ownership and bluetoothd logs"
    elif attach_order == "virtual-first":
        attribution = "unattributed; internal controller remains available"
    else:
        attribution = "unattributed-control-traffic"
    return observed, from_probe, bool(attach_order == "capture-first" and observed), attribution


def classify_controller_selection(daemon, virtual_scan_results):
    """Prefer explicit controller selection; interface scan results are not verdicts."""
    if "Use external Bluetooth USB Host Controller" in daemon:
        return "external-path-selected"
    if "Use internal Bluetooth USB Host Controller" in daemon:
        return "internal-path-selected"
    if virtual_scan_results and not any(
        row["interfaces_found"] for row in virtual_scan_results
    ):
        return "candidate-scan-returned-false-selection-unknown"
    if virtual_scan_results:
        return "candidate-scan-returned-true-selection-unknown"
    if "External Bluetooth dongle was not found" in daemon:
        return "no-virtual-candidate-observed-in-daemon-scan"
    return "selection-undetermined"


def classify_hci_reset_gate(configured, reset_observed, scan_results,
                            owned_by_bluetoothd, exclusive_owner,
                            exclusive_open_failures):
    """Describe the last proven stage without treating scan false as rejection."""
    if exclusive_owner and not re.search(r"\bbluetoothd\b", exclusive_owner, re.I):
        return "virtual-device-currently-owned-by-another-process"
    if reset_observed:
        return "hci-reset-reached-usbip-device"
    if not configured:
        return "usb-configuration-did-not-complete"
    if exclusive_open_failures and not scan_results:
        return "exclusive-open-conflict-observed; daemon-scan-not-observed-cause-unproven"
    if not scan_results:
        return "bluetoothd-did-not-log-virtual-candidate-scan"
    if not any(row.get("interfaces_found") for row in scan_results):
        return "interface-scan-false-selection-unknown"
    if not owned_by_bluetoothd:
        return "interface-scan-passed-but-bluetoothd-did-not-own-device"
    return "bluetoothd-owned-device-but-no-hci-reset-observed"


def classify_pre_hci_gate(configured, candidate_discovered, scan_observed,
                          scan_passed, virtual_open, bluetoothd_userclient,
                          hci_command_count):
    """Name the earliest proven attach stage and keep HCI downstream of discovery."""
    if hci_command_count:
        # A USB user-client entry only proves somebody opened the device. It
        # does not correlate the HCI bytes with bluetoothd (firmware loaders
        # and diagnostic probes can also issue them). Require a matching
        # BTDeviceOpen at the virtual LocationID before advancing this stage.
        if not virtual_open:
            return {
                "stage": "hci-traffic-observed-source-unattributed",
                "next_focus": "correlate BTDeviceOpen at the virtual LocationID and event timestamps before calling this a bluetoothd attach",
            }
        return {
            "stage": "virtual-btdeviceopen-and-hci-traffic-observed-source-check-needed",
            "next_focus": "confirm command timestamps fall after the matching open; then compare event bytes, credits, firmware and transport timing",
        }
    if virtual_open:
        return {
            "stage": "virtual-btdeviceopen-no-hci-observed",
            "next_focus": "match the open timestamp to interface claim, endpoint creation, pending event reads and firmware preflight",
        }
    if bluetoothd_userclient:
        return {
            "stage": "bluetoothd-usb-userclient-without-virtual-btdeviceopen",
            "next_focus": "correlate candidate scan and BTDeviceCreate/Configure lifecycle before investigating HCI payloads",
        }
    if scan_observed and scan_passed:
        return {
            "stage": "candidate-scan-passed-no-open",
            "next_focus": "controller selection policy, ownership and device-open result",
        }
    if scan_observed:
        return {
            "stage": "candidate-scan-returned-false-selection-unknown",
            "next_focus": "full descriptors, interface discovery and selection policy; false alone is not a verdict",
        }
    if candidate_discovered:
        return {
            "stage": "candidate-discovered-no-interface-scan",
            "next_focus": "USB interface matching and candidate evaluation before transport open",
        }
    if configured:
        return {
            "stage": "configured-no-bluetoothd-candidate-observed",
            "next_focus": "IORegistry provider ancestry, service publication, identity policy and discovery timing",
        }
    return {
        "stage": "usb-configuration-not-proven",
        "next_focus": "USB enumeration, descriptor responses and SET_CONFIGURATION sequencing",
    }


def sco_pipe_api_evidence(probe_text):
    """Summarize live SCO pipe queries without confusing descriptors with pipes."""
    if not probe_text:
        return {
            "status": "not-measured",
            "pipe_queries": [],
            "pipe_failures": [],
            "alternate_selections": [],
            "selection_succeeded_alternates": [],
            "active_pipe_queries_succeeded": False,
            "active_isochronous_pipe_properties_succeeded": False,
            "active_alternate_settings_with_pipes": [],
            "active_alternates_with_non_isochronous_pipes": [],
            "selected_alternates": [],
            "bluetooth_conformance_check_passed": False,
            "interpretation": "No live SCO IOUSBLib probe was recorded.",
        }

    queries = []
    for alt, pipe, status, description, direction, number, transfer_type, packet, interval in re.findall(
        r"exact-sco-alt=(\d+) pipe=(\d+) status=0x([0-9a-fA-F]{8}) \((.*)\) direction=(\d+) number=(\d+) type=(\d+) packet=(\d+) interval=(\d+)",
        probe_text,
    ):
        queries.append({
            "alternate_setting": int(alt),
            "pipe_ref": int(pipe),
            "ior_return": f"0x{status.lower()}",
            "description": description,
            "direction": int(direction),
            "endpoint_number": int(number),
            "transfer_type": int(transfer_type),
            "max_packet_size": int(packet),
            "interval": int(interval),
        })
    failures = [row for row in queries if row["ior_return"] != "0x00000000"]
    active_query_alts = sorted({row["alternate_setting"] for row in queries if row["alternate_setting"] > 0})
    active_failures = [row for row in failures if row["alternate_setting"] > 0]
    def active_alt_has_two_directions(alt):
        rows = [row for row in queries if row["alternate_setting"] == alt]
        good = [row for row in rows if row["ior_return"] == "0x00000000"]
        return (
            len(good) == 2
            and len({row["pipe_ref"] for row in good}) == 2
            and {row["direction"] for row in good} == {0, 1}
            and {row["endpoint_number"] for row in good} == {3}
            and all(row["max_packet_size"] > 0 for row in good)
        )
    successful_active_alts = [alt for alt in active_query_alts if active_alt_has_two_directions(alt)]
    active_queries_succeeded = bool(active_query_alts) and not active_failures and all(
        active_alt_has_two_directions(alt) for alt in active_query_alts
    )
    active_non_iso_alts = sorted({
        row["alternate_setting"] for row in queries
        if row["alternate_setting"] > 0 and row["ior_return"] == "0x00000000"
        and row["transfer_type"] != 1
    })
    active_iso_succeeded = active_queries_succeeded and not active_non_iso_alts and all(
        row["max_packet_size"] > 0 for row in queries
        if row["alternate_setting"] > 0 and row["ior_return"] == "0x00000000"
    )

    selections = []
    for alt, status, current, current_status, endpoints, endpoint_status, result in re.findall(
        r"exact-sco-alt=(\d+) select=0x([0-9a-fA-F]{8}) current=(\d+)\(0x([0-9a-fA-F]{8})\) endpoints=(\d+)\(0x([0-9a-fA-F]{8})\) result=(PASS|FAIL)",
        probe_text,
    ):
        selections.append({
            "alternate_setting": int(alt),
            "select_ior_return": f"0x{status.lower()}",
            "selected_alternate": int(current),
            "current_alternate_ior_return": f"0x{current_status.lower()}",
            "endpoint_count": int(endpoints),
            "endpoint_count_ior_return": f"0x{endpoint_status.lower()}",
            "bluetooth_conformance_result": result,
        })
    selected = [row["alternate_setting"] for row in selections if row["select_ior_return"] == "0x00000000"]
    conformance_passed = "exact-sco-check result=PASS" in probe_text
    if active_queries_succeeded and active_non_iso_alts:
        status = "active-pipes-present-but-not-isochronous"
        interpretation = (
            "The active alternate pipe references are readable, but at least one reports "
            "a non-isochronous transfer type. Pipe existence does not establish a valid SCO pipe."
        )
    elif active_queries_succeeded and any(row["alternate_setting"] == 0 for row in failures):
        status = "active-pipes-pass-alt0-pipe-not-recognized"
        interpretation = (
            "Both live pipe references were readable for every probed active SCO alternate. "
            "Only alternate 0 pipe refs were not recognized; its zero-bandwidth endpoints "
            "need not have active pipes."
        )
    elif active_iso_succeeded:
        status = "active-isochronous-pipe-properties-pass"
        interpretation = "Both active SCO pipe references were readable and report isochronous transfer type."
    elif active_failures and any(row["ior_return"] == "0xe0004061" for row in active_failures):
        status = "pipe-ref-not-recognized"
        interpretation = (
            "One or more probed active SCO alternate pipe refs are not recognized by IOUSBLib; "
            "compare this result with the physical controller before assigning cause."
        )
    elif active_failures:
        status = "active-pipe-query-failed"
        interpretation = "At least one active SCO alternate has a nonzero pipe-property IOReturn."
    elif any(row["ior_return"] == "0xe0004061" for row in failures):
        status = "pipe-ref-not-recognized"
        interpretation = (
            "One or more probed SCO alternate pipe refs are not recognized by IOUSBLib; "
            "compare this result with the physical controller before assigning cause."
        )
    elif conformance_passed:
        status = "pipe-properties-pass"
        interpretation = "Live SCO pipe properties were readable through IOUSBLib."
    elif "exact-sco-check open=0x" in probe_text:
        status = "probe-incomplete-or-other-failure"
        interpretation = "The SCO probe ran but did not establish readable pipe properties."
    else:
        status = "probe-output-unrecognized"
        interpretation = "Probe output was present but did not match a known result pattern."

    return {
        "status": status,
        "pipe_queries": queries,
        "pipe_failures": failures,
        "alternate_selections": selections,
        "selection_succeeded_alternates": selected,
        "active_pipe_queries_succeeded": active_queries_succeeded,
        "active_isochronous_pipe_properties_succeeded": active_iso_succeeded,
        "active_alternate_settings_with_pipes": successful_active_alts,
        "active_alternates_with_non_isochronous_pipes": active_non_iso_alts,
        "selected_alternates": selected,
        "bluetooth_conformance_check_passed": conformance_passed,
        "interpretation": interpretation,
    }


def hci_pipe_api_evidence(probe_text):
    """Summarize live interface-0 HCI pipes, separate from SCO pipe evidence."""
    if not probe_text:
        return {
            "status": "not-measured",
            "open_ior_return": None,
            "result": "not-measured",
            "pipes": [],
            "interpretation": "No live HCI interface IOUSBLib probe was recorded.",
        }

    open_match = re.search(r"exact-check open=0x([0-9a-fA-F]{8})", probe_text)
    result_match = re.search(r"exact-check result=(PASS|FAIL)", probe_text)
    pipes = []
    for pipe, status, description, direction, number, transfer_type, packet, interval in re.findall(
        r"exact-pipe pipe=(\d+) status=0x([0-9a-fA-F]{8}) \((.*)\) direction=(\d+) number=(\d+) type=(\d+) packet=(\d+) interval=(\d+)",
        probe_text,
    ):
        pipes.append({
            "pipe_ref": int(pipe),
            "ior_return": f"0x{status.lower()}",
            "description": description,
            "direction": int(direction),
            "endpoint_number": int(number),
            "transfer_type": int(transfer_type),
            "max_packet_size": int(packet),
            "interval": int(interval),
        })

    result = result_match.group(1).lower() if result_match else "not-reported"
    if result == "pass":
        status = "hci-pipes-pass"
        interpretation = "Interface 0 opened and its HCI pipe properties passed the probe."
    elif any(row["ior_return"] != "0x00000000" for row in pipes):
        status = "pipe-property-failure"
        interpretation = "One or more interface-0 HCI pipe property queries failed."
    elif open_match and int(open_match.group(1), 16) != 0:
        status = "interface-open-failure"
        interpretation = "The interface-0 HCI interface could not be opened."
    elif result == "fail":
        status = "hci-pipe-check-failed"
        interpretation = "The HCI pipe check failed its endpoint/type/size validation."
    else:
        status = "probe-incomplete"
        interpretation = "The HCI probe ran but did not report a final result."

    return {
        "status": status,
        "open_ior_return": f"0x{open_match.group(1).lower()}" if open_match else None,
        "result": result.upper() if result in ("pass", "fail") else result,
        "pipes": pipes,
        "interpretation": interpretation,
    }


def exclusive_blockers_at_location(details, location_id):
    if not location_id:
        return []
    try:
        wanted = int(str(location_id), 0) & 0xFFFFFFFF
    except ValueError:
        return []
    return [
        row for row in details
        if (int(str(row.get("location_id", "0")), 0) & 0xFFFFFFFF) == wanted
    ]


def summarize_nvram_line(key, output):
    """Keep only safe metadata; never persist a controller address or raw blob."""
    line = next((item for item in output.splitlines() if item.startswith(key + "\t")), "")
    if not line:
        return {"present": False}
    value = line.split("\t", 1)[1].strip()
    encoded = re.findall(r"%([0-9a-fA-F]{2})", value)
    if encoded:
        raw = bytes(int(byte, 16) for byte in encoded)
        result = {"present": True, "byte_count": len(raw)}
        if key == "bluetoothInternalControllerInfo":
            result["all_zero"] = not any(raw)
        elif key == "bluetoothExternalDongleFailed":
            result["hex"] = raw.hex()
        return result
    return {"present": True, "value": value}


def bluetoothd_external_selection_diagnostics(daemon_log, nvram_state):
    """Classify the pre-HCI external-controller gate using safe NVRAM metadata."""
    external_found = len(re.findall(
        r"Found external Bluetooth dongle", daemon_log, re.I,
    ))
    external_not_found = len(re.findall(
        r"External Bluetooth dongle was not found", daemon_log, re.I,
    ))
    vendor_product_retries = len(re.findall(
        r"Can't obtain vendorID and productID", daemon_log, re.I,
    ))
    internal_info_missing = len(re.findall(
        r"Internal controller info missing|HasInternalControllerAddr.*(?:missing|false)",
        daemon_log, re.I,
    ))

    internal_info = nvram_state.get("bluetoothInternalControllerInfo", {})
    failed_flag = nvram_state.get("bluetoothExternalDongleFailed", {})
    switch = nvram_state.get("bluetoothHostControllerSwitchBehavior", {})
    reference_nvram_profile = (
        internal_info.get("present") is True
        and internal_info.get("byte_count") == 14
        and internal_info.get("all_zero") is True
        and failed_flag.get("present") is True
        and failed_flag.get("byte_count") == 1
        and failed_flag.get("hex", "").lower() == "00"
    )

    if external_found:
        outcome = "external-controller-recognized"
    elif vendor_product_retries:
        outcome = "bm3-usb-vendor-product-retry-loop"
    elif external_not_found and reference_nvram_profile:
        outcome = "reference-nvram-profile-present-but-external-candidate-not-recognized"
    elif external_not_found:
        outcome = "external-candidate-not-found-reference-nvram-profile-incomplete-or-unreadable"
    else:
        outcome = "no-explicit-external-selection-result-in-log"

    return {
        "external_found_markers": external_found,
        "external_not_found_markers": external_not_found,
        "vendor_product_retry_markers": vendor_product_retries,
        "internal_controller_info_missing_markers": internal_info_missing,
        "reported_openintel_nvram_profile_matches": reference_nvram_profile,
        "switch_behavior_always": switch.get("value") == "always",
        "outcome": outcome,
        "interpretation_scope": "selection-stage evidence only; does not establish USB transport or HCI success",
    }


def read_bluetooth_nvram_state():
    """Read Bluetooth switch flags while avoiding storage of private address bytes."""
    state = {}
    for key in (
        "bluetoothInternalControllerInfo",
        "bluetoothExternalDongleFailed",
        "bluetoothHostControllerSwitchBehavior",
    ):
        try:
            result = subprocess.run(
                ["/usr/sbin/nvram", key], capture_output=True, text=True,
                check=False, timeout=3,
            )
            state[key] = summarize_nvram_line(key, result.stdout)
            if result.returncode != 0 and not state[key]["present"]:
                state[key]["readable"] = False
        except (OSError, subprocess.TimeoutExpired):
            state[key] = {"present": False, "readable": False}
    return state


def collect_exclusive_open_details(lines):
    """Record both the rejected opener and existing exclusive owner."""
    details = []
    pattern = re.compile(
        r"failed to open (?P<device>[^@\n]+)@(?P<location>[0-9a-f]+):.*?"
        r"exclusive access by pid (?P<pid>\d+), (?P<owner>[^\s]+)", re.I,
    )
    for line in lines:
        match = pattern.search(line)
        if not match:
            continue
        row = {
            "device": match.group("device").strip(),
            "location_id": "0x" + match.group("location").lower(),
            "pid": int(match.group("pid")),
            "kernel_process_name": match.group("owner"),
            "requesting_process_name": None,
            "live_process_name": None,
        }
        requester = re.search(
            r"\]\s+(?:\([^)]*\)\s+)?(?P<process>[^:@]+?)(?:@\([^)]*\))?: "
            r"AppleUSBHostUserClient::openGated:",
            line,
        )
        if requester:
            row["requesting_process_name"] = requester.group("process")
        try:
            process = subprocess.run(
                ["/bin/ps", "-p", str(row["pid"]), "-o", "comm="],
                capture_output=True, text=True, check=False, timeout=2,
            )
            if process.returncode == 0 and process.stdout.strip():
                row["live_process_name"] = process.stdout.strip()
        except (OSError, subprocess.TimeoutExpired):
            pass
        details.append(row)
    return details


def collect_persisted_logs(folder, start, end):
    """Fetch complete saved Unified Log windows; live log stream can drop rows."""
    start_text = start.astimezone().strftime("%Y-%m-%d %H:%M:%S")
    end_text = end.astimezone().strftime("%Y-%m-%d %H:%M:%S")
    for name, predicate in (("bluetoothd", BLUETOOTHD_LOG_PREDICATE),
                            ("bluetooth-subsystem", BLUETOOTH_SUBSYSTEM_LOG_PREDICATE),
                            ("bluetooth-services", BLUETOOTH_SERVICE_LOG_PREDICATE),
                            ("attach-environment", ATTACH_ENVIRONMENT_LOG_PREDICATE),
                            ("usbhost", USBHOST_LOG_PREDICATE),
                            ("bluetooth-firmware", FIRMWARE_LOG_PREDICATE)):
        try:
            result = subprocess.run(
                ["/usr/bin/log", "show", "--style", "compact", "--start", start_text,
                 "--end", end_text, "--info", "--debug", "--predicate", predicate],
                capture_output=True, text=True, timeout=45,
            )
        except (OSError, subprocess.SubprocessError) as exc:
            (folder / f"{name}-persisted.err").write_text(str(exc) + "\n")
            continue
        (folder / f"{name}-persisted.log").write_text(result.stdout)
        if result.returncode != 0:
            (folder / f"{name}-persisted.err").write_text(result.stderr)


def wait_for(path, needle, proc, seconds):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        if needle in path.read_text(errors="replace"):
            return True
        if proc.poll() is not None:
            break
        time.sleep(0.1)
    return False


def wait_for_capture_handoff(folder, proc, seconds):
    """Confirm bluetoothd lost exclusive ownership while the USB device remains."""
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        if proc.poll() is not None:
            break
        try:
            report = subprocess.run(
                [sys.executable, str(REPORT), "--fast"], capture_output=True,
                text=True, timeout=4, check=True,
            )
            data = json.loads(report.stdout)
            intel = next((device for device in data["usb_bluetooth_class_devices"]
                          if device["id"] == "8087:0032"), None)
            if intel and not intel["bluetoothd_exclusive_owner"]:
                with (folder / "capture-handoff.json").open("w") as out:
                    json.dump({"intel_present": True, "bluetoothd_exclusive_owner": False,
                               "observed_at": time.strftime("%Y-%m-%dT%H:%M:%S%z")}, out, indent=2)
                return True
        except (subprocess.SubprocessError, ValueError, KeyError, json.JSONDecodeError):
            pass
        time.sleep(0.5)
    return False


def record_capture_release(folder):
    """Record the helper's confirmed physical-device release boundary."""
    handoff_path = folder / "capture-handoff.json"
    capture_log_path = folder / "capture.log"
    if not handoff_path.is_file() or not capture_log_path.is_file():
        return
    try:
        handoff = json.loads(handoff_path.read_text())
        capture_log = capture_log_path.read_text(errors="replace")
    except (OSError, ValueError, json.JSONDecodeError):
        return
    handoff["release_observed"] = "Capture released." in capture_log
    if handoff["release_observed"]:
        handoff["released_at"] = datetime.now().astimezone().isoformat(timespec="seconds")
    handoff_path.write_text(json.dumps(handoff, indent=2) + "\n")


def coreaudio_default_bluetooth_output_matches(inventory_text, output_name):
    """Return true only when System Profiler confirms this Bluetooth output is default."""
    try:
        inventory = json.loads(inventory_text)
    except (TypeError, ValueError, json.JSONDecodeError):
        return False
    sections = inventory.get("SPAudioDataType", []) if isinstance(inventory, dict) else []
    for section in sections:
        if not isinstance(section, dict):
            continue
        for device in section.get("_items", []):
            if not isinstance(device, dict):
                continue
            if (device.get("_name") == output_name and
                    device.get("coreaudio_default_audio_output_device") == "spaudio_yes" and
                    device.get("coreaudio_device_transport") == "coreaudio_device_type_bluetooth" and
                    device.get("coreaudio_device_output")):
                return True
    return False


def run_a2dp_playback_probe(folder, server_log, output_name, capture_proc):
    """Play a quiet tone only after the exact virtual Bluetooth output is verified."""
    result = {
        "requested": True,
        "output_name": output_name,
        "selection_marker_seen": False,
        "coreaudio_default_output_verified": False,
        "playback_gate": None,
        "played": False,
        "afplay_exit_status": None,
        "media_start_signal_seen": False,
        "media_rtp_sbc_packets": 0,
    }
    deadline = time.monotonic() + 35
    next_audio_inventory_at = time.monotonic() + 3
    marker = f"COREAUDIO selected output={output_name}"
    while time.monotonic() < deadline:
        if capture_proc is not None and capture_proc.poll() is not None:
            result["error"] = "physical-controller capture ended before output selection"
            break
        try:
            text = server_log.read_text(errors="replace") if server_log.is_file() else ""
        except OSError as exc:
            text = ""
            result["log_read_error"] = str(exc)
        if marker in text:
            result["selection_marker_seen"] = True
            result["playback_gate"] = "native-selection-marker"
            break
        if time.monotonic() >= next_audio_inventory_at:
            next_audio_inventory_at = time.monotonic() + 4
            try:
                inventory = subprocess.run(
                    ["/usr/sbin/system_profiler", "SPAudioDataType", "-json", "-timeout", "6"],
                    capture_output=True, text=True, timeout=8, check=False,
                )
                inventory_path = folder / "a2dp-coreaudio-inventory.json"
                inventory_path.write_text(inventory.stdout or "{}\n")
                if inventory.returncode != 0:
                    (folder / "a2dp-coreaudio-inventory.err").write_text(
                        f"system_profiler exit status {inventory.returncode}\n{inventory.stderr}"
                    )
                else:
                    (folder / "a2dp-coreaudio-inventory.err").unlink(missing_ok=True)
                if coreaudio_default_bluetooth_output_matches(inventory.stdout, output_name):
                    result["coreaudio_default_output_verified"] = True
                    result["playback_gate"] = "system-profiler-default-bluetooth-output"
                    break
            except (OSError, subprocess.TimeoutExpired) as exc:
                result["coreaudio_inventory_error"] = f"{type(exc).__name__}: {exc}"
        time.sleep(0.25)

    if result["playback_gate"]:
        wav_path = folder / "a2dp-playback-probe.wav"
        sample_rate = 44100
        frame_count = sample_rate * 3
        with wave.open(str(wav_path), "wb") as audio:
            audio.setnchannels(2)
            audio.setsampwidth(2)
            audio.setframerate(sample_rate)
            frames = bytearray()
            for frame in range(frame_count):
                # Quiet 440 Hz tone; capped at roughly -20 dBFS.
                sample = int(32767 * 0.10 * math.sin(2 * math.pi * 440 * frame / sample_rate))
                frames.extend(struct.pack("<hh", sample, sample))
            audio.writeframes(frames)
        result["wav"] = str(wav_path)
        result["started_at"] = datetime.now().astimezone().isoformat(timespec="milliseconds")
        try:
            playback = subprocess.run(
                ["/usr/bin/afplay", "-v", "0.15", str(wav_path)],
                capture_output=True, text=True, timeout=10, check=False,
            )
            result["afplay_exit_status"] = playback.returncode
            result["played"] = playback.returncode == 0
            (folder / "a2dp-playback-probe.log").write_text(
                f"exit_status={playback.returncode}\nstdout:\n{playback.stdout}\nstderr:\n{playback.stderr}"
            )
        except (OSError, subprocess.TimeoutExpired) as exc:
            result["error"] = str(exc)
        result["finished_at"] = datetime.now().astimezone().isoformat(timespec="milliseconds")
    else:
        result.setdefault(
            "error",
            "neither the native output-selection marker nor a matching default Bluetooth output was observed within 35 seconds",
        )

    try:
        text = server_log.read_text(errors="replace") if server_log.is_file() else ""
    except OSError:
        text = ""
    result["media_start_signal_seen"] = bool(re.search(
        r"AVDTP\[[^\]]+\] command signal=0x07\b", text, re.IGNORECASE,
    ))
    result["media_rtp_sbc_packets"] = len(re.findall(
        r"AVDTP\[[^\]]+\].*(?:RTP|media packet|SBC frame)", text, re.IGNORECASE,
    ))
    # AVDTP writes captures beneath Cable-N, where N is the configured audio
    # accessory index. Search the real output tree instead of checking its root.
    media_captures = sorted((folder / "server-output").glob("Cable-*/**/a2dp-media.rtp-sbc"))
    media_capture_bytes = sum(path.stat().st_size for path in media_captures if path.is_file())
    result["media_capture_files"] = [str(path) for path in media_captures]
    result["media_capture_file"] = str(media_captures[0]) if len(media_captures) == 1 else None
    result["media_capture_bytes_at_probe_end"] = media_capture_bytes
    decoded_captures = sorted((folder / "server-output").glob("Cable-*/**/a2dp-decoded-*.wav"))
    result["decoded_pcm_files"] = [str(path) for path in decoded_captures]
    result["decoded_pcm"] = [wav_audio_metrics(path) for path in decoded_captures]
    return result


def wav_audio_metrics(path):
    """Summarize decoded A2DP PCM without storing or printing audio samples."""
    try:
        with wave.open(str(path), "rb") as audio:
            channels = audio.getnchannels()
            rate = audio.getframerate()
            frames = audio.getnframes()
            raw = audio.readframes(frames)
        sample_count = len(raw) // 2
        if channels not in (1, 2) or sample_count == 0:
            return {"file": str(path), "error": "empty or unsupported PCM format"}
        samples = struct.unpack("<%dh" % sample_count, raw[:sample_count * 2])
        mono = [samples[i] if channels == 1 else (samples[i] + samples[i + 1]) / 2.0
                for i in range(0, sample_count, channels)]
        rms = math.sqrt(sum(sample * sample for sample in mono) / len(mono))
        peak = max(abs(sample) for sample in samples)
        clipped = sum(1 for sample in samples if abs(sample) >= 32760)
        silence = sum(1 for sample in mono if abs(sample) <= 32)
        channel_rms = [math.sqrt(sum(sample * sample for sample in samples[ch::channels]) /
                                 max(1, len(samples[ch::channels]))) for ch in range(channels)]
        # Analyze a one-second middle window so a short generated tone is not
        # diluted by the silent pre-roll or the post-playback tail.
        window_size = min(rate, len(mono))
        start = max(0, (len(mono) - window_size) // 2)
        window = mono[start:start + window_size]
        bin_index = round(440 * len(window) / rate) if rate else 0
        omega = 2 * math.pi * bin_index / len(window) if window else 0
        coefficient = 2 * math.cos(omega)
        q1 = q2 = 0.0
        for sample in window:
            q0 = sample + coefficient * q1 - q2
            q2, q1 = q1, q0
        power = max(0.0, q1 * q1 + q2 * q2 - coefficient * q1 * q2)
        tone_rms = math.sqrt(2 * power) / len(window) if window else 0.0
        residual_rms = math.sqrt(max(0.0, rms * rms - tone_rms * tone_rms))
        tone_residual_db = 20 * math.log10(tone_rms / residual_rms) if tone_rms > 0 and residual_rms > 0 else None
        return {"file": str(path), "frames": frames, "rate": rate, "channels": channels,
                "duration_seconds": round(frames / rate, 3) if rate else 0,
                "rms": round(rms, 2), "tone_440_rms": round(tone_rms, 2),
                "rms_dbfs": round(20 * math.log10(rms / 32768), 2) if rms > 0 else None,
                "peak": peak, "peak_dbfs": round(20 * math.log10(peak / 32768), 2) if peak > 0 else None,
                "clipped_samples": clipped, "clipped_percent": round(100 * clipped / sample_count, 5),
                "near_silence_percent": round(100 * silence / len(mono), 3),
                "channel_rms": [round(x, 2) for x in channel_rms],
                "stereo_rms_imbalance_db": round(20 * math.log10(channel_rms[0] / channel_rms[1]), 2)
                    if channels == 2 and channel_rms[0] > 0 and channel_rms[1] > 0 else None,
                "tone_440_fraction": round(tone_rms / rms, 3) if rms else 0.0,
                "tone_440_to_residual_db": round(tone_residual_db, 2) if tone_residual_db is not None else None}
    except (OSError, EOFError, ValueError, wave.Error, struct.error) as exc:
        return {"file": str(path), "error": str(exc)}


def run_case(name, row, client, server, keychain=None, quick=False,
             observe_seconds=0.0, observe_interval=1.0,
             restart_bluetoothd_after_capture=False,
             restart_bluetoothd_twice_after_capture=False,
             probe_sco_alternates=False, run_bulk_probe=False,
             run_hci_init_matrix=False, server_overrides=None,
             skip_interface_probes=False, configure_before_snapshot=False,
             unconfigure_internal_during_capture=False,
             probe_a2dp_playback=False):
    profile, speed, _, order, config, settle, broadcom = row
    sco_as_bulk = bool((server_overrides or {}).get("sco_endpoints_as_bulk"))
    target_vendor, target_product = usb_identity_for_profile(profile, broadcom)
    if restart_bluetoothd_after_capture and order != "capture-first":
        raise ValueError("bluetoothd restart test requires attach_order=capture-first")
    WORK.mkdir(parents=True, exist_ok=True)
    folder = Path(tempfile.mkdtemp(prefix=name + ".", dir=WORK))
    print(f"Logs: {folder}", flush=True)
    bluetooth_nvram_state = read_bluetooth_nvram_state()
    (folder / "bluetooth-nvram-state.json").write_text(
        json.dumps(bluetooth_nvram_state, indent=2, sort_keys=True) + "\n"
    )
    probe_source = TOOLS / "Probe-USB-Bluetooth-Interface.m"
    probe_binary = folder / "probe-usb-bt-interface"
    subprocess.run([
        "/usr/bin/xcrun", "clang", "-Wall", "-Wextra", "-Werror",
        "-framework", "IOKit", "-framework", "CoreFoundation",
        str(probe_source), "-o", str(probe_binary),
    ], check=True)
    verify = ["/usr/bin/codesign", "--verify", "--strict"]
    if keychain:
        verify.extend(["--keychain", str(keychain)])
    verify.append(str(client))
    subprocess.run(verify, check=True)
    if order != "control":
        sudo = subprocess.run(["/usr/bin/sudo", "-v"], capture_output=True, text=True)
        if sudo.returncode != 0:
            raise RuntimeError("Capture needs an interactive Terminal session; run this command from Terminal so sudo can authenticate.")
        helper_source = TOOLS / "Test-Intel-Bluetooth-Capture.m"
        if not HELPER.is_file() or helper_source.stat().st_mtime > HELPER.stat().st_mtime:
            subprocess.run([
                "/usr/bin/xcrun", "clang", "-fobjc-arc", "-Wall", "-Wextra", "-Werror",
                "-framework", "Foundation", "-framework", "IOUSBHost", "-framework", "IOKit",
                str(helper_source), "-o", str(HELPER),
            ], check=True)
    env = dict(os.environ, VCOM_USBIP_TRACE_CI="1")
    env.pop("VCOM_USBIP_EXPERIMENTAL_PERIODIC_FRAMES", None)
    fcfe_return_parameters = (server_overrides or {}).get("fcfe_return_parameters")
    if fcfe_return_parameters:
        # Scope the selected candidate to this server child only. The profile,
        # descriptors and parent environment stay fixed for the next matrix case.
        env["VCOM_BROADCOM_FCFE_RET_HEX"] = fcfe_return_parameters
    if profile in ("internal-connector", "intel-clone-internal-connector"):
        env["VCOM_USBIP_INTERNAL_CONNECTOR"] = "1"
    else:
        env.pop("VCOM_USBIP_INTERNAL_CONNECTOR", None)
    children = {}
    removal_event_seen = None
    case_started = datetime.now().astimezone()
    configured_early = False

    def spawn(key, command):
        logfile = folder / f"{key}.log"
        with logfile.open("w") as out:
            proc = subprocess.Popen(
                command,
                stdin=subprocess.PIPE if key == "attach" else None,
                stdout=out,
                stderr=subprocess.STDOUT,
                env=env,
            )
        children[key] = proc
        return proc, logfile

    def stop(key, sig=signal.SIGTERM):
        proc = children.pop(key, None)
        if not proc:
            return
        if proc.poll() is None:
            if key == "attach" and proc.stdin:
                # Avoid delivering SIGINT/SIGTERM while IOUSBHost's asynchronous
                # Objective-C callback is executing on its private queue. The
                # Go signal trampoline cannot safely unwind that C callback on
                # all macOS releases; use the client's in-band shutdown path.
                try:
                    proc.stdin.write(b"shutdown\n")
                    proc.stdin.flush()
                except BrokenPipeError:
                    pass
                finally:
                    proc.stdin.close()
            else:
                proc.send_signal(sig)
        # A USB/IP client shutting down IOUSBHostControllerInterface must wait
        # for UserHCI's asynchronous EndpointPause/EndpointDestroy/DeviceDestroy
        # sequence. The old 12-second generic child timeout killed it during
        # that drain, which made the kernel report failed endpointDestroy and
        # an unrecoverable UserHCI exception. Give the attached client enough
        # time to complete its own graceful teardown before considering SIGKILL.
        # The laptop's UserHCI drain took ~46 seconds from shutdown request to
        # controller stop. A 45-second deadline killed the client just before
        # its own teardown completed and left the follow-up ioreg snapshot
        # blocked. Leave a wider window for orderly DeviceDestroy/controller
        # shutdown before using the existing forced cleanup fallback.
        timeout = 75 if key == "attach" else 12
        try:
            proc.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            # The capture helper releases its device itself. Avoid killing it hard.
            if key == "capture":
                print("Capture cleanup has not completed.", file=sys.stderr)
            else:
                if key == "attach":
                    print(f"USB/IP client did not finish graceful UserHCI teardown within {timeout} seconds; forcing process cleanup.", file=sys.stderr)
                proc.kill()
                proc.wait()

    def attach():
        return spawn("attach", [str(client), "--server", MATRIX_ADDRESS, "--attach", "1-1",
                                 "--shutdown-on-stdin"])[0]

    try:
        spawn("bluetoothd", ["/usr/bin/log", "stream", "--style", "compact", "--level",
                             "debug", "--predicate",
                             BLUETOOTHD_LOG_PREDICATE])
        spawn("bluetooth-subsystem", ["/usr/bin/log", "stream", "--style", "compact", "--level",
                                       "debug", "--predicate",
                                       BLUETOOTH_SUBSYSTEM_LOG_PREDICATE])
        spawn("bluetooth-services", ["/usr/bin/log", "stream", "--style", "compact", "--level",
                                      "debug", "--predicate",
                                      BLUETOOTH_SERVICE_LOG_PREDICATE])
        spawn("attach-environment", ["/usr/bin/log", "stream", "--style", "compact", "--level",
                                      "debug", "--predicate",
                                      ATTACH_ENVIRONMENT_LOG_PREDICATE])
        spawn("usbhost", ["/usr/bin/log", "stream", "--style", "compact", "--level",
                           "debug", "--predicate",
                           '(senderImagePath CONTAINS[c] "AppleUSBUserHCI") OR '
                           '(senderImagePath CONTAINS[c] "IOUSBHostFamily") OR '
                           '(subsystem CONTAINS[c] "usbhost")'])
        spawn("bluetooth-firmware", ["/usr/bin/log", "stream", "--style", "compact",
                                     "--level", "debug", "--predicate",
                                     FIRMWARE_LOG_PREDICATE])
        snapshot(folder, "before", full=not quick,
                 audio=bool((server_overrides or {}).get("audio_only")))
        command = [str(server), "--listen", MATRIX_ADDRESS, "--console", "--verbose",
                   "--usb-speed", speed, "--output", str(folder / "server-output")]
        if (server_overrides or {}).get("auto_connect_virtual_peer"):
            command.extend([
                "--auto-connect",
                "--auto-connect-address", "02:00:00:CA:00:21",
                "--auto-connect-output-name",
                (server_overrides or {}).get("auto_connect_output_name", "Virtual Bluetooth Headset"),
            ])
        if (server_overrides or {}).get("audio_only"):
            command.append("--audio-only")
        if profile == "csr-e0":
            command.append("--csr-usb-hci-test-profile")
        elif profile == "composite":
            command.append("--usb-iad")
        elif profile == "broadcom-e0":
            command.append("--broadcom-standard-device-class")
        elif profile == "broadcom-minimal-e0":
            command.append("--broadcom-minimal-e0-hci")
        elif profile in ("broadcom-asus-bt400", "broadcom-module-6417", "broadcom-bcm2070-217d"):
            test_ids = {
                "broadcom-asus-bt400": (0x0B05, 0x17CB),
                "broadcom-module-6417": (0x0A5C, 0x6417),
                "broadcom-bcm2070-217d": (0x0A5C, 0x217D),
            }
            vendor_id, product_id = test_ids[profile]
            command.extend(["--usb-test-vendor-id", hex(vendor_id),
                            "--usb-test-product-id", hex(product_id),
                            "--broadcom-standard-device-class"])
        elif profile == "broadcom" and broadcom:
            command.append("--broadcom-standard-device-class")
        elif profile in ("broadcom-minimal-e0-event64", "broadcom-minimal-e0-internal-metadata"):
            command.extend(["--broadcom-minimal-e0-hci", "--usb-hci-event-max-packet", "64"])
            if profile == "broadcom-minimal-e0-internal-metadata":
                command.extend([
                    "--usb-bcd-usb", "0x0201", "--usb-bcd-device", "0x0000",
                    "--usb-omit-device-strings",
                ])
        elif profile == "event64":
            command.extend(["--usb-hci-event-max-packet", "64"])
        elif profile == "bcdusb201":
            command.extend(["--usb-bcd-usb", "0x0201"])
        elif profile == "bcddevice0":
            command.extend(["--usb-bcd-device", "0x0000"])
        elif profile == "no-strings":
            command.append("--usb-omit-device-strings")
        elif profile == "intel-metadata":
            command.extend(["--usb-hci-event-max-packet", "64", "--usb-bcd-usb", "0x0201",
                            "--usb-bcd-device", "0x0000", "--usb-omit-device-strings"])
        elif profile == "no-hci-alt":
            command.extend(["--usb-hci-event-max-packet", "64", "--usb-bcd-usb", "0x0201",
                            "--usb-bcd-device", "0x0000", "--usb-omit-device-strings",
                            "--usb-omit-hci-alt1"])
        elif profile in ("intel-clone", "intel-clone-internal-connector", "intel-clone-bulk-alt", "intel-clone-product-name"):
            command.append("--intel-8087-0032-test-profile")
            if profile == "intel-clone-bulk-alt":
                command.append("--intel-usb-bulk-alt-test-profile")
            if profile == "intel-clone-product-name":
                command.append("--usb-internal-bt-product-name-test-profile")
        elif profile in (
            "intel-reference-generic", "intel-reference-generic-bulk-alt",
            "intel-reference-generic-product-name", "intel-reference-generic-product-name-pid4012",
            "intel-reference-generic-external-product-name",
            "intel-reference-generic-intel-hci", "intel-reference-generic-product-name-intel-hci",
            "intel-reference-generic-external-product-name-intel-hci",
            "intel-reference-generic-identity-broadcom-0a5c-21e8",
            "intel-reference-generic-identity-asus-0b05-17cb",
            "intel-reference-generic-identity-csr-0a12-0001",
        ):
            command.append("--intel-reference-descriptors-test-profile")
            if profile == "intel-reference-generic-bulk-alt":
                command.append("--intel-usb-bulk-alt-test-profile")
            if profile in (
                "intel-reference-generic-product-name", "intel-reference-generic-product-name-pid4012",
                "intel-reference-generic-product-name-intel-hci",
            ):
                command.append("--usb-internal-bt-product-name-test-profile")
            if profile == "intel-reference-generic-external-product-name":
                command.extend(["--usb-test-product-name", "USB Bluetooth Adapter"])
            if profile == "intel-reference-generic-external-product-name-intel-hci":
                command.extend(["--usb-test-product-name", "USB Bluetooth Adapter"])
            if profile in ("intel-reference-generic-intel-hci", "intel-reference-generic-product-name-intel-hci"):
                command.append("--intel-hci-response-test-profile")
            if profile == "intel-reference-generic-external-product-name-intel-hci":
                command.append("--intel-hci-response-test-profile")
            identity_overrides = {
                "intel-reference-generic-identity-broadcom-0a5c-21e8": (0x0A5C, 0x21E8),
                "intel-reference-generic-identity-asus-0b05-17cb": (0x0B05, 0x17CB),
                "intel-reference-generic-identity-csr-0a12-0001": (0x0A12, 0x0001),
            }
            if profile in identity_overrides:
                vendor_id, product_id = identity_overrides[profile]
                command.extend([
                    "--usb-internal-bt-product-name-test-profile",
                    "--intel-hci-response-test-profile",
                    "--usb-test-vendor-id", hex(vendor_id),
                    "--usb-test-product-id", hex(product_id),
                ])
            if profile == "intel-reference-generic-product-name-pid4012":
                command.extend(["--usb-test-product-id", "0x4012"])
            if run_hci_init_matrix:
                # Test the captured Intel feature replies through the known
                # working USB/IP bulk-serialized HCI path, without Intel VID/PID
                # matching claiming the interface.
                command.append("--intel-hci-response-test-profile")
        elif profile == "legacy":
            command.append("--usb-legacy-device-protocol")
        elif profile == "omit-idle-sco":
            command.append("--usb-omit-idle-sco-endpoints")
        if broadcom:
            command.append("--broadcom-bcm20702-test-profile")
        for key, value in (server_overrides or {}).items():
            if key == "event_packet_size":
                command.extend(["--usb-hci-event-max-packet", str(value)])
            elif key == "bcd_usb":
                command.extend(["--usb-bcd-usb", hex(value)])
            elif key == "bcd_device":
                command.extend(["--usb-bcd-device", hex(value)])
            elif key == "omit_device_strings" and value:
                command.append("--usb-omit-device-strings")
            elif key == "omit_idle_sco" and value:
                command.append("--usb-omit-idle-sco-endpoints")
            elif key == "iad" and value:
                command.append("--usb-iad")
            elif key == "omit_hci_alt1" and value:
                command.append("--usb-omit-hci-alt1")
            elif key == "legacy_device_protocol" and value:
                command.append("--usb-legacy-device-protocol")
            elif key == "sco_endpoints_as_bulk" and value:
                command.append("--usb-diagnostic-sco-as-bulk")
        proc, path = spawn("server", command)
        if not wait_for(path, "listening on", proc, SERVER_STARTUP_TIMEOUT_SECONDS):
            detail = path.read_text(errors="replace").strip()[-1000:]
            raise RuntimeError(f"USB/IP server failed to start on {MATRIX_ADDRESS}; see {path}: {detail}")
        if order in ("virtual-first", "control"):
            attach_proc = attach()
            # Give enumeration/configuration a bounded opportunity before the
            # capture transition; save a distinct sample to establish ordering.
            time.sleep(1 if (order == "control" and configure_before_snapshot and config == "explicit") else 3)
            if order == "control" and configure_before_snapshot and config == "explicit":
                target_id = f"{target_vendor:04x}:{target_product:04x}:1"
                proc, configure_log = spawn("configure", [str(client), "--configure-usb-device", target_id])
                try:
                    proc.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    stop("configure")
                    raise RuntimeError(f"early SET_CONFIGURATION diagnostic timed out; see {configure_log}")
                children.pop("configure", None)
                if proc.returncode != 0:
                    raise RuntimeError(f"early SET_CONFIGURATION diagnostic failed with exit {proc.returncode}; see {configure_log}")
                configured_early = True
            snapshot(folder, "virtual-attached", full=not quick,
                     audio=bool((server_overrides or {}).get("audio_only")))
            if not skip_interface_probes:
                probe_usb_interfaces(folder, "virtual-attached", probe_binary)
        if order != "control":
            capture_seconds = min(120, max(45, int(40 + observe_seconds)))
            capture_command = ["/usr/bin/sudo", "-n", str(HELPER), "--capture"]
            if unconfigure_internal_during_capture:
                capture_command.append("--unconfigure-during-capture")
            capture_command.extend(["--seconds", str(capture_seconds)])
            proc, path = spawn("capture", capture_command)
            if not wait_for(path, "Capture opened", proc, 8):
                detail = path.read_text(errors="replace").strip()
                if not detail:
                    detail = "helper produced no output before its startup deadline"
                raise RuntimeError(
                    f"Intel capture did not open; helper log {path}: {detail[-1200:]}"
                )
        if order == "capture-first":
            # Capture does not remove the USB node. Wait for the observable
            # handoff: Intel remains enumerated, but bluetoothd no longer owns it.
            removal_event_seen = wait_for_capture_handoff(
                folder, children["capture"], max(15, settle),
            )
            if removal_event_seen:
                attach_proc = attach()
                time.sleep(2)
                snapshot(folder, "virtual-attached", full=False,
                         audio=bool((server_overrides or {}).get("audio_only")))
                if not skip_interface_probes:
                    probe_usb_interfaces(folder, "virtual-attached", probe_binary)
                if probe_sco_alternates:
                    probe_sco_alternate_matrix(
                        folder, "virtual-attached", probe_binary,
                        target_vendor, target_product,
                    )
            else:
                attach_proc = None
        else:
            time.sleep(settle)
        if config == "explicit" and not configured_early:
            time.sleep(1)
            target_id = f"{target_vendor:04x}:{target_product:04x}:1"
            proc, configure_log = spawn("configure", [str(client), "--configure-usb-device", target_id])
            try:
                proc.wait(timeout=2)
            except subprocess.TimeoutExpired:
                stop("configure")
                raise RuntimeError(f"explicit SET_CONFIGURATION diagnostic timed out; see {configure_log}")
            children.pop("configure", None)
            if proc.returncode != 0:
                raise RuntimeError(f"explicit SET_CONFIGURATION diagnostic failed with exit {proc.returncode}; see {configure_log}")
        if run_bulk_probe and order != "control":
            raise ValueError("bulk/HCI probes are restricted to control cases; they must not capture the built-in controller")
        # The exact check opens the USB interface. Keep it out of adoption
        # cases and run it after the control case has attempted configuration.
        if order == "control":
            snapshot(folder, "virtual-configured", full=False)
            if not skip_interface_probes:
                probe_usb_interfaces(folder, "virtual-configured", probe_binary)
                probe_exact_bluetooth_interface(
                    folder, "virtual-configured", probe_binary,
                    target_vendor, target_product,
                )
            if probe_sco_alternates:
                # SCO alternate settings require a configured device. Running
                # this at virtual-attached (before explicit SET_CONFIGURATION)
                # silently produces an empty probe, so do it only here.
                probe_sco_alternate_matrix(
                    folder, "virtual-configured", probe_binary,
                    target_vendor, target_product,
                )
        if run_bulk_probe:
            probe_bulk_serialization(
                folder, "virtual-configured", probe_binary,
                target_vendor, target_product,
                init_command_matrix=run_hci_init_matrix,
            )
        daemon_pid_before_restart = None
        daemon_pid_after_restart = None
        if restart_bluetoothd_after_capture:
            capture_proc = children.get("capture")
            if not capture_proc or capture_proc.poll() is not None:
                raise RuntimeError("Refusing bluetoothd restart: Intel capture is no longer holding the internal controller")
            before = subprocess.run(
                ["/bin/launchctl", "print", "system/com.apple.bluetoothd"],
                capture_output=True, text=True, check=True, timeout=5,
            )
            (folder / "launchctl-before-restart.txt").write_text(before.stdout)
            before_match = re.search(r"(?m)^\s*pid = (\d+)", before.stdout)
            daemon_pid_before_restart = int(before_match.group(1)) if before_match else None
            snapshot(folder, "before-bluetoothd-restart", full=False)
            restart_timed_out = False
            # A capture handoff can leave bluetoothd between launchd starts:
            # `launchctl print` then reports `active count = 0` / `spawn
            # scheduled` and no PID. `kickstart -k` is wrong in that state: it
            # asks launchd to kill/restart an instance that does not exist and
            # can hang with “launch already in progress”. Ask launchd to start
            # the service instead. Preserve the historical forced-restart
            # behavior when an actual daemon PID is present.
            restart_command = ["/usr/bin/sudo", "-n", "/bin/launchctl", "kickstart"]
            if daemon_pid_before_restart:
                restart_command.append("-k")
            restart_command.append("system/com.apple.bluetoothd")
            try:
                restart = subprocess.run(
                    restart_command, capture_output=True, text=True, timeout=12,
                )
            except subprocess.TimeoutExpired as exc:
                # kickstart -k can outlive its CLI deadline while launchd is
                # terminating bluetoothd. Do not abort the capture immediately:
                # first determine whether launchd actually replaced the PID.
                restart_timed_out = True
                stdout = exc.stdout or ""
                stderr = exc.stderr or ""
                if isinstance(stdout, bytes):
                    stdout = stdout.decode(errors="replace")
                if isinstance(stderr, bytes):
                    stderr = stderr.decode(errors="replace")
                restart = subprocess.CompletedProcess(restart_command, 124, stdout, stderr)
            (folder / "bluetoothd-restart.log").write_text(
                f"exit={restart.returncode}\ntimed_out={restart_timed_out}\n"
                f"stdout={restart.stdout}\nstderr={restart.stderr}\n"
            )
            # Launchd may be in backoff after an earlier failed daemon start.
            # Keep the capture open while allowing that start to settle.
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline:
                after = subprocess.run(
                    ["/bin/launchctl", "print", "system/com.apple.bluetoothd"],
                    capture_output=True, text=True, check=False, timeout=5,
                )
                (folder / "launchctl-after-restart.txt").write_text(after.stdout)
                after_match = re.search(r"(?m)^\s*pid = (\d+)", after.stdout)
                daemon_pid_after_restart = int(after_match.group(1)) if after_match else None
                if daemon_pid_after_restart and daemon_pid_after_restart != daemon_pid_before_restart:
                    break
                time.sleep(0.25)
            if not daemon_pid_after_restart or daemon_pid_after_restart == daemon_pid_before_restart:
                if restart_timed_out or restart.returncode != 0:
                    raise RuntimeError("launchctl start/restart failed or timed out and bluetoothd did not become active; see bluetoothd-restart.log and launchctl-after-restart.txt")
                raise RuntimeError("bluetoothd did not become active within 30 seconds; see launchctl-after-restart.txt")
            if restart_timed_out or restart.returncode != 0:
                with (folder / "bluetoothd-restart.log").open("a") as out:
                    out.write(f"\nrestart_confirmed_by_pid_change={daemon_pid_before_restart}->{daemon_pid_after_restart}\n")
            time.sleep(5)
            snapshot(folder, "after-bluetoothd-restart", full=False)
            if restart_bluetoothd_twice_after_capture:
                # The first scan can race interface/pipe publication. Wait
                # until the initial scan has finished and the controller has
                # processed any endpoint commands, then restart once more
                # without changing the USB device or releasing capture.
                time.sleep(2)
                before_second = subprocess.run(
                    ["/bin/launchctl", "print", "system/com.apple.bluetoothd"],
                    capture_output=True, text=True, check=True, timeout=5,
                )
                (folder / "launchctl-before-second-restart.txt").write_text(before_second.stdout)
                second_before_match = re.search(r"(?m)^\s*pid = (\d+)", before_second.stdout)
                second_pid_before = int(second_before_match.group(1)) if second_before_match else None
                snapshot(folder, "before-second-bluetoothd-restart", full=False)
                second_restart_timed_out = False
                second_restart_command = ["/usr/bin/sudo", "-n", "/bin/launchctl", "kickstart", "-k",
                                          "system/com.apple.bluetoothd"]
                try:
                    second_restart = subprocess.run(
                        second_restart_command, capture_output=True, text=True, timeout=12,
                    )
                except subprocess.TimeoutExpired as exc:
                    second_restart_timed_out = True
                    stdout = exc.stdout or ""
                    stderr = exc.stderr or ""
                    if isinstance(stdout, bytes):
                        stdout = stdout.decode(errors="replace")
                    if isinstance(stderr, bytes):
                        stderr = stderr.decode(errors="replace")
                    second_restart = subprocess.CompletedProcess(second_restart_command, 124, stdout, stderr)
                (folder / "bluetoothd-second-restart.log").write_text(
                    f"exit={second_restart.returncode}\ntimed_out={second_restart_timed_out}\n"
                    f"stdout={second_restart.stdout}\nstderr={second_restart.stderr}\n"
                )
                second_pid_after = None
                deadline = time.monotonic() + 10
                while time.monotonic() < deadline:
                    after_second = subprocess.run(
                        ["/bin/launchctl", "print", "system/com.apple.bluetoothd"],
                        capture_output=True, text=True, check=False, timeout=5,
                    )
                    (folder / "launchctl-after-second-restart.txt").write_text(after_second.stdout)
                    second_after_match = re.search(r"(?m)^\s*pid = (\d+)", after_second.stdout)
                    second_pid_after = int(second_after_match.group(1)) if second_after_match else None
                    if second_pid_after and second_pid_after != second_pid_before:
                        break
                    time.sleep(0.25)
                (folder / "second-bluetoothd-restart.json").write_text(json.dumps({
                    "requested": True,
                    "pid_before": second_pid_before,
                    "pid_after": second_pid_after,
                    "pid_changed": bool(second_pid_before and second_pid_after and second_pid_before != second_pid_after),
                    "waited_for_endpoint_activity_seconds": 2,
                }, indent=2))
                if not second_pid_after or second_pid_after == second_pid_before:
                    if second_restart_timed_out or second_restart.returncode != 0:
                        raise RuntimeError("second launchd restart failed or timed out and bluetoothd PID did not change")
                    raise RuntimeError("bluetoothd did not visibly relaunch for the second time")
                if second_restart_timed_out or second_restart.returncode != 0:
                    with (folder / "bluetoothd-second-restart.log").open("a") as out:
                        out.write(f"\nrestart_confirmed_by_pid_change={second_pid_before}->{second_pid_after}\n")
                time.sleep(5)
                snapshot(folder, "after-second-bluetoothd-restart", full=False)
        if observe_seconds > 0:
            deadline = time.monotonic() + observe_seconds
            sample = 0
            while time.monotonic() < deadline:
                phase = f"observe-{sample:04d}-{time.strftime('%H%M%S')}"
                snapshot(folder, phase, full=False)
                sample += 1
                time.sleep(min(observe_interval, max(0, deadline - time.monotonic())))
        a2dp_playback_probe = None
        if probe_a2dp_playback:
            a2dp_playback_probe = run_a2dp_playback_probe(
                folder, folder / "server.log",
                (server_overrides or {}).get("auto_connect_output_name", "Virtual Bluetooth Headset"),
                children.get("capture"),
            )
            (folder / "a2dp-playback-probe.json").write_text(
                json.dumps(a2dp_playback_probe, indent=2) + "\n"
            )
        snapshot(folder, "during", full=not quick,
                 audio=bool((server_overrides or {}).get("audio_only")))
        if not skip_interface_probes:
            probe_usb_interfaces(folder, "during", probe_binary)
        observed_while_captured = order != "control" and children["capture"].poll() is None
        attach_exit_at_sample = attach_proc.poll() if attach_proc else None
    finally:
        stop("attach", signal.SIGINT)
        stop("capture", signal.SIGINT)
        record_capture_release(folder)
        stop("configure")
        stop("server")
        try:
            # bluetoothd may take several seconds after deviceCapture releases
            # a controller before it reclaims the physical USB interface.
            # A 2-second sample was too early on this host.
            time.sleep(3 if quick else 15)
            snapshot(folder, "recovered", full=not quick,
                     audio=bool((server_overrides or {}).get("audio_only")))
        finally:
            stop("bluetoothd")
            stop("bluetooth-subsystem")
            stop("bluetooth-services")
            stop("attach-environment")
            stop("usbhost")
            stop("bluetooth-firmware")
            collect_persisted_logs(folder, case_started, datetime.now().astimezone())
    wire = (folder / "server.log").read_text(errors="replace")
    if a2dp_playback_probe is not None:
        a2dp_playback_probe["media_start_signal_seen"] = bool(re.search(
            r"AVDTP\[[^\]]+\] command signal=0x07\b", wire, re.IGNORECASE,
        ))
        media_captures = sorted((folder / "server-output").glob("Cable-*/a2dp-media.rtp-sbc"))
        a2dp_playback_probe["media_capture_files"] = [str(path) for path in media_captures]
        a2dp_playback_probe["media_capture_file"] = str(media_captures[0]) if len(media_captures) == 1 else None
        a2dp_playback_probe["media_capture_bytes_final"] = sum(
            path.stat().st_size for path in media_captures if path.is_file()
        )
        decoded_captures = sorted((folder / "server-output").glob("Cable-*/a2dp-decoded-*.wav"))
        a2dp_playback_probe["decoded_pcm_files"] = [str(path) for path in decoded_captures]
        a2dp_playback_probe["decoded_pcm"] = [wav_audio_metrics(path) for path in decoded_captures]
        (folder / "a2dp-playback-probe.json").write_text(
            json.dumps(a2dp_playback_probe, indent=2) + "\n"
        )
    product_string_evidence = parse_usb_product_string_descriptors(wire)
    usb_descriptor_comparison = parse_usb_descriptor_transfers(wire)
    daemon_stream = (folder / "bluetoothd.log").read_text(errors="replace")
    bluetooth_subsystem_stream = (folder / "bluetooth-subsystem.log").read_text(errors="replace")
    bluetooth_services_stream = (folder / "bluetooth-services.log").read_text(errors="replace")
    attach_environment_stream = (folder / "attach-environment.log").read_text(errors="replace")
    usbhost_stream = (folder / "usbhost.log").read_text(errors="replace")
    firmware_stream = (folder / "bluetooth-firmware.log").read_text(errors="replace")
    daemon_persisted = folder / "bluetoothd-persisted.log"
    bluetooth_subsystem_persisted = folder / "bluetooth-subsystem-persisted.log"
    usbhost_persisted = folder / "usbhost-persisted.log"
    firmware_persisted = folder / "bluetooth-firmware-persisted.log"
    daemon_persisted_used = (daemon_persisted.is_file() and
                             not (folder / "bluetoothd-persisted.err").exists() and
                             daemon_persisted.stat().st_size > 100)
    usbhost_persisted_used = (usbhost_persisted.is_file() and
                              not (folder / "usbhost-persisted.err").exists() and
                              usbhost_persisted.stat().st_size > 100)
    daemon = (daemon_persisted.read_text(errors="replace") if daemon_persisted_used
              else daemon_stream)
    bluetooth_subsystem = (
        bluetooth_subsystem_persisted.read_text(errors="replace")
        if bluetooth_subsystem_persisted.is_file()
        and not (folder / "bluetooth-subsystem-persisted.err").exists()
        and bluetooth_subsystem_persisted.stat().st_size > 100
        else bluetooth_subsystem_stream
    )
    bluetooth_services_persisted = folder / "bluetooth-services-persisted.log"
    bluetooth_services_persisted_used = (
        bluetooth_services_persisted.is_file()
        and not (folder / "bluetooth-services-persisted.err").exists()
        and bluetooth_services_persisted.stat().st_size > 100
    )
    bluetooth_services = (
        bluetooth_services_persisted.read_text(errors="replace")
        if bluetooth_services_persisted_used
        else bluetooth_services_stream
    )
    attach_environment_persisted = folder / "attach-environment-persisted.log"
    attach_environment_persisted_used = (
        attach_environment_persisted.is_file()
        and not (folder / "attach-environment-persisted.err").exists()
        and attach_environment_persisted.stat().st_size > 100
    )
    attach_environment = (
        attach_environment_persisted.read_text(errors="replace")
        if attach_environment_persisted_used
        else attach_environment_stream
    )
    usbhost = (usbhost_persisted.read_text(errors="replace") if usbhost_persisted_used
               else usbhost_stream)
    firmware_persisted_used = (firmware_persisted.is_file() and
                               not (folder / "bluetooth-firmware-persisted.err").exists() and
                               firmware_persisted.stat().st_size > 100)
    firmware_log = (firmware_persisted.read_text(errors="replace")
                    if firmware_persisted_used else firmware_stream)
    exclusive_open_lines = [
        line for line in usbhost.splitlines()
        if "failed to open" in line.lower() and "exclusive access by pid" in line.lower()
    ]
    exclusive_open_owners = sorted(set(re.findall(
        r"exclusive access by pid \d+, ([^\n]+)$", "\n".join(exclusive_open_lines), re.I | re.M,
    )))
    exclusive_open_details = collect_exclusive_open_details(exclusive_open_lines)
    interface_scan_results = re.findall(
        r"FoundBluetoothInterfaces\(\).*?returned\s+(true|false)", daemon, re.I,
    )
    # Keep the interface scan tied to the VID/PID it actually examined. The
    # daemon emits the same generic scan result for the captured built-in
    # controller and for our virtual candidate; aggregate true/false counts
    # alone hide that distinction.
    interface_scan_by_identity = parse_interface_scan_results(daemon)
    bluetoothd_usb_discoveries = parse_bluetooth_usb_discovery(daemon)
    virtual_usb_discoveries = [
        row for row in bluetoothd_usb_discoveries
        if row.get("vendor_id") == target_vendor
        and row.get("product_id") == target_product
    ]
    bluetoothd_usb_identity_retry_count = count_bluetooth_usb_identity_retries(daemon)
    control_requests = re.findall(r"USB CONTROL DONE[^\n]*bmRequestType=0x([0-9a-fA-F]{2}) bRequest=0x([0-9a-fA-F]{2}) value=0x([0-9a-fA-F]{4})", wire)
    hci_class_requests = [r for r in control_requests if int(r[0], 16) & 0x60 == 0x20]
    hci_standard_requests = [r for r in control_requests if int(r[0], 16) & 0x60 == 0]
    usb_control_timeline = parse_usb_control_timeline(wire)
    usb_submits = parse_usb_submits(wire)
    controller_snapshots = {}
    for phase in ("before", "during", "recovered"):
        profiler_path = folder / f"{phase}.bluetooth.json"
        profiler = json.loads(profiler_path.read_text()) if profiler_path.exists() else {}
        properties = next((
            node["controller_properties"]
            for node in walk_dicts(profiler)
            if isinstance(node.get("controller_properties"), dict)
        ), {})
        address = properties.get("controller_address")
        controller_snapshots[phase] = {
            "chipset": properties.get("controller_chipset"),
            "transport": properties.get("controller_transport"),
            "token": hashlib.sha256(address.encode()).hexdigest()[:12]
            if isinstance(address, str) and address not in ("", "NULL") else None,
        }
    # The server emits both a raw Bulk Serialization record and a decoded
    # HCI COMMAND RX record for a serialized command. Exclude those duplicate
    # decoded records from the legacy/control-path count so a diagnostic probe
    # cannot be mistaken for bluetoothd traffic.
    bulk_command_sequences = set(re.findall(
        r"HCI BULK SERIALIZED RX seq=(\d+) type=0x01 ", wire,
    ))
    hci_command_rows = re.findall(
        r"HCI COMMAND RX seq=(\d+)[^\n]*packet=([0-9A-Fa-f ]+)", wire,
    )
    legacy_hci_commands = [
        packet for seq, packet in hci_command_rows
        if seq not in bulk_command_sequences
    ]
    hci_control_command_opcodes = []
    for packet in legacy_hci_commands:
        try:
            raw = bytes.fromhex(packet)
            if len(raw) >= 3:
                hci_control_command_opcodes.append(f"0x{int.from_bytes(raw[:2], 'little'):04X}")
        except ValueError:
            continue
    legacy_hci_reset = any(
        re.sub(r"\s", "", packet).upper().startswith("030C00")
        for packet in legacy_hci_commands
    )
    bulk_hci_reset = bool(re.search(
        r"HCI BULK SERIALIZED RX seq=\d+ type=0x01 length=3 packet=03 0C 00(?:\s|$)",
        wire,
    ))
    host_hci_reset, hci_reset_from_probe, capture_first_reset_candidate, hci_reset_attribution = classify_hci_reset(
        order, run_bulk_probe, legacy_hci_reset, bulk_hci_reset,
    )
    exact_probe_path = folder / "virtual-configured.iousblib-exact-check.txt"
    if not exact_probe_path.exists():
        exact_probe_path = folder / "virtual-attached.iousblib-exact-check.txt"
    exact_probe = exact_probe_path.read_text(errors="replace") if exact_probe_path.exists() else ""
    hci_pipe_evidence = hci_pipe_api_evidence(exact_probe)
    sco_probe_path = folder / "virtual-configured.iousblib-sco-alt-matrix.txt"
    if not sco_probe_path.exists():
        sco_probe_path = folder / "virtual-attached.iousblib-sco-alt-matrix.txt"
    sco_probe = sco_probe_path.read_text(errors="replace") if sco_probe_path.exists() else ""
    bulk_probe_path = folder / "virtual-configured.iousblib-bulk-serialization.txt"
    if not bulk_probe_path.exists():
        bulk_probe_path = folder / "virtual-attached.iousblib-bulk-serialization.txt"
    bulk_probe = bulk_probe_path.read_text(errors="replace") if bulk_probe_path.exists() else ""
    hci_matrix_rows = re.findall(
        r"bulk-hci-matrix name=\S+ opcode=0x[0-9a-fA-F]{4} .*?result=(PASS|FAIL)",
        bulk_probe,
    )
    sco_open_match = re.search(r"exact-sco-check open=0x([0-9a-fA-F]{8})", sco_probe)
    sco_alt_results = re.findall(
        r"exact-sco-alt=(\d+) select=0x[0-9a-fA-F]{8} .*?result=(PASS|FAIL)",
        sco_probe,
    )
    sco_alt_select_status = re.findall(
        r"exact-sco-alt=(\d+) select=0x([0-9a-fA-F]{8})", sco_probe,
    )
    sco_pipe_evidence = sco_pipe_api_evidence(sco_probe)
    target_vendor, target_product = usb_identity_for_profile(profile, broadcom)
    interface_scan_identity_results = [
        row for row in interface_scan_by_identity
        if row["vendor_id"] == target_vendor and row["product_id"] == target_product
    ]
    bluetooth_selection_timeline = []
    switch_behavior_values = []
    selection_terms = (
        ("device_found_callback", "DeviceFoundCB] called"),
        ("register_bt_device", "RegisterBTDevice] called"),
        ("internal_controller_info_missing", "Internal controller info missing"),
        ("external_controller_found", "Found external Bluetooth dongle"),
        ("device_create", "BTDeviceCreate] called"),
        ("device_configure", "BTDeviceConfigure] called"),
        ("device_close", "BTDeviceClose] called"),
        ("device_destroy", "BTDeviceDestroy] called"),
        ("switch_behavior", "bluetoothHostControllerSwitchBehavior is set to"),
        ("interface_scan", "FoundBluetoothInterfaces()"),
        ("internal_fallback_flag", "setting gUseInternalController to TRUE"),
        ("external_not_found", "External Bluetooth dongle was not found"),
        ("vendor_product_retry", "Can't obtain vendorID and productID"),
        ("use_internal_controller", "Use internal Bluetooth USB Host Controller"),
        ("use_external_controller", "Use external Bluetooth USB Host Controller"),
        ("transport_init_failed", "OI_HciIfc_Init_USB"),
        ("device_open", "BTDeviceOpen] called"),
    )
    for line_number, line in enumerate(daemon.splitlines(), 1):
        for event, marker in selection_terms:
            if marker.lower() in line.lower():
                bluetooth_selection_timeline.append({
                    "line": line_number,
                    "timestamp": line[:23] if re.match(r"^\d{4}-\d\d-\d\d ", line) else None,
                    "event": event,
                    "text": line.strip()[:500],
                })
                if event == "switch_behavior":
                    match = re.search(r"is set to\s+([^\s]+)", line, re.I)
                    if match:
                        switch_behavior_values.append(match.group(1).rstrip(".,"))
                break
    virtual_usb_observations = {}
    internal_usb_observations = {}
    usb_interface_observations = {}
    for phase in ("virtual-attached", "during", "after-bluetoothd-restart", "recovered"):
        snapshot_path = folder / f"{phase}.json"
        snapshot_data = (
            json.loads(snapshot_path.read_text()) if snapshot_path.is_file() else {}
        )
        devices = snapshot_data.get("usb_devices", [])
        node = select_usb_identity_node(devices, target_vendor, target_product)
        owner = str(node.get("exclusive_owner") or "")
        virtual_usb_observations[phase] = {
            "present": bool(node),
            "configuration": node.get("configuration"),
            "exclusive_owner": owner or None,
            "owned_by_bluetoothd": bool(re.search(r"\bbluetoothd\b", owner, re.I)),
        }
        internal_node = select_usb_identity_node(
            devices, 0x8087, 0x0032, prefer_virtual=False,
        )
        internal_owner = str(internal_node.get("exclusive_owner") or "")
        internal_usb_observations[phase] = {
            "present": bool(internal_node),
            "configuration": internal_node.get("configuration"),
            "location_id": internal_node.get("location_id_hex"),
            "exclusive_owner": internal_owner or None,
            "owned_by_capture_helper": bool(re.search(r"\bintel-bt-capture\b", internal_owner, re.I)),
            "owned_by_bluetoothd": bool(re.search(r"\bbluetoothd\b", internal_owner, re.I)),
        }
        interface_path = folder / f"{phase}.interfaces.ioreg"
        interface_rows = parse_usb_host_interfaces(interface_path)
        usb_interface_observations[phase] = [
            row for row in interface_rows
            if (row["vendor_id"], row["product_id"]) in {
                (target_vendor, target_product), (0x8087, 0x0032),
            }
        ]
    during_virtual = virtual_usb_observations["during"]
    configured_successfully = bool(re.search(
        r"bRequest=0x09 value=0x0001[^\n]*status=0", wire,
    ))
    during_virtual_layout = interface_zero_alt_zero_layout(
        usb_interface_observations["during"], target_vendor, target_product,
    )
    during_internal_layout = interface_zero_alt_zero_layout(
        usb_interface_observations["during"], 0x8087, 0x0032, prefer_virtual=False,
    )
    during_virtual_interfaces = interface_layouts(
        usb_interface_observations["during"], target_vendor, target_product,
    )
    during_internal_interfaces = interface_layouts(
        usb_interface_observations["during"], 0x8087, 0x0032, prefer_virtual=False,
    )
    virtual_ioreg_location_id = location_id_hex(
        usb_interface_observations["during"], target_vendor, target_product,
    )
    virtual_discovery_location_id = location_from_bluetooth_discovery(
        bluetoothd_usb_discoveries, target_vendor, target_product,
    )
    virtual_location_id = virtual_ioreg_location_id or virtual_discovery_location_id
    virtual_location_id_source = (
        "during-ioreg" if virtual_ioreg_location_id else
        "bluetoothd-usb-discovery" if virtual_discovery_location_id else
        "unavailable"
    )
    during_virtual_user_clients = usb_device_user_clients(
        folder / "during.services.ioreg", virtual_location_id,
    )
    during_virtual_userclient_creators = sorted({
        item["creator"] for item in during_virtual_user_clients if item.get("creator")
    })
    during_has_bluetoothd_userclient = any(
        re.search(r"\bbluetoothd\b", creator, re.I)
        for creator in during_virtual_userclient_creators
    )
    # Match the daemon's scan against the virtual node's low 32-bit LocationID.
    # VID/PID alone conflates this clone with the physical Intel controller.
    virtual_scan_results = select_virtual_interface_scan_results(
        interface_scan_identity_results, virtual_location_id,
    )
    # Keep candidate enumeration and the private scan boolean as raw evidence;
    # the scan result is not itself proof of controller adoption.
    controller_selection_result = classify_controller_selection(
        daemon, virtual_scan_results,
    )
    internal_location_id = location_id_hex(
        usb_interface_observations["during"], 0x8087, 0x0032, prefer_virtual=False,
    )
    bluetoothd_open_attribution = classify_bluetooth_open_locations(
        parse_bluetooth_device_open_events(daemon),
        virtual_location_id,
        internal_location_id,
    )
    virtual_candidate_timeline = build_virtual_candidate_timeline(
        virtual_usb_discoveries,
        interface_scan_identity_results,
        bluetoothd_open_attribution,
        target_vendor,
        target_product,
        virtual_location_id,
    )
    if bluetoothd_open_attribution["virtual_candidate_open_count"]:
        virtual_candidate_selection_result = "virtual-candidate-open-observed"
    elif any(row.get("interfaces_found") for row in virtual_scan_results):
        virtual_candidate_selection_result = "virtual-scan-passed-but-no-open-observed"
    elif virtual_scan_results:
        virtual_candidate_selection_result = "virtual-scan-false-no-open-observed"
    elif virtual_usb_discoveries:
        virtual_candidate_selection_result = "virtual-candidate-discovered-no-matching-open"
    else:
        virtual_candidate_selection_result = "virtual-candidate-not-observed"
    ancestry = parse_usb_device_ancestry(folder / "during.ioreg")

    def ancestry_for(location_id):
        if not location_id:
            return None
        try:
            key = f"0x{int(str(location_id), 0) & 0xFFFFFFFF:08X}"
        except ValueError:
            return None
        return ancestry.get(key)

    usb_device_parent_paths = {
        "virtual": ancestry_for(virtual_location_id),
        "internal_intel": ancestry_for(internal_location_id),
    }
    virtual_exclusive_blockers = exclusive_blockers_at_location(
        exclusive_open_details, virtual_location_id,
    )
    internal_controller_fallback_count = daemon.count(
        "Use internal Bluetooth USB Host Controller",
    )
    internal_selected_while_capture_active = bool(
        observed_while_captured
        and internal_usb_observations["during"]["present"]
        and internal_controller_fallback_count
    )
    hci_reset_gate_stage = classify_hci_reset_gate(
        configured_successfully,
        legacy_hci_reset or bulk_hci_reset,
        virtual_scan_results,
        during_virtual["owned_by_bluetoothd"],
        during_virtual["exclusive_owner"],
        virtual_exclusive_blockers,
    )
    virtual_firmware_config_lines = firmware_configuration_lines_for_location(
        usbhost, virtual_location_id,
    )
    hci_wire_timeline = parse_hci_command_timeline(wire)
    intel_init_exchange_progress = parse_intel_init_exchange_progress(wire)
    supported_command_observation = parse_hci_supported_command_observations(wire)
    virtual_hci_opcodes = {row["opcode"][2:] for row in hci_wire_timeline}
    hci_wire_opcodes_in_order = [row["opcode"] for row in hci_wire_timeline]
    fcfe_positions = [index for index, opcode in enumerate(hci_wire_opcodes_in_order)
                      if opcode == "0xFCFE"]
    after_first_fcfe = (
        hci_wire_opcodes_in_order[fcfe_positions[0] + 1:]
        if fcfe_positions else []
    )
    bulk_hci_command_count = len(re.findall(
        r"HCI BULK SERIALIZED RX .* type=0x01 ", wire,
    ))
    virtual_hci_command_count = len(legacy_hci_commands) + bulk_hci_command_count
    if bluetoothd_open_attribution["virtual_candidate_open_count"] or during_virtual["owned_by_bluetoothd"]:
        virtual_transport_stage = "bluetoothd-open-or-owner-observed"
    elif during_has_bluetoothd_userclient:
        virtual_transport_stage = "bluetoothd-usb-userclient-present-without-btdeviceopen"
    elif virtual_firmware_config_lines and {"FC05", "FC52"}.issubset(virtual_hci_opcodes):
        virtual_transport_stage = "intel-firmware-provider-probe-before-bluetoothd-open; sender-unproven"
    elif virtual_scan_results:
        virtual_transport_stage = "bluetoothd-candidate-scanned-but-not-opened"
    elif virtual_usb_discoveries:
        virtual_transport_stage = "bluetoothd-candidate-discovered-but-not-opened"
    else:
        virtual_transport_stage = "no-attributed-bluetoothd-candidate-or-open"
    pre_hci_gate = classify_pre_hci_gate(
        configured_successfully,
        bool(virtual_usb_discoveries),
        bool(virtual_scan_results),
        any(row.get("interfaces_found") for row in virtual_scan_results),
        bool(bluetoothd_open_attribution["virtual_candidate_open_count"]),
        during_has_bluetoothd_userclient,
        virtual_hci_command_count,
    )
    firmware_config_total = usbhost.count("IntelBluetoothFirmware selected configuration")
    firmware_driver_inventory = driver_inventory_matches(folder, "during")
    bluetooth_stack_modifiers = classify_bluetooth_stack_modifiers(firmware_driver_inventory)
    virtual_configuration_descriptor = parse_configuration_descriptor(wire)
    intel_configuration_sha256 = captured_intel_configuration_sha256()
    offline_device_destroy_count = len(re.findall(
        r"failed deviceDestroy 0x[0-9a-fA-F]+", usbhost,
    ))
    attach_log = (folder / "attach.log").read_text(errors="replace") if (folder / "attach.log").is_file() else ""
    userhci_exception_attribution = classify_userhci_exceptions(
        usbhost, attach_log, folder / "during.ioreg", virtual_location_id,
    )
    bluetooth_lifecycle_window = classify_bluetooth_lifecycle_window(
        daemon, attach_log, folder / "capture-handoff.json",
    )
    daemon_capture_markers = summarize_daemon_capture_markers(
        daemon, bluetooth_lifecycle_window,
    )
    deferred_no_worker_acks = deferred_no_worker_ack_summary(attach_log)
    report = {
        "case": name,
        "fcfe_return_parameters_override": fcfe_return_parameters,
        "interface_probes_skipped": skip_interface_probes,
        "configuration_before_snapshot": configured_early,
        "client_graceful_shutdown_completed": "USB/IP attach shutdown: runtime " in attach_log and " closed cleanly" in attach_log,
        "client_graceful_shutdown_log_marker": next((line.strip() for line in reversed(attach_log.splitlines())
                                                       if "USB/IP attach shutdown:" in line), None),
        **deferred_no_worker_acks,
        "identity_profile": identity_profile_for_usb_profile(profile, broadcom),
        "descriptor_profile": (
            "diagnostic-invalid-sco-as-bulk" if sco_as_bulk else
            "broadcom-minimal-e0-hci-sco-event64-internal-metadata" if profile == "broadcom-minimal-e0-internal-metadata" else
            "broadcom-minimal-e0-hci-sco-event64" if profile == "broadcom-minimal-e0-event64" else
            "broadcom-minimal-e0-hci-sco" if profile == "broadcom-minimal-e0" else
            "intel-8087-0032-bcdusb201-bcddevice0-strings0-event64-no-bulk-serialization-alt1" if profile in ("intel-clone", "intel-clone-internal-connector", "intel-clone-product-name") else
            "intel-8087-0032-bcdusb201-bcddevice0-strings0-event64-with-bulk-serialization-alt1" if profile == "intel-clone-bulk-alt" else
            "captured-intel-descriptors-generic-id-with-bulk-serialization-alt1" if profile == "intel-reference-generic-bulk-alt" else
            "captured-intel-descriptors-generic-id-with-internal-product-name-and-intel-hci" if profile == "intel-reference-generic-product-name-intel-hci" else
            "captured-intel-descriptors-generic-id-with-external-product-name-and-intel-hci" if profile == "intel-reference-generic-external-product-name-intel-hci" else
            "captured-intel-descriptors-generic-id-with-intel-hci" if profile == "intel-reference-generic-intel-hci" else
            "captured-intel-descriptors-generic-id-with-internal-product-name" if profile == "intel-reference-generic-product-name" else
            "captured-intel-descriptors-with-broadcom-0a5c-21e8-identity-only" if profile == "intel-reference-generic-identity-broadcom-0a5c-21e8" else
            "captured-intel-descriptors-with-asus-0b05-17cb-identity-only" if profile == "intel-reference-generic-identity-asus-0b05-17cb" else
            "captured-intel-descriptors-with-csr-0a12-0001-identity-only" if profile == "intel-reference-generic-identity-csr-0a12-0001" else
            "captured-intel-configuration-and-device-metadata-with-project-vid-pid" if profile == "intel-reference-generic" else
            "broadcom-bcm20702a0-e0-iad-alt6" if profile == "broadcom-e0" else
            "broadcom-bcm20702a0-standard-class-IAD-alt6" if profile in ("broadcom", "broadcom-asus-bt400", "broadcom-module-6417", "broadcom-bcm2070-217d") else
            "broadcom-bcm20702a0-reference" if broadcom else profile
        ),
        "target_usb_vendor_id": f"0x{target_vendor:04X}",
        "target_usb_product_id": f"0x{target_product:04X}",
        "usb_speed": speed,
        **product_string_evidence,
        "attach_order": order,
        "virtual_configuration_descriptor": virtual_configuration_descriptor,
        "usb_control_transfer_count": len(usb_control_timeline["transfers"]),
        "usb_control_transfer_error_count": sum(
            transfer.get("status", 0) != 0
            for transfer in usb_control_timeline["transfers"]
        ),
        "usb_control_transfer_request_summary": usb_control_timeline["request_summary"],
        "usb_control_transfer_timeline": usb_control_timeline["transfers"][:500],
        "usb_descriptor_reference_comparison": usb_descriptor_comparison,
        "virtual_configuration_matches_captured_intel": (
            virtual_configuration_descriptor is not None
            and intel_configuration_sha256 is not None
            and virtual_configuration_descriptor["sha256"] == intel_configuration_sha256
        ),
        "captured_intel_configuration_sha256": intel_configuration_sha256,
        "internal_connector_capability_advertised": profile in ("internal-connector", "intel-clone-internal-connector"),
        "configuration_mode": config,
        "settle_seconds": settle,
        "observe_seconds": observe_seconds,
        "observe_interval_seconds": observe_interval if observe_seconds else None,
        "a2dp_playback_probe": a2dp_playback_probe,
        "legacy_hci_commands": len(legacy_hci_commands),
        "bulk_hci_commands": len(re.findall(r"HCI BULK SERIALIZED RX .* type=0x01 ", wire)),
        "legacy_hci_reset_observed": legacy_hci_reset,
        "bulk_serialized_hci_reset_observed": bulk_hci_reset,
        "host_hci_reset_observed": host_hci_reset,
        "hci_reset_gate_stage": hci_reset_gate_stage,
        "hci_reset_from_diagnostic_probe": hci_reset_from_probe,
        "capture_first_hci_reset_candidate": capture_first_reset_candidate,
        "hci_reset_attribution": hci_reset_attribution,
        "bulk_hci_init_command_matrix_passed": "bulk-hci-init-command-matrix=PASS" in bulk_probe,
        "bulk_hci_init_commands_passed": sum(result == "PASS" for result in hci_matrix_rows),
        "bulk_hci_init_commands_failed": sum(result == "FAIL" for result in hci_matrix_rows),
        "usb_bulk_serialization_selected": bool(re.search(
            r"USB SET_INTERFACE[^\n]*interface=0[^\n]*requestedAlt=1[^\n]*status=0", wire,
        )),
        "iousblib_bulk_alt_pipe_check_passed": "bulk-serialization pipe-check=PASS" in bulk_probe,
        "iousblib_bulk_hci_reset_roundtrip_passed": (
            "bulk-serialization HCI-Reset-roundtrip=PASS" in bulk_probe or
            bool(re.search(
                r"bulk-hci-matrix name=Reset opcode=0x0c03 .*?result=PASS",
                bulk_probe,
            ))
        ),
        # Backward-compatible transport field. This says a non-Bulk-
        # Serialization reset was observed at the USB/IP server; it does not
        # identify the process that issued it.
        "hci_reset_observed": legacy_hci_reset,
        "hci_reset_gate_stage": hci_reset_gate_stage,
        "bluetoothd_candidate_evaluation_status": (
            "currently-owned-by-other-process" if (
                during_virtual["exclusive_owner"] and
                not re.search(r"\bbluetoothd\b", during_virtual["exclusive_owner"], re.I)
            ) else
            "transient-exclusive-open-failure-owner-not-present-at-sample" if virtual_exclusive_blockers else
            "not-scanned" if not virtual_scan_results else
            "scan-false-selection-unknown"
            if not any(row.get("interfaces_found") for row in virtual_scan_results) else
            "scan-passed"
        ),
        # A failed open records a contention attempt, not proof that the
        # process still owns the device. Keep event-time and snapshot-time
        # evidence separate so a transient Chrome/WebUSB open is not mislabeled
        # as the current HCI attach blocker.
        "virtual_exclusive_open_state": {
            "owner_at_during_sample": during_virtual["exclusive_owner"],
            "reported_exclusive_holders_in_open_conflicts": virtual_exclusive_blockers,
        },
        # Preserve the rejected caller separately from the holder so a
        # Chrome/WebUSB or other app open cannot be misattributed to bluetoothd.
        "virtual_exclusive_open_attempts": virtual_exclusive_blockers,
        "virtual_exclusive_open_conflicts": virtual_exclusive_blockers,
        # Backward-compatible key retained; entries are the existing holders
        # named by openGated conflict logs, not the process whose open failed.
        "virtual_exclusive_open_blockers": virtual_exclusive_blockers,
        **summarize_usb_submits(usb_submits),
        "successful_usb_configuration": configured_successfully,
        "diagnostic_sco_endpoints_described_as_bulk": sco_as_bulk,
        "bluetooth_sco_transport_compliant": not sco_as_bulk,
        "iousblib_hci_pipe_open_check_passed": "exact-check result=PASS" in exact_probe,
        "iousblib_hci_pipe_api_evidence": hci_pipe_evidence,
        "iousblib_sco_interface_open_status": int(sco_open_match.group(1), 16) if sco_open_match else None,
        "iousblib_sco_pipe_check_passed": "exact-sco-check result=PASS" in sco_probe,
        "iousblib_sco_alt_settings_checked": len(sco_alt_results),
        "iousblib_sco_alt_select_succeeded": [int(alt) for alt, status in sco_alt_select_status if int(status, 16) == 0],
        # Selection status and descriptor/pipe conformance are different gates.
        # `result=FAIL` in Probe-USB-Bluetooth-Interface means its strict SCO
        # checks failed; it does not mean SetAlternateInterface failed.
        "iousblib_sco_alt_settings_failed": [int(alt) for alt, status in sco_alt_select_status if int(status, 16) != 0],
        "iousblib_sco_alt_conformance_failed": [int(alt) for alt, result in sco_alt_results if result != "PASS"],
        "iousblib_sco_alt_selection_results": sco_pipe_evidence["alternate_selections"],
        "iousblib_sco_pipe_ref_not_recognized_count": len(re.findall(
            r"exact-sco-alt=\d+ pipe=\d+ status=0xe0004061", sco_probe, re.I,
        )),
        "iousblib_sco_active_pipe_properties_passed": sco_pipe_evidence["active_pipe_queries_succeeded"],
        "iousblib_sco_active_isochronous_pipe_properties_passed": sco_pipe_evidence["active_isochronous_pipe_properties_succeeded"],
        "iousblib_sco_active_alternates_with_pipes": sco_pipe_evidence["active_alternate_settings_with_pipes"],
        "iousblib_sco_active_alternates_with_non_isochronous_pipes": sco_pipe_evidence["active_alternates_with_non_isochronous_pipes"],
        "iousblib_sco_pipe_query_count": len(sco_pipe_evidence["pipe_queries"]),
        "iousblib_sco_pipe_query_failure_count": len(sco_pipe_evidence["pipe_failures"]),
        "iousblib_sco_pipe_api_evidence": sco_pipe_evidence,
        "control_request_count": len(control_requests),
        "class_control_request_count": len(hci_class_requests),
        "standard_control_request_count": len(hci_standard_requests),
        "endpoint_or_usbhost_log_lines": sum("endpoint" in line.lower() or "pipe" in line.lower() for line in usbhost.splitlines()),
        "capture_still_open_at_sample": observed_while_captured,
        "internal_unconfigure_during_capture_requested": unconfigure_internal_during_capture,
        "internal_unconfigure_observed": (
            "temporarily unconfigured (SET_CONFIGURATION=0)" in
            ((folder / "capture.log").read_text(errors="replace")
             if (folder / "capture.log").is_file() else "")
        ),
        "internal_configuration_restored_before_capture_release": (
            "configuration restored to 1 before releasing capture" in
            ((folder / "capture.log").read_text(errors="replace")
             if (folder / "capture.log").is_file() else "")
        ),
        "bluetoothd_removal_event_seen_before_virtual_attach": removal_event_seen,
        "bluetoothd_restart_requested": restart_bluetoothd_after_capture,
        "bluetoothd_second_restart_requested": restart_bluetoothd_twice_after_capture,
        "bluetoothd_pid_before_restart": daemon_pid_before_restart,
        "bluetoothd_pid_after_restart": daemon_pid_after_restart,
        "bluetoothd_pid_changed": bool(daemon_pid_before_restart and daemon_pid_after_restart and daemon_pid_before_restart != daemon_pid_after_restart),
        "attach_exit_at_sample": attach_exit_at_sample,
        "daemon_removal_events": daemon.count("Bluetooth device removed:"),
        "daemon_log_lines": len(daemon.splitlines()),
        "bluetoothd_persisted_log_used": daemon_persisted_used,
        "bluetoothd_full_process_log_capture": True,
        "bluetoothd_hci_related_log_lines": sum(
            any(term in line.lower() for term in ("hci", "usb", "transport", "controller", "interface", "dongle"))
            for line in daemon.splitlines()
        ),
        "bluetooth_subsystem_log_lines": len(bluetooth_subsystem.splitlines()),
        "bluetooth_subsystem_hci_related_log_lines": sum(
            any(term in line.lower() for term in ("hci", "usb", "transport", "controller", "interface", "dongle"))
            for line in bluetooth_subsystem.splitlines()
        ),
        "bluetoothd_interface_scan_true": sum(x.lower() == "true" for x in interface_scan_results),
        "bluetoothd_interface_scan_false": sum(x.lower() == "false" for x in interface_scan_results),
        "bluetoothd_interface_scan_by_identity": interface_scan_by_identity,
        "bluetoothd_identity_interface_scan_results": interface_scan_identity_results,
        "bluetoothd_virtual_interface_scan_attribution": (
            "exact-location-id" if virtual_location_id else "unavailable"
        ),
        "bluetoothd_usb_discoveries": bluetoothd_usb_discoveries,
        "bluetoothd_usb_identity_retry_count": bluetoothd_usb_identity_retry_count,
        "bluetoothd_switch_behavior_values": switch_behavior_values,
        "bluetooth_nvram_state": bluetooth_nvram_state,
        "bluetoothd_external_selection_diagnostics": bluetoothd_external_selection_diagnostics(
            daemon, bluetooth_nvram_state,
        ),
        "bluetoothd_controller_selection_timeline": bluetooth_selection_timeline[:100],
        "bluetoothd_lifecycle_events": [
            item for item in bluetooth_selection_timeline
            if item["event"] in {
                "device_found_callback", "register_bt_device", "device_create",
                "device_configure", "device_open", "device_close", "device_destroy",
            }
        ][:100],
        "bluetoothd_virtual_candidate_timeline": virtual_candidate_timeline,
        "bluetoothd_lifecycle_capture_window": bluetooth_lifecycle_window,
        "bluetoothd_controller_selection_result": controller_selection_result,
        "bluetoothd_virtual_interface_scan_results": virtual_scan_results,
        "bluetoothd_virtual_candidate_discovered": bool(virtual_usb_discoveries),
        "bluetoothd_virtual_candidate_discoveries": virtual_usb_discoveries,
        "bluetoothd_virtual_candidate_seen_in_scan": bool(virtual_scan_results),
        "bluetoothd_virtual_candidate_interfaces_found": any(
            row["interfaces_found"] for row in virtual_scan_results
        ),
        "virtual_usb_observations": virtual_usb_observations,
        "usb_interface_observations": usb_interface_observations,
        "virtual_interface_zero_alt_zero_layout": during_virtual_layout,
        "internal_intel_interface_zero_alt_zero_layout": during_internal_layout,
        "virtual_usb_interface_layouts": during_virtual_interfaces,
        "internal_intel_usb_interface_layouts": during_internal_interfaces,
        "virtual_usb_interface_layouts_match_internal": (
            bool(during_virtual_interfaces)
            and during_virtual_interfaces == during_internal_interfaces
        ),
        "virtual_usb_location_id": virtual_location_id,
        "virtual_usb_location_id_source": virtual_location_id_source,
        "internal_intel_usb_location_id": internal_location_id,
        "usb_device_parent_paths": usb_device_parent_paths,
        "virtual_interface_zero_alt_zero_matches_internal": (
            during_virtual_layout is not None
            and during_virtual_layout == during_internal_layout
        ),
        "virtual_usb_device_present_in_sample": during_virtual["present"],
        "virtual_usb_device_configuration_in_sample": during_virtual["configuration"],
        "virtual_usb_device_exclusive_owner_in_sample": during_virtual["exclusive_owner"],
        "bluetoothd_owned_virtual_usb_device_in_sample": during_virtual["owned_by_bluetoothd"],
        "virtual_usb_user_clients_during": during_virtual_user_clients,
        "virtual_usb_userclient_creators_during": during_virtual_userclient_creators,
        "bluetoothd_virtual_usb_userclient_present_during": during_has_bluetoothd_userclient,
        "capture_active_in_sample": observed_while_captured,
        "internal_usb_observations": internal_usb_observations,
        "internal_controller_still_enumerated_during_capture": bool(
            observed_while_captured and internal_usb_observations["during"]["present"]
        ),
        "internal_controller_capture_owner_during_capture": (
            internal_usb_observations["during"]["exclusive_owner"]
        ),
        "bluetoothd_internal_controller_selected_count": internal_controller_fallback_count,
        "bluetoothd_selected_internal_while_capture_active": internal_selected_while_capture_active,
        "bluetoothd_virtual_selection_verdict": (
            "internal-controller-remained-enumerated-and-bluetoothd-selected-internal"
            if internal_selected_while_capture_active else
            "no-internal-fallback-observed" if not internal_controller_fallback_count else
            "internal-fallback-observed-but-not-during-capture"
        ),
        # Backward-compatible aliases. For control-order cases the `during`
        # snapshot is not a capture window; use the neutral keys above.
        "virtual_usb_device_present_during_capture": during_virtual["present"],
        "virtual_usb_device_configured_during_capture": (
            during_virtual["configuration"] not in (None, 0, "0")
        ),
        "virtual_usb_device_exclusive_owner_during_capture": during_virtual["exclusive_owner"],
        # IORegistry exclusive ownership proves that bluetoothd opened or
        # claimed the virtual USB device at the snapshot time. It does not by
        # itself prove HCI transport initialization; the HCI/USB trace remains
        # the authority for that later stage.
        "bluetoothd_owned_virtual_usb_device_during_capture": during_virtual["owned_by_bluetoothd"],
        "bluetoothd_owned_virtual_usb_device_any_snapshot": any(
            phase["owned_by_bluetoothd"] for phase in virtual_usb_observations.values()
        ),
        "bluetoothd_internal_fallback": daemon.count("setting gUseInternalController to TRUE"),
        # Backward-compatible key retained for existing reports. This is a
        # log-marker observation, not a conclusion that no candidate was seen.
        "bluetoothd_external_not_found": "External Bluetooth dongle was not found" in daemon,
        "bluetoothd_external_not_found_marker": "External Bluetooth dongle was not found" in daemon,
        "bluetoothd_usb_reenumerate_statuses": usb_reenumerate_statuses(daemon),
        "bluetoothd_supported_list_events": bluetoothd_supported_list_events(daemon),
        "bluetoothd_use_internal_controller": internal_controller_fallback_count,
        "bluetoothd_device_open_markers": daemon.count("BTDeviceOpen] called"),
        "bluetoothd_device_open_attribution": bluetoothd_open_attribution,
        "bluetoothd_virtual_open_observed": (
            bluetoothd_open_attribution["virtual_candidate_open_count"] > 0
        ),
        "bluetoothd_virtual_candidate_selection_result": virtual_candidate_selection_result,
        "bluetoothd_hci_usb_init_markers": daemon.count("OI_HciIfc_Init_USB"),
        "bluetoothd_device_create_markers": daemon.count("BTDeviceCreate] called"),
        # Keep the legacy field, but scope it to the virtual candidate. The
        # total count is also exposed because the physical controller may
        # reattach during recovery and select configuration in the same log.
        "intel_firmware_selected_configuration_count": len(virtual_firmware_config_lines),
        "intel_firmware_selected_configuration_virtual_count": len(virtual_firmware_config_lines),
        "intel_firmware_selected_configuration_total_count": firmware_config_total,
        "virtual_transport_stage": virtual_transport_stage,
        "pre_hci_attach_gate": pre_hci_gate,
        "bluetooth_service_log_source": (
            "persisted" if bluetooth_services_persisted_used else "live"
        ),
        "bluetooth_service_log_line_count": len(bluetooth_services.splitlines()),
        "bluetooth_service_log_matches": [line.strip()[:500] for line in bluetooth_services.splitlines()
                                          if any(term in line.lower() for term in (
                                              "bluetooth", "controller", "transport", "firmware", "usb", "hci"))][:100],
        "attach_environment_log_source": (
            "persisted" if attach_environment_persisted_used else "live"
        ),
        "attach_environment_log_line_count": len(attach_environment.splitlines()),
        "attach_environment_log_matches": [line.strip()[:500] for line in attach_environment.splitlines()
                                            if any(term in line.lower() for term in (
                                                "bluetooth", "controller", "transport", "firmware",
                                                "usb", "hci", "denied", "entitlement", "matching",
                                                "endpoint command", "endpoint async response",
                                                "hci cmd raw", "commandqueue::executecommand"))][:200],
        # Preserve UserHCI command and client-response evidence independently
        # from the broad log filter. EndpointPause (0x2b) can time out after
        # BTDeviceOpen even when no HCI command reached USB/IP.
        "native_ci_command_trace": [line.strip()[:1000]
                                    for line in (attach_log + "\n" + attach_environment).splitlines()
                                    if any(term in line.lower() for term in (
                                        "hci cmd raw", "vcom ci[", "vcom endpoint command",
                                        "vcom endpoint async response",
                                        "vcom runtime endpoint", "vcom ep0",
                                        "appleusbhcicommandqueue::executecommand"))][:500],
        "native_ci_endpoint_pause_events": [line.strip()[:1000]
                                            for line in (attach_log + "\n" + attach_environment).splitlines()
                                            if ("endpoint command" in line.lower() or
                                                "endpoint async response" in line.lower()) and
                                               ("type=43" in line.lower() or "type=0x2b" in line.lower())][:100],
        "native_ci_endpoint_pause_timeout_count": sum(
            "command 0x0000802b" in line.lower() and "timed out" in line.lower()
            for line in (attach_log + "\n" + attach_environment + "\n" + usbhost).splitlines()
        ),
        "native_ci_ep0_setup_events": [line.strip()[:1000] for line in attach_log.splitlines()
                                       if "VCOM EP0 SETUP completion" in line][:200],
        "native_ci_ep0_worker_trace": [line.strip()[:1000] for line in attach_log.splitlines()
                                       if any(term in line.lower() for term in (
                                           "vcom ep0 pump", "vcom ep0 capture", "vcom ep0 stage",
                                           "vcom ep0 setup", "vcom ep0 data stage",
                                           "vcom ep0 usb/ip control", "vcom ep0 pause",
                                           "vcom ep0 doorbell", "vcom ep0 capture unavailable",
                                           "vcom ep0 no valid current transfer", "vcom ep0 completion advanced",
                                           "vcom ep0 completion queued", "vcom ep0 completion committed",
                                           "vcom runtime endpoint command",
                                           "vcom runtime endpoint pause",
                                           "vcom runtime endpoint response could not queue"))][:300],
        "native_hci_control_setup_candidates": [line.strip()[:1000] for line in attach_log.splitlines()
                                                if "VCOM EP0 SETUP completion" in line
                                                and "bmRequestType=0x21" in line
                                                and "bRequest=0x00" in line][:100],
        "native_ci_ep0_data_phase_completions": sum(
            "VCOM EP0 completion begin" in line and "type=57" in line
            for line in attach_log.splitlines()
        ),
        "bluetooth_firmware_log_lines": len(firmware_log.splitlines()),
        "bluetooth_firmware_log_matches": [line.strip()[:500] for line in firmware_log.splitlines()
                                            if any(term in line.lower() for term in (
                                                "firmware", "bluetoolfixup", "intelbtpatcher",
                                                "bluetooth usb host controller"))][:100],
        "bluetooth_extension_inventory_during": firmware_driver_inventory,
        "bluetooth_stack_modifiers_during": bluetooth_stack_modifiers,
        "usbhost_failed_device_destroy_count": offline_device_destroy_count,
        "usbhost_unrecoverable_userhci_exception_count": sum(
            userhci_exception_attribution[key]
            for key in ("during_active_run", "after_clean_client_shutdown", "unattributed")
        ),
        "usbhost_other_userhci_exception_count": userhci_exception_attribution["other_controller"],
        "usbhost_userhci_exception_attribution": userhci_exception_attribution,
        "hci_vendor_command_opcodes": sorted(set(
            opcode.upper() for opcode in re.findall(
                r"HCI COMMAND RX opcode=0x([0-9A-Fa-f]{4})", wire,
            ) if int(opcode, 16) >= 0xFC00
        )),
        "hci_control_command_count": len(legacy_hci_commands),
        "hci_control_command_opcodes": hci_control_command_opcodes,
        "hci_wire_command_timeline": hci_wire_timeline[:200],
        "intel_init_exchange_progress": intel_init_exchange_progress,
        "hci_supported_command_observation": supported_command_observation,
        "fcfe_matrix_diagnostics": {
            "return_parameters_override": fcfe_return_parameters,
            "controller_selection_result_semantics": "bluetoothd selection-branch log only; does not establish successful HCI initialization",
            "fcfe_command_count": len(fcfe_positions),
            "read_local_version_after_fcfe": "0x1001" in after_first_fcfe,
            "set_event_mask_after_fcfe": "0x0C01" in after_first_fcfe,
            "set_event_mask_page2_after_fcfe": "0x0C63" in after_first_fcfe,
            "bluetoothd_stack_initialization_complete_during_capture": daemon_capture_markers["during_capture"]["stack_initialization_complete"] > 0,
            "bluetoothd_hci_initialization_failed_during_capture": daemon_capture_markers["during_capture"]["hci_initialization_failed"] > 0,
            "bluetoothd_status_408_during_capture_count": daemon_capture_markers["during_capture"]["status_408"],
            "bluetoothd_status_46_during_capture_count": daemon_capture_markers["during_capture"]["status_46"],
            "bluetoothd_outcome_markers": daemon_capture_markers,
        },
        "hci_interrupt_event_count": hci_interrupt_event_packet_count(wire.splitlines()),
        "hci_interrupt_event_observations": hci_interrupt_event_observations(wire.splitlines()),
        "hci_non_success_command_responses": hci_non_success_command_responses(wire.splitlines()),
        "hci_sender_attribution": {
            "usbip_observed_commands": len(hci_wire_timeline),
            "daemon_open_marker_seen": "BTDeviceOpen] called" in daemon,
            "virtual_device_owned_by_bluetoothd": during_virtual["owned_by_bluetoothd"],
            "virtual_intel_firmware_configuration_seen": bool(virtual_firmware_config_lines),
            "firmware_extension_loaded_lines": firmware_driver_inventory["kmutil-showloaded"]["matches"],
            "conclusion": (
                "virtual Intel device reached the Intel firmware-provider stage (selected configuration plus FC05/FC52); no Bluetooth daemon open/ownership was attributed, and USB/IP cannot prove which process issued those commands"
                if virtual_transport_stage == "intel-firmware-provider-probe-before-bluetoothd-open; sender-unproven" else
                "USB/IP logs prove packets reached the virtual device, but cannot identify the sending process; correlate daemon open/ownership and loaded extension evidence"
                if hci_wire_timeline else
                "no HCI command reached the virtual USB/IP device; firmware and descriptor responses cannot yet be judged"
            ),
        },
        "hci_vendor_traffic_source_hint": (
            "no HCI commands observed on virtual USB/IP device"
            if virtual_hci_command_count == 0 else
            "HCI command traffic observed; source remains unproven by the USB/IP trace"
        ),
        "usbhost_log_lines": len(usbhost.splitlines()),
        "usbhost_persisted_log_used": usbhost_persisted_used,
        "bluetooth_firmware_persisted_log_used": firmware_persisted_used,
        "usb_exclusive_open_failure_count": len(exclusive_open_lines),
        "usb_exclusive_open_owner_processes": exclusive_open_owners,
        "usb_exclusive_open_details": exclusive_open_details,
        "controller_snapshots": controller_snapshots,
        "logs": str(folder),
        "coreaudio_inventory_snapshots": {
            phase: str(folder / f"{phase}.audio.json")
            for phase in ("before", "during", "recovered")
            if (folder / f"{phase}.audio.json").is_file()
        },
        "service_plane_snapshot": (
            str(folder / "during.services.ioreg")
            if (folder / "during.services.ioreg").is_file() else None
        ),
    }
    (folder / "summary.json").write_text(json.dumps(report, indent=2) + "\n")
    print(json.dumps(report, indent=2))


def walk_dicts(value):
    """Yield nested JSON objects so System Profiler output shape can vary."""
    if isinstance(value, dict):
        yield value
        for child in value.values():
            yield from walk_dicts(child)
    elif isinstance(value, list):
        for child in value:
            yield from walk_dicts(child)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    matrix = dict(cases())
    parser.add_argument("--case", choices=matrix, metavar="CASE")
    parser.add_argument("--list-prefix", help="list planned cases whose name starts with this prefix")
    parser.add_argument("--client", type=Path, help="current signed usbip-client-host executable")
    parser.add_argument("--server", type=Path, help="server binary built for the profile named in CASE")
    parser.add_argument("--keychain", type=Path, help="temporary keychain containing the matching development identity")
    parser.add_argument("--usb-speed", choices=("full", "high"), help="override the case USB speed")
    parser.add_argument("--attach-order", choices=("virtual-first", "capture-first", "control"), help="override the case attach order")
    parser.add_argument("--configuration", choices=("automatic", "explicit"), help="override configuration behavior")
    parser.add_argument("--settle-seconds", type=int, help="override the bounded settle interval")
    parser.add_argument("--event-packet-size", type=int, choices=(16, 64))
    parser.add_argument(
        "--fcfe-return-parameters",
        choices=("01", "00:04:00:00", "00:04:00:01", "00:04:00:02", "00:04:01:02"),
        help="LOCAL EXPERIMENT ONLY: select a recorded FCFE candidate; valid only for the internal-product-name capture-first case",
    )
    parser.add_argument("--bcd-usb", type=lambda value: int(value, 0))
    parser.add_argument("--bcd-device", type=lambda value: int(value, 0))
    parser.add_argument("--omit-device-strings", action="store_true")
    parser.add_argument("--omit-idle-sco", action="store_true")
    parser.add_argument("--iad", action="store_true")
    parser.add_argument("--omit-hci-alt1", action="store_true")
    parser.add_argument("--sco-endpoints-as-bulk", action="store_true",
                        help="LOCAL INVALID-PROFILE TEST ONLY: describe active SCO isoch endpoints as Bulk")
    parser.add_argument("--legacy-device-protocol", action="store_true")
    parser.add_argument("--audio-only", action="store_true",
                        help="expose only configured audio accessories and capture Core Audio inventory even in quick mode")
    parser.add_argument("--auto-connect-virtual-peer", action="store_true",
                        help="after USB/IP import, use IOBluetooth to connect to the synthetic headset, query SDP, and select its Core Audio output if available")
    parser.add_argument("--auto-connect-output-name", default="Virtual Bluetooth Headset",
                        help="Core Audio output name for --auto-connect-virtual-peer")
    parser.add_argument("--probe-a2dp-playback", action="store_true",
                        help="after the auto-connect helper selects the virtual Core Audio output, play a quiet 3-second tone and record whether AVDTP Start/media traffic follows")
    parser.add_argument("--quick", action="store_true", help="skip slow System Profiler snapshots and use a 3-second recovery window")
    parser.add_argument("--observe-seconds", type=float, default=0.0,
                        help="hold an attached control or capture-first case and sample IORegistry (capture-first also holds the physical controller capture)")
    parser.add_argument("--observe-interval", type=float, default=1.0,
                        help="interval between read-only samples during --observe-seconds")
    parser.add_argument("--restart-bluetoothd-after-capture", action="store_true",
                        help="restart the launchd-managed bluetoothd only in a capture-first case, after Intel ownership is released and the virtual device is attached/configured")
    parser.add_argument("--restart-bluetoothd-after-capture-twice", action="store_true",
                        help="in a capture-first case, repeat the daemon restart after the first scan and endpoint activity, without changing descriptors or releasing capture")
    parser.add_argument("--probe-sco-alternates", action="store_true",
                        help="actively select SCO alternate settings; adds USB control traffic, so use only in a dedicated probe run")
    parser.add_argument("--probe-bulk-serialization", action="store_true",
                        help="actively select interface-0 alt 1 and round-trip HCI Reset over bulk; use only in a dedicated probe run")
    parser.add_argument("--probe-hci-init-command-matrix", action="store_true",
                        help="actively select interface-0 alt 1 and verify common HCI initialization command/event pairs over USB/IP; control cases only")
    parser.add_argument("--skip-interface-probes", action="store_true",
                        help="do not launch auxiliary IOUSBLib interface probes; isolate the USB/IP client's own attach/configure/teardown path")
    parser.add_argument("--configure-before-snapshot", action="store_true",
                        help="in a control case, send SET_CONFIGURATION immediately after enumeration instead of waiting for diagnostic snapshots")
    parser.add_argument("--unconfigure-internal-during-capture", action="store_true",
                        help="temporarily issue SET_CONFIGURATION(0) to the captured built-in Intel controller during capture-first; restore configuration 1 before releasing capture")
    parser.add_argument("--native", action="store_true", help="run one native case on a dedicated test Mac")
    args = parser.parse_args()
    if not args.native:
        selected = (args.case,) if args.case else matrix
        if args.list_prefix:
            selected = (name for name in selected if name.startswith(args.list_prefix))
        for name in selected:
            print(name)
        return
    if not (args.case and args.client and args.server):
        parser.error("--native requires --case, --client and --server")
    if os.geteuid() == 0:
        parser.error(
            "Run native matrix cases as the logged-in user from Terminal, without sudo. "
            "The runner elevates only the capture helper; running the whole harness as root "
            "can duplicate device capture, change TCC context, and create unreadable reports."
        )
    row = matrix[args.case]
    row = list(row)
    if args.usb_speed:
        row[1] = args.usb_speed
    if args.attach_order:
        row[3] = args.attach_order
    if args.configuration:
        row[4] = args.configuration
    if args.settle_seconds is not None:
        if not 0 <= args.settle_seconds <= 60:
            parser.error("--settle-seconds must be between 0 and 60")
        row[5] = args.settle_seconds
    server_overrides = {
        key: value for key, value in (
            ("event_packet_size", args.event_packet_size),
            ("bcd_usb", args.bcd_usb),
            ("bcd_device", args.bcd_device),
            ("omit_device_strings", args.omit_device_strings),
            ("omit_idle_sco", args.omit_idle_sco),
            ("iad", args.iad),
            ("omit_hci_alt1", args.omit_hci_alt1),
            ("sco_endpoints_as_bulk", args.sco_endpoints_as_bulk),
            ("legacy_device_protocol", args.legacy_device_protocol),
            ("audio_only", args.audio_only),
            ("auto_connect_virtual_peer", args.auto_connect_virtual_peer),
            ("auto_connect_output_name", args.auto_connect_output_name if args.auto_connect_virtual_peer else None),
        ) if value is not None and value is not False
    }
    if args.fcfe_return_parameters:
        if row[3] != "capture-first" or "internal-product-string" not in args.case:
            parser.error("--fcfe-return-parameters requires an internal-product-string capture-first case")
        server_overrides["fcfe_return_parameters"] = args.fcfe_return_parameters
    for key in ("bcd_usb", "bcd_device"):
        if key in server_overrides and not 0 <= server_overrides[key] <= 0xFFFF:
            parser.error(f"--{key.replace('_', '-')} must be between 0 and 65535")
    if args.observe_seconds < 0 or args.observe_interval < 0.25:
        parser.error("--observe-seconds must be non-negative and --observe-interval at least 0.25")
    if args.auto_connect_virtual_peer:
        if not args.auto_connect_output_name.strip():
            parser.error("--auto-connect-output-name must not be empty")
        if sys.platform != "darwin":
            parser.error("--auto-connect-virtual-peer is available only on macOS")
        subprocess.run(["/bin/bash", str(TOOLS / "Build-Bluetooth-Connect.sh")], check=True)
    if args.probe_a2dp_playback and not args.auto_connect_virtual_peer:
        parser.error("--probe-a2dp-playback requires --auto-connect-virtual-peer")
    if args.probe_a2dp_playback and row[3] != "capture-first":
        parser.error("--probe-a2dp-playback requires a capture-first case so HCI/media traffic is recorded")
    if args.observe_seconds and row[3] not in ("control", "capture-first"):
        parser.error("long observation requires a control or capture-first case")
    if args.observe_seconds and row[3] == "capture-first" and args.observe_seconds > 25:
        parser.error("capture-first observation is limited to 25 seconds for bounded physical-controller downtime")
    if args.restart_bluetoothd_after_capture and row[3] != "capture-first":
        parser.error("--restart-bluetoothd-after-capture requires a capture-first case")
    if args.unconfigure_internal_during_capture and row[3] != "capture-first":
        parser.error("--unconfigure-internal-during-capture requires a capture-first case")
    if args.restart_bluetoothd_after_capture_twice and (row[3] != "capture-first" or not args.restart_bluetoothd_after_capture):
        parser.error("--restart-bluetoothd-after-capture-twice requires a capture-first case and --restart-bluetoothd-after-capture")
    if (args.probe_bulk_serialization or args.probe_hci_init_command_matrix) and row[3] != "control":
        parser.error("Bulk/HCI diagnostic probes require a control case; they must not capture the built-in controller")
    WORK.mkdir(parents=True, exist_ok=True)
    lock_path = WORK / "native-matrix-run.lock"
    with lock_path.open("a") as lock_file:
        try:
            fcntl.flock(lock_file.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            parser.error(
                "Another native Bluetooth matrix case is already running. "
                "Wait for it to finish before starting another capture."
            )
        try:
            run_case(args.case, row, args.client.resolve(), args.server.resolve(),
                     args.keychain.resolve() if args.keychain else None, args.quick,
                     args.observe_seconds, args.observe_interval,
                     args.restart_bluetoothd_after_capture,
                     args.restart_bluetoothd_after_capture_twice,
                     args.probe_sco_alternates,
                     args.probe_bulk_serialization or args.probe_hci_init_command_matrix,
                     args.probe_hci_init_command_matrix, server_overrides,
                     args.skip_interface_probes, args.configure_before_snapshot,
                     args.unconfigure_internal_during_capture,
                     args.probe_a2dp_playback)
        finally:
            fcntl.flock(lock_file.fileno(), fcntl.LOCK_UN)


if __name__ == "__main__":
    main()
