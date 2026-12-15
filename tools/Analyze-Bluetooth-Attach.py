#!/usr/bin/env python3
"""Correlate bluetoothd lifecycle, USB ownership snapshots and USB/IP traffic.

Usage: python3 tools/Analyze-Bluetooth-Attach.py <captured-case-directory>
The report deliberately separates direct observations from temporal inference:
bluetoothd's current logs do not always include a USB registry entry ID beside
BTDeviceCreate/BTDeviceOpen.
"""

import json
from datetime import datetime
from pathlib import Path
import re
import sys


LIFECYCLE = re.compile(
    r"(?P<time>\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d+)"
    r".*?"
    r"(?P<event>BTDeviceCreate|BTDeviceConfigure|BTDeviceOpen|BTDeviceClose|BTDeviceRemoved|"
    r"BTDeviceDestroy|DeviceFoundCB|RegisterBTDevice|FoundBluetoothInterfaces|"
    r"OI_HciIfc_Init_USB|Bluetooth device removed|Initialization failed|Not in supported list|Use external Bluetooth USB Host Controller|"
    r"Found external Bluetooth dongle|Found internal Bluetooth|"
    r"Use internal Bluetooth USB Host Controller|"
    r"setting gUseInternalController|External Bluetooth dongle was not found|"
    r"Found USB Device|USB Product Name|USB Vendor ID|USB Product ID|USB Device Class)"
    r"(?P<tail>.*)"
)
USB_EVENT = re.compile(
    r"USB (?:SUBMIT|CONTROL DONE|SET_CONFIGURATION|SET_INTERFACE|RET_SUBMIT)"
    r"|HCI COMMAND RX|HCI BULK SERIALIZED RX|HCI ACL RX|HCI EVENT TX|HCI TX |HCI ACL TX"
)
SNAP_TIME = re.compile(r"snapshot-(\d+)-")
LOG_TIME = re.compile(r"^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d+)")
VIRTUAL_IDS = {"CAFE:4011", "0A5C:21E8", "05AC:828D", "0B05:17CB"}
OI_STATUS_NAMES = {
    408: "OI_STATUS_INVALID_STATE",
    1201: "OI_HCITRANS_CANNOT_CONNECT_TO_DEVICE",
    1203: "OI_HCITRANS_BUFFER_TOO_SMALL",
    1204: "OI_HCITRANS_NULL_DEVICE_HANDLE",
    1205: "OI_HCITRANS_IO_ERROR",
    1206: "OI_HCITRANS_DEVICE_NOT_READY",
    1207: "OI_HCITRANS_FUNCTION_NOT_SUPPORTED",
    1209: "OI_HCITRANS_ACCESS_DENIED",
    1210: "OI_HCITRANS_ACL_DATA_ERROR",
    1211: "OI_HCITRANS_SCO_DATA_ERROR",
    1212: "OI_HCITRANS_EVENT_DATA_ERROR",
    1214: "OI_HCITRANS_INTERNAL_ERROR",
    1215: "OI_HCITRANS_LINK_NOT_ACTIVE",
    1216: "OI_HCITRANS_INITIALIZING",
}


def oi_status_label(value):
    try:
        value = int(value, 0) if isinstance(value, str) else int(value)
    except (TypeError, ValueError):
        return "unknown"
    name = OI_STATUS_NAMES.get(value)
    return f"{value}({name})" if name else f"{value}(unmapped-OI-status)"


def hci_command_opcodes_from_usbip(lines):
    """Return opcodes actually delivered to the emulated controller."""
    opcodes = []
    legacy_packet = re.compile(r"HCI COMMAND RX seq=\d+[^\n]*?packet=([0-9A-Fa-f ]+)")
    bulk_packet = re.compile(
        r"HCI BULK SERIALIZED RX seq=\d+ type=0x01 length=\d+ packet=([0-9A-Fa-f ]+)"
    )
    for line in lines:
        match = legacy_packet.search(line) or bulk_packet.search(line)
        if not match:
            continue
        try:
            packet = bytes.fromhex(match.group(1))
        except ValueError:
            continue
        if len(packet) >= 3 and packet[2] == len(packet) - 3:
            opcodes.append(int.from_bytes(packet[:2], "little"))
    return opcodes


def load_candidates(path):
    try:
        data = json.loads(path.read_text())
    except (OSError, json.JSONDecodeError):
        return []
    return data.get("usb_devices", [])


