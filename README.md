# ccu-addon-battery

[:uk: English README](README.en.md)

Batteriewechsel erkennen und Batterien auswerten, für Homematic-Geräte: ein Addon für
[openccu-lite](https://github.com/openccu-lite/openccu-lite), die klassische CCU3, OpenCCU und piVCCU. Es
zeichnet die Batteriespannung und die Batterie-leer-Meldung jedes Geräts auf, erkennt daraus
Batteriewechsel, lässt Sie eintragen, welche Batterien eingelegt wurden, und macht aus dem
Protokoll: wie lange Batterien halten, welche Geräte Batteriefresser sind, welche Batterien am
besten abschneiden, was bald fällig ist und was zu kaufen ist.

**Stand: 1.7.10** ([Änderungen](CHANGELOG.md); die Pakete stehen auf der
[Release-Seite](https://github.com/hobbyquaker/ccu-addon-battery/releases)). Getestet auf
openccu-lite mit echten Geräten und auf OpenCCU; Rückmeldungen von piVCCU gibt es aus dem
Homematic-Forum, auf der CCU3-Firmware bisher ohne angelernte Batteriegeräte – Rückmeldungen sind
willkommen.

## Die Seiten

Die Anwendung öffnet sich unter `/addons/battery/` (auf openccu-lite in der Oberfläche des Systems,
mit dessen Design und Sprache):

- **Geräte:** jedes Batteriegerät mit Bild, Status, Batterien, Spannung, der bisherigen Haltedauer
  seiner Batterien (Durchschnitt, kürzeste, längste, Anzahl – sortierbar, kürzeste zuerst, um die
  Batteriefresser zu finden) und wie lange die aktuellen schon drin sind. Ein Gerät öffnet seine
  Detailseite: der Spannungsverlauf über die gesamte Aufzeichnung mit den Wechseln als Marken und
  den Batterie-leer-Phasen als Bändern, und seine Wechsel, jeder bearbeitbar. *Gewechselt …* bucht
  einen Wechsel.
- **Eingang:** was die Erkennung gefunden hat und auf Ihre Antwort wartet – ja (mit den eingelegten
  Batterien), an einem anderen Tag, oder nein; auch schon, solange die Spannung noch geprüft wird. Darunter alle gebuchten Wechsel.
- **Batterien:** jede je eingetragene Batterie (Hersteller, Typ, Größe): wie viele eingelegt
  wurden, in welchen Geräten und Modellen, wie lange sie hielten, was sie pro Batterie und pro
  Jahr kosteten – und, weil die Haltedauer vom Gerät abhängt, die Haltedauer je Gerätemodell
  hinter jeder Zeile, dazu ein Vergleich innerhalb eines Modells oder einer Größe.
- **Einkauf:** welche Geräte jetzt leer melden oder in einem Zeitraum Ihrer Wahl fällig werden, was
  sie je Batteriegröße brauchen, gegen den Vorrat zu Hause gerechnet, und was zu kaufen ist – als
  Liste kopierbar; je Größe, welche Batterien im Vorrat sind, die der Wechseldialog dann vorschlägt. Die Prognose dahinter steht in der Spalte *Fällig* der Geräteliste: die erwartete
  Haltedauer ist der Median der eigenen Haltedauern des Geräts, bei weniger als zwei der Median
  seines Modells hier, sonst die Angabe der Batterietabelle; fällig ist der letzte Wechsel plus
  diese Dauer minus zwei Wochen, vorgezogen, wenn der Spannungstrend der letzten Wochen – nur der
  aktuellen Batterien – die Leer-Schwelle früher erreicht. Ein Trend braucht mindestens drei verschiedene Spannungswerte:
  eine einzelne Stufe von 0,1 V ist noch keiner.
- **Statistik:** die letzten zwölf Monate in Zahlen, die Geräte mit den kürzesten Haltedauern, die
  Haltedauer je Modell und je Größe, und die Exporte.

Die **Einstellungsseite** ist davon getrennt (auf openccu-lite unter *Addons → Batterie →
Einstellungen*, auf einer CCU der *Einstellungen*-Knopf des Addons): der Speicherort der Datenbank,
die Benachrichtigungen und, auf einer CCU, der Dienst, sein Protokoll und die Version.
Dienststeuerung und Protokoll sind auf openccu-lite die Seiten des Systems selbst.

**Benachrichtigungen:** über [ntfy](https://ntfy.sh) oder einen eigenen Webhook meldet das Addon,
wenn ein Gerät eine leere Batterie meldet oder seine Spannung die Leer-Schwelle erreicht, ein Wechsel fällig oder bald fällig ist oder ein
erkannter Wechsel im Eingang wartet – jede Meldung einmal und frühestens nach einer Woche erneut;
dass ein Wechsel fällig oder bald fällig ist, gilt als dieselbe Meldung, solange das Gerät seine
Batterien behält, auch wenn sich das vorhergesagte Datum verschiebt.
Das System selbst bietet einem Addon noch keinen Kanal; sobald es einen hat, wird er hier der
dritte.

## Rundgang

Ein Rundgang mit Bildern durch jede Seite des Addons, in der Oberfläche von openccu-lite (Version
`0.0.0-prod.4` auf openccu-lite `1.0.0-rc.3`). Die Bilder zeigen ein echtes System: 67
Batteriegeräte, 149 Batteriewechsel aus einer eigenen Liste und einem älteren Messwertarchiv
übernommen, die Aufzeichnung selbst läuft dort erst seit einem Tag. Namen, Räume, Seriennummern
und SGTINs sind verändert. Jedes Bild gibt es im hellen und im dunklen Design; Ihr Browser zeigt
das, das zu seiner Einstellung passt.

### Geräte

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/01-geraete-dunkel.png"><img alt="Geräte" src="docs/screenshots/01-geraete.png"></picture>

Jedes Batteriegerät mit Bild, Status (nicht erreichbar, Batterie leer – vom Gerät gemeldet oder
an seiner Spannung erkannt, siehe [Wann eine Batterie als leer gilt](#wann-eine-batterie-als-leer-gilt) –, OK), den Batterien
aus der Batterietabelle, der letzten Spannung, der bisherigen Haltedauer seiner Batterien, wie
lange die aktuellen schon drin sind, wann der nächste Wechsel fällig ist und wann es sich zuletzt
gemeldet hat. Jede Spalte lässt sich sortieren und filtern; Geräte mit Netz- oder Busversorgung
blendet der Haken oben ein. Zwei weitere Haken blenden Geräte aus: die gerade nicht erreichbaren
und – auf einer CCU3, OpenCCU und piVCCU – die, deren Servicemeldungen in der CCU abgeschaltet
sind (*Einstellungen → Geräte*, Haken *Servicemeldungen*; openccu-lite hat keinen solchen Schalter
je Gerät). Ohne Haken zeigt die Liste alle Geräte; die Wahl merkt sich der Browser.
*Gewechselt …* bucht einen Wechsel direkt aus der Liste. *Nicht überwachen* nimmt ein Gerät aus
der Liste, der Vorhersage, der Einkaufsliste und den Benachrichtigungen – etwa einen Taster, der
doch am Netz hängt; seine Werte werden weiter aufgezeichnet, und *Ignorierte anzeigen* holt es
zurück (*Wieder überwachen*).

### Ein Gerät

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/02-geraet-dunkel.png"><img alt="Ein Gerät" src="docs/screenshots/02-geraet.png"></picture>

Ein Klick auf den Namen öffnet das Gerät: Batterien, Spannung, die Schwellen für frisch und leer
(mit der Herkunft der Leer-Schwelle: am Gerät eingestellt, aus der Batterietabelle oder eigene
Einstellung, siehe [Wann eine Batterie als leer gilt](#wann-eine-batterie-als-leer-gilt)), die Haltedauern und der Spannungsverlauf über die ganze Aufzeichnung, mit den Wechseln als Marken
und den Batterie-leer-Phasen als Bändern. Ein Modell, das mit Batterien oder an einem Netzteil
läuft (etwa der Kombisignalgeber HmIP-MP3P), hat hier die Wahl *Stromversorgung: Automatisch /
Batterien / Netzteil*; am Netzteil gibt es keine Vorhersage und keine Wechselerkennung.
*Automatisch* (die Voreinstellung) erkennt es an der Spannung: ab 4,9 V – mehr, als die Batterien
liefern – oder mit dem Spannungsstatus OVERFLOW, eine Stunde lang gemeldet, gilt das Gerät als am
Netzteil, und die Seite sagt, dass es automatisch erkannt wurde; eine Stunde lang zurück im
Bereich der Batterien gilt es wieder als batteriebetrieben. Ein einzelner Ausreißer ändert
nichts. *Batterien bearbeiten…* stellt ein, was die Batterietabelle sagt oder nicht weiß:
Stromversorgung, Batteriefächer (Anzahl und Typ je Fach), Batterieart, Akkus und *Im Freien* –
für *nur dieses Gerät* oder für *alle Geräte des Modells*. Die Werte eines Geräts gehen denen
seines Modells vor, die des Modells der Tabelle; neben jedem Wert steht, woher er kommt (aus der
Batterietabelle, eigener Wert für alle Geräte des Modells, eigener Wert dieses Geräts), und unter
*Eigene Werte* lässt sich jede Stufe für sich zurücksetzen. So bekommt auch ein Modell, das in
der Tabelle fehlt (etwa ein selbst gebautes HB-Gerät), seine Batterien. Steckt ein Gerät im
Tischaufsteller von eQ-3 (HmIP-DS55), genügt ein Klick auf *Im Tischaufsteller (2× AA)*: der
Aufsteller versorgt das Gerät aus seinen eigenen zwei Mignon-Zellen statt der Micro-Zellen des
Geräts, und die Tabelle rechnet mit der doppelten Laufzeit, die eQ-3 nennt. Angeboten wird das
bei den Geräten im 55er-Format, für die eQ-3 den Aufsteller nennt (Wandtaster, Wandthermostate,
Temperatursensoren, Drehtaster, Bewegungsmelder für 55er-Rahmen und die 55er-Taster und -Displays
von Homematic); neben den Batterien steht dann *Tischaufsteller*. *Nicht überwachen*
gibt es auch hier. Darunter alle gebuchten Wechsel des Geräts, jeder
bearbeitbar und löschbar; hier die übernommenen mit ihrer Herkunft in der Notiz.

### Einen Wechsel buchen

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/03-wechsel-dunkel.png"><img alt="Einen Wechsel buchen" src="docs/screenshots/03-wechsel.png"></picture>

*Gewechselt …* fragt, wann, und je Batteriefach, was eingelegt wurde: Hersteller und Typ (mit
Vorschlägen aus den bisher eingetragenen), den Preis pro Batterie (vorgeschlagen: der zuletzt
bezahlte) und ob es Akkus sind. Die Größe kommt aus der Batterietabelle. Ist unter *Einkauf* für
diese Größe eingetragen, welche Batterien im Vorrat sind, stehen deren Hersteller, Typ und Preis
schon im Fach („Vorschlag aus dem Vorrat“); jedes Feld lässt sich überschreiben.

### Eingang

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/04-eingang-dunkel.png"><img alt="Eingang" src="docs/screenshots/04-eingang.png"></picture>

Was die Erkennung für einen Batteriewechsel hält, wartet hier auf Ihre Antwort: ja (mit den
eingelegten Batterien), an einem anderen Tag, oder nein – auch schon, solange die Erkennung noch
geprüft wird. Auf dem gezeigten System wartet gerade
nichts. Darunter alle gebuchten Wechsel aller Geräte.

### Batterien

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/05-batterien-dunkel.png"><img alt="Batterien" src="docs/screenshots/05-batterien.png"></picture>

Jede je eingetragene Batterie, nach Hersteller, Typ und Größe: wie viele eingelegt wurden, in
wie vielen Wechseln und Geräten, in welchen Modellen, wie lange sie hielten und was sie pro
Batterie und pro Jahr kosteten.

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/06-batterien-modelle-dunkel.png"><img alt="Haltedauer je Gerätemodell" src="docs/screenshots/06-batterien-modelle.png"></picture>

Die Haltedauer hängt vom Gerät ab: *Je Modell* zeigt sie für eine Batterie getrennt nach
Gerätemodell.

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/07-batterien-vergleich-dunkel.png"><img alt="Batterien vergleichen" src="docs/screenshots/07-batterien-vergleich.png"></picture>

Fair vergleichen lassen sich Batterien deshalb nur innerhalb eines Modells oder einer Größe: hier
die Batterien, die in den Heizkörperthermostaten HM-CC-RT-DN waren, nach Haltedauer sortiert, mit
den Kosten pro Jahr. Die Zahl in Klammern sagt, auf wie vielen Haltedauern der Wert beruht.

### Einkauf

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/08-einkauf-dunkel.png"><img alt="Einkauf" src="docs/screenshots/08-einkauf.png"></picture>

Welche Geräte jetzt leer melden oder im gewählten Zeitraum fällig werden, was sie je
Batteriegröße brauchen, gegen den Vorrat zu Hause gerechnet, und was zu kaufen ist – als Liste
kopierbar. Darunter die fälligen Geräte selbst.

**Batterien im Vorrat:** Je Batteriegröße, die Ihre Geräte brauchen, können Sie eintragen, welche
Batterien Sie gerade zu Hause haben – wie viele, Hersteller, Typ und Preis pro Batterie, alles
freiwillig. Die Anzahl ist der Vorrat, den die Einkaufsliste abrechnet; hier steht sie für jede
Größe, auch wenn gerade kein Gerät dieser Größe fällig ist und die Einkaufsliste sie nicht zeigt.
**Jeder gebuchte Batteriewechsel bucht seine Batterien vom Vorrat ab:** ein mit *Gewechselt …*
eingetragener und eine im Posteingang bestätigte Erkennung, je Fach Anzahl mal Größe (ohne
eingetragene Batterien die, die das Gerät laut Batterietabelle oder eigener Einstellung nimmt).
Wird der Wechsel gelöscht, abgelehnt oder wieder offen gesetzt, kommen sie zurück; ändern Sie
Größe oder Anzahl, wird die Abbuchung mitgeändert. Der Vorrat fällt nie unter 0: Ist weniger da,
als ein Wechsel braucht, wird nur das Vorhandene abgebucht (und beim Löschen nur das
zurückgegeben). Eine unbekannte Größe (fest verbaute Zellen, ein Akkupack) bucht nichts ab,
ebenso importierte Wechsel (Import per Script oder CSV) und Wechsel, die vor Version 1.7.5 gebucht
wurden.
Der Dialog *Gewechselt …* schlägt genau diese Werte für jedes Fach dieser Größe vor; ohne Eintrag
bleibt es bei den bisherigen Vorschlägen (Hersteller und Typ aus dem bisher Eingetragenen, der
zuletzt gezahlte Preis). Nach dem nächsten Einkauf tragen Sie die neuen Batterien einfach darüber
ein, *Leeren* leert die Zeile. Es gibt je Größe nur diesen einen Eintrag, keine Liste der
Einkäufe; in der Einkaufsliste lässt sich die Anzahl ebenso ändern (Spalte *Vorrat*). Die Einträge
stehen in den Einstellungen des Addons (`etc/battery.json`) und sind damit in jeder Sicherung des
Systems.

### Statistik

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/09-statistik-dunkel.png"><img alt="Statistik" src="docs/screenshots/09-statistik.png"></picture>

Die letzten zwölf Monate in Zahlen, die Geräte mit den kürzesten Haltedauern (die
Batteriefresser) und die Haltedauer je Modell und je Größe: der Balken reicht von der kürzesten
bis zur längsten, die Marke ist der Median. Weiter unten, nicht mehr im Bild, die Exporte.

### Einstellungen

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/10-einstellungen-datenbank-dunkel.png"><img alt="Einstellungen: Datenbank" src="docs/screenshots/10-einstellungen-datenbank.png"></picture>

Die Einstellungsseite (auf openccu-lite unter *Zusatzsoftware → Batterie → Einstellungen*) zeigt,
wo die Datenbank liegt und wie es ihr geht, und verschiebt sie zwischen der Benutzerpartition und
einem USB-Stick (so oder so als geprüfte Kopie in den Backups des Systems) – hier liegt sie auf dem
Stick.

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/11-einstellungen-benachrichtigungen-dunkel.png"><img alt="Einstellungen: Benachrichtigungen" src="docs/screenshots/11-einstellungen-benachrichtigungen.png"></picture>

Die Benachrichtigungen: der Kanal (ntfy oder ein Webhook), wobei gemeldet wird, und die Sprache
der Meldungen; eine Testnachricht prüft den Kanal. Ohne Kanal wird nichts gesendet.

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/12-einstellungen-info-dunkel.png"><img alt="Einstellungen: Info" src="docs/screenshots/12-einstellungen-info.png"></picture>

Info: die installierte Version, das System und die Suche nach einer neueren Version, die nur auf
Ihren Klick hin ins Internet geht.

## Was aufgezeichnet wird

| Signal | Wo | Geräte |
| --- | --- | --- |
| `OPERATING_VOLTAGE`, `OPERATING_VOLTAGE_STATUS`, `LOW_BAT`, `BOOTED`, `UNREACH` | Kanal 0 | jedes Homematic-IP-Gerät |
| `LOWBAT`, `UNREACH` | Kanal 0 | jedes BidCos-Funkgerät |
| `BATTERY_STATE` | der Thermostatkanal | HM-CC-RT-DN, HM-TC-IT-WM-W-EU |
| `OPERATING_VOLTAGE`, sonst `BATTERY_VOLTAGE` (in Volt) | der erste Kanal, der sie trägt | selbstgebaute Geräte (HB-…), die ihre Spannung nicht auf Kanal 0 melden |

Aufgezeichnet werden die Schnittstellen `HmIP-RF` und `BidCos-RF`. BidCos-Wired (netzbetriebene
Geräte) und VirtualDevices (die Gruppen des Systems) lässt das Addon ganz aus: es liest dort keine
Geräteliste und meldet sich nicht für ihre Ereignisse an. Ein Gerät wird aufgezeichnet, wenn seine
Beschreibungen einen der Batterie-Datenpunkte tragen.
Auf einer CCU3, OpenCCU oder piVCCU schreibt das Addon beim Start in sein Log
(`/var/log/battery.log`), welche Schnittstellen es aufzeichnet. Ein Funkprozess, den das System in
`/etc/config/InterfacesList.xml` nennt, der aber noch nicht antwortet, steht dort als *not answering
yet*; das Addon fragt ihn alle 30 Sekunden wieder und lernt seine Geräte, sobald er antwortet.
Beim Start übernimmt das Addon die Werte aus dem Zustandsspeicher des Systems und, für Homematic
IP, aus dem Cache des Funkprozesses (kein Funkverkehr). Bei BidCos-Geräten, deren Batterie-leer-Meldung
noch unbekannt ist, kommen LOWBAT und UNREACH aus dem Cache des BidCos-Prozesses (ebenfalls kein
Funkverkehr; "Letzte Meldung" bleibt, wie sie war), denn BidCos-Geräte melden den Wert nur, wenn er
sich ändert. Die Werte werden ausgedünnt: eine Zeile, wenn sich die Spannung um 0,01 V bewegt hat,
wenn sich die Batterie-leer-Meldung geändert hat, oder einmal am Tag. Kurzes Hin- und Herspringen
um 0,1 V zeichnet der Verlauf nicht mehr auf: Eine Änderung um höchstens 0,1 V kommt erst hinein,
wenn sie einen halben Tag (und mindestens zwei Meldungen lang) gehalten hat, dann mit der Zeit, zu
der sie zuerst kam; springt der Wert vorher zurück, bleibt nichts davon. Größere Sprünge (ein
Batteriewechsel, ein nachgebender Satz) und jede Batterie-leer-Meldung kommen sofort hinein, und die
aktuellen Werte, die Wechselerkennung und die Warnungen sehen jede Meldung, wie sie kommt. Die Übergänge von
Batterie-leer und Nicht-erreichbar sowie `BOOTED` bleiben als Beleg erhalten.

## Welche Batterien ein Gerät nimmt

[data/batteries.json](data/README.md) ist eine Tabelle von 464 Homematic-Modellen: die
Stromversorgung (Batterie, Akku, Netz, Bus, …), die Batteriefächer (Anzahl und Typ), der
Spannungs-Datenpunkt, die Batterie-leer-Schwelle des Geräts und die Quellen jeder Zeile – für die
meisten Batteriemodelle die Produktseiten und Anleitungen von eQ-3 selbst; ein Modell, das
weder eine Herstellerangabe noch eine frei lizenzierte Tabelle nennt, steht als *unbekannt* da
statt geraten. Ein Modell, das in der Tabelle fehlt und eine Spannung, aber keine
Batterie-leer-Meldung kennt, gilt als netzbetrieben (so melden sich die Aktoren von Homematic IP).
Die Daten sind CC0:
nehmen Sie sie für jedes Projekt. Das Addon bettet sie ein, sucht Modelle ohne Rücksicht auf
Groß- und Kleinschreibung (und über ihre Aliasse) und lässt sie je Modell oder je Gerät
korrigieren (eine Fernbedienung im Tischaufsteller, Lithium- oder Akkuzellen): auf der
Geräteseite unter *Batterien bearbeiten…*, oder über die API. Korrekturen an der
Tabelle sind als Pull Requests willkommen; `python3 data/check.py` prüft sie (die CI führt es aus),
und [tools/](tools/README.md) enthält die Skripte, mit denen sie gebaut wurde.

## Wann eine Batterie als leer gilt

Ein Gerät zeigt *Batterie leer* (und kommt in die Einkaufsliste und die Benachrichtigungen), wenn
eines von beidem zutrifft – verglichen werden die aktuellen Werte, es muss nichts über die Zeit
beobachtet werden:

- **das Gerät meldet es:** seine eigene Batterie-leer-Meldung (`LOW_BAT`, `LOWBAT` auf Kanal 0)
  ist gesetzt. Das entscheidet das Gerät nach seiner eigenen Schwelle; auch selbstgebaute Geräte
  (HB-…) haben diese Meldung;
- **die Spannung hat die Leer-Schwelle erreicht:** die zuletzt gemeldete Spannung liegt auf oder
  unter dem Wert *leer*, den die Geräteseite zeigt (*Frisch / leer*). Dieser Wert ist, in dieser
  Reihenfolge: eine unter *Batterien bearbeiten…* eingetragene *Leer-Schwelle* (*eigener Wert*);
  sonst die am Gerät eingestellte Schwelle (*Low-Bat.-Schwelle* im Wartungskanal, `LOW_BAT_LIMIT`),
  die das Addon vom Gerät liest – beim Anlernen, einmal am Tag und nachdem das Gerät eine geänderte
  Einstellung übernommen hat (*am Gerät eingestellt*); sonst mit unter *Batterien bearbeiten…*
  gesetzten Batterien oder Zellenarten die Zellenzahl mal dem Wert der Zellenart (*eigene
  Einstellung*); sonst die Standard-Schwelle des Modells aus der Batterietabelle, und wo die keine
  kennt, die Zellenzahl mal dem Wert der Zellenart (1,1 V je Alkaline-Zelle, also 1,10 V bei 1× AA
  und 2,20 V bei 2× AA; *aus der Batterietabelle*). Die Geräteseite nennt hinter dem Wert, woher er
  kommt; Vorhersage und Einkaufsliste rechnen mit demselben Wert. Ein selbstgebautes Gerät, dessen
  Firmware eine eigene Schwelle hat, die es nicht als `LOW_BAT_LIMIT` anbietet, bekommt diese als
  eigene *Leer-Schwelle*, für sich oder für alle Geräte seines Typs. So wird auch ein Gerät
  gefunden, dessen eigene Meldung eine Schwelle hat, die nicht zu seinen Zellen passt, oder das
  sie nie setzt – auch wenn es diese Spannung schon hatte, bevor das Addon installiert wurde. Die
  Geräteseite sagt dann, dass die Leer-Schwelle erreicht ist und das Gerät selbst keine leere
  Batterie meldet.

Ein nicht erreichbares Gerät zeigt stattdessen das; eines am Netzteil ist nie leer. Eine Spannung
unter der Hälfte der Leer-Schwelle liefert keine Batterie: Manche Geräte (etwa selbstgebaute
HB-Sec-RHS-3) melden 0–0,5 V und *Batterie leer*, solange die Batterie heraus ist und bis zur
ersten Statusmeldung nach dem Einsetzen. Ein solcher Wert zählt nicht als leer – die Geräteseite
sagt „keine Batterie gemessen“, der Status ist *Unbekannt* –, und er fließt weder in die
Vorhersage noch in den Spannungsverlauf ein.

## Wie ein Batteriewechsel erkannt wird

Ein Neustart des Geräts (`BOOTED`), ein Spannungssprung auf das Frischniveau, das Erlöschen
der Batterie-leer-Meldung oder eine Spannung, die nach einem Wert ohne Batterie über der vorherigen
zurückkommt, ergibt einen *Kandidaten*. Dieselben halb verbrauchten Zellen neu
einzusetzen sieht eine Weile genauso aus – ihre Spannung erholt sich, sobald die Last weg ist –,
deshalb wird ein Kandidat einen Tag lang geprüft: hält die Spannung dann noch das Frischniveau, ist
die Erkennung bestätigt, ebenso, wenn sie nach einer Batterie-leer-Meldung, einem Neustart oder
einer Zeit ohne Verbindung eine volle Stufe über der alten und nahe am Frischniveau liegt (manche
Geräte lesen neue Zellen etwas darunter); sonst wird sie als Neustart protokolliert. Ein Neustart, nach dem die
Spannung nicht höher ist als vorher – ein Firmware-Update, ein Reset –, wird sofort als Neustart
protokolliert. Im **Eingang** steht der
Kandidat schon während der Prüfung, markiert mit „wird noch geprüft bis …“. Nichts wird von allein
gebucht: Sie bestätigen eine Erkennung, verwerfen sie oder sagen, dass es ein anderer Tag war –
gleich oder nach der Prüfung. Ihre Antwort gilt; die Prüfung ändert sie nicht mehr. Geräte, die nur
eine Batterie-leer-Meldung liefern, werden erkannt, wenn die Meldung erlischt, nachdem sie
mindestens eine Stunde stand – schwache Zellen melden *Batterie leer* beim Senden und nehmen es
eine Minute später zurück, das ist kein Wechsel; für diese und jedes
andere Gerät bucht *Gewechselt …* einen Wechsel von Hand. [docs/detection.md](docs/detection.md)
beschreibt die Regeln.

## Die Batterien und was sie kosten

Bei jedem Wechsel können Sie eintragen, was eingelegt wurde, je Fach: den Hersteller („Varta“), den
Typ („Power on Demand“), ob es Akkus sind, und den Preis einer Batterie. Hersteller und Typ werden
aus dem bisher Eingetragenen vorgeschlagen, damit ein Hersteller nicht auf drei Arten geschrieben
wird; der Preis wird mit dem zuletzt für diesen Hersteller und Typ gezahlten vorbelegt. Eine
*Haltedauer* ist die Zeit zwischen zwei bestätigten Wechseln eines Geräts; die Statistik entsteht
aus den Haltedauern, die laufende zählt in keinem Durchschnitt mit. Die Gerätebilder sind die der
Plattform selbst (der Katalog der WebUI, den auch openccu-lite mitbringt).

## Die API

Alles, was die Seite tut, läuft über die API des Addons unter `/addons/battery/api/v1/`, hinter der
Anmeldung des Systems: Geräte mit ihren Batterieprofilen, Bildern und Haltedauern, die Wechsel
(auflisten, buchen, bestätigen, bearbeiten, löschen), Massenimport vergangener Wechsel (JSON oder
CSV, mit Probelauf, dedupliziert und mit dem Erkannten zusammengeführt), Spannungsverläufe, ein
Erkennungslauf über importierte Verläufe, Wertvorschläge, der letzte Preis, die Statistik und die
Exporte. [docs/api.md](docs/api.md) erklärt sie mit einem curl-Rezept;
[docs/openapi.json](docs/openapi.json) spezifiziert sie.

## Auf openccu-lite

Installieren Sie das Addon aus dem Katalog (*Addons*), oder das Paket von der Release-Seite über die Addons-Seite.
Das Addon läuft eingeschränkt als eigener Benutzer, liest die APIs des Systems mit seinem eigenen
Token (`rpc:read`, `meta:read`) und liefert seine Seite unter `/addons/battery/`, eingebettet in die
Oberfläche des Systems mit dessen Design und Sprache; seine Einstellungsseite ist
`/addons/battery-config/`. Aktualisierungen kommen über die Addons-Seite des Systems.

### Wo die Datenbank liegt

Die Datenbank ist eine SQLite-Datei, `battery.db`. Standardmäßig liegt sie im eigenen Verzeichnis
des Addons auf der Benutzerpartition, `/usr/local/addons/battery/var/`. Sie kann auf einen vom
System eingebundenen USB-Stick verschoben werden (die Einstellungsseite) – auch auf einen Stick
ohne Namen: Das Addon erkennt einen Stick an seinem Namen, ohne Namen an der UUID seines
Dateisystems, und wo das System beides nicht nennt (piVCCU), an der Stelle, an der er eingebunden
ist. Netzwerkfreigaben werden nicht angeboten: SQLite braucht lokale Dateisperren, die NFS und SMB
nicht geben.

**In den Backups des Systems** ist die Datenbank eine geprüfte Kopie, wo immer sie liegt – auch auf
dem Stick: Vor jedem Backup lässt das System das Addon eine Kopie anlegen (`VACUUM INTO` nach
`/usr/local/addons/battery/backup/`, danach `integrity_check` auf der Kopie; openccu-lite ab
1.3.0-beta.0), und das Backup nimmt diese Kopie statt der laufenden Datei, die während eines
Schreibvorgangs halb geschrieben sein könnte. Die Seite *Sicherung* des Systems zeigt das unter den
Addon-Daten und kann es für dieses Addon ausschalten; die Datenbank ist dann in keinem Backup. Nach
einer Wiederherstellung kommt die Kopie dorthin zurück, wo die Datenbank liegt, außer die Datei dort
ist neuer; ist der Stick dann nicht eingesteckt, landet die Datenbank auf der Benutzerpartition, und
die Einstellungsseite sagt das. Auf einem älteren openccu-lite legt das Addon selbst eine Kopie an
derselben Stelle ab, täglich oder – auf der Einstellungsseite wählbar – wöchentlich, und nur, was sich
geändert hat: die Kopie der Datenbank nur, wenn sich die Datenbank selbst geändert hat, sonst die
kleine Kopie ihres Änderungsprotokolls, und nichts, wenn sich nichts geändert hat.

**Schreiben auf die SD-Karte:** Das Addon schreibt so wenig wie möglich. Neue Werte sammelt es im
Arbeitsspeicher und hängt standardmäßig alle 6 Stunden nur die neuen an ein kleines
Änderungsprotokoll neben der Datenbank an (eine kurze Zeile je Wert); die Datenbank selbst übernimmt
das Protokoll selten – nach 30 Tagen, beim nächsten Start und vor einem Export –, denn jedes Schreiben
in die Datenbank schreibt ganze 4-KB-Seiten für wenige Bytes neu. In einer Simulation mit 100
Batteriegeräten sind das etwa 4 KB pro Stunde, mit 1.5.10 waren es 53 KB. Auf der Einstellungsseite
(*Datenbank*) lässt sich 1, 5, 10, 30 oder 60 Minuten oder 3, 6 oder 12 Stunden wählen. Bei einem
Stromausfall gehen die Spannungswerte von höchstens einem Abstand verloren, sonst nichts: Eine Zeile
des Protokolls, die ein Stromausfall abgeschnitten hat, wird für sich allein verworfen.
Batteriewechsel, Ihre Eingaben und die Einstellungen werden immer sofort geschrieben. Ein Bericht,
der nur dieselben Werte wiederholt, schreibt nichts, und ebenso wenig ein kurzer Sprung der Spannung
um 0,1 V, der gleich wieder zurückgeht (oben, *Was aufgezeichnet wird*).

Das Verschieben ist sicher: Die Schreiber halten an (neue Werte warten im Arbeitsspeicher), die
ausstehenden Zeilen werden geschrieben, mit `VACUUM INTO` entsteht eine konsistente Kopie, die
Kopie wird geprüft (`integrity_check`, die Zeilenzahl jeder Tabelle), die Einstellung wird
umgeschaltet, das Addon öffnet die neue Datei, und die alte Datei wird nach Ihrer Wahl behalten
oder entfernt. Schlägt ein Schritt fehl, ändert sich nichts. Wird ein Stick mit der Datenbank
abgezogen, sammelt das Addon die neuen Werte im Arbeitsspeicher (bis zu 20.000 Zeilen), sagt das
auf seiner Seite und im Journal und macht weiter, sobald der Stick zurück ist – es beginnt nie von
sich aus anderswo eine neue Datenbank.

Die Einstellungen sind `storage`, `write_interval` (Minuten) und `backup_copy_days` in
`/usr/local/addons/battery/etc/battery.json`
(`{"storage": {"location": "usb:<label>", "folder": "battery"}, "write_interval": 360}`; ein Stick ohne
Namen steht dort als `usb-uuid:<uuid>` oder `usb-path:/media/usb<N>`). Kann das System Namen oder UUID eines
Sticks nicht lesen (piVCCU, bei manchen Sticks), erkennt das Addon seinen Stick an der Datenbank im gewählten Ordner darauf; die Einzelheiten stehen in
[docs/storage.md](docs/storage.md).

**Der Stick ist plötzlich „nicht vorhanden“ (piVCCU):** Die Meldung nennt, was das System statt des Sticks
eingebunden hat, und „nothing is mounted at /media/usb<N>“ heißt: Das System bindet den Stick nicht mehr ein.
Auf piVCCU mit einem Debian 13 (Trixie) als Host ist das der Normalfall nach etwa zehn Tagen: piVCCU legt die
Einhängepunkte der CCU in `/tmp` des Hosts an, und Debian 13 räumt in `/tmp` auf, was zehn Tage nicht benutzt
wurde; damit verschwindet der Stick aus der CCU. Bemerkbar wird das spätestens beim nächsten Update des Addons.
Abhilfe auf dem Raspberry Pi (dem Host, nicht in der CCU), danach piVCCU einmal neu starten:

```sh
echo 'x /tmp/pivccu-*' | sudo tee /etc/tmpfiles.d/pivccu.conf
sudo systemctl restart pivccu
```

### Deinstallation

Entfernt das Programm und behält `/usr/local/addons/battery/etc` (die Einstellungen), `var`
(die Datenbank) und `backup` (ihre Kopie) für eine Neuinstallation. Entfernen Sie dieses Verzeichnis von Hand, um die Daten
loszuwerden.

## Auf einer CCU3 oder OpenCCU

Dasselbe Paket lässt sich als klassisches Addon installieren (*Einstellungen → Systemsteuerung →
Zusatzsoftware*, oder `/bin/install_addon` auf OpenCCU). Es gibt ein Paket je Architektur: `armv7l`
für die CCU3, `aarch64` für OpenCCU auf einem Raspberry Pi 3, 4 oder 5, `x86_64` für die OVA und
Intel-Rechner – welches, sagt `uname -m`. Ein Paket für eine andere Architektur weist die
Installation ab (OpenCCU meldet *Error (13)*), und die installierte Version läuft unverändert
weiter; der Update-Hinweis der Zusatzsoftware-Seite führt direkt zum passenden Paket. Dort zeichnet der Dienst direkt von den
Schnittstellenprozessen auf – er meldet sich per XML-RPC auf dem Loopback (Port 8292) für ihre
Ereignisse an, liest die Geräteliste und alle Viertelstunde den Kanal 0 der Homematic-IP-Geräte
aus dem Cache des Prozesses – und nimmt Namen und Räume aus der ReGaHSS; der *Einstellungen*-Knopf
des Addons in der WebUI öffnet die Einstellungsseite (Dienst, Protokoll, Datenbank,
Benachrichtigungen, Version), deren Knopf *Batterie öffnen* die Anwendung mit der Sitzung der WebUI
öffnet. Nach außen spricht nur der Webserver. Einstellungen und Datenbank liegen in
`/usr/local/addons/battery/etc` und `var`; eine geprüfte Kopie der Datenbank, höchstens einen Tag
(oder, nach Wahl, eine Woche) alt, legt das Addon in `backup/` ab, und das Backup der CCU nimmt sie mit – auch wenn die Datenbank
auf einem USB-Stick liegt. *Deinstallieren* behält sie, wie oben.
Getestet auf OpenCCU 3.89 (x86_64) und auf einer CCU3 mit der Firmware 3.89.11 von eQ-3 (`armv7l`),
dort bisher ohne angelernte Batteriegeräte – Rückmeldungen sind willkommen.

## Entwicklung

```sh
go test -race ./...                      # Speicher, Aufzeichnung, Erkennung, Wechsel, Statistik, API, Paketdateien
python3 data/check.py                    # die Batterietabelle
(cd ui && npm ci && npm run check && npm test && npm run build)   # die Anwendung und die Einstellungsseite
(cd ui && npx playwright test)           # die Geräteseite im Browser gegen die echte API (internal/e2eserver, nach dem Build)
VERSION=1.7.10 scripts/build.sh           # dist/battery-<arch>-<version>.tar.gz für aarch64, x86_64, armv7l
scripts/install-test.sh 1.7.10            # die Pakete in einem busybox-Container installiert (docker, x86_64)
```

Ein Release ist ein Tag `v<version>` auf `main`: [release.yml](.github/workflows/release.yml) prüft,
dass die Version im Manifest steht und das Changelog einen Abschnitt dafür hat, lässt die Prüfungen
laufen, baut die drei Pakete mit ihren `.sha256`-Dateien und legt das Release an (Titel = Tag, als
Latest). Die Release-Notizen sind `release-notes/<version>.md`, wenn es die Datei gibt, sonst der
Abschnitt des Changelogs.

Die Go-Seite nutzt `addonkit` (Sitzung, CSRF, Token, Manifest) und `litesource` (der Ereignisstrom
mit Wiederaufnahme, der Zustandsspeicher, die Metadaten-API) aus
[ccu-addon-kit](https://github.com/hobbyquaker/ccu-addon-kit); die Anwendung ist Svelte 5 auf
[occulite-ui](https://github.com/hobbyquaker/occulite-ui) mit [uPlot](https://github.com/leeoniya/uPlot)
für den Spannungsverlauf; die Einstellungsseite ist der Rahmen des Kits mit dem eigenen Tab des
Addons, von `ccu-addon-kit vendor` aus [addon/kit.json](addon/kit.json) ins Paket übernommen. Der
Dienst nimmt `-no-session-check` und `-token-file` für die Entwicklung gegen ein anderes System als
das, auf dem er läuft:

```sh
go run ./cmd/battery -addon-dir /tmp/battery -www ui/dist -system http://<system> -token-file ./token -no-session-check
```

## Lizenz

MIT; die Batterietabelle (`data/batteries.json` und ihr Schema) ist CC0-1.0.
