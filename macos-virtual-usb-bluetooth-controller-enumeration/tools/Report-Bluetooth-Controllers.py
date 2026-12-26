#!/usr/bin/env python3
"""Report USB Bluetooth candidates and daemon ownership without opening a device."""

import hashlib
import argparse
import json
import re
import subprocess


PROPERTY = re.compile(r'"([^"]+)" = (.*)')


def location_fields(value):
    """Normalize IORegistry location IDs without losing their high bits."""
    if value in (None, ""):
        return {"location_id": value, "location_id_hex": None}
    try:
        number = int(str(value), 0)
    except ValueError:
        return {"location_id": value, "location_id_hex": None}
    return {"location_id": number, "location_id_hex": f"0x{number:08X}"}


def usb_devices():
    registry = subprocess.run(
        ["/usr/sbin/ioreg", "-p", "IOUSB", "-l", "-w0"],
        check=True, capture_output=True, text=True,
    ).stdout
    for entry in re.split(r"(?m)^.*\+-o ", registry)[1:]:
        title, _, properties = entry.partition("\n")
        if "<class IOUSBHostDevice," not in title:
            continue
        props = dict(PROPERTY.findall(properties))
        try:
            vendor = int(props["idVendor"])
            product = int(props["idProduct"])
        except (KeyError, ValueError):
            continue
        class_tuple = [int(props.get(key, "0")) for key in
                       ("bDeviceClass", "bDeviceSubClass", "bDeviceProtocol")]
        item = {
            "registry_name": title.split("  <class", 1)[0].strip(),
            "id": f"{vendor:04X}:{product:04X}",
            "vendor_name": props.get("USB Vendor Name", ""),
            "product_name": props.get("USB Product Name", ""),
            "device_class": class_tuple,
            "configuration": int(props.get("kUSBCurrentConfiguration", "0")),
            "link_bps": int(props.get("UsbLinkSpeed", "0")),
            "registry_entry_id": props.get("IORegistryEntryID"),
            "usb_address": props.get("USB Address"),
            "built_in": props.get("built-in"),
            "exclusive_owner": props.get("UsbExclusiveOwner", ""),
            "bluetoothd_exclusive_owner": "bluetoothd" in props.get("UsbExclusiveOwner", ""),
        }
        item.update(location_fields(props.get("locationID")))
        yield item


def usb_candidates(devices):
    return [device for device in devices if device["device_class"][0] == 224]


def usb_bluetooth_interfaces():
    """List interface-class Bluetooth candidates, including composite devices."""
    registry = subprocess.run(
        ["/usr/sbin/ioreg", "-r", "-c", "IOUSBHostInterface", "-l", "-w0"],
        check=True, capture_output=True, text=True,
    ).stdout
    rows = []
    current = None

    def finish():
        if not current:
            return
        try:
            class_tuple = [int(current[key]) for key in (
                "bInterfaceClass", "bInterfaceSubClass", "bInterfaceProtocol",
            )]
            if class_tuple != [224, 1, 1]:
                return
            vendor = int(current["idVendor"])
            product = int(current["idProduct"])
            row = {
                "registry_name": current.get("registry_name"),
                "id": f"{vendor:04X}:{product:04X}",
                "interface_number": int(current.get("bInterfaceNumber", "0")),
                "alternate_setting": int(current.get("bAlternateSetting", "0")),
                "interface_class": class_tuple,
                "endpoint_count": int(current.get("bNumEndpoints", "0")),
                "configuration": int(current.get("bConfigurationValue", "0")),
                "usb_port_type": int(current.get("USBPortType", "-1")),
                "built_in": current.get("built-in"),
            }
            row.update(location_fields(current.get("locationID")))
            rows.append(row)
        except (KeyError, ValueError):
            return

    for line in registry.splitlines():
        if "<class IOUSBHostInterface," in line:
            finish()
            match = re.search(r"\+-o\s+(.*?)\s+<class IOUSBHostInterface,", line)
            current = {"registry_name": match.group(1) if match else None}
            continue
        if current is None:
            continue
        if "<class " in line:
            finish()
            current = None
            continue
        prop = PROPERTY.search(line)
        if prop:
            current[prop.group(1)] = prop.group(2).strip().strip('"')
    finish()
    return rows


def system_controller():
    result = subprocess.run(
        ["/usr/sbin/system_profiler", "SPBluetoothDataType", "-json", "-timeout", "8"],
        check=True, capture_output=True, text=True,
    )
    for item in json.loads(result.stdout).get("SPBluetoothDataType", []):
        props = item.get("controller_properties", {})
        if props:
            address = props.get("controller_address")
            return {
                "chipset": props.get("controller_chipset"),
                "transport": props.get("controller_transport"),
                "firmware": props.get("controller_firmwareVersion"),
                # Compare two runs without including the controller address in the report.
                "token": hashlib.sha256(address.encode()).hexdigest()[:12] if address else None,
            }
    return None


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--fast", action="store_true", help="skip system_profiler; registry-only snapshot")
    args = parser.parse_args()
    devices = list(usb_devices())
    report = {
        "usb_devices": devices,
        "usb_bluetooth_class_devices": usb_candidates(devices),
        "usb_bluetooth_interfaces": usb_bluetooth_interfaces(),
        "note": "usb_bluetooth_class_devices reports device-level class codes; usb_bluetooth_interfaces reports interface-level E0/01/01, including composite adapters.",
    }
    if not args.fast:
        report["system_controller"] = system_controller()
    print(json.dumps(report, indent=2))
