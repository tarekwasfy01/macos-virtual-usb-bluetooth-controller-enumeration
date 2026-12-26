# Mikrofon-Diagnose

Am Test-Mac verweigerte macOS den Zugriff unmittelbar. Die App erschien nach
der Anfrage nicht in Datenschutz & Sicherheit → Mikrofon.

Getestet wurden ein Apple-Development-Build, ein Developer-ID-Build, ein
Sandbox-Build sowie ein separater Developer-ID-Sandbox-Diagnosebuild mit
ausschließlich Audio-Input- und Sandbox-Entitlements. Auch die separate
Diagnose-ID erhielt keine sichtbare Mikrofonabfrage. Ein gezieltes
`tccutil reset Microphone` für die App-ID und ein Neustart änderten das
Ergebnis nicht. Es wurde keine Berechtigung erzwungen.

Die laufenden Diagnose- und Vergleichs-Apps meldeten über csops das
Platform-Binary-Flag. Das ist auffällig, belegt die konkrete Ursache der
TCC-Ablehnung aber allein nicht. Die bisherige TCC-Diagnose deutet auf eine
abweichende Code-Signing-Klassifizierung hin. Prüfung auf einem regulär
installierten, unterstützten macOS-System ist der nächste Vergleich.

Die Ausgabe des virtuellen Treibers wurde separat mit einem generierten
Signal geprüft. Für den Eingang muss eine reguläre macOS-Freigabe vorliegen.
Nach erfolgreicher Freigabe den signierten App-Prozess neu starten und
`--driver-input-test` ausführen. Exit 2 mit
`microphone-permission-required` bedeutet, dass der Test den Eingang
absichtlich nicht geöffnet hat.

Keine Änderungen an SIP, TCC-Datenbanken oder Systemsignaturen vornehmen.
