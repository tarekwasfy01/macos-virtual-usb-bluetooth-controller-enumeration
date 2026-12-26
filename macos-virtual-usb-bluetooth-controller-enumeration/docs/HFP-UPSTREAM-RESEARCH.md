# HFP-Referenzen

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

Die folgenden öffentlichen Quelltexte wurden für die Untersuchung lokal ausgecheckt. Die meisten Checkouts verwenden Sparse Checkout. Die Commit-IDs halten den untersuchten Stand fest. Die temporären Arbeitskopien liegen unter `/private/tmp/hfp-upstreams`, nOBEX unter `/private/tmp/nobex-review`.


- **Repository** [Infineon/mtb-example-psoc-edge-btstack-hfp-hf](https://github.com/Infineon/mtb-example-psoc-edge-btstack-hfp-hf) · **Commit** `04f0a6b89f12f35def94175f94787932ec10593d`
- **Repository** [Nikolay-Kha/BluetoothAudio](https://github.com/Nikolay-Kha/BluetoothAudio) · **Commit** `fd4040e4a553339fa3cb2ceffbabcc62a51acd28`
- **Repository** [PavelTarlev1/handsfree-linux](https://github.com/PavelTarlev1/handsfree-linux) · **Commit** `8e6026ca9b1bb4e63f5f6955369d22df7fdb09dd`
- **Repository** [PipeWire/pipewire](https://github.com/PipeWire/pipewire) · **Commit** `3181412573359289be7f18a160dc1e702095608a`
- **Repository** [arkq/bluez-alsa](https://github.com/arkq/bluez-alsa) · **Commit** `8bac18dbcbe55139d873dc6e8dbaf6ba95de60b8`
- **Repository** [bluekitchen/btstack](https://github.com/bluekitchen/btstack) · **Commit** `80847419689c627717684551d3dde0e8c47299cf`
- **Repository** [bluez/bluez](https://github.com/bluez/bluez) · **Commit** `fc302ab6774cbf2ad20bd7a020bb0eff353863de`
- **Repository** [espressif/esp-idf](https://github.com/espressif/esp-idf) · **Commit** `be3962c13405c525d8c5c5875ab1c0ef4b37b984`
- **Repository** [google/bumble](https://github.com/google/bumble) · **Commit** `50203659326eff7da5c6d8dfcb538adf22fa1e63`
- **Repository** [heinervdm/nohands](https://github.com/heinervdm/nohands) · **Commit** `d289c32aa843e46305d0d590640f56d5abdc0339`
- **Repository** [maratsarbasov/HFPilot](https://github.com/maratsarbasov/HFPilot) · **Commit** `a7b762a0fb7e5520428ad950f1ab53ee6f96ed4c`
- **Repository** [pali/hsphfpd-prototype](https://github.com/pali/hsphfpd-prototype) · **Commit** `d294d064879591e9570ca3f444fa3eee2f269df8`
- **Repository** [zephyrproject-rtos/zephyr](https://github.com/zephyrproject-rtos/zephyr) · **Commit** `b69a664f1e7fbd538dc93ab3b15465ce8b6bebeb`
- **Repository** [nccgroup/nOBEX](https://github.com/nccgroup/nOBEX) · **Commit** `6924df1be2a08ccf4a37537a5b6227e7b19cfa17`
- **Repository** [Infineon/mtb-example-btstack-threadx-audio-headset-speaker](https://github.com/Infineon/mtb-example-btstack-threadx-audio-headset-speaker) · **Commit** `80ffecfdd7cf2ee148518f8749229462cc493fcd`
- **Repository** [Infineon/mtb-example-btstack-threadx-le-audio-headset](https://github.com/Infineon/mtb-example-btstack-threadx-le-audio-headset) · **Commit** `7262d56c24d3bb671de9602350b86fa321503f1f`
- **Repository** [Infineon/mtb-example-psoc-edge-btstack-a2dp-source](https://github.com/Infineon/mtb-example-psoc-edge-btstack-a2dp-source) · **Commit** `913351aa9638c892c1f61eeb14954c4d997665b2`


| [TheButterZone/MacIntercom](https://github.com/thebutterzone/macintercom) | `b68047c510beaff7de6ea16584457f3e44a60d3e` |

## Befunde

- Bumble `bumble/hfp.py` beschreibt die Reihenfolge der Dienstverbindung und die bedingte Codec-Aushandlung. `AT+BAC` setzt beidseitige Unterstützung voraus. Auf `+BCS` folgt die Bestätigung mit `AT+BCS`.
- BTstack `src/classic/hfp_hf.c` und `hfp_msbc.c` zeigen die HF-Zustandsmaschine und mSBC mit H2-Sequenz und Padding. Die Lizenzbedingungen von BTstack sind vor einer Übernahme gesondert zu prüfen.
- PipeWire `spa/plugins/bluez5/hfp-h2.h` und `hfp-codec-msbc.c` dienen als Referenz für H2-Framing und Codec-Verarbeitung.
- BlueZ `doc/btmon-hfp.rst` dokumentiert SDP, AT-Sequenzen und die HCI-Synchronverbindung. HFP-Codec-IDs und HCI-Coding-Format-IDs sind getrennte Namensräume.
- nOBEX `examples/servers/hfp.py` liefert hauptsächlich konfigurierbare AT-Antworten. Es ist keine vollständige SCO-Audiobrücke.
- Infineons Beispiel setzt einen physischen AIROC-Controller und eine eingebettete Audioanbindung voraus. Es liefert keine macOS-USB-Host-Implementierung.
- Die übrigen Referenzen zeigen Linux-Sockets, Profile oder plattformspezifische Audiopfade. Ihre Transportanbindung ist für den macOS-USB/IP-Pfad gesondert zu prüfen.

## Lokaler Messstand

Der Lauf `20261225-041147` zeigt erfolgreiches RFCOMM und die CVSD-Dienstverbindung mit `BRSF`, `CIND` und `CMER`. Danach fordert macOS eine synchrone Verbindung an. Die emulierte HCI-Verbindung wird gemeldet. Die USB-Isochronstrecke wurde in diesem Lauf nicht geöffnet. Die erfolgreiche A2DP-Messung belegt keinen HFP-Ton. Siehe `AUDIO-MATRIX-2026-12-25.md`.

Die temporären Checkouts dienen der Untersuchung. Quelltexte und Lizenzen bleiben in ihren jeweiligen Upstream-Repositories. Die Commit-IDs erlauben ein erneutes Auschecken nach dem Löschen des temporären Verzeichnisses.

## Vergleich der aktuellen Blockade mit IOUSBHost-Referenzen

- Apple beschreibt `IOUSBHostCIEndpointStateMachine` als zuständig für
  `EndpointCreate`, `EndpointSetNextTransfer`, Doorbells und Transfer-
  Completions. Die Endpoint-State-Machine muss vor dem nächsten Host-Befehl
  antworten: [Apple IOUSBHostCIEndpointStateMachine](https://developer.apple.com/documentation/iousbhost/iousbhostciendpointstatemachine).
- Eine aktuelle synthetische macOS-USB-Implementierung verwendet ebenfalls
  `IOUSBHostCIEndpointStateMachine`, beantwortet `EndpointCreate` und verarbeitet
  danach Doorbells durch wiederholtes `enqueueTransferCompletion`; sie nutzt
  `interruptRateHz: 0`: [Synthetic IOUSB device example](https://gist.github.com/JJTech0130/fae6b6ee6ae4232172a9188fb199d5d9).
- Unser Code erfüllt die gleiche State-Machine-Struktur. Der aktuelle Fehler
  `Not enough space for interrupts` tritt jedoch schon vor HCI-Ready auf und
  bleibt auch mit 16-Byte-Interruptpipe und `interruptRateHz=0` bestehen. Das
  grenzt die Ursache auf die aktuelle macOS-USB/IP-Kernel-/Attach-Session ein,
  nicht auf HFP-AT, SCO-Codec oder den Audio-PCM-Code.
- Die Bluetooth-Spezifikation bestätigt außerdem: Legacy-HCI transportiert SCO
  über Interface 1 mit Isochron-Endpunkten; Bulk Serialization ist optional und
  wird nur durch Auswahl von Interface 0 Alt 1 aktiviert. [Bluetooth Core USB Transport](https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v7.0/out/en/host-controller-interface/usbtransport-layer-hci-usb--specification.html)

### Lösungsreihenfolge

1. Attach-Session/Host-Controller sauber zurücksetzen und erst danach erneut
   HCI-Ready messen; ein Lauf ohne HCI-Ready ist kein HFP-Test.
2. Mit dem synthetischen IOUSBHost-Muster die native Queue isoliert testen:
   HCI-Interrupt-Endpoint ohne Bluetooth-Audio, danach ACL, danach SCO.
3. Erst wenn Doorbells und Completions stabil sind, den Legacy-SCO-Pfad mit
   `EndpointCreate` für beide Richtungen prüfen.
4. Bulk Serialization nur als separaten Host-Auswahltest behandeln; sie ersetzt
   nicht automatisch den Legacy-SCO-Pfad.

### Schritt 1 Ergebnis (isolierter Interrupt-Fixture-Test)

Der signierte Developer-Client meldet `controllerCreated=true`. Ein synthetischer
USB-Fixture ohne Bluetooth/HFP wird importiert und EP0 wird erstellt, ohne dass
`Not enough space for interrupts` auftritt. Der Minimal-Fixture provoziert keine
Interrupt-Pipe; der vollständige Audio-Fixture wird nur enumeriert und beendet
die Session vor EndpointCreate. Damit ist der IOUSBHost-Basispfad verfügbar,
aber die nächste Isolation muss eine explizite vendor-class Interrupt-Schnitt-
stelle mit eigener EndpointCreate/SetNextTransfer-Sequenz verwenden.

### Sicherheitskorrektur nach Kernel-Panic

Ein Panic-Report von macOS 25G424 landet in
`AppleUSBUserHCI::processInterrupts` mit `type=0=divide error`. Die lokale
Ursache ist der Diagnosewert `interruptRateHz=0`; die Host-Runtime und die
Matrix setzen deshalb wieder einen positiven Wert (1000 Hz). Ein weiterer
privilegierter Attach-Test mit dem alten Wert wäre nicht vertretbar. Die
IOUSBHost-Referenz mit `interruptRateHz: 0` ist damit für diese konkrete
Darwin-Version nicht direkt übertragbar und wird nur noch als API-Vergleich,
nicht als Laufzeitvorgabe verwendet.

## Weitere Infineon-Beispiele

- Das ThreadX-Headset verwendet AIROC-Audiobibliotheken und ein physisches Codec-Board.
- Das LE-Audio-Headset implementiert Unicast- und Broadcast-Sink mit BAP, CAP und TMAP. Dieser Pfad benötigt LE Audio und eigene Audio-Transportfunktionen.
- Die PSOC-Edge-A2DP-Quelle liest PCM aus Flash und kodiert es mit SBC für einen A2DP-Sink.
- Das HFP-HF-Beispiel bindet eine Audio-Front-End-Verarbeitung mit Echounterdrückung und Rauschminderung an die Board-Hardware an. Die Beispiele enthalten keinen Ersatz für den macOS-USB-Isochrontransport.

## MacIntercom

Der vollständige Checkout liegt unter `/private/tmp/macintercom-review`. `Sources/AudioCapture.swift`, `AudioOutput.swift`, `AudioInspector.swift` und die beiden Richtungs-Engines zeigen Core-Audio-Geräteauswahl, Formatbehandlung und Routing. MacIntercom verwendet bereits von macOS bereitgestellte Bluetooth-Audiogeräte. Der untersuchte Quelltext implementiert keinen virtuellen USB-HCI-Controller oder dessen Isochrontransport. Lizenz des Projekts ist GPL-3.0.