def snapshot_series(folder):
    rows = []
    paths = sorted(list(folder.glob("snapshot-*.json")) + list(folder.glob("observe-*.json")))
    for path in paths:
        stamp_path = path.with_suffix(".time")
        try:
            stamp = datetime.fromisoformat(stamp_path.read_text().strip())
            devices = load_candidates(path)
        except (OSError, ValueError):
            continue
        rows.append((stamp, path.name, devices))
    return rows


def event_timestamp(line):
    match = LOG_TIME.search(line)
    if not match:
        return None
    try:
        # log stream compact omits an offset; use the Mac's local timezone.
        return datetime.fromisoformat(match.group(1)).astimezone()
    except ValueError:
        return None


def matching_scan_location(log_lines, scan_index, scan_line):
    """Return a LocationID only when a nearby USB block matches the scan IDs."""
    scan = re.search(
        r"deviceClass\s*\((\d+)\).*?idVendor\s*=\s*0x([0-9a-fA-F]+).*?"
        r"idProduct\s*=\s*0x([0-9a-fA-F]+)", scan_line, re.I,
    )
    if not scan:
        return None
    expected = (int(scan.group(1)), int(scan.group(2), 16), int(scan.group(3), 16))
    # Unified-log output from the same probe can include unrelated daemon
    # activity between the USB property block and its predicate result.
    for start in range(scan_index - 1, max(-1, scan_index - 81), -1):
        if "Found USB Device" not in log_lines[start]:
            continue
        block = "\n".join(log_lines[start:min(scan_index + 1, start + 10)])
        vendor = re.search(r"idVendor\s*=\s*0x([0-9a-fA-F]+)", block, re.I)
        product = re.search(r"idProduct\s*=\s*0x([0-9a-fA-F]+)", block, re.I)
        device_class = re.search(r"deviceClass\s*=\s*0x[0-9a-fA-F]+\s*\((\d+)\)", block, re.I)
        location = re.search(r"locationID\s*=\s*(0x[0-9a-fA-F]+)", block, re.I)
        if not (vendor and product and device_class and location):
            continue
        observed = (int(device_class.group(1)), int(vendor.group(1), 16), int(product.group(1), 16))
        if observed == expected:
            return location.group(1).replace("0X", "0x")
    return None


def matching_firmware_configuration_lines(usbhost_lines, location_id):
    """Keep physical-controller recovery logs out of virtual-node attribution."""
    try:
        low_location = int(str(location_id), 0) & 0xFFFFFFFF
    except (TypeError, ValueError):
        return []
    marker = re.compile(
        rf"@(?:0x)?{low_location:08x}:.*"
        r"IntelBluetoothFirmware selected configuration",
        re.I,
    )
    return [line for line in usbhost_lines if marker.search(line)]


def hci_interrupt_event_packet_count(lines):
    """Count event packets returned on HCI Interrupt IN in either log format."""
    legacy = re.compile(r"\bHCI EVENT TX ep1\b", re.I)
    current = re.compile(r"\bHCI TX type=0x04\s+endpoint=0x81\b", re.I)
    return sum(bool(legacy.search(line) or current.search(line)) for line in lines)


def device_summary(devices):
    values = []
    for device in devices:
        identity = str(device.get("id", "")).upper()
        name = str(device.get("product_name", "")).strip('"')
        if identity in VIRTUAL_IDS or identity.startswith("8087:0032") or device.get("device_class", [0])[0] == 224:
            location = format_location(device.get("location_id"))
            owner = str(device.get("exclusive_owner", "")).strip('"')
            if not owner and device.get("bluetoothd_exclusive_owner"):
                owner = "bluetoothd (legacy snapshot, owner string not retained)"
            values.append(f"{identity}@{location}:{name}:owner={owner or 'none'}")
    return "; ".join(values) if values else "no recognized BT identity in device-level report"


def format_location(value):
    try:
        return f"0x{int(value, 0) if isinstance(value, str) else int(value):08X}"
    except (TypeError, ValueError):
        return value


def summarize_usbip_submits(lines):
    """Count submitted USB/IP URBs by endpoint number and direction.

    USB/IP's URB endpoint is the low endpoint number; direction is a separate
    field. USB descriptor addresses such as 0x81 must therefore be represented
    as endpoint=1, direction=1 in the wire log.
    """
    rows = []
    for line in lines:
        match = re.search(
            r"USB SUBMIT seq=(\d+) (?:endpoint=0x[0-9a-fA-F]+\s+)?"
            r"ep=(\d+) dir=(\d+) len=(\d+) packets=(\d+)",
            line,
        )
        if match:
            rows.append(tuple(map(int, match.groups())))

    def count(endpoint, direction):
        return sum(ep == endpoint and dr == direction for _, ep, dr, _, _ in rows)

    isoch_in = count(3, 1)
    isoch_out = count(3, 0)
    return {
        "total": len(rows),
        "interrupt_in_0x81": count(1, 1),
        "bulk_in_0x82": count(2, 1),
        "bulk_out_0x02": count(2, 0),
        "isochronous_in_0x83": isoch_in,
        "isochronous_out_0x03": isoch_out,
        "isochronous": isoch_in + isoch_out,
    }


