# HFP Debug- und Umsetzungsplan

> Current status — The virtual USB Bluetooth controller has initialized with macOS on the tested development Mac. Profile connections and HFP/SCO control setup have been observed. Live HFP PCM through bluetoothd remains unverified. Historical experiments below may describe earlier failures. See [current findings](FINDINGS.md).

## Ziel

Audio von einem virtuellen Core-Audio-Kabel über macOS HFP und den enumerierten USB-Bluetooth-Controller bis zu einem verbundenen Headset übertragen. Rückrichtung separat als Mikrofon-Audio messen.

Ein Lauf gilt erst als erfolgreich, wenn auf dem Headset ein definierter Testton hörbar ist und die Rückrichtung im WAV-Capture messbare Audiodaten enthält.

## Protokollgrundlage

Bluetooth Core USB Transport Layer definiert Legacy und optional Bulk Serialization.

- Legacy transportiert HCI-Kommandos über EP0, Events über Interrupt, ACL über Bulk und SCO über Isochron.
- Bulk Serialization wird über Interface 0, Alt 1 gewählt. Alle HCI-Pakettypen gehen über Bulk. SCO verwendet das Paketindikatorbyte 0x03.
- Wenn Bulk Serialization aktiv ist, muss der Controller Interfacewechsel an Interface 1 ablehnen.
- Wenn an Interface 1 ein nichtnull Alt-Setting aktiv ist, muss der Host den Wechsel von Interface 0 in Bulk Serialization ablehnen.

Quelle: https://www.bluetooth.com/wp-content/uploads/Files/Specification/HTML/Core_v7.0/out/en/host-controller-interface/usbtransport-layer-hci-usb--specification.html

## Gesicherter Stand aus Messdaten

Messordner .mac-toolchain/capture-audio-matrix/20261225-041147/intel.

1. RFCOMM verbunden, HFP SLC erfolgreich. `+CIEV: 2,1` wird jetzt als
   `audioRequested=true` protokolliert; damit ist der AG-Anrufindikator vom
   späteren USB-Audiotransport getrennt auswertbar.
2. macOS sendet HCI Setup Synchronous Connection mit Voice Setting 0x0060.
3. Virtueller Controller meldet Synchronous Connection Complete.
4. USB/IP erfasst SET_INTERFACE interface 1 alt 2, direkt danach interface 1 alt 0.
5. Keine USB SCO Isochron IN/OUT Anfragen, kein SCO-Audio am Server.
6. In diesem Lauf wurde Interface 0 Alt 1 und damit Bulk Serialization nicht gewählt.
7. Der Server-Bulkpfad besteht den lokalen USB/IP 440-Hz-Rundlauftest. Das beweist den Serverpfad und nicht macOS-Auswahl oder Headset-Wiedergabe.

Bericht erzeugen:

    python3 tools/hfp_diagnostics.py .mac-toolchain/capture-audio-matrix/20261225-041147/intel

## Schrittweise Tests

### A. Statische USB-Profilprüfung

- Vollständige Konfigurationsdeskriptoren für Interfaces und alle Alternate Settings ausgeben.
- Für Interface 0 sicherstellen, dass Alt 1 ausschließlich die Bulk-Endpunkte enthält.
- Interface 1 Alt 0 muss ohne SCO-Bandbreite sein. Alt 2 muss die erwarteten SCO-Endpunkte und Paketgrößen enthalten.
- Sicherstellen, dass Endpunktadressen in Deskriptor, nativer Registry, USB/IP Bridge und Go-Server übereinstimmen.
- Den Modusstatus und Interface-Alt-Settings in einem gemeinsamen Zustandsbericht ausgeben.

### B. HFP-Steuerpfad

- RFCOMM SLC, BRSF, CIND und CMER mit Zeitstempeln erfassen.
- HCI Setup Synchronous Connection vollständig dekodieren, inklusive Voice Setting, packet type, latency, retransmission und Bandwidth.
- Command Status und Connection Complete gegen Handle, Linktyp, Air mode und maximale Paketlänge validieren.
- Nach HCI-Verbindung jedes Hostkommando und jede SCO-Paketlänge zählen.

### C. Legacy-SCO-Pfad

- Native CI-Kommandotypen für EndpointCreate, EndpointDestroy, EndpointPause und EndpointSetNextTransfer gezielt erfassen.
- Für EndpointCreate Interface, Alt-Setting, Adresse, Deskriptorbytes, nativen Status und NSError ausgeben.
- Beim Übergang Alt 2 zu Alt 0 Zeitstempel, auslösendes CI-Kommando und Status korrelieren.
- Bei erfolgreichem Create pro Richtung Doorbells, ISO Requests, Completion Status und tatsächliche Bytes zählen.
- ISO-Fragmente streamweise zu vollständigen HCI SCO-Paketen zusammensetzen. Fehlende, doppelte und verspätete Bytes getrennt melden.
- Eingehendes HFP-SCO dekodieren, WAV schreiben und RMS, Peak, Samplezahl sowie Testtonanteil bestimmen.
- Ausgehendes PCM aus dem Kabel framen und als HCI SCO über die USB-Isochronstrecke senden.

