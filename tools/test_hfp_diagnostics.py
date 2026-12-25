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