def classify_attach_stage(virtual_seen, internal_selected, external_selected,
                          legacy_reset, bulk_reset, opened_markers,
                          created_markers=0, diagnostic_probe_reset=False):
    """Summarize explicit path markers without treating interface-scan false as rejection."""
    if diagnostic_probe_reset:
        return "HCI Reset observed from IOUSBLib diagnostic probe; this is not bluetoothd attachment"
    if bulk_reset:
        return "bulk-serialized HCI Reset observed; sender attribution still required"
    if legacy_reset:
        return "legacy HCI Reset observed; correlate process and controller owner"
    if external_selected:
        return "external controller path selected; no HCI Reset observed"
    if created_markers and not opened_markers:
        if internal_selected:
            return "BTDeviceCreate observed; subsequent internal fallback; no virtual BTDeviceOpen/HCI Reset attribution"
        return "BTDeviceCreate observed; no BTDeviceOpen/HCI Reset attribution"
    if internal_selected:
        return "internal controller path selected; virtual open is not established"
    if virtual_seen and opened_markers == 0:
        return "virtual USB candidate present; no attributable BTDeviceOpen or HCI Reset observed"
    if opened_markers:
        return "BTDeviceOpen marker observed, but it is not keyed to this USB identity"
    return "no directly attributable virtual BT open; inspect registration timing and owner"


def match_virtual_exclusive_open_blockers(lines, virtual_locations):
    """Find exclusive-open failures by USB location, regardless of product string."""
    blockers = []
    for line in lines:
        match = re.search(
            r"failed to open [^:\n]+@([0-9a-f]+):.*exclusive access by pid ([^,]+), ([^\s]+)",
            line, re.I,
        )
        if match and match.group(1).lower().zfill(8) in virtual_locations:
            blockers.append((match.group(2), match.group(3), line))
    return blockers


def _io_service_usb_nodes(path):
    """Parse USB device paths plus descendant drivers and user clients."""
    try:
        lines = Path(path).read_text(errors="replace").splitlines()
    except OSError:
        return []
    rows, nodes, stack, current = [], [], [], None
    wanted = {
        "locationID", "USBSpeed", "UsbLinkSpeed", "idVendor", "idProduct",
        "bDeviceClass", "bDeviceSubClass", "bDeviceProtocol", "bcdUSB",
        "bcdDevice", "bNumConfigurations", "bConfigurationValue",
        "kUSBCurrentConfiguration", "FirmwareLoaded", "UsbExclusiveOwner",
        "IOUserClientCreator", "IOClass", "IOProviderClass", "IONameMatched",
        "IOMatched", "USBPortType", "built-in", "PortNum", "USBAddress",
        "DeviceSpeed", "CurrentPowerState", "MaxPowerState", "USBPowerAvailable",
        "USBPowerRequired", "bInterfaceNumber", "bAlternateSetting",
        "bInterfaceClass", "bInterfaceSubClass", "bInterfaceProtocol", "bNumEndpoints",
    }

    def finish():
        if current:
            nodes.append(current)

    for line in lines:
        match = re.search(r"(\+-o )(.+?)\s+<class ([^,>]+)", line)
        if match:
            finish()
            indent = match.start(1)
            while stack and stack[-1][0] >= indent:
                stack.pop()
            parent = stack[-1][1] if stack else None
            current = {
                "name": match.group(2), "class": match.group(3),
                "properties": {}, "parent": parent, "indent": indent,
            }
            stack.append((indent, current))
            continue
        if current is None:
            continue
        prop = re.search(r'"([^"\n]+)"\s*=\s*(.*)$', line)
        if prop and prop.group(1) in wanted:
            current["properties"][prop.group(1)] = prop.group(2).strip()
    finish()
    for node in nodes:
        if node["class"] != "IOUSBHostDevice":
            continue
        ancestors, parent = [], node["parent"]
        while parent is not None:
            ancestors.append(parent)
            parent = parent["parent"]
        ancestors.reverse()
        descendants = []
        for candidate in nodes:
            if candidate is node:
                continue
            parent = candidate["parent"]
            while parent is not None and parent is not node:
                parent = parent["parent"]
            if parent is node:
                descendants.append(candidate)
        node["parents"] = [entry["name"] for entry in ancestors]
        node["parent_classes"] = [entry["class"] for entry in ancestors]
        node["descendant_services"] = [
            {
                "name": child["name"], "class": child["class"],
                "properties": {
                    key: value for key, value in child["properties"].items()
                    if key in wanted
                },
            }
            for child in descendants
        ]
        node["child_user_clients"] = [
            {
                "name": child["name"], "class": child["class"],
                "creator": child["properties"].get("IOUserClientCreator"),
            }
            for child in descendants if "UserClient" in child["class"]
        ]
        try:
            node["vendor_id"] = int(node["properties"].get("idVendor", ""), 0)
            node["product_id"] = int(node["properties"].get("idProduct", ""), 0)
        except ValueError:
            node["vendor_id"] = node["product_id"] = None
        rows.append(node)
    return rows