### D. Bulk-Serialization-Pfad

- Einen separaten Lauf starten, in dem macOS Interface 0 Alt 1 auswählt.
- Prüfen, dass SET_INTERFACE Status 0 hat und Serverzustand Bulk aktiviert wird.
- Jede Bulk-Einheit nach 0x01 Command, 0x02 ACL, 0x03 SCO, 0x04 Event oder 0x05 ISO klassifizieren.
- Alle Pakete auf vollständigen HCI-Header und deklarierte Länge prüfen.
- Im Bulkmodus HCI-Control-Kommandos auf EP0 mit STALL ablehnen.
- Interface-1-Alt-Setting-Wechsel im Bulkmodus mit STALL beantworten.
- Den Moduswechsel mit wartenden Events, ACL und SCO testen, damit kein Paket verloren geht.
- Audio getrennt in beide Richtungen messen und nicht allein aus RFCOMM oder Connection Complete auf Audio schließen.

### E. Audio-Ende-zu-Ende

- Kabelquelle mit bekanntem 440-Hz-Testton aktivieren.
- Vor Bluetooth-Übergabe PCM-Samplerate, Kanäle, RMS, Peak und Tonanteil messen.
- Auf USB/HCI-Grenze dieselben Kennzahlen nach SCO-Decode messen.
- Headset-Ausgang mit dokumentiertem Mikrofon/Loopback-Probe bestätigen.
- Headset-Mikrofon mit Testton oder Sprache separat erfassen und bis zum virtuellen Kabel verfolgen.
- Bei jedem Übergang Paketanzahl, Bytes, Zeitbasis, Drop-Zähler und letzte Fehlermeldung im Ergebnis-JSON speichern.

## Entscheidungspunkte nach dem nächsten Live-Trace

- Kein CI EndpointCreate für SCO: Host wählt kein Isochronpipe. Bulkmodus oder Hostprofil/Matching untersuchen.
- EndpointCreate abgelehnt: Deskriptorbytes, Status und NSError mit dem erwarteten aktiven SCO-Endpoint vergleichen.
- EndpointCreate erfolgreich, aber keine Doorbell: native Endpoint-Aktivierung und Host-Planung untersuchen.
- Doorbells ohne USB/IP Submit: native Queue-Capture oder Frameplanung untersuchen.
- USB/IP Submit ohne HCI SCO-Payload: Serverqueue/Framing untersuchen.
- SCO IN/OUT vorhanden, aber Capture still: Voice Setting, Codec, Packet-Status und PCM-Umwandlung untersuchen.
- PCM vorhanden, Headset still: HCI Tx-Format, Framerate und Audioroute gegen CoreAudio-Loopback verifizieren.

## Diagnosegrenze

Der Live-Test vom 2026-12-25-05:09 lief erfolgreich bis zum HFP-SCO-Link. RFCOMM-SLC, `+CIEV: 2,1`, HCI-Setup, `Synchronous Connection Complete`, `FC57` und `FCE2` wurden bestätigt. Im experimentellen Bulk-Profil wurde ein SCO-OUT-Endpunkt erstellt; macOS sendete danach weder `EndpointSetNextTransfer` noch eine Doorbell und räumte den Endpunkt wieder auf. Damit liegt der aktuelle Fehler hinter dem HCI-SCO-Handshake und vor der USB-Transferplanung. Der lokale Bulk-Rundlauf bleibt erfolgreich, aber das macOS-Bluetooth-Audiomodul nutzt diesen diagnostischen Bulk-SCO-Ersatz nicht automatisch. Ein HFP-Link bzw. ein verbundenes Audiogerät darf deshalb weiterhin nicht als bestätigte Tonübertragung bezeichnet werden.

Der erneute Lauf `20261225-053229` erreichte dagegen nicht einmal HCI-Ready: macOS meldete wiederholt `IOUSBHostErrorDomain Code=-536870181` / `Not enough space for interrupts`. Dieser Fall wird nun separat als `native_interrupt_resource_exhausted` klassifiziert und nicht mit einem HFP- oder SCO-Protokollfehler vermischt. Vor jedem weiteren Audiovergleich muss deshalb ein sauberer Host-Controller-Zustand hergestellt werden.

Der Kontrolllauf `20261225-053910` mit `intel-bulk-16` (16 statt 64 Byte
Interrupt-Maximum) zeigt denselben Fehler. Die Paketgröße ist damit als Ursache
ausgeschlossen; die Blockade liegt in der nativen IOUSBHost-CI-/Interrupt-Queue
des aktuellen Attach-Zustands. Der Lauf erreicht weiterhin kein HCI-Ready und
keinen HFP-SLC.

### Sicherheitsbefund: `interruptRateHz=0` nicht weiter verwenden

