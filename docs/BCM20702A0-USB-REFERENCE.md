# BCM20702A0 USB reference profile

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

This local diagnostic profile is based on the public `lsusb -v` dump for a
Plugable USB-BT4LE adapter, VID/PID `0a5c:21e8`:

- Source: https://gist.github.com/pklaus/65da8fc2e20d26290df0
- USB identity: USB 2.0, device class `ff/01/01`, Broadcom Corp / BCM20702A0,
  device revision `01.12`.
- Configuration: 218 bytes, four interfaces, configuration value 1,
  attributes `e0`.
- Interface 0: vendor-specific `ff/01/01`; interrupt IN `81`/16 bytes,
  bulk IN `82`/64 bytes, bulk OUT `02`/64 bytes.
- Interface 1: vendor-specific `ff/01/01`; SCO isochronous endpoints `83` and
  `03`, alternate settings 0 through 5, packet sizes 0, 9, 17, 25, 33, 49.
- Interface 2: vendor diagnostic `ff/ff/ff`; bulk endpoints `84` and `04`,
  32 bytes.
- Interface 3: DFU `fe/01/01`, with a DFU functional descriptor.
- The dump reports the adapter as Full-Speed. Its accompanying macOS success
  log is from OS X 10.8.5, not a current macOS release.

The Go test fixture reproduces descriptor structure and identity strings for
local controller-adoption experiments. Runtime HCI address and serial remain
generated locally; firmware, Broadcom NVRAM contents, RF behavior, and hardware
are not emulated. The source does not establish that current macOS accepts this
USB identity or that the interface arrangement is sufficient for attachment.
Do not use the test VID/PID to impersonate real hardware in a released app or
on a network exposed to other hosts.

The fixture intentionally differs from the app's normal device descriptor,
which advertises the Bluetooth HCI class tuple `e0/01/01`. This lets the matrix
separate USB-level candidate matching from the standard class-based profile.