def _select_service_nodes(path):
    nodes = _io_service_usb_nodes(path)
    result = {}
    virtual = [node for node in nodes if any(
        "AppleUSBUserHCI" in parent for parent in node["parents"]
    )]
    # A UserHCI controller can host unrelated virtual devices as well as the
    # Bluetooth clone. Prefer a USB Bluetooth-class node (or a known local test
    # identity) instead of whichever IOUSBHostDevice happens to appear first.
    known_bluetooth_ids = {
        (0x8087, 0x0032), (0x0A12, 0x0001), (0x0A5C, 0x21E8),
        (0x05AC, 0x828D), (0x0B05, 0x17CB), (0xCAFE, 0x4011),
    }

    def is_bluetooth_candidate(node):
        props = node["properties"]
        try:
            device_class = int(props.get("bDeviceClass", "-1").strip('"'), 0)
        except ValueError:
            device_class = -1
        return (
            device_class == 0xE0
            or (node["vendor_id"], node["product_id"]) in known_bluetooth_ids
            or "bluetooth" in node["name"].lower()
        )

    preferred_virtual = [node for node in virtual if is_bluetooth_candidate(node)]
    if preferred_virtual:
        virtual = preferred_virtual
    physical = [node for node in nodes if node not in virtual and (
        node["vendor_id"] == 0x8087 and node["product_id"] == 0x0032
    )]
    if not physical:
        physical = [node for node in nodes if node not in virtual and
                    node["properties"].get("bDeviceClass", "").strip('"') in ("224", "0xE0")]
    if physical:
        result["physical"] = physical[0]
    if virtual:
        result["userhci"] = virtual[0]
    return result


def service_chains(path):
    """Return provider ancestry for the observed physical and virtual USB nodes."""
    selected = _select_service_nodes(path)
    return {
        kind: [f"{name} [{service_class}]"
               for name, service_class in zip(node["parents"], node["parent_classes"])]
        + [f"{node['name']} [{node['class']}]" ]
        for kind, node in selected.items()
    }


def service_properties(path):
    """Extract comparison fields without assuming a specific Mac LocationID."""
    selected = _select_service_nodes(path)
    wanted = (
        "locationID", "USBSpeed", "UsbLinkSpeed", "idVendor", "idProduct",
        "bDeviceClass", "bDeviceSubClass", "bDeviceProtocol", "bcdUSB",
        "bcdDevice", "bNumConfigurations", "bConfigurationValue",
        "kUSBCurrentConfiguration", "FirmwareLoaded", "UsbExclusiveOwner",
        "IOUserClientCreator", "IOClass", "IOProviderClass", "IONameMatched",
        "IOMatched", "USBPortType", "built-in", "PortNum", "USBAddress",
        "DeviceSpeed", "CurrentPowerState", "MaxPowerState", "USBPowerAvailable",
        "USBPowerRequired", "child_user_clients", "descendant_services",
    )
    result = {}
    for kind, node in selected.items():
        value = {key: node["properties"][key] for key in wanted
                 if key in node["properties"]}
        value["descendant_services"] = node.get("descendant_services", [])
        value["child_user_clients"] = node.get("child_user_clients", [])
        providers = []
        parent = node.get("parent")
        while parent is not None:
            providers.append({
                "name": parent["name"],
                "class": parent["class"],
                "properties": {
                    key: val for key, val in parent["properties"].items()
                    if key in wanted
                },
            })
            parent = parent.get("parent")
        value["provider_chain"] = list(reversed(providers))
        result[kind] = value
    return result


