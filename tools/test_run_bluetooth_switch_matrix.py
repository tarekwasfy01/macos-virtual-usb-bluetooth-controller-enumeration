#!/usr/bin/env python3
"""Regression tests for the USB/IP evidence counters."""

import importlib.util
import json
from pathlib import Path
from unittest.mock import patch
import subprocess
import tempfile
import unittest


MODULE_PATH = Path(__file__).with_name("Run-Bluetooth-Switch-Matrix.py")
SPEC = importlib.util.spec_from_file_location("bluetooth_matrix", MODULE_PATH)
MATRIX = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(MATRIX)
ANALYZER_PATH = Path(__file__).with_name("Analyze-Bluetooth-Attach.py")
ANALYZER_SPEC = importlib.util.spec_from_file_location("bluetooth_analyzer", ANALYZER_PATH)
ANALYZER = importlib.util.module_from_spec(ANALYZER_SPEC)
ANALYZER_SPEC.loader.exec_module(ANALYZER)


class USBSubmitSummaryTests(unittest.TestCase):
    def test_server_readiness_deadline_allows_slow_usb_stick_startup(self):
        self.assertGreaterEqual(MATRIX.SERVER_STARTUP_TIMEOUT_SECONDS, 20)

    def test_snapshot_ioreg_timeout_is_recorded_without_aborting_run(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            folder = Path(temp_dir)

            def fake_run(command, stdout=None, stderr=None, check=False, timeout=None, **kwargs):
                if command[:3] == ["/usr/sbin/ioreg", "-p", "IOService"]:
                    raise subprocess.TimeoutExpired(command, timeout)
                if stdout is not None and command[0] == MATRIX.sys.executable:
                    stdout.write("{}\n")
                return subprocess.CompletedProcess(command, 0)

            with patch.object(MATRIX.subprocess, "run", side_effect=fake_run):
                MATRIX.snapshot(folder, "recovered", full=False, audio=False)

            error = (folder / "recovered.services.ioreg.err").read_text()
            self.assertIn("SNAPSHOT_COMMAND_FAILED=TimeoutExpired", error)
            self.assertTrue((folder / "recovered.ioreg").exists())
            self.assertTrue((folder / "recovered.interfaces.ioreg").exists())
            self.assertTrue((folder / "recovered.kmutil-showloaded.txt").exists())

    def test_identity_only_profiles_report_the_requested_usb_ids(self):
        expected = {
            "intel-reference-generic-identity-broadcom-0a5c-21e8": (0x0A5C, 0x21E8),
            "intel-reference-generic-identity-asus-0b05-17cb": (0x0B05, 0x17CB),
            "intel-reference-generic-identity-csr-0a12-0001": (0x0A12, 0x0001),
        }
        for profile, identity in expected.items():
            with self.subTest(profile=profile):
                self.assertEqual(MATRIX.usb_identity_for_profile(profile), identity)
                label = MATRIX.identity_profile_for_usb_profile(profile)
                self.assertTrue(label.startswith("identity-only-"))

        cases = dict(MATRIX.cases())
        for case_name in (
            "identity-broadcom-0a5c-21e8-intel-reference-descriptors-internal-name-intel-hci-capture-first-20s",
            "identity-asus-0b05-17cb-intel-reference-descriptors-internal-name-intel-hci-capture-first-20s",
            "identity-csr-0a12-0001-intel-reference-descriptors-internal-name-intel-hci-capture-first-20s",
        ):
            self.assertEqual(cases[case_name][4], "explicit")

    def test_generic_profiles_keep_project_ids_in_reports(self):
        self.assertEqual(
            MATRIX.usb_identity_for_profile("intel-reference-generic-product-name-pid4012"),
            (0xCAFE, 0x4012),
        )
        self.assertEqual(
            MATRIX.identity_profile_for_usb_profile("intel-reference-generic"),
            "project-cafe-4011-with-captured-intel-descriptors",
        )

    def test_controller_profile_runner_restarts_daemon_during_capture(self):
        runner = Path(__file__).with_name("Run-Intel-Clone-Attach-Once.command").read_text()
        self.assertIn("--restart-bluetoothd-after-capture", runner)
        matrix_loop = runner.split('if [[ "$CONTROLLER_PROFILE_MATRIX" == "1" ]]', 1)[1]
        matrix_loop = matrix_loop.split("elif [[", 1)[0]
        self.assertIn("--skip-interface-probes --restart-bluetoothd-after-capture", matrix_loop)

    def test_a2dp_playback_probe_waits_for_selected_virtual_output(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            folder = Path(temp_dir)
            server_log = folder / "server.log"
            server_log.write_text(
                "COREAUDIO selected output=Virtual Bluetooth Headset\n"
                "AVDTP[Virtual Bluetooth Headset] command signal=0x07 len=1\n"
            )
            completed = subprocess.CompletedProcess(
                ["/usr/bin/afplay"], 0, stdout="", stderr="",
            )
            with patch.object(MATRIX.subprocess, "run", return_value=completed) as play:
                result = MATRIX.run_a2dp_playback_probe(
                    folder, server_log, "Virtual Bluetooth Headset",
                    type("Capture", (), {"poll": lambda self: None})(),
                )
            play.assert_called_once()
            self.assertTrue(result["selection_marker_seen"])
            self.assertTrue(result["played"])
            self.assertTrue(result["media_start_signal_seen"])
            self.assertTrue((folder / "a2dp-playback-probe.wav").is_file())

    def test_a2dp_probe_accepts_verified_default_bluetooth_output_without_marker(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            folder = Path(temp_dir)
            server_log = folder / "server.log"
            server_log.write_text("A2DP link is connected; no helper marker was emitted\n")
            inventory = json.dumps({"SPAudioDataType": [{"_items": [{
                "_name": "Virtual Bluetooth Headset",
                "coreaudio_default_audio_output_device": "spaudio_yes",
                "coreaudio_device_output": 2,
                "coreaudio_device_transport": "coreaudio_device_type_bluetooth",
            }]}]})
            system_profiler = subprocess.CompletedProcess(
                ["/usr/sbin/system_profiler"], 0, stdout=inventory, stderr="",
            )
            playback = subprocess.CompletedProcess(
                ["/usr/bin/afplay"], 0, stdout="", stderr="",
            )
            with patch.object(MATRIX.subprocess, "run", side_effect=[system_profiler, playback]) as run:
                result = MATRIX.run_a2dp_playback_probe(
                    folder, server_log, "Virtual Bluetooth Headset",
                    type("Capture", (), {"poll": lambda self: None})(),
                )
            self.assertEqual(run.call_count, 2)
            self.assertFalse(result["selection_marker_seen"])
            self.assertTrue(result["coreaudio_default_output_verified"])
            self.assertEqual(result["playback_gate"], "system-profiler-default-bluetooth-output")
            self.assertTrue(result["played"])
            self.assertTrue((folder / "a2dp-playback-probe.wav").is_file())

    def test_a2dp_probe_does_not_accept_nondefault_or_nonbluetooth_route(self):
        inventory = json.dumps({"SPAudioDataType": [{"_items": [{
            "_name": "Virtual Bluetooth Headset",
            "coreaudio_default_audio_output_device": "spaudio_no",
            "coreaudio_device_output": 2,
            "coreaudio_device_transport": "coreaudio_device_type_bluetooth",
        }]}]})
        self.assertFalse(MATRIX.coreaudio_default_bluetooth_output_matches(
            inventory, "Virtual Bluetooth Headset",
        ))
        inventory = inventory.replace("spaudio_no", "spaudio_yes").replace(
            "coreaudio_device_type_bluetooth", "coreaudio_device_type_unknown",
        )
        self.assertFalse(MATRIX.coreaudio_default_bluetooth_output_matches(
            inventory, "Virtual Bluetooth Headset",
        ))

    def test_sanitized_builtin_descriptor_reference_is_loaded(self):
        reference = MATRIX.captured_intel_usb_descriptor_reference()
        self.assertEqual(len(reference["device"]), 18)
        self.assertEqual(len(reference["configuration"]), 200)
        self.assertEqual(len(reference["bos"]), 12)
        self.assertEqual(
            MATRIX.captured_intel_configuration_sha256(),
            "5614bb85b0353fc3be66d445669715e7813fdf580c9d294d59dc4648a552a279",
        )

    def test_intel_firmware_configuration_matches_named_virtual_usb_node(self):
        log = "\n".join([
            "Bluetooth USB Host Controller@80100000: "
            "IOUSBHostDevice::setConfigurationGated: "
            "IntelBluetoothFirmware selected configuration 1",
            "IOUSBHostDevice@14c00000: "
            "IOUSBHostDevice::setConfigurationGated: "
            "IntelBluetoothFirmware selected configuration 1",
        ])
        self.assertEqual(
            MATRIX.firmware_configuration_lines_for_location(
                log, "0xFFFFFFFF80100000",
            ),
            [log.splitlines()[0]],
        )
        self.assertEqual(
            ANALYZER.matching_firmware_configuration_lines(
                log.splitlines(), "0xFFFFFFFF80100000",
            ),
            [log.splitlines()[0]],
        )

    def test_control_timeline_joins_setup_payload_and_hci_completion(self):
        wire = "\n".join([
            "2026/12/13 09:00:00.000001 USB CONTROL seq=7 dir=0 "
            "setup=20 00 00 00 00 00 03 00 payload=03 0C 00",
            "2026/12/13 09:00:00.000120 USB CONTROL DONE seq=7 "
            "bmRequestType=0x20 bRequest=0x00 value=0x0000 index=0x0000 "
            "status=0 actual=0 requested=3 config=1 alt0=0 alt1=0 "
            "bulkSerialized=false data=",
        ])
        result = MATRIX.parse_usb_control_timeline(wire)
        self.assertEqual(len(result["transfers"]), 1)
        transfer = result["transfers"][0]
        self.assertEqual(transfer["hci_opcode"], "0x0C03")
        self.assertEqual(transfer["payload_hex"], "030C00")
        self.assertEqual(transfer["status"], 0)
        self.assertTrue(transfer["setup_observed"])

    def test_control_timeline_reports_unpaired_failed_ep0_completion(self):
        wire = (
            "2026/12/13 09:00:00.000120 USB CONTROL DONE seq=9 "
            "bmRequestType=0x80 bRequest=0x06 value=0x0100 index=0x0000 "
            "status=-32 actual=0 requested=18 config=0 alt0=0 alt1=0 "
            "bulkSerialized=false data="
        )
        result = MATRIX.parse_usb_control_timeline(wire)
        self.assertEqual(result["transfers"][0]["status"], -32)
        self.assertFalse(result["transfers"][0]["setup_observed"])
        self.assertEqual(result["request_summary"]["0x80/0x06/0x0100/0x0000"]["status_counts"], {"-32": 1})

    def test_usb_reenumerate_decodes_no_device_from_iokit(self):
        rows = MATRIX.usb_reenumerate_statuses(
            "2026-12-12 02:03:22.802 [bm3_usb] USBDeviceReEnumerate() returned 0xE00002C0"
        )
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["code"], "0xe00002c0")
        self.assertEqual(rows[0]["symbol"], "kIOReturnNoDevice")

    def test_supported_list_events_preserve_explicit_candidate_gate(self):
        rows = MATRIX.bluetoothd_supported_list_events("\n".join([
            "[bm3_usb] in BAM supported list",
            "[bm3_usb] -- Not in supported list",
            "FoundBluetoothInterfaces() returned false",
        ]))
        self.assertEqual(len(rows), 2)
        self.assertIn("in BAM supported list", rows[0])
        self.assertIn("Not in supported list", rows[1])

    def test_usb_user_clients_are_scoped_to_exact_virtual_device(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            registry = Path(temp_dir) / "services.ioreg"
            registry.write_text("\n".join([
                "  +-o Other Bluetooth@14c00000 <class IOUSBHostDevice, id 1>",
                '  |   "locationID" = 348127232',
                "  |   +-o bluetoothd <class AppleUSBHostDeviceUserClient, id 2>",
                '  |   |   "IOUserClientCreator" = "pid 1, bluetoothd"',
                "  +-o Bluetooth USB Host Controller@81100000 <class IOUSBHostDevice, id 3>",
                '      "locationID" = 18446744071579893760',
                "      +-o bluetoothd <class AppleUSBHostDeviceUserClient, id 4>",
                '      |   "IOUserClientCreator" = "pid 20, bluetoothd"',
                "      +-o Google Chrome <class AppleUSBHostDeviceUserClient, id 5>",
                '          "IOUserClientCreator" = "pid 21, Google Chrome"',
            ]))
            clients = MATRIX.usb_device_user_clients(registry, "0xFFFFFFFF81100000")
        self.assertEqual(clients, [
            {"service": "bluetoothd", "creator": "pid 20, bluetoothd"},
            {"service": "Google Chrome", "creator": "pid 21, Google Chrome"},
        ])

    def test_intel_capture_hold_case_preserves_attach_without_restarting_daemon(self):
        cases = dict(MATRIX.cases())
        row = cases["intel-8087-0032-clone-capture-first-no-restart-hold-20s"]
        self.assertEqual(row[3], "capture-first")
        self.assertEqual(row[4], "automatic")
        self.assertFalse(row[6])

    def test_generic_intel_descriptor_capture_hold_avoids_intel_firmware_identity(self):
        cases = dict(MATRIX.cases())
        row = cases["intel-reference-descriptors-generic-id-capture-first-no-restart-hold-20s"]
        self.assertEqual(row[0], "intel-reference-generic")
        self.assertEqual(row[3], "capture-first")
        self.assertEqual(row[4], "explicit")
        self.assertFalse(row[6])

    def test_generic_intel_bulk_alt_capture_hold_isolated_from_intel_firmware_identity(self):
        cases = dict(MATRIX.cases())
        row = cases[
            "intel-reference-descriptors-generic-id-bulk-alt-capture-first-no-restart-hold-20s"
        ]
        self.assertEqual(row[0], "intel-reference-generic-bulk-alt")
        self.assertEqual(row[3], "capture-first")
        self.assertEqual(row[4], "explicit")
        self.assertFalse(row[6])

    def test_generic_auto_enumeration_matrix_includes_intel_hci_response_ab(self):
        cases = dict(MATRIX.cases())
        no_string = cases["generic-cafe-auto-enumeration-intel-hci-no-product-string-capture-first-hold-20s"]
        internal_name = cases["generic-cafe-auto-enumeration-intel-hci-internal-product-string-capture-first-hold-20s"]
        self.assertEqual(no_string[0], "intel-reference-generic-intel-hci")
        self.assertEqual(internal_name[0], "intel-reference-generic-product-name-intel-hci")
        for row in (no_string, internal_name):
            self.assertEqual(row[3:5], ("capture-first", "automatic"))
            self.assertFalse(row[6])

    def test_native_broadcom_alias_matrix_has_distinct_documented_ids(self):
        cases = dict(MATRIX.cases())
        expected = {
            "native-usb-broadcom-reference-0a5c-21e8-capture-first-hold-20s": "broadcom",
            "native-usb-broadcom-id-only-asus-bt400-0b05-17cb-capture-first-hold-20s": "broadcom-asus-bt400",
            "native-usb-broadcom-id-only-bcm20702-module-0a5c-6417-capture-first-hold-20s": "broadcom-module-6417",
            "native-usb-broadcom-id-only-bcm2070-0a5c-217d-capture-first-hold-20s": "broadcom-bcm2070-217d",
        }
        for name, profile in expected.items():
            self.assertEqual(cases[name][0], profile)
            self.assertTrue(cases[name][6])
            self.assertEqual(cases[name][3:5], ("capture-first", "automatic"))

    def test_generic_intel_internal_product_name_case_changes_single_descriptor_field(self):
        cases = dict(MATRIX.cases())
        baseline = cases[
            "intel-reference-descriptors-generic-id-capture-first-no-restart-hold-20s"
        ]
        product_name = cases[
            "intel-reference-descriptors-generic-id-internal-product-name-capture-first-no-restart-hold-20s"
        ]
        self.assertEqual(baseline[1:], product_name[1:])
        self.assertEqual(baseline[0], "intel-reference-generic")
        self.assertEqual(product_name[0], "intel-reference-generic-product-name")

    def test_generic_hci_external_product_name_ab_uses_same_runtime_settings(self):
        cases = dict(MATRIX.cases())
        internal_name = cases[
            "generic-cafe-auto-enumeration-internal-product-string-capture-first-hold-20s"
        ]
        external_name = cases[
            "generic-cafe-auto-enumeration-external-product-string-generic-hci-capture-first-hold-20s"
        ]
        external_name_restart = cases[
            "generic-cafe-auto-enumeration-external-product-string-generic-hci-capture-first-restart-hold-20s"
        ]
        internal_name_restart = cases[
            "generic-cafe-auto-enumeration-internal-product-string-generic-hci-capture-first-restart-hold-20s"
        ]
        self.assertEqual(internal_name[1:], external_name[1:])
        self.assertEqual(internal_name[0], "intel-reference-generic-product-name")
        self.assertEqual(external_name[0], "intel-reference-generic-external-product-name")
        self.assertEqual(external_name[3:5], ("capture-first", "automatic"))
        self.assertFalse(external_name[6])
        self.assertEqual(external_name_restart[:6], external_name[:6])
        self.assertFalse(external_name_restart[6])
        self.assertEqual(internal_name_restart[1:], external_name_restart[1:])
        self.assertEqual(internal_name_restart[0], "intel-reference-generic-product-name")
        self.assertFalse(internal_name_restart[6])

    def test_product_string_parser_decodes_utf16le_get_descriptor_response(self):
        # USB string descriptor: bLength, STRING type, UTF-16LE payload.
        name = "Bluetooth USB Host Controller"
        payload = bytes((len(name.encode("utf-16le")) + 2, 0x03)) + name.encode("utf-16le")
        wire = (
            "USB CONTROL DONE seq=7 bmRequestType=0x80 bRequest=0x06 "
            "value=0x0301 index=0x0409 status=0 actual="
            f"{len(payload)} data={payload.hex(' ')}"
        )
        result = MATRIX.parse_usb_product_string_descriptors(wire)
        self.assertEqual(result["usb_product_string_request_count"], 1)
        self.assertEqual(result["usb_product_string_success_count"], 1)
        self.assertEqual(result["usb_product_string_names_returned"], [name])
        self.assertTrue(result["usb_product_string_exact_internal_name_seen"])

    def test_product_string_parser_does_not_count_failed_or_non_product_requests(self):
        wire = "\n".join([
            "USB CONTROL DONE seq=7 bmRequestType=0x80 bRequest=0x06 value=0x0301 index=0x0409 status=-1 actual=0 data=",
            "USB CONTROL DONE seq=8 bmRequestType=0x80 bRequest=0x06 value=0x0302 index=0x0409 status=0 actual=4 data=04034100",
        ])
        result = MATRIX.parse_usb_product_string_descriptors(wire)
        self.assertEqual(result["usb_product_string_request_count"], 1)
        self.assertEqual(result["usb_product_string_success_count"], 0)
        self.assertFalse(result["usb_product_string_exact_internal_name_seen"])

    def test_device_create_in_shutdown_boundary_is_not_counted_during_capture(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            handoff = Path(temp_dir) / "capture-handoff.json"
            handoff.write_text('{"observed_at":"2026-12-12T00:00:39+01:00"}')
            result = MATRIX.classify_bluetooth_lifecycle_window(
                "\n".join([
                    "2026-12-12 00:00:45.000 Df bluetoothd[1:1] [bm3_usb][BTDeviceCreate] called",
                    "2026-12-12 00:01:05.988 Df bluetoothd[1:1] [bm3_usb][BTDeviceCreate] called",
                ]),
                "2026/12/12 00:01:05 USB/IP attach shutdown: runtime 1/1 closed cleanly",
                handoff,
            )
        self.assertEqual(result["device_create_during_capture_count"], 1)
        self.assertEqual(result["device_create_after_shutdown_count"], 1)
        self.assertEqual(len(result["events_during_capture"]), 1)

    def test_device_open_after_capture_release_is_not_attributed_to_virtual_hold(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            handoff = Path(temp_dir) / "capture-handoff.json"
            handoff.write_text(json.dumps({
                "observed_at": "2026-12-13T14:28:44+01:00",
                "release_observed": True,
                "released_at": "2026-12-13T14:29:45+01:00",
            }))
            result = MATRIX.classify_bluetooth_lifecycle_window("\n".join([
                "2026-12-13 14:28:50.030 Df bluetoothd[1:1] [bm3_usb][BTDeviceOpen] called",
                "2026-12-13 14:29:53.220 Df bluetoothd[2:2] [bm3_usb][BTDeviceOpen] called",
            ]), "", handoff)
        self.assertEqual(result["device_open_during_capture_count"], 1)
        self.assertEqual(result["device_open_after_capture_release_count"], 1)
        self.assertEqual(len(result["events_after_capture_release"]), 1)

    def test_interrupt_event_counter_accepts_current_and_legacy_log_formats(self):
        lines = [
            "HCI EVENT TX ep1 len=6 packet=0E 04 01 52 FC 00",
            "HCI TX type=0x04 endpoint=0x81 mode=legacy len=6 packet=0E 04 01 52 FC 00",
            "HCI TX type=0x02 endpoint=0x82 mode=legacy len=6 packet=02 00 00 00 00 00",
        ]
        self.assertEqual(MATRIX.hci_interrupt_event_packet_count(lines), 2)
        self.assertEqual(ANALYZER.hci_interrupt_event_packet_count(lines), 2)

    def test_supported_command_observation_includes_init_command_bits(self):
        result = MATRIX.parse_hci_supported_command_observations(
            "HCI SUPPORTED COMMANDS TX set_event_mask=true "
            "set_event_mask_page2=true le_set_event_mask=true "
            "write_simple_pairing_mode=true write_le_host_support=true "
            "le_read_maximum_data_length=true le_read_buffer_size_v2=true "
            "read_erroneous_data_reporting=true write_erroneous_data_reporting=true"
        )
        self.assertEqual(result["response_count"], 1)
        self.assertTrue(result["set_event_mask"])
        self.assertTrue(result["set_event_mask_page2"])
        self.assertTrue(result["le_set_event_mask"])
        self.assertTrue(result["write_simple_pairing_mode"])
        self.assertTrue(result["write_le_host_support"])
        self.assertTrue(result["le_read_maximum_data_length"])
        self.assertTrue(result["le_read_buffer_size_v2"])
        self.assertTrue(result["read_erroneous_data_reporting"])
        self.assertTrue(result["write_erroneous_data_reporting"])

    def test_intel_init_progress_pairs_device_side_commands_and_completions(self):
        result = MATRIX.parse_intel_init_exchange_progress("\n".join([
            "2026/12/14 21:13:19.100 HCI COMMAND RX opcode=0x0C6D len=2 packet=6D 0C 02 01 01",
            "2026/12/14 21:13:19.101 HCI TX type=0x04 endpoint=0x81 mode=legacy len=6 packet=0E 04 01 6D 0C 00",
            "2026/12/14 21:13:19.102 HCI COMMAND RX opcode=0x2060 len=0 packet=60 20 00",
            "2026/12/14 21:13:19.103 HCI TX type=0x04 endpoint=0x81 mode=legacy len=12 packet=0E 0A 01 60 20 00 FB 00 03 F8 00 08",
            "2026/12/14 21:13:19.104 HCI COMMAND RX opcode=0x202F len=0 packet=2F 20 00",
            "2026/12/14 21:13:19.105 HCI TX type=0x04 endpoint=0x81 mode=legacy len=14 packet=0E 0C 01 2F 20 00 FB 00 90 0A FB 00 90 0A",
            "2026/12/14 21:13:19.106 HCI COMMAND RX opcode=0x0C5B len=1 packet=5B 0C 01 01",
            "2026/12/14 21:13:19.107 HCI TX type=0x04 endpoint=0x81 mode=legacy len=6 packet=0E 04 01 5B 0C 00",
        ]))
        self.assertEqual(result["0x0C6D"]["command_count"], 1)
        self.assertEqual(result["0x0C6D"]["command_completes"][0]["status"], 0)
        self.assertTrue(result["0x0C6D"]["all_completions_successful"])
        self.assertEqual(result["0x2060"]["command_completes"][0]["event"],
                         "0E 0A 01 60 20 00 FB 00 03 F8 00 08")
        self.assertEqual(result["0x202F"]["command_completes"][0]["status"], 0)
        self.assertTrue(result["0x0C5B"]["all_completions_successful"])

    def test_intel_init_progress_does_not_claim_success_without_completion(self):
        result = MATRIX.parse_intel_init_exchange_progress(
            "2026/12/14 21:13:19.100 HCI COMMAND RX opcode=0x0C6D len=2 packet=6D 0C 02 01 01"
        )
        self.assertEqual(result["0x0C6D"]["command_count"], 1)
        self.assertEqual(result["0x0C6D"]["command_complete_count"], 0)
        self.assertIsNone(result["0x0C6D"]["all_completions_successful"])

    def test_deferred_no_worker_endpoint_acknowledgements_are_counted(self):
        attach = "\n".join([
            "VCOM endpoint lifecycle endpoint=0x81 type=0x2b disposition=deferred-no-worker generation=1",
            "VCOM endpoint lifecycle deferred-no-worker acknowledged endpoint=0x81 type=0x2b generation=1",
            "VCOM endpoint lifecycle endpoint=0x82 type=0x29 disposition=deferred-no-worker generation=2",
            "deferred no-worker endpoint acknowledgement failed endpoint=0x82 type=0x29 result=1",
        ])
        self.assertEqual(MATRIX.deferred_no_worker_ack_summary(attach), {
            "deferred_no_worker_endpoint_commands": 2,
            "deferred_no_worker_endpoint_acks": 1,
            "deferred_no_worker_endpoint_ack_failures": 1,
        })

    def test_userhci_exceptions_are_split_at_clean_client_shutdown(self):
        attach = "2026/12/09 23:22:24 USB/IP attach shutdown: runtime 1/1 closed cleanly\n"
        kernel = "\n".join([
            "2026-12-09 23:22:23.999 Df kernel (IOUSBHostFamily) AppleUSBUserHCI@81000000: AppleUSBHostController::hardwareExceptionThreadCallGated: unrecoverable: exception 0x40000000 shutdown 0x00000000",
            "2026-12-09 23:22:24.100 Df kernel (IOUSBHostFamily) AppleUSBUserHCI@81000000: AppleUSBHostController::hardwareExceptionThreadCallGated: unrecoverable: exception 0x40000000 shutdown 0x00000000",
        ])
        result = MATRIX.classify_userhci_exceptions(kernel, attach)
        self.assertEqual(result["during_active_run"], 1)
        self.assertEqual(result["after_clean_client_shutdown"], 1)
        self.assertEqual(result["unattributed"], 0)
        self.assertTrue(result["shutdown_marker_found"])

    def test_userhci_exception_without_shutdown_marker_is_unattributed(self):
        kernel = "2026-12-09 23:22:24.100 Df kernel (IOUSBHostFamily) AppleUSBUserHCI@81000000: AppleUSBHostController::hardwareExceptionThreadCallGated: unrecoverable: exception 0x40000000 shutdown 0x00000000"
        result = MATRIX.classify_userhci_exceptions(kernel, "")
        self.assertEqual(result["unattributed"], 1)
        self.assertFalse(result["shutdown_marker_found"])

    def test_driver_inventory_runs_each_read_only_probe(self):
        with tempfile.TemporaryDirectory() as temporary_directory:
            folder = Path(temporary_directory)

            def fake_run(command, **kwargs):
                return subprocess.CompletedProcess(command, 0, stdout="probe output\n", stderr="")

            with patch.object(MATRIX.subprocess, "run", side_effect=fake_run) as run:
                MATRIX.capture_driver_inventory(folder, "during")
            self.assertEqual(run.call_count, 3)
            files = list(folder.glob("during.*.txt"))
            self.assertEqual(
                {path.name for path in files},
                {"during.kmutil-showloaded.txt", "during.systemextensions.txt", "during.os-version.txt"},
            )
            self.assertTrue(all(path.read_text() == "probe output\n" for path in files))

    def test_inventory_flags_modified_bluetooth_host_stack_without_assuming_causality(self):
        inventory = {
            "kmutil-showloaded": {"matches": [
                "as.acidanthera.BlueToolFixup (2.7.3)",
                "com.zxystd.IntelBluetoothFirmware (2.5.0)",
            ]}
        }
        result = MATRIX.classify_bluetooth_stack_modifiers(inventory)
        self.assertTrue(result["third_party_or_patch_components_loaded"])
        self.assertEqual(len(result["matching_loaded_components"]), 2)
        self.assertIn("compare results", result["interpretation"])

    def test_inventory_reports_clean_known_component_check(self):
        result = MATRIX.classify_bluetooth_stack_modifiers({"kmutil-showloaded": {"matches": []}})
        self.assertFalse(result["third_party_or_patch_components_loaded"])

    def test_usb_ancestry_distinguishes_physical_and_userhci_parent_paths(self):
        tree = """+-o Root <class IORegistryEntry, id 0x1>
  +-o XHC@14000000 <class AppleUSBXHCISPT, id 0x2>
  | +-o Bluetooth USB Host Controller@14c00000 <class IOUSBHostDevice, id 0x3>
  |   { "locationID" = 348127232 }
  +-o AppleUSBUserHCI@80000000 <class AppleUSBUserHCI, id 0x4>
    +-o Bluetooth USB Host Controller@80100000 <class IOUSBHostDevice, id 0x5>
      { "locationID" = 18446744071563116544 }
"""
        with tempfile.TemporaryDirectory() as temporary_directory:
            path = Path(temporary_directory) / "during.ioreg"
            path.write_text(tree)
            ancestry = MATRIX.parse_usb_device_ancestry(path)

        self.assertEqual(
            ancestry["0x14C00000"]["parent_path"],
            ["Root", "XHC@14000000"],
        )
        self.assertEqual(
            ancestry["0x80100000"]["parent_path"],
            ["Root", "AppleUSBUserHCI@80000000"],
        )

    def test_service_comparison_prefers_bluetooth_userhci_device_over_virtual_network_device(self):
        tree = """+-o Root <class IORegistryEntry, id 0x1>
  +-o XHC@14000000 <class AppleUSBXHCISPT, id 0x2>
  | +-o Bluetooth USB Host Controller@14c00000 <class IOUSBHostDevice, id 0x3>
  |   \"locationID\" = 348127232
  |   \"idVendor\" = 32903
  |   \"idProduct\" = 50
  |   \"bDeviceClass\" = 224
  +-o AppleUSBUserHCI@80000000 <class AppleUSBUserHCI, id 0x4>
    +-o Virtual USB Ethernet@80100000 <class IOUSBHostDevice, id 0x5>
    | \"locationID\" = 18446744071563116544
    | \"idVendor\" = 51966
    | \"idProduct\" = 57345
    | \"bDeviceClass\" = 239
    +-o Bluetooth USB Host Controller@81100000 <class IOUSBHostDevice, id 0x6>
      \"locationID\" = 18446744071579893760
      \"idVendor\" = 32903
      \"idProduct\" = 50
      \"bDeviceClass\" = 224
"""
        with tempfile.TemporaryDirectory() as temporary_directory:
            path = Path(temporary_directory) / "during.services.ioreg"
            path.write_text(tree)
            props = ANALYZER.service_properties(path)
            chains = ANALYZER.service_chains(path)
        self.assertEqual(int(props["userhci"]["locationID"]) & 0xFFFFFFFF, 0x81100000)
        self.assertTrue(any("Bluetooth USB Host Controller@81100000" in n
                            for n in chains["userhci"]))

    def test_false_interface_scan_remains_unknown_at_hci_gate(self):
        stage = MATRIX.classify_hci_reset_gate(
            configured=True,
            reset_observed=False,
            scan_results=[{"interfaces_found": False}],
            owned_by_bluetoothd=False,
            exclusive_owner=None,
            exclusive_open_failures=[],
        )
        self.assertEqual(stage, "interface-scan-false-selection-unknown")

    def test_sco_alt_selection_success_does_not_imply_live_pipe_properties(self):
        probe = "\n".join([
            "exact-sco-check open=0x00000000 ((os/kern) successful)",
            "exact-sco-alt=0 pipe=1 status=0xe0004061 ((iokit/usb) pipe ref not recognized) direction=255 number=255 type=255 packet=65535 interval=255",
            "exact-sco-alt=0 select=0x00000000 current=0(0x00000000) endpoints=2(0x00000000) result=FAIL",
            "exact-sco-alt=1 pipe=2 status=0xe0004061 ((iokit/usb) pipe ref not recognized) direction=255 number=255 type=255 packet=65535 interval=255",
            "exact-sco-alt=1 select=0x00000000 current=1(0x00000000) endpoints=2(0x00000000) result=FAIL",
        ])
        evidence = MATRIX.sco_pipe_api_evidence(probe)
        self.assertEqual(evidence["status"], "pipe-ref-not-recognized")
        self.assertEqual(evidence["selected_alternates"], [0, 1])
        self.assertEqual(len(evidence["pipe_failures"]), 2)
        self.assertIn("pipe ref not recognized", evidence["pipe_failures"][0]["description"])
        self.assertIn("compare this result with the physical controller", evidence["interpretation"])

    def test_sco_bulk_probe_passes_active_pipes_and_separates_empty_alt_zero(self):
        rows = [
            "exact-sco-check open=0x00000000 ((os/kern) successful)",
            "exact-sco-alt=0 pipe=1 status=0xe0004061 ((iokit/usb) pipe ref not recognized) direction=255 number=255 type=255 packet=65535 interval=255",
            "exact-sco-alt=0 pipe=2 status=0xe0004061 ((iokit/usb) pipe ref not recognized) direction=255 number=255 type=255 packet=65535 interval=255",
            "exact-sco-alt=0 select=0x00000000 current=0(0x00000000) endpoints=2(0x00000000) result=FAIL",
        ]
        for alt in range(1, 7):
            for pipe in (1, 2):
                rows.append(
                    f"exact-sco-alt={alt} pipe={pipe} status=0x00000000 ((os/kern) successful) direction={1 if pipe == 1 else 0} number=3 type=2 packet=64 interval=0"
                )
            rows.append(
                f"exact-sco-alt={alt} select=0x00000000 current={alt}(0x00000000) endpoints=2(0x00000000) result=FAIL"
            )
        rows.append("exact-sco-check result=FAIL (alternate-settings=0..6)")
        evidence = MATRIX.sco_pipe_api_evidence("\n".join(rows))
        self.assertEqual(evidence["status"], "active-pipes-present-but-not-isochronous")
        self.assertEqual(len(evidence["pipe_queries"]), 14)
        self.assertEqual(len(evidence["pipe_failures"]), 2)
        self.assertTrue(evidence["active_pipe_queries_succeeded"])
        self.assertFalse(evidence["active_isochronous_pipe_properties_succeeded"])
        self.assertEqual(evidence["active_alternate_settings_with_pipes"], [1, 2, 3, 4, 5, 6])
        self.assertEqual(evidence["active_alternates_with_non_isochronous_pipes"], [1, 2, 3, 4, 5, 6])
        self.assertEqual(evidence["selected_alternates"], [0, 1, 2, 3, 4, 5, 6])
        self.assertFalse(evidence["bluetooth_conformance_check_passed"])
        self.assertTrue(all(row["transfer_type"] == 2 for row in evidence["pipe_queries"] if row["alternate_setting"] > 0))

    def test_sco_pipe_probe_distinguishes_unmeasured_from_passing(self):
        self.assertEqual(MATRIX.sco_pipe_api_evidence("")["status"], "not-measured")
        passed = MATRIX.sco_pipe_api_evidence("exact-sco-check result=PASS (alternate-settings=0..6)")
        self.assertEqual(passed["status"], "pipe-properties-pass")

    def test_sco_isochronous_properties_are_distinguished_from_pipe_presence(self):
        probe = "\n".join([
            "exact-sco-alt=1 pipe=1 status=0x00000000 ((os/kern) successful) direction=1 number=3 type=1 packet=9 interval=1",
            "exact-sco-alt=1 pipe=2 status=0x00000000 ((os/kern) successful) direction=0 number=3 type=1 packet=9 interval=1",
            "exact-sco-alt=1 select=0x00000000 current=1(0x00000000) endpoints=2(0x00000000) result=PASS",
            "exact-sco-check result=PASS (alternate-settings=0..6)",
        ])
        evidence = MATRIX.sco_pipe_api_evidence(probe)
        self.assertEqual(evidence["status"], "active-isochronous-pipe-properties-pass")
        self.assertTrue(evidence["active_isochronous_pipe_properties_succeeded"])
        self.assertTrue(evidence["bluetooth_conformance_check_passed"])
        self.assertEqual(evidence["selected_alternates"], [1])

    def test_virtual_iso_sco_alternates_select_but_userhci_exposes_no_pipe_refs(self):
        rows = ["exact-sco-check open=0x00000000 ((os/kern) successful)"]
        for alt in range(7):
            for pipe in (1, 2):
                rows.append(
                    f"exact-sco-alt={alt} pipe={pipe} status=0xe0004061 ((iokit/usb) pipe ref not recognized) direction=255 number=255 type=255 packet=65535 interval=255"
                )
            rows.append(
                f"exact-sco-alt={alt} select=0x00000000 current={alt}(0x00000000) endpoints=2(0x00000000) result=FAIL"
            )
        rows.append("exact-sco-check result=FAIL (alternate-settings=0..6)")
        evidence = MATRIX.sco_pipe_api_evidence("\n".join(rows))
        self.assertEqual(evidence["status"], "pipe-ref-not-recognized")
        self.assertEqual(len(evidence["pipe_queries"]), 14)
        self.assertEqual(len(evidence["pipe_failures"]), 14)
        self.assertEqual(evidence["selected_alternates"], list(range(7)))
        self.assertFalse(evidence["active_pipe_queries_succeeded"])
        self.assertFalse(evidence["active_isochronous_pipe_properties_succeeded"])
        self.assertFalse(evidence["bluetooth_conformance_check_passed"])

    def test_physical_iso_sco_alt_zero_and_active_pipe_properties_pass(self):
        rows = ["exact-sco-check open=0x00000000 ((os/kern) successful)"]
        packet_sizes = [0, 9, 17, 25, 33, 49, 63]
        for alt, packet in enumerate(packet_sizes):
            for pipe, direction in ((1, 0), (2, 1)):
                rows.append(
                    f"exact-sco-alt={alt} pipe={pipe} status=0x00000000 ((os/kern) successful) direction={direction} number=3 type=1 packet={packet} interval=1"
                )
            rows.append(
                f"exact-sco-alt={alt} select=0x00000000 current={alt}(0x00000000) endpoints=2(0x00000000) result=PASS"
            )
        rows.append("exact-sco-check result=PASS (alternate-settings=0..6)")
        evidence = MATRIX.sco_pipe_api_evidence("\n".join(rows))
        self.assertEqual(evidence["status"], "active-isochronous-pipe-properties-pass")
        self.assertEqual(len(evidence["pipe_failures"]), 0)
        self.assertEqual(evidence["selected_alternates"], list(range(7)))
        self.assertEqual(evidence["active_alternate_settings_with_pipes"], list(range(1, 7)))
        self.assertTrue(evidence["active_isochronous_pipe_properties_succeeded"])

    def test_hci_pipe_probe_records_live_pipe_tuples(self):
        probe = "\n".join([
            "exact-check open=0x00000000 ((os/kern) successful)",
            "exact-pipe pipe=1 status=0x00000000 ((os/kern) successful) direction=1 number=1 type=3 packet=64 interval=1",
            "exact-pipe pipe=2 status=0x00000000 ((os/kern) successful) direction=0 number=2 type=2 packet=64 interval=0",
            "exact-pipe pipe=3 status=0x00000000 ((os/kern) successful) direction=1 number=2 type=2 packet=64 interval=0",
            "exact-check result=PASS (interrupt-in=1 bulk-in=1 bulk-out=1 properties-valid=1 packet-sizes-valid=1)",
        ])
        evidence = MATRIX.hci_pipe_api_evidence(probe)
        self.assertEqual(evidence["status"], "hci-pipes-pass")
        self.assertEqual(len(evidence["pipes"]), 3)
        self.assertEqual(evidence["pipes"][0]["max_packet_size"], 64)
        self.assertEqual(evidence["pipes"][0]["transfer_type"], 3)

    def test_hci_pipe_probe_distinguishes_failure_and_missing_data(self):
        self.assertEqual(MATRIX.hci_pipe_api_evidence("")["status"], "not-measured")
        failed = MATRIX.hci_pipe_api_evidence("exact-check open=0xe00002c5 ((iokit/common) exclusive access)")
        self.assertEqual(failed["status"], "interface-open-failure")

    def test_virtual_exclusive_open_takes_precedence_at_hci_gate(self):
        stage = MATRIX.classify_hci_reset_gate(
            configured=True,
            reset_observed=False,
            scan_results=[],
            owned_by_bluetoothd=False,
            exclusive_owner="pid 55, Chrome",
            exclusive_open_failures=[],
        )
        self.assertEqual(
            stage, "virtual-device-currently-owned-by-another-process",
        )

    def test_transient_exclusive_open_failure_is_not_current_ownership(self):
        stage = MATRIX.classify_hci_reset_gate(
            configured=True,
            reset_observed=False,
            scan_results=[],
            owned_by_bluetoothd=False,
            exclusive_owner=None,
            exclusive_open_failures=[{"pid": 55, "process": "Chrome"}],
        )
        self.assertEqual(
            stage,
            "exclusive-open-conflict-observed; daemon-scan-not-observed-cause-unproven",
        )

    def test_location_matching_normalizes_userhci_location_high_bits(self):
        details = [{"location_id": "0x80100000", "pid": 55}]
        self.assertEqual(
            MATRIX.exclusive_blockers_at_location(details, "0xFFFFFFFF80100000"),
            details,
        )

    def test_interface_layouts_compare_all_alternates_and_separate_duplicate_ids(self):
        rows = [
            {"vendor_id": 0x8087, "product_id": 0x0032, "location_id": "0x14C00000",
             "interface_number": 0, "alternate_setting": 0, "interface_class": 224,
             "interface_subclass": 1, "interface_protocol": 1, "endpoint_count": 3,
             "configuration": 1},
            {"vendor_id": 0x8087, "product_id": 0x0032, "location_id": "0x14C00000",
             "interface_number": 1, "alternate_setting": 0, "interface_class": 224,
             "interface_subclass": 1, "interface_protocol": 1, "endpoint_count": 2,
             "configuration": 1},
            {"vendor_id": 0x8087, "product_id": 0x0032, "location_id": "0xFFFFFFFF80100000",
             "interface_number": 0, "alternate_setting": 0, "interface_class": 224,
             "interface_subclass": 1, "interface_protocol": 1, "endpoint_count": 3,
             "configuration": 1},
            {"vendor_id": 0x8087, "product_id": 0x0032, "location_id": "0xFFFFFFFF80100000",
             "interface_number": 1, "alternate_setting": 0, "interface_class": 224,
             "interface_subclass": 1, "interface_protocol": 1, "endpoint_count": 2,
             "configuration": 1},
        ]
        virtual = MATRIX.interface_layouts(rows, 0x8087, 0x0032)
        internal = MATRIX.interface_layouts(rows, 0x8087, 0x0032, prefer_virtual=False)
        self.assertEqual(len(virtual), 2)
        self.assertEqual(virtual, internal)
        rows[-1]["endpoint_count"] = 1
        self.assertNotEqual(
            MATRIX.interface_layouts(rows, 0x8087, 0x0032),
            MATRIX.interface_layouts(rows, 0x8087, 0x0032, prefer_virtual=False),
        )

    def test_virtual_selector_does_not_fall_back_to_only_physical_clone_identity(self):
        device = {"id": "8087:0032", "location_id": "0x14C00000"}
        interface = {
            "vendor_id": 0x8087, "product_id": 0x0032,
            "location_id": "0x14C00000", "interface_number": 0,
            "alternate_setting": 0, "interface_class": 224,
            "interface_subclass": 1, "interface_protocol": 1,
            "endpoint_count": 3, "configuration": 1,
        }
        self.assertEqual(MATRIX.select_usb_identity_node([device], 0x8087, 0x0032), {})
        self.assertIsNone(MATRIX.select_usb_interface_row([interface], 0x8087, 0x0032))
        self.assertEqual(MATRIX.interface_layouts([interface], 0x8087, 0x0032), [])
        self.assertEqual(
            MATRIX.select_usb_identity_node([device], 0x8087, 0x0032, prefer_virtual=False),
            device,
        )

    @patch.object(MATRIX.subprocess, "run")
    def test_exclusive_open_capture_records_pid_and_live_process_name(self, run):
        run.return_value = subprocess.CompletedProcess(
            ["ps"], 0, stdout="/Applications/ChatGPT.app/Contents/MacOS/ChatGPT\n", stderr="",
        )
        details = MATRIX.collect_exclusive_open_details([
            "2026-12-14 15:06:55.708 E kernel[0:25f9] [com.apple.usb:all] "
            "Google Chrome@(null): AppleUSBHostUserClient::openGated: "
            "failed to open Virtual Bluetooth Device Radio A@80100000: provider "
            "is already opened for exclusive access by pid 2045, ChatGPT",
        ])
        self.assertEqual(len(details), 1)
        self.assertEqual(details[0]["location_id"], "0x80100000")
        self.assertEqual(details[0]["pid"], 2045)
        self.assertEqual(details[0]["kernel_process_name"], "ChatGPT")
        self.assertEqual(details[0]["requesting_process_name"], "Google Chrome")
        self.assertEqual(
            details[0]["live_process_name"],
            "/Applications/ChatGPT.app/Contents/MacOS/ChatGPT",
        )

    def test_virtual_exclusive_open_match_accepts_custom_product_string(self):
        line = (
            "AppleUSBHostUserClient::openGated: failed to open "
            "Virtual Bluetooth Device Radio A@80100000: provider is already "
            "opened for exclusive access by pid 2045, ChatGPT"
        )
        blockers = ANALYZER.match_virtual_exclusive_open_blockers(
            [line], {"80100000"},
        )
        self.assertEqual(len(blockers), 1)
        self.assertEqual(blockers[0][:2], ("2045", "ChatGPT"))

    def test_physical_exclusive_open_failure_is_not_virtual_blocker(self):
        line = (
            "failed to open Bluetooth USB Host Controller@14c00000: provider "
            "is already opened for exclusive access by pid 7219, intel-bt-capture"
        )
        blockers = ANALYZER.match_virtual_exclusive_open_blockers(
            [line], {"80100000"},
        )
        self.assertEqual(blockers, [])

    def test_nvram_summary_reports_zero_blob_without_persisting_raw_bytes(self):
        result = MATRIX.summarize_nvram_line(
            "bluetoothInternalControllerInfo",
            "bluetoothInternalControllerInfo\t" + "%00" * 14,
        )
        self.assertEqual(result, {"present": True, "byte_count": 14, "all_zero": True})

    def test_nvram_summary_reports_failed_flag_and_switch_policy(self):
        failed = MATRIX.summarize_nvram_line(
            "bluetoothExternalDongleFailed", "bluetoothExternalDongleFailed\t%00",
        )
        switch = MATRIX.summarize_nvram_line(
            "bluetoothHostControllerSwitchBehavior", "bluetoothHostControllerSwitchBehavior\talways",
        )
        self.assertEqual(failed["hex"], "00")
        self.assertEqual(switch["value"], "always")

    def test_issue_513_nvram_state_does_not_claim_virtual_attach(self):
        nvram = {
            "bluetoothExternalDongleFailed": {
                "present": True, "byte_count": 1, "hex": "00",
            },
            "bluetoothInternalControllerInfo": {
                "present": True, "byte_count": 14, "all_zero": True,
            },
            "bluetoothHostControllerSwitchBehavior": {
                "present": True, "value": "always",
            },
        }
        result = MATRIX.bluetoothd_external_selection_diagnostics(
            "External Bluetooth dongle was not found", nvram,
        )
        self.assertTrue(result["reported_openintel_nvram_profile_matches"])
        self.assertTrue(result["switch_behavior_always"])
        self.assertEqual(
            result["outcome"],
            "reference-nvram-profile-present-but-external-candidate-not-recognized",
        )
        self.assertIn("does not establish", result["interpretation_scope"])

    def test_issue_513_retry_loop_is_classified_as_pre_hci_selection_failure(self):
        result = MATRIX.bluetoothd_external_selection_diagnostics(
            "Can't obtain vendorID and productID -- try again",
            {},
        )
        self.assertEqual(result["vendor_product_retry_markers"], 1)
        self.assertEqual(result["outcome"], "bm3-usb-vendor-product-retry-loop")

    def test_issue_513_external_recognition_marker_is_counted(self):
        result = MATRIX.bluetoothd_external_selection_diagnostics(
            "Found external Bluetooth dongle -- setting chipset to THIRD_PARTY_DONGLE",
            {},
        )
        self.assertEqual(result["external_found_markers"], 1)
        self.assertEqual(result["outcome"], "external-controller-recognized")

    def test_internal_selection_is_independent_of_interface_scan_false(self):
        stage = ANALYZER.classify_attach_stage(
            virtual_seen=True,
            internal_selected=True,
            external_selected=False,
            legacy_reset=False,
            bulk_reset=False,
            opened_markers=1,
        )
        self.assertEqual(
            stage,
            "internal controller path selected; virtual open is not established",
        )

    def test_virtual_candidate_without_selection_remains_unknown(self):
        stage = ANALYZER.classify_attach_stage(
            virtual_seen=True,
            internal_selected=False,
            external_selected=False,
            legacy_reset=False,
            bulk_reset=False,
            opened_markers=0,
        )
        self.assertEqual(
            stage,
            "virtual USB candidate present; no attributable BTDeviceOpen or HCI Reset observed",
        )

    def test_device_create_followed_by_internal_fallback_is_not_attach_success(self):
        self.assertEqual(
            ANALYZER.classify_attach_stage(
                virtual_seen=True,
                internal_selected=True,
                external_selected=False,
                legacy_reset=False,
                bulk_reset=False,
                opened_markers=0,
                created_markers=1,
            ),
            "BTDeviceCreate observed; subsequent internal fallback; no virtual BTDeviceOpen/HCI Reset attribution",
        )

    def test_open_marker_without_path_selection_is_not_lost(self):
        self.assertEqual(
            ANALYZER.classify_attach_stage(
                virtual_seen=True,
                internal_selected=False,
                external_selected=False,
                legacy_reset=False,
                bulk_reset=False,
                opened_markers=1,
            ),
            "BTDeviceOpen marker observed, but it is not keyed to this USB identity",
        )

    def test_diagnostic_probe_reset_is_not_reported_as_bluetoothd_attachment(self):
        self.assertEqual(
            ANALYZER.classify_attach_stage(
                virtual_seen=True,
                internal_selected=False,
                external_selected=False,
                legacy_reset=False,
                bulk_reset=True,
                opened_markers=0,
                diagnostic_probe_reset=True,
            ),
            "HCI Reset observed from IOUSBLib diagnostic probe; this is not bluetoothd attachment",
        )

    def test_false_interface_scan_is_not_classified_as_attach_rejection(self):
        scan = [{"interfaces_found": False}]
        self.assertEqual(
            MATRIX.classify_controller_selection(
                "FoundBluetoothInterfaces() returned false", scan,
            ),
            "candidate-scan-returned-false-selection-unknown",
        )

    def test_explicit_external_selection_overrides_false_scan_observation(self):
        scan = [{"interfaces_found": False}]
        self.assertEqual(
            MATRIX.classify_controller_selection(
                "FoundBluetoothInterfaces() returned false\n"
                "Use external Bluetooth USB Host Controller",
                scan,
            ),
            "external-path-selected",
        )

    def test_explicit_internal_selection_is_reported_despite_false_scan(self):
        scan = [{"interfaces_found": False}]
        self.assertEqual(
            MATRIX.classify_controller_selection(
                "FoundBluetoothInterfaces() returned false\n"
                "Use internal Bluetooth USB Host Controller",
                scan,
            ),
            "internal-path-selected",
        )

    def test_interface_scan_parser_disambiguates_identical_ids_by_location(self):
        log = "\n".join([
            "[bm3_usb] -- Found USB Device :",
            "    idVendor = 0x8087",
            "    idProduct = 0x0032",
            "    deviceClass = 0xE0 (224)",
            "    locationID = 0x14C00000",
            "[bm3_usb] -- FoundBluetoothInterfaces() for deviceClass (224), idVendor = 0x8087, idProduct = 0x0032 returned false",
            "[bm3_usb] -- Found USB Device :",
            "    idVendor = 0x8087",
            "    idProduct = 0x0032",
            "    deviceClass = 0xE0 (224)",
            "    locationID = 0x80100000",
            "[bm3_usb] -- FoundBluetoothInterfaces() for deviceClass (224), idVendor = 0x8087, idProduct = 0x0032 returned false",
        ])
        rows = MATRIX.parse_interface_scan_results(log)
        self.assertEqual([row["location_id"] for row in rows], ["0x14C00000", "0x80100000"])
        self.assertEqual([row["interfaces_found"] for row in rows], [False, False])

    def test_interface_scan_parser_does_not_guess_location_without_class(self):
        log = "\n".join([
            "[bm3_usb] -- Found USB Device :",
            "    idVendor = 0x8087",
            "    idProduct = 0x0032",
            "    locationID = 0x14C00000",
            "[bm3_usb] -- FoundBluetoothInterfaces() for deviceClass (224), idVendor = 0x8087, idProduct = 0x0032 returned false",
        ])
        rows = MATRIX.parse_interface_scan_results(log)
        self.assertEqual(len(rows), 1)
        self.assertIsNone(rows[0]["location_id"])

    def test_bluetoothd_usb_discovery_tracks_physical_virtual_and_retry(self):
        log = "\n".join([
            "2026-12-09 15:40:02.596 Df bluetoothd [bm3_usb][Found_USB_Dongle] -- Found USB Device :",
            "2026-12-09 15:40:02.596 Df bluetoothd     USB Product Name = (null)",
            "2026-12-09 15:40:02.596 Df bluetoothd      USB Vendor Name = (null)",
            "2026-12-09 15:40:02.596 Df bluetoothd             idVendor = 0x8087",
            "2026-12-09 15:40:02.596 Df bluetoothd            idProduct = 0x0032",
            "2026-12-09 15:40:02.596 Df bluetoothd          deviceClass = 0xE0 (224)",
            "2026-12-09 15:40:02.596 Df bluetoothd           locationID = 0x14C00000",
            "2026-12-09 15:40:02.600 Df bluetoothd [bm3_usb][Found_USB_Dongle] -- Found USB Device :",
            "2026-12-09 15:40:02.600 Df bluetoothd     USB Product Name = (null)",
            "2026-12-09 15:40:02.600 Df bluetoothd      USB Vendor Name = (null)",
            "2026-12-09 15:40:02.600 Df bluetoothd             idVendor = 0x8087",
            "2026-12-09 15:40:02.600 Df bluetoothd            idProduct = 0x0032",
            "2026-12-09 15:40:02.600 Df bluetoothd          deviceClass = 0xE0 (224)",
            "2026-12-09 15:40:02.600 Df bluetoothd           locationID = 0x80100000",
            "2026-12-09 15:40:03.630 Df bluetoothd [bm3_usb][IOThreadFunc] -- USB -- Can't obtain vendorID and productID -- try again",
        ])
        rows = MATRIX.parse_bluetooth_usb_discovery(log)
        self.assertEqual(len(rows), 2)
        self.assertEqual(rows[0]["source"], "Found_USB_Dongle")
        self.assertEqual(rows[0]["location_id"], "0x14C00000")
        self.assertEqual(rows[1]["location_id"], "0x80100000")
        self.assertTrue(all(row["vendor_id"] == 0x8087 for row in rows))
        self.assertEqual(MATRIX.count_bluetooth_usb_identity_retries(log), 1)

    def test_bluetooth_device_open_is_attributed_to_configured_location(self):
        log = "\n".join([
            "2026-12-05 20:39:46.050 Df bluetoothd[1627:3775] [bm3_usb][BTDeviceOpen] called",
            "2026-12-05 20:39:46.050 Df bluetoothd[1627:3775] [bm3_usb][BTDeviceOpen] exited",
            "2026-12-05 20:39:46.050 Df bluetoothd[1627:3775] Configuring bluetooth device: Bluetooth USB Host Controller [0x14C00000]",
        ])
        events = MATRIX.parse_bluetooth_device_open_events(log)
        result = MATRIX.classify_bluetooth_open_locations(
            events, "0xFFFFFFFF80100000", "0x14C00000",
        )
        self.assertEqual(result["virtual_candidate_open_count"], 0)
        self.assertEqual(result["physical_internal_open_count"], 1)
        self.assertEqual(result["events"][0]["target"], "physical-internal-controller")

    def test_endpoint_number_and_direction_are_counted_separately(self):
        submits = [
            (1, 0, 1, 18, 0),   # EP0 descriptor read
            (2, 1, 1, 4096, 0), # USB address 0x81, interrupt IN
            (3, 2, 1, 4096, 0), # USB address 0x82, bulk IN
            (4, 2, 0, 64, 0),   # USB address 0x02, bulk OUT
            (5, 3, 1, 63, 1),   # USB address 0x83, isochronous IN
            (6, 3, 0, 63, 1),   # USB address 0x03, isochronous OUT
        ]

        summary = MATRIX.summarize_usb_submits(submits)

        self.assertEqual(summary["usb_submit_count"], 6)
        self.assertEqual(summary["interrupt_in_endpoint_0x81_submits"], 1)
        self.assertEqual(summary["bulk_in_endpoint_0x82_submits"], 1)
        self.assertEqual(summary["bulk_out_endpoint_2_submits"], 1)
        self.assertEqual(summary["isochronous_in_endpoint_0x83_submits"], 1)
        self.assertEqual(summary["isochronous_out_endpoint_0x03_submits"], 1)
        self.assertEqual(summary["isochronous_endpoint_0x83_or_0x03_submits"], 2)

    def test_current_usbip_submit_format_with_full_endpoint_address_is_counted(self):
        log = "\n".join([
            "USB SUBMIT seq=13 endpoint=0x81 ep=1 dir=1 len=4096 packets=0 flags=0x0",
            "USB SUBMIT seq=14 endpoint=0x00 ep=0 dir=0 len=11 packets=0 flags=0x0",
            "USB RET_SUBMIT seq=13 endpoint=0x81 ep=1 dir=1 status=0 actual=53",
        ])
        rows = MATRIX.parse_usb_submits(log)
        self.assertEqual(rows, [(13, 1, 1, 4096, 0), (14, 0, 0, 11, 0)])
        summary = MATRIX.summarize_usb_submits(rows)
        self.assertEqual(summary["usb_submit_count"], 2)
        self.assertEqual(summary["interrupt_in_endpoint_0x81_submits"], 1)

    def test_virtual_scan_result_does_not_inherit_physical_same_identity_result(self):
        rows = [
            {"location_id": "0x14C00000", "interfaces_found": False},
            {"location_id": "0x80100000", "interfaces_found": False},
            {"location_id": "0x14C00000", "interfaces_found": True},
        ]
        virtual = MATRIX.select_virtual_interface_scan_results(
            rows, "0xFFFFFFFF80100000",
        )
        self.assertEqual(virtual, [rows[1]])
        self.assertFalse(any(row["interfaces_found"] for row in virtual))
        self.assertEqual(MATRIX.select_virtual_interface_scan_results(rows, None), [])

    def test_virtual_location_falls_back_to_bluetoothd_discovery_when_ioreg_node_is_gone(self):
        rows = [
            {"vendor_id": 0x8087, "product_id": 0x0032, "location_id": "0x14C00000",
             "source": "Found_USB_Dongle"},
            {"vendor_id": 0xCAFE, "product_id": 0x4011, "location_id": "0x81100000",
             "source": "Found_USB_Dongle"},
        ]
        location = MATRIX.location_from_bluetooth_discovery(rows, 0xCAFE, 0x4011)
        self.assertEqual(location, "0x0000000081100000")
        opens = MATRIX.classify_bluetooth_open_locations([
            {"location_id": "0x80100000"},
        ], location, "0x0000000014C00000")
        self.assertEqual(opens["virtual_candidate_open_count"], 0)
        self.assertEqual(opens["unknown_location_open_count"], 1)
        self.assertEqual(opens["physical_internal_open_count"], 0)

    def test_empty_trace_counts_zero(self):
        summary = MATRIX.summarize_usb_submits([])
        self.assertTrue(all(value == 0 for value in summary.values()))

    def test_hci_event_observations_counts_extended_advertising_reports(self):
        observations = MATRIX.hci_interrupt_event_observations([
            "HCI TX type=0x04 endpoint=0x81 mode=legacy len=6 packet=3E 04 0D 01 13 00",
            "HCI TX type=0x04 endpoint=0x81 mode=legacy len=6 packet=0E 04 01 42 20 00",
            "HCI TX type=0x04 endpoint=0x81 mode=legacy len=6 packet=3E 04 0D 01 13 00",
        ])
        self.assertEqual(observations["event_code_counts"], {"0x3E": 2, "0x0E": 1})
        self.assertEqual(observations["le_meta_subevent_counts"], {"0x0D": 2})
        self.assertEqual(observations["le_extended_advertising_report_count"], 2)

    def test_attach_analyzer_uses_usbip_endpoint_number_and_direction(self):
        log_lines = [
            "USB SUBMIT seq=10 ep=1 dir=1 len=4096 packets=0 flags=0x0",
            "USB SUBMIT seq=11 ep=2 dir=1 len=64 packets=0 flags=0x0",
            "USB SUBMIT seq=12 ep=2 dir=0 len=64 packets=0 flags=0x0",
        ]
        summary = ANALYZER.summarize_usbip_submits(log_lines)
        self.assertEqual(summary["interrupt_in_0x81"], 1)
        self.assertEqual(summary["bulk_in_0x82"], 1)
        self.assertEqual(summary["bulk_out_0x02"], 1)

    def test_attach_analyzer_does_not_count_control_or_returns(self):
        summary = ANALYZER.summarize_usbip_submits([
            "USB RET_SUBMIT seq=2 ep=1 dir=1 status=0 actual=6",
            "USB CONTROL DONE seq=3 ep=0 dir=0 status=0",
        ])
        self.assertEqual(summary["total"], 0)

    def test_attach_analyzer_counts_current_usbip_submit_format(self):
        summary = ANALYZER.summarize_usbip_submits([
            "USB SUBMIT seq=13 endpoint=0x81 ep=1 dir=1 len=4096 packets=0 flags=0x0",
            "USB SUBMIT seq=14 endpoint=0x00 ep=0 dir=0 len=11 packets=0 flags=0x0",
            "USB RET_SUBMIT seq=13 endpoint=0x81 ep=1 dir=1 status=0 actual=53",
        ])
        self.assertEqual(summary["total"], 2)
        self.assertEqual(summary["interrupt_in_0x81"], 1)


if __name__ == "__main__":
    unittest.main()
