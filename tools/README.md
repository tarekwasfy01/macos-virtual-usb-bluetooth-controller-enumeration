# Diagnostic tools

The included Python tools analyze local Bluetooth logs and enumerate a case matrix. They do not install extensions. `Run-Bluetooth-Switch-Matrix.py` lists planned cases by default; `--list-prefix generic-cafe-auto-enumeration` selects the four generic auto-configuration cases. Native capture-first execution requires a separately built/signed test client, a matching emulator server binary, the local `intel-bt-capture` helper at `.mac-toolchain/bluetooth-adoption-matrix/intel-bt-capture`, and a dedicated macOS test host. The helper is deliberately not included here. It can temporarily capture a physical controller when a capture-first case is selected. Review the script before any native run.

No capture helper, administrator-password automation, keychain secret, credential file, or hardware-changing launcher is included in this repository.