def main(folder):
    folder = Path(folder)
    daemon_path = folder / "bluetoothd.log"
    usbhost_path = folder / "usbhost.log"
    attach_path = folder / "attach.log"
    server_path = folder / "server.log"
    service_snapshot = folder / "during.services.ioreg"
    if not daemon_path.exists() and not (folder / "bluetoothd-and-usbhost.log").exists():
        raise SystemExit(f"Missing {daemon_path} or bluetoothd-and-usbhost.log")

    series = snapshot_series(folder)
    if series:
        print(f"CONTINUOUS_SNAPSHOTS count={len(series)} first={series[0][1]} last={series[-1][1]}")
        for stamp, name, devices in series:
            print(f"SNAPSHOT {stamp.isoformat()} {name} {device_summary(devices)}")

    print(f"CASE_DIR={folder.resolve()}")
    if service_snapshot.is_file():
        print(f"IO_SERVICE_SNAPSHOT path={service_snapshot} bytes={service_snapshot.stat().st_size}")
        chains = service_chains(service_snapshot)
        properties = service_properties(service_snapshot)
        for kind in ("physical", "userhci"):
            if kind in chains:
                print(f"IO_SERVICE_CHAIN {kind}=" + " -> ".join(chains[kind]))
            if kind in properties:
                print(f"IO_DEVICE_PROPERTIES {kind}=" + json.dumps(properties[kind], sort_keys=True))
        if "physical" in chains and "userhci" in chains:
            physical_classes = [entry.rsplit(" [", 1)[-1].rstrip("]") for entry in chains["physical"]]
            virtual_classes = [entry.rsplit(" [", 1)[-1].rstrip("]") for entry in chains["userhci"]]
            if physical_classes != virtual_classes:
                print("IO_SERVICE_CHAIN_DIFF=USB descriptors may match, but the physical XHCI and virtual UserHCI provider chains differ")
        if "physical" in properties and "userhci" in properties:
            shared = sorted(set(properties["physical"]) & set(properties["userhci"]))
            differing = [key for key in shared if properties["physical"][key] != properties["userhci"][key]]
            print("IO_DEVICE_PROPERTY_DIFF=" + (", ".join(
                f"{key}: physical={properties['physical'][key]} userhci={properties['userhci'][key]}"
                for key in differing
            ) if differing else "none among captured comparison fields"))
    else:
        properties = {}
    print("\nIO_USB_USER_CLIENTS_BY_PHASE (presence proves user-client creation, not successful HCI attach)")
    for phase in ("virtual-attached", "during", "after-bluetoothd-restart", "recovered"):
        phase_path = folder / f"{phase}.services.ioreg"
        phase_properties = service_properties(phase_path) if phase_path.is_file() else {}
        userhci = phase_properties.get("userhci", {})
        clients = userhci.get("child_user_clients", [])
        print(f"IO_USB_USER_CLIENTS phase={phase} present={int(bool(userhci))} "
              f"clients={json.dumps(clients, ensure_ascii=False, sort_keys=True)}")
    for phase in ("before", "virtual-attached", "during", "recovered"):
        candidates = [d for d in load_candidates(folder / f"{phase}.json")
                      if str(d.get("id", "")).upper() in VIRTUAL_IDS
                      or str(d.get("id", "")).upper().startswith("8087:0032")
                      or d.get("device_class", [0])[0] == 224]
        if candidates:
            for d in candidates:
                print(f"USB_SNAPSHOT phase={phase} id={d.get('id')} locationID={format_location(d.get('location_id'))} "
                      f"configuration={d.get('configuration')} exclusiveOwner={d.get('exclusive_owner') or ('bluetoothd (legacy snapshot)' if d.get('bluetoothd_exclusive_owner') else 'none')} "
                      f"product={d.get('product_name','').strip(chr(34))}")

    print("\nBLUETOOTHD_LIFECYCLE (nearest snapshot is temporal evidence, not a direct daemon-to-device key)")
    persisted_daemon = folder / "bluetoothd-persisted.log"
    log_source = (
        persisted_daemon if persisted_daemon.is_file() and persisted_daemon.stat().st_size > 100
        else daemon_path if daemon_path.exists()
        else folder / "bluetoothd-and-usbhost.log"
    )
    lifecycle_lines = []
    log_lines = log_source.read_text(errors="replace").splitlines()
    for line_index, line in enumerate(log_lines):
        m = LIFECYCLE.search(line)
        if m:
            pid_match = re.search(r"\bbluetoothd\[(\d+):", line)
            process_id = pid_match.group(1) if pid_match else "unknown"
            timestamp = event_timestamp(line)
            nearest = min(series, key=lambda row: abs((row[0] - timestamp).total_seconds())) if series and timestamp else None
            proximity = ""
            if nearest:
                delta = (nearest[0] - timestamp).total_seconds()
                proximity = f" nearest={nearest[1]} delta_s={delta:+.2f} [{device_summary(nearest[2])}]"
            candidate_location = ""
            if m.group("event") == "FoundBluetoothInterfaces":
                location = matching_scan_location(log_lines, line_index - 1, line)
                candidate_location = (
                    f" candidateLocationID={location} locationAttribution=matching-usb-device-log-block"
                    if location else " candidateLocationID=unknown locationAttribution=unattributed"
                )
            item = f"{m.group('time')} bluetoothd[{process_id}] {m.group('event')}{candidate_location}{m.group('tail')}{proximity}"
            lifecycle_lines.append(item)
            print(item)

    def calls(name):
        return sum(f"{name}] called" in line for line in lifecycle_lines)

    created = calls("BTDeviceCreate")
    opened = calls("BTDeviceOpen")
    configured = calls("BTDeviceConfigure")
    registered = calls("RegisterBTDevice") + calls("DeviceFoundCB")
    print(f"LIFECYCLE_CALLS found_or_registered={registered} create={created} configure={configured} open={opened} close={calls('BTDeviceClose')} destroy={calls('BTDeviceDestroy')} hci_usb_init={calls('OI_HciIfc_Init_USB')}")

    if usbhost_path.exists():
        print("\nUSB_HOST_KERNEL_EVENTS")
        for line in usbhost_path.read_text(errors="replace").splitlines():
            if re.search(
                r"exclusive access|terminateDevice|enumerat|setConfiguration|failed to open|"
                r"EndpointCreate|isochron|hardwareException|deviceDestroy|unexpected command completion|clientClose",
                line, re.I,
            ):
                print(line)

    if attach_path.exists():
        # Native HCI trace emits structured endpoint lifecycle events. Count
        # these separately from USB/IP submissions: endpoint 0 existing does
        # not mean the Bluetooth interrupt/bulk pipes were created.
        created = []
        for line in attach_path.read_text(errors="replace").splitlines():
            match = re.search(r'"type"\s*:\s*"endpoint-created"\s*,\s*"endpoint"\s*:\s*(\d+)', line)
            if match:
                created.append(int(match.group(1)))
        unique = sorted(set(created))
        print(f"\nIOUSBHOST_ENDPOINTS created_events={len(created)} "
              f"unique_addresses={','.join(f'0x{x:02X}' for x in unique) if unique else 'none'} "
              f"non_control_created={sum(x != 0 for x in created)}")

    tail_paths = sorted(folder.glob("snapshot-*.server-tail.log"))
    if server_path.exists() or tail_paths:
        if server_path.exists():
            lines = server_path.read_text(errors="replace").splitlines()
        else:
            # Each sampled tail overlaps the previous one; de-duplicate exact
            # lines while keeping their first-seen order.
            lines = []
            seen = set()
            for path in tail_paths:
                for line in path.read_text(errors="replace").splitlines():
                    if line not in seen:
                        seen.add(line)
                        lines.append(line)
        selected = [line for line in lines if USB_EVENT.search(line)]
        # Parse the full device descriptor returned to the USB host. This
        # establishes which identity/class the daemon could have observed;
        # it does not imply that bluetoothd accepted that identity.
        descriptor = None
        for line in selected:
            if "USB CONTROL DONE" not in line or "bRequest=0x06" not in line or "value=0x0100" not in line:
                continue
            data_match = re.search(r"\bdata=((?:[0-9A-Fa-f]{2} ?){18})", line)
            if not data_match:
                continue
            raw = bytes.fromhex(data_match.group(1))
            if len(raw) >= 18 and raw[1] == 1:
                descriptor = raw[:18]
                break
        if descriptor:
            print(f"\nUSB_DEVICE_DESCRIPTOR bcdUSB=0x{descriptor[3]:02X}{descriptor[2]:02X} "
                  f"class={descriptor[4]:02X}/{descriptor[5]:02X}/{descriptor[6]:02X} "
                  f"VID:PID={descriptor[9]:02X}{descriptor[8]:02X}:{descriptor[11]:02X}{descriptor[10]:02X} "
                  f"bcdDevice=0x{descriptor[13]:02X}{descriptor[12]:02X}")
        bulk_command_sequences = {
            match.group(1) for line in selected
            if (match := re.search(r"HCI BULK SERIALIZED RX seq=(\d+) type=0x01 ", line))
        }
        decoded_commands = []
        for line in selected:
            match = re.search(r"HCI COMMAND RX seq=(\d+)[^\n]*packet=([0-9A-Fa-f ]+)", line)
            if match and match.group(1) not in bulk_command_sequences:
                decoded_commands.append(match.group(2))
        legacy_reset = any(re.sub(r"\s", "", packet).upper().startswith("030C00")
                           for packet in decoded_commands)
        bulk_reset = any(re.search(
            r"HCI BULK SERIALIZED RX seq=\d+ type=0x01 length=3 packet=03 0C 00(?:\s|$)", line
        ) for line in selected)
        probe_text = "\n".join(
            path.read_text(errors="replace")
            for path in folder.glob("*.iousblib*.txt")
        )
        diagnostic_probe_reset = bool(
            (bulk_reset or legacy_reset)
            and re.search(
                r"(?:bulk-hci-matrix name=Reset opcode=0x0c03 .*?result=PASS|"
                r"bulk-serialization HCI-Reset-roundtrip=PASS|"
                r"HCI Reset.*diagnostic probe)",
                probe_text, re.I,
            )
        )
        if bulk_reset or legacy_reset:
            print(f"HCI_RESET_ATTRIBUTION={'iousblib-diagnostic-probe' if diagnostic_probe_reset else 'source-unattributed'}")
        submits = summarize_usbip_submits(selected)
        command_opcodes = []
        for packet in decoded_commands:
            try:
                raw = bytes.fromhex(packet)
                if len(raw) >= 3:
                    command_opcodes.append(f"0x{int.from_bytes(raw[:2], 'little'):04X}")
            except ValueError:
                continue
        event_count = hci_interrupt_event_packet_count(selected)
        delivered_opcodes = hci_command_opcodes_from_usbip(selected)
        event_mask_wire_count = sum(op == 0x0C01 for op in delivered_opcodes)
        event_mask_page2_wire_count = sum(op == 0x0C63 for op in delivered_opcodes)
        send_failures = []
        set_event_mask_failures = []
        for line in log_lines:
            if "OI_HCIIfc_SendHciCommand failed" in line:
                match = re.search(r"status\s*[=:]\s*(\d+)", line, re.I)
                send_failures.append((match.group(1) if match else "unknown", line))
            if "OI_HCICMD_SetEventMask returned" in line or "OI_HCICMD_SetEventMaskPage2 returned" in line:
                match = re.search(r"returned\D+(\d+)", line, re.I)
                set_event_mask_failures.append((match.group(1) if match else "unknown", line))
        if send_failures:
            rendered = ",".join(oi_status_label(status) for status, _ in send_failures)
            print(f"HCI_INTERFACE_SEND_FAILURES count={len(send_failures)} statuses={rendered}")
            for _, line in send_failures:
                print(f"  {line}")
        if set_event_mask_failures or event_mask_wire_count or event_mask_page2_wire_count:
            if set_event_mask_failures and not event_mask_wire_count and not event_mask_page2_wire_count:
                conclusion = "scheduler-or-transport-pre-submit; no 0x0C01/0x0C63 USB/IP command observed, so no controller reply can explain this error"
            elif event_mask_wire_count or event_mask_page2_wire_count:
                conclusion = "event-mask command reached USB/IP; inspect its matching Command Complete and command-credit sequence"
            else:
                conclusion = "daemon logged an event-mask scheduling result, but wire attribution is absent"
            rendered = ",".join(status for status, _ in set_event_mask_failures) or "none"
            print(f"SET_EVENT_MASK_TRACE host_scheduler_results={rendered} usbip_0c01={event_mask_wire_count} usbip_0c63={event_mask_page2_wire_count} conclusion={conclusion}")
            for _, line in set_event_mask_failures:
                print(f"  {line}")
        usbhost_lines = (
            usbhost_path.read_text(errors="replace").splitlines()
            if usbhost_path.exists() else []
        )
        firmware_match_count = sum(
            "IntelBluetoothFirmware selected configuration" in line
            for line in usbhost_lines
        )
        virtual_firmware_lines = matching_firmware_configuration_lines(
            usbhost_lines, properties.get("userhci", {}).get("locationID"),
        )
        print(f"HCI_HOST_ACTIVITY ep0CommandCount={len(decoded_commands)} "
              f"commandOpcodes={','.join(command_opcodes) if command_opcodes else 'none'} "
              f"interruptEventPackets={event_count} "
              f"intelFirmwareConfigurationMatches={len(virtual_firmware_lines)} "
              f"intelFirmwareConfigurationTotal={firmware_match_count} "
              f"resetSeen={int(legacy_reset or bulk_reset)}")
        print(f"\nUSBIP_COUNTS totalLines={len(lines)} controlSubmit={sum('USB CONTROL DONE' in x for x in selected)} "
              f"LegacyHCIReset={int(legacy_reset)} BulkSerializedHCIReset={int(bulk_reset)} "
              f"interruptIN={submits['interrupt_in_0x81']} "
              f"bulkIN={submits['bulk_in_0x82']} "
              f"bulkOUT={submits['bulk_out_0x02']} "
              f"isoIN={submits['isochronous_in_0x83']} "
              f"isoOUT={submits['isochronous_out_0x03']} "
              f"iso={submits['isochronous']}")
        for line in selected:
            print(line)

        virtual_seen = any(str(d.get("id", "")).upper() in VIRTUAL_IDS
                           for _, _, devices in series for d in devices)
        if not series:
            virtual_seen = any(str(d.get("id", "")).upper() in VIRTUAL_IDS
                               for phase in ("before", "virtual-attached", "during", "recovered")
                               for d in load_candidates(folder / f"{phase}.json"))
        internal_selected = any(
            "Use internal Bluetooth USB Host Controller" in line
            for line in lifecycle_lines
        )
        external_selected = any(
            "Use external Bluetooth USB Host Controller" in line
            for line in lifecycle_lines
        )
        print(f"\nBLUETOOTHD_SELECTION internal_path_marker={int(internal_selected)} "
              f"external_path_marker={int(external_selected)} "
              f"interface_scan_false_count={sum('returned false' in line and 'FoundBluetoothInterfaces' in line for line in lifecycle_lines)}")
        stage = classify_attach_stage(
            virtual_seen, internal_selected, external_selected,
            legacy_reset, bulk_reset, opened, created, diagnostic_probe_reset,
        )
        persisted_host_log = folder / "usbhost-persisted.log"
        stream_host_log = folder / "usbhost.log"
        host_log = persisted_host_log if persisted_host_log.is_file() else stream_host_log
        try:
            host_lines = host_log.read_text(errors="replace").splitlines()
        except OSError:
            host_lines = []
        usbhost_lines = [
            line for line in host_lines
            if "failed to open" in line.lower() and "exclusive access by pid" in line.lower()
        ]
        if usbhost_lines:
            print(f"\nUSB_EXCLUSIVE_OPEN_FAILURES={len(usbhost_lines)}")
            for line in usbhost_lines:
                print(line)

        # Match kernel exclusive-open conflicts to the virtual UserHCI node by
        # its 32-bit port suffix. The PID in this message identifies the
        # existing exclusive holder; it does not identify which client made
        # the failed open, nor prove that the conflict caused bluetoothd to
        # skip candidate discovery.
        virtual_locations = set()
        for phase in ("virtual-attached", "during", "recovered"):
            for device in load_candidates(folder / f"{phase}.json"):
                location = device.get("location_id")
                identity = str(device.get("id", "")).upper()
                try:
                    location = int(location, 0) if isinstance(location, str) else int(location)
                except (TypeError, ValueError):
                    continue
                if location > 0xFFFFFFFF and (
                    identity in VIRTUAL_IDS or identity.startswith("8087:0032")
                ):
                    virtual_locations.add(f"{location & 0xFFFFFFFF:08x}")
        virtual_blockers = match_virtual_exclusive_open_blockers(
            usbhost_lines, virtual_locations,
        )
        if virtual_blockers:
            holders = sorted({f"pid {pid}, {name}" for pid, name, _ in virtual_blockers})
            print(f"VIRTUAL_EXCLUSIVE_OPEN_CONFLICTS=existing-holder:{'; '.join(holders)}")
            for _, _, line in virtual_blockers:
                print(line)
            print("ATTACH_INTERPRETATION=an exclusive-open conflict was logged for the virtual USB location; this is a separate observation and does not establish why bluetoothd did or did not discover/open the candidate")
        print(f"\nATTACH_STAGE={stage}")
        if stage == "no directly attributable virtual BT open; inspect registration timing and owner":
            print("NEXT_LAYER=compare IORegistry provider chain, service publication, daemon discovery timing, identity policy and loaded firmware/BlueTool components; HCI response bytes are downstream")
        elif "candidate" in stage and "open" in stage:
            print("NEXT_LAYER=resolve candidate selection and interface ownership before changing HCI payloads")
        elif "HCI Reset observed" in stage:
            print("NEXT_LAYER=attribute this packet to bluetoothd and this USB LocationID before treating it as a native attach")

    print("\nLIMITATION: BTDevice* logs are not always tagged with VID/PID or locationID."
          " A unique candidate appearing at the same time is suggestive only. The IORegistry snapshots expose USB identity/location/ownership, but do not prove which object a private bluetoothd BTDevice refers to.")


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit(__doc__)
    main(sys.argv[1])
