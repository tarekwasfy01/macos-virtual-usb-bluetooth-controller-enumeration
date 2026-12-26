import tempfile
import unittest
from pathlib import Path
from hfp_diagnostics import summarize


class DiagnosticsTests(unittest.TestCase):
    def test_missing_and_transport_boundary(self):
        with tempfile.TemporaryDirectory() as directory:
            folder = Path(directory)
            self.assertEqual(summarize(folder)["first_unobserved_boundary"], "server_log_missing")
            (folder / "server.log").write_text(
                "HFP service-level connection established\n"
                "HCI Setup Synchronous Connection voice=0x0060\n"
                "Cable SCO[Cable 1] established\n"
                "SCO audio queue dropping stale packets\n")
            result = summarize(folder)
            self.assertEqual(result["first_unobserved_boundary"], "usb_iso_transfer_not_observed")
            self.assertIsNone(result["native_trace_counts"])
            with (folder / "server.log").open("a") as stream:
                stream.write(
                    "USB SCO first isochronous IN request\nUSB SCO first isochronous OUT request\n")
            self.assertEqual(summarize(folder)["first_unobserved_boundary"], "transport_observed_verify_pcm")

    def test_native_endpoint_create_markers(self):
        with tempfile.TemporaryDirectory() as directory:
            folder = Path(directory)
            (folder / "server.log").write_text(
                "HFP service-level connection established\n"
                "HCI Setup Synchronous Connection voice=0x0060\n"
                "Cable SCO[Cable 1] established\n")
            (folder / "attach.log").write_text(
                "HCI CMD RAW type=0x28 control=0x0 data0=0x00008301 data1=0\n"
                "VCOM endpoint command begin port=1 address=1 endpoint=131 type=43 state=1\n"
                "VCOM SCO endpoint create requested address=0x83\n"
                "VCOM SCO endpoint create failed address=0x83 error=bad argument\n"
                "VCOM host command failed: bad argument\n")
            counts = summarize(folder, native_trace=True)["native_trace_counts"]
            self.assertEqual(counts["raw_endpoint_create"], 1)
            self.assertEqual(counts["raw_sco_endpoint_create"], 1)
            self.assertEqual(counts["endpoint_command_begin"], 1)
            self.assertEqual(counts["create_failed"], 1)
            self.assertEqual(counts["endpoint_command_failed"], 1)

    def test_audio_probe_metrics_are_included(self):
        with tempfile.TemporaryDirectory() as directory:
            folder = Path(directory)
            (folder / "cable-1-to-1-smoke.log").write_text(
                "PROBE starting output\n"
                '{"input_callbacks":235,"output_callbacks":272,"passed":false,'
                '"peak":0,"rms_dbfs":-160,"samples":216864,'
                '"tone_fraction":0,"tone_hz":440}\n')
            reports = summarize(folder)["audio_probe_reports"]
            self.assertEqual(len(reports), 1)
            self.assertFalse(reports[0]["passed"])
            self.assertEqual(reports[0]["rms_dbfs"], -160)
            self.assertEqual(reports[0]["tone_fraction"], 0)

    def test_bulk_only_boundaries_distinguish_host_selection_and_sco_flow(self):
        with tempfile.TemporaryDirectory() as directory:
            folder = Path(directory)
            base = (
                "EXPERIMENT: SCO streaming alternates removed; HFP audio requires host selection of interface 0 alt 1\n"
                "HFP service-level connection established\n"
                "HCI Setup Synchronous Connection voice=0x0060\n"
                "Cable SCO[Cable 1] established\n")
            log = folder / "server.log"
            log.write_text(base)
            result = summarize(folder)
            self.assertEqual(result["first_unobserved_boundary"], "host_did_not_select_bulk_serialization")

            log.write_text(
                "EXPERIMENT: SCO streaming alternates removed; HFP audio requires host selection of interface 0 alt 1\n"
                "Cable HFP[Cable 1 Output] service-level connection established\n"
                "HFP HCI setup voice=0x0060 packetType=0x02be\n"
                "Cable SCO[Cable 1 Output] established acl=0x000B sco=0x0042\n")
            result = summarize(folder)
            self.assertEqual(result["first_unobserved_boundary"], "host_did_not_select_bulk_serialization")

            log.write_text(base +
                "USB SET_INTERFACE seq=2 interface=0 oldAlt=0 requestedAlt=1 status=0 bulkSerialized=true\n")
            result = summarize(folder)
            self.assertEqual(result["first_unobserved_boundary"], "bulk_selected_but_sco_packets_not_observed")

            with log.open("a") as stream:
                stream.write("HFP bulk SCO IN first transfer completed bytes=64\n")
            self.assertEqual(summarize(folder)["first_unobserved_boundary"],
                             "bulk_sco_host_to_device_not_observed")

            with log.open("a") as stream:
                stream.write("HFP bulk SCO OUT first packet bytes=63\n")
            self.assertEqual(summarize(folder)["first_unobserved_boundary"],
                             "bulk_sco_transport_observed_verify_pcm")

    def test_voice_alternate_duration_ignores_failed_changes(self):
        from hfp_diagnostics import voice_alternate_durations
        lines = [
            "2026/12/25 10:16:35.000000 USB SET_INTERFACE seq=1 interface=1 oldAlt=0 requestedAlt=2 status=0 bulkSerialized=false",
            "2026/12/25 10:16:35.000400 USB SET_INTERFACE seq=2 interface=1 oldAlt=2 requestedAlt=0 status=-1 bulkSerialized=false",
            "2026/12/25 10:16:35.001200 USB SET_INTERFACE seq=3 interface=1 oldAlt=2 requestedAlt=0 status=0 bulkSerialized=false",
        ]
        self.assertEqual(voice_alternate_durations(lines)[0]["duration_ms"], 1.2)

    def test_native_trace_without_endpoint_create_is_distinct(self):
        with tempfile.TemporaryDirectory() as directory:
            folder = Path(directory)
            (folder / "server.log").write_text(
                "HFP service-level connection established\n"
                "HCI Setup Synchronous Connection voice=0x0060\n"
                "Cable SCO[Cable 1] established\n"
                "USB SET_INTERFACE seq=1 interface=1 oldAlt=0 requestedAlt=2 status=0 bulkSerialized=false\n")
            (folder / "attach.log").write_text("VCOM CI controller trace enabled\n")
            result = summarize(folder, native_trace=True)
            self.assertEqual(result["first_unobserved_boundary"], "native_endpoint_create_not_observed")

    def test_latest_hfp_attempt_does_not_inherit_older_sco_success(self):
        with tempfile.TemporaryDirectory() as directory:
            folder = Path(directory)
            (folder / "server.log").write_text(
                "EXPERIMENT: SCO streaming alternates removed; HFP audio requires host selection of interface 0 alt 1\n"
                "HFP service-level connection established\n"
                "HCI Setup Synchronous Connection voice=0x0060\n"
                "Cable SCO[Cable 1] established acl=0x000B sco=0x0042\n"
                "HFP service-level connection established\n"
            )
            result = summarize(folder)
            self.assertEqual(result["first_unobserved_boundary"], "host_did_not_select_bulk_serialization")
            self.assertEqual(
                result["latest_hfp_attempt"]["first_unobserved_boundary"],
                "hfp_slc_without_synchronous_setup",
            )
            self.assertFalse(result["latest_hfp_attempt"]["hci_setup_observed"])

    def test_native_interrupt_resource_error_is_separate_boundary(self):
        with tempfile.TemporaryDirectory() as directory:
            folder = Path(directory)
            (folder / "server.log").write_text("Virtual Bluetooth Device Studio\n")
            (folder / "attach.log").write_text(
                'Error Domain=IOUSBHostErrorDomain Code=-536870181 "Failed to send interrupts."\n'
            )
            result = summarize(folder, native_trace=True)
            self.assertEqual(result["first_unobserved_boundary"], "native_interrupt_resource_exhausted")
            self.assertEqual(result["native_trace_counts"]["interrupt_resource_error"], 1)


if __name__ == "__main__":
    unittest.main()