Ein lokaler Panic-Report auf macOS 25G424 zeigt einen Divide-by-zero-Trap in
`com.apple.driver.usb.AppleUSBUserHCI`, Funktion
`AppleUSBUserHCI::processInterrupts`. Der bisherige Diagnose-Override
`VCOM_USBIP_TRACE_DEFAULT_INTERRUPT_RATE=1` setzte `interruptRateHz` auf 0 und
ist deshalb entfernt/deaktiviert. Weitere Attach-Tests verwenden wieder
1000 Hz. Eine kontrollierte Rate kann ausschließlich über
`VCOM_USBIP_INTERRUPT_RATE_HZ=1..100000` gesetzt werden; ungültige Werte,
insbesondere `0`, werden verworfen und auf 1000 Hz zurückgesetzt. Der Panic ist
kein HFP- oder Codec-Fehler, sondern ein Fehler an der UserHCI-Kernel-
Schnittstelle; er hat Vorrang vor weiteren Live-Attach-Versuchen.

### Schritt 2 Ergebnis (entitlement-freier SCO-Audiopfad)

Der lokale USB/IP-Smoke-Test läuft nun außerhalb der Sandbox erfolgreich:
80 SCO-Pakete, 2400 PCM-Samples und ein gemessener 440-Hz-Ton in beide
Richtungen. Damit sind HCI-SCO-Framing, Fragmentierung, Queueing und PCM-
Bridging im Server nachgewiesen. Dieser Test verwendet keinen Apple-
USBHostController und beweist daher noch nicht die macOS-HCI-Enumeration oder
ein physisch verbundenes Bluetooth-Audiogerät.

### Schritt 3 Ergebnis (native Build-Prüfung)

Der macOS-Server wurde mit CGO und IOUSBHost-Unterstützung für beide
Architekturen kompiliert: Intel `x86_64` und Apple Silicon `arm64`. Beide
Mach-O-Binaries wurden erzeugt. Dieser Schritt signiert oder attachiert nichts;
er bestätigt nur, dass die sichere Interrupt-Ratenvalidierung und der aktuelle
HFP-/SCO-Code in beiden nativen Zielarchitekturen kompilierbar sind.

### Codec-Grenze vor der mSBC-Integration

Der derzeitige RFCOMM-HFP-Handshake bleibt absichtlich beim obligatorischen
CVSD-Pfad: SDP bewirbt keine optionale Codec-Aushandlung, und `AT+BAC`/`+BCS`
werden nicht gesendet. Die HCI- und USB-Tests enthalten bereits mSBC-große
63-Byte-Alternates als Deskriptor-/Transportprüfung, aber das ist noch kein
mSBC-HFP-Audiopfad. Die nächste funktionale Erweiterung muss daher in dieser
Reihenfolge erfolgen: `AT+BAC`/`+BCS`, mSBC-H2-Framing, dann die Auswahl des
63-Byte-SCO-Alternates. CVSD darf dabei als Regressionstest unverändert
funktionieren.

### Schritt 4 Ergebnis (mSBC-H2-Transportparser)

Der vorhandene SBC-Decoder hat jetzt einen separaten `DecodeH2MSBC`-Einstieg
für vollständige 60-Byte-HFP-Pakete. Er prüft H2-Marker, Sequenz-Nibble,
mSBC-Syncwort und das erwartete Format (16 kHz, mono, 120 Samples). Der
CVSD-/PCM-Pfad bleibt unverändert; eine Codec-Aushandlung oder Live-Auswahl des
mSBC-Alternates erfolgt noch nicht. Die Negativtests für Länge und Header
bestehen.

Zusätzlich besteht jetzt ein positiver Test mit dem veröffentlichten Android-
Referenzpaket für einen mSBC-Nullframe: 16 kHz, mono, 120 Samples und nur
Nullwerte werden korrekt dekodiert. Damit ist der Decoder gegen ein echtes
Referenzformat geprüft; die HFP-Aushandlung bleibt weiterhin separat.

### Schritt 5 Ergebnis (mSBC über den simulierten USB/SCO-Pfad)

Der Integrationstest führt die HFP-Dienstverbindung einschließlich
`AT+BAC`, `+BCS` und `AT+BCS` durch. Der Controller nimmt das
mSBC-Setup erst nach dem abschließenden `OK` an und meldet transparentes
eSCO mit 60 Byte Nutzlast. Der Test speist PCM in das virtuelle Kabel ein,
reassembliert das 63-Byte-HCI-Paket aus USB/IP-Fragmenten und gibt es über
SCO OUT zurück. Beide WAV-Dateien enthalten je 120 nicht-stille Mono-Samples
bei 16 kHz. Die Auswahl der USB-Alternateinstellung 6 ist zusätzlich durch
einen eigenen USB/IP-Test abgedeckt.

Der Nachweis gilt für die Simulation. Die Auswahl der mSBC-Alternateinstellung
durch den macOS-Treiber und der reale CoreAudio-Signalfluss sind nach dem
UserHCI-Panic noch ohne erneute Live-Messung.
