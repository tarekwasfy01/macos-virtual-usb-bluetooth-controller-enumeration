#!/usr/bin/env python3
"""Compare a captured physical USB Bluetooth descriptor set to a USB/IP log."""

import argparse
import json
from pathlib import Path
import re


CAPTURE_LINE = re.compile(r"^(device|configuration|bos) length=(\d+) hex=([0-9A-Fa-f ]+)$", re.M)
SERVER_CONFIGURATION = re.compile(
    r"USB CONTROL DONE[^\n]*bRequest=0x06 value=0x0200"
    r"[^\n]*actual=(\d+)[^\n]*data=([0-9A-Fa-f ]+)", re.I,
)
SERVER_DEVICE = re.compile(
    r"USB CONTROL DONE[^\n]*bRequest=0x06 value=0x0100"
    r"[^\n]*actual=(\d+)[^\n]*data=([0-9A-Fa-f ]+)", re.I,
)
SERVER_BOS = re.compile(
    r"USB CONTROL DONE[^\n]*bRequest=0x06 value=0x0f00"
    r"[^\n]*actual=(\d+)[^\n]*data=([0-9A-Fa-f ]+)", re.I,
)


def parse_capture(path):
    text = Path(path).read_text(errors="replace")
    result = {}
    for kind, length, hex_data in CAPTURE_LINE.findall(text):
        data = bytes.fromhex(hex_data)
        if len(data) == int(length):
            result[kind] = data
    missing = {"device", "configuration"} - result.keys()
    if missing:
        raise ValueError(f"capture is missing descriptor(s): {', '.join(sorted(missing))}")
    return result


def parse_server_configuration(path):
    text = Path(path).read_text(errors="replace")
    candidates = []
    for length, hex_data in SERVER_CONFIGURATION.findall(text):
        data = bytes.fromhex(hex_data)
        if len(data) == int(length):
            candidates.append(data)
    if not candidates:
        raise ValueError("USB/IP log has no complete GET_DESCRIPTOR(Configuration) response")
    return max(candidates, key=len)


def parse_server_device(path):
    text = Path(path).read_text(errors="replace")
    for length, hex_data in SERVER_DEVICE.findall(text):
        data = bytes.fromhex(hex_data)
        if len(data) == int(length) and len(data) >= 18:
            return data[:18]
    raise ValueError("USB/IP log has no complete GET_DESCRIPTOR(Device) response")


def parse_server_bos(path):
    text = Path(path).read_text(errors="replace")
    candidates = []
    for length, hex_data in SERVER_BOS.findall(text):
        data = bytes.fromhex(hex_data)
        if len(data) == int(length):
            candidates.append(data)
    return max(candidates, key=len) if candidates else None


def byte_differences(reference, actual):
    size = max(len(reference), len(actual))
    return [
        {"offset": index,
         "reference": reference[index] if index < len(reference) else None,
         "usbip": actual[index] if index < len(actual) else None}
        for index in range(size)
        if index >= len(reference) or index >= len(actual)
        or reference[index] != actual[index]
    ]


def named_device_differences(differences):
    names = {
        2: "bcdUSB low byte", 3: "bcdUSB high byte",
        4: "bDeviceClass", 5: "bDeviceSubClass", 6: "bDeviceProtocol",
        7: "bMaxPacketSize0", 8: "idVendor low byte", 9: "idVendor high byte",
        10: "idProduct low byte", 11: "idProduct high byte",
        12: "bcdDevice low byte", 13: "bcdDevice high byte",
        14: "iManufacturer", 15: "iProduct", 16: "iSerialNumber",
    }
    for row in differences:
        row["field"] = names.get(row["offset"], "descriptor byte")
    return differences


def compare(capture_path, server_log_path):
    captured = parse_capture(capture_path)
    virtual_device = parse_server_device(server_log_path)
    virtual_config = parse_server_configuration(server_log_path)
    virtual_bos = parse_server_bos(server_log_path)
    report = {
        "physical_device_descriptor_length": len(captured["device"]),
        "usbip_device_descriptor_length": len(virtual_device),
        "physical_configuration_descriptor_length": len(captured["configuration"]),
        "usbip_configuration_descriptor_length": len(virtual_config),
        "device_descriptor_differences": named_device_differences(
            byte_differences(captured["device"], virtual_device)
        ),
        "configuration_byte_differences": byte_differences(
            captured["configuration"], virtual_config
        ),
        "configuration_exact_match": captured["configuration"] == virtual_config,
    }
    if "bos" in captured:
        report["physical_bos_descriptor_length"] = len(captured["bos"])
        report["usbip_bos_descriptor_length"] = len(virtual_bos) if virtual_bos else None
        report["bos_exact_match"] = virtual_bos == captured["bos"]
        report["bos_byte_differences"] = (
            byte_differences(captured["bos"], virtual_bos) if virtual_bos is not None else None
        )
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("captured_descriptors", type=Path)
    parser.add_argument("usbip_server_log", type=Path)
    args = parser.parse_args()
    report = compare(args.captured_descriptors, args.usbip_server_log)
    print(json.dumps(report, indent=2, sort_keys=True))


if __name__ == "__main__":
    main()
