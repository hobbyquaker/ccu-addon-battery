# ccu-addon-battery

[:de: Deutsche README](README.md)

Battery change detection and statistics for Homematic devices: an addon for
[openccu-lite](https://github.com/openccu-lite/openccu-lite), the classic CCU3, OpenCCU and piVCCU. It
records the battery voltage and the low-battery flag of every device, detects battery changes from
them, lets you say which batteries went in, and turns the record into how long batteries last, which
devices eat batteries, which batteries do best, what is due soon and what to buy.

**Status: 1.7.10** ([changelog](CHANGELOG.md); the packages are on the [releases
page](https://github.com/hobbyquaker/ccu-addon-battery/releases)). Tested on openccu-lite with real
devices and on OpenCCU; feedback from piVCCU comes from the Homematic forum, on the CCU3 firmware so
far without paired battery devices - feedback is welcome.

## The pages

The app opens at `/addons/battery/` (on openccu-lite inside the system's shell, with its theme
and language):

- **Devices:** every battery device with its picture, status, batteries, voltage, how long its
  batteries lasted so far (mean, shortest, longest, the number of lives - sortable, shortest
  first, to find the battery-hungry devices) and how long the current ones have been in. A device
  opens its detail: the voltage curve over the whole record with the changes marked and the
  low-battery phases as bands, and its changes, each editable. *Changed…* records a change.
- **Inbox:** what the detector found, waiting for your answer - yes (with the batteries that went
  in), another day, or no; already while the voltage is still being checked. Below it, every
  recorded change.
- **Batteries:** every battery ever recorded (vendor, product line, size): how many went in, in
  which devices and models, how long they lasted, what they cost per battery and per year - and,
  since a battery's life depends on the device, the life per device model behind each row, plus a
  comparison within one model or size.
- **Shopping:** which devices are low now or due within a horizon you choose, what they need per
  battery type against the stock you keep at home, and what to buy - copyable as a list; per size,
  which batteries are in stock, which the change dialog then suggests. The
  forecast behind it is in the Devices table's *Due* column: the expected life is the median of
  the device's own lives, with fewer than two the median of its model here, else the battery
  table's figure; due is the last change plus that minus a fortnight, pulled forward when the
  voltage trend of the last weeks - of the current batteries only - reaches the low level earlier. A trend needs at least three
  different voltages: a single 0.1 V step is none yet.
- **Statistics:** the last twelve months in numbers, the devices with the shortest lives, the life
  per model and per size, and the exports.

The **settings page** is separate (on openccu-lite under *Addons → Battery → Settings*, on a CCU the
addon's *Einstellungen* button): where the database lives, the notifications and, on a CCU, the
service, its log and the version. Service control and the log are the system's own pages on
openccu-lite.

**Notifications:** over [ntfy](https://ntfy.sh) or a webhook of yours, the addon tells you when a
device reports a low battery or its voltage reaches the low level, a change is due or due soon, or a detected change waits in the
inbox - each once, and again only after a week; that a change is due or due soon is the same
notice while the device keeps its batteries, even when the forecast's date moves. The system itself offers an addon no channel
yet; once it does, it becomes a third one here.

## A walk through the pages

Pictures of every page of the addon, inside openccu-lite's shell (version `0.0.0-prod.4` on
openccu-lite `1.0.0-rc.3`; the UI is German here, the app also speaks English). They show a real
system: 67 battery devices, 149 battery changes taken over from a list of its own and an older
measurement archive; the recording itself has been running there for one day only. Names, rooms,
serial numbers and SGTINs are changed. Every picture comes in the light and the dark theme; your
browser shows the one that matches its setting.

### Devices (Geräte)

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/01-geraete-dunkel.png"><img alt="Devices" src="docs/screenshots/01-geraete.png"></picture>

Every battery device with its picture, status (unreachable, low battery - reported by the device
or by its voltage, see [When a battery counts as low](#when-a-battery-counts-as-low) -, OK), the batteries from
the battery table, the last voltage, how long its batteries lasted so far, how long the current
ones have been in, when the next change is due and when it last reported. Every column sorts and
filters; the box at the top adds the mains- and bus-powered devices. Two more boxes hide devices:
the ones that are unreachable right now and - on a CCU3, OpenCCU and piVCCU - the ones whose
service messages are switched off in the CCU (*Settings → Devices*, the *Service messages*
checkbox; openccu-lite has no such switch per device). With no box ticked the list shows every
device; the browser remembers the choice. *Gewechselt …* (Changed…) records a change straight from
the list. *Nicht überwachen* (Do not monitor) takes a device out of the list, the forecast, the
shopping list and the notifications - a push-button that turns out to be mains-powered, say; its
readings are still recorded, and *Ignorierte anzeigen* (Show ignored) brings it back (*Wieder
überwachen*, Monitor again).

### A device

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/02-geraet-dunkel.png"><img alt="A device" src="docs/screenshots/02-geraet.png"></picture>

A click on the name opens the device: batteries, voltage, the fresh and empty thresholds (with
where the empty one comes from: set on the device, from the battery table or your own setting, see
[When a battery counts as low](#when-a-battery-counts-as-low)), the battery lives and the voltage curve over the whole record, with the changes as marks and the
low-battery phases as bands. A model that runs on batteries or on a power supply unit (the
HmIP-MP3P sounder, say) offers *Stromversorgung: Automatisch / Batterien / Netzteil* (power supply:
automatic / batteries / power supply unit) here; on a power supply there is no forecast and no
change detection. *Automatic* (the default) tells it by the voltage: 4.9 V or more - above what the
cells give - or the voltage status OVERFLOW, held for an hour, is the power supply unit, and the
page says it was detected automatically; back in the cells' range for an hour it is batteries
again. A single outlier changes nothing. *Batterien bearbeiten…* (edit batteries) sets what the
battery table says or does not know: the power supply, the battery slots (count and type per
slot), the battery kind, rechargeables and *outdoors* - for *this device only* or for *all
devices of the model*. A device's values come before its model's, the model's before the table's;
beside every value the page says where it comes from (the battery table, an own value for all
devices of the model, this device's own value), and *Eigene Werte* (own values) resets each level
on its own. So a model missing from the table (a self-built HB device, say) gets its batteries
too. A device in eQ-3's table stand (HmIP-DS55) takes one click, *Im Tischaufsteller (2× AA)* (in
the table stand): the stand feeds the device from its own two AA cells instead of the device's
AAA cells, and the table counts with the doubled battery life eQ-3 states. It is offered for the
55 mm devices eQ-3 names the stand for (wall-mount remotes, wall thermostats, temperature sensors,
the rotary button, the motion detector for 55 mm frames and Homematic's 55 mm buttons and
displays); the page then says *Tischaufsteller* (table stand) beside the batteries. *Do not monitor* is here as well. Below it every recorded change of the device, each editable and
deletable; here the imported ones, their origin in the note.

### Recording a change

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/03-wechsel-dunkel.png"><img alt="Recording a change" src="docs/screenshots/03-wechsel.png"></picture>

*Gewechselt …* asks when, and per battery slot what went in: vendor and product line (suggested
from the ones entered before), the price per battery (suggested: the last one paid) and whether
they are rechargeable. The size comes from the battery table. When *Einkauf* (Shopping) names the
batteries in stock for that size, their vendor, product line and price are already in the slot
("suggested from your stock"); every field can be overwritten.

### Inbox (Eingang)

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/04-eingang-dunkel.png"><img alt="Inbox" src="docs/screenshots/04-eingang.png"></picture>

What the detector takes for a battery change waits here for your answer: yes (with the batteries
that went in), on another day, or no - already while the detection is still being checked. On
the system shown nothing is waiting. Below it every
recorded change of every device.

### Batteries (Batterien)

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/05-batterien-dunkel.png"><img alt="Batteries" src="docs/screenshots/05-batterien.png"></picture>

Every battery ever entered, by vendor, product line and size: how many went in, in how many
changes and devices, in which models, how long they lasted and what they cost per battery and
per year.

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/06-batterien-modelle-dunkel.png"><img alt="Battery life per device model" src="docs/screenshots/06-batterien-modelle.png"></picture>

How long a battery lasts depends on the device: *Je Modell* (per model) splits it by device model.

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/07-batterien-vergleich-dunkel.png"><img alt="Comparing batteries" src="docs/screenshots/07-batterien-vergleich.png"></picture>

So batteries compare fairly only within one model or one size: here the batteries that were in
the HM-CC-RT-DN radiator thermostats, sorted by life, with their cost per year. The number in
brackets is how many lives the value rests on.

### Shopping (Einkauf)

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/08-einkauf-dunkel.png"><img alt="Shopping" src="docs/screenshots/08-einkauf.png"></picture>

Which devices report low now or fall due in the chosen period, what they need per battery size,
set against the stock at home, and what to buy - copyable as a list. Below it the devices that
are due.

**Batteries in stock (Batterien im Vorrat):** for every battery size your devices take you can
enter which batteries you have at home now - how many, vendor, product line and price per
battery, all optional. The count is the stock the shopping list takes off; it stands here for
every size, also when no device of that size is due and the shopping list does not show it.
**Every recorded battery change takes its batteries off the stock:** one entered with
*Gewechselt …* (Changed…) and a detection confirmed in the inbox, count times size per slot
(without batteries entered, those the device takes by the battery table or your own setting).
Deleting the change, rejecting it or setting it back to open gives them back; changing its size
or count moves the deduction. The stock never goes below 0: with fewer in stock than a change
needs only those are taken (and only those come back on a delete). An unknown size (fixed cells,
a pack) takes nothing, nor do imported changes (by a script or CSV) and changes recorded before
version 1.7.5. The *Gewechselt …* (Changed…) dialog suggests exactly these for every slot of that size;
without an entry it keeps the usual suggestions (vendor and product line from what was entered
before, the price last paid). After the next purchase just enter the new batteries over them,
*Leeren* (Clear) empties the row. There is one entry per size, no list of purchases; the count
can be changed in the shopping list as well (column *Vorrat*, In stock). The entries live in the
addon's settings (`etc/battery.json`) and so are in every backup of the system.

### Statistics (Statistik)

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/09-statistik-dunkel.png"><img alt="Statistics" src="docs/screenshots/09-statistik.png"></picture>

The last twelve months in numbers, the devices with the shortest battery lives (the battery
eaters) and the life per model and per size: the bar runs from the shortest to the longest, the
mark is the median. Further down, out of the picture, the exports.

### Settings

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/10-einstellungen-datenbank-dunkel.png"><img alt="Settings: database" src="docs/screenshots/10-einstellungen-datenbank.png"></picture>

The settings page (on openccu-lite under *Zusatzsoftware → Batterie → Einstellungen*) shows where
the database lives and how it is doing, and moves it between the user partition and a USB stick
(in the system's backups either way, as a checked copy) - here it is on the stick.

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/11-einstellungen-benachrichtigungen-dunkel.png"><img alt="Settings: notifications" src="docs/screenshots/11-einstellungen-benachrichtigungen.png"></picture>

The notifications: the channel (ntfy or a webhook), what to report and the language of the
messages; a test message checks the channel. Without a channel nothing is sent.

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/12-einstellungen-info-dunkel.png"><img alt="Settings: info" src="docs/screenshots/12-einstellungen-info.png"></picture>

Info: the installed version, the system, and the check for a newer version, which goes to the
internet only when you click it.

## What it records

| Signal | Where | Devices |
| --- | --- | --- |
| `OPERATING_VOLTAGE`, `OPERATING_VOLTAGE_STATUS`, `LOW_BAT`, `BOOTED`, `UNREACH` | channel 0 | every Homematic IP device |
| `LOWBAT`, `UNREACH` | channel 0 | every BidCos radio device |
| `BATTERY_STATE` | the thermostat channel | HM-CC-RT-DN, HM-TC-IT-WM-W-EU |
| `OPERATING_VOLTAGE`, else `BATTERY_VOLTAGE` (in volts) | the first channel that carries it | self-built devices (HB-…) that do not report their voltage on channel 0 |

The interfaces recorded are `HmIP-RF` and `BidCos-RF`. BidCos-Wired (mains-powered devices) and
VirtualDevices (the system's groups) are left out entirely: the addon lists no devices there and does
not register for their events. A device is tracked when its descriptions carry one of the battery
datapoints. On a CCU3, OpenCCU or piVCCU the addon writes into its log (`/var/log/battery.log`) at its start
which interfaces it records. A radio process the system names in `/etc/config/InterfacesList.xml`
that does not answer yet is listed as *not answering yet*; the addon asks it again every 30 seconds
and learns its devices once it answers. At the start the
addon seeds the values from the system's state store and, for Homematic IP, from the radio
process's cache (no radio traffic); for a BidCos device whose low-battery flag is still unknown,
LOWBAT and UNREACH come from the BidCos process's cache (no radio traffic either, and "Last report"
stays as it was), since BidCos devices report the flag only when it changes. Samples are
downsampled: a row when the voltage moved by 0.01 V, when the low-battery flag changed, or once a
day. The history no longer records short 0.1 V flips: a change of at most 0.1 V goes in only once
it held for half a day (over two reports at least), at the time it first came; if the value flips
back before, nothing of it stays. Larger steps (a battery change, a pack giving out) and every
low-battery transition go in at once, and the current values, the change detection and the warnings
see every report as it comes. The low-battery and unreachable transitions and `BOOTED` are kept as evidence.

## Which batteries a device takes

[data/batteries.json](data/README.md) is a table of 464 Homematic models: the power source
(battery, rechargeable, mains, bus, …), the battery slots (count and type), the voltage datapoint,
the device's own low-battery threshold, and the sources every row stands on - for most battery
models eQ-3's own product pages and manuals; a model that neither the manufacturer nor a freely licensed table
names is shown as *unknown* instead of guessed. A model missing from the table that reports a voltage but
no low-battery flag counts as mains-powered (that is how Homematic IP actuators report). The data is CC0: take it for any project. The addon
embeds it, looks models up case-insensitively (and by their aliases), and lets you correct it
per model or per device (a remote in a desk stand, lithium or rechargeable cells): on the device
page under *Batterien bearbeiten…* (edit batteries), or through the API. Corrections to
the table are welcome as pull requests; `python3 data/check.py` checks it (CI runs it), and
[tools/](tools/README.md) has the scripts it was built with.

## When a battery counts as low

A device shows *Battery low* (and goes into the shopping list and the notifications) when either
of two things holds - the current values are compared, nothing has to be watched over time:

- **the device says so:** its own low-battery flag (`LOW_BAT`, `LOWBAT` on channel 0) is set. The
  device decides that by its own limit; self-built devices (HB-…) have the flag as well;
- **the voltage has reached the low level:** the last reported voltage is at or below the *low*
  level the device page shows (*Fresh / low*). That level is, in this order: a *low level* entered
  under *Batterien bearbeiten…* (*your own value*); otherwise the limit set on the device
  (*Low-Bat.-Schwelle* on its maintenance channel, `LOW_BAT_LIMIT`), which the addon reads from the
  device - when it is learned, once a day and after the device took a changed configuration (*set on
  the device*); otherwise, with batteries or a cell chemistry set under *Batterien bearbeiten…*, the
  number of cells times the level of their kind (*your own setting*); otherwise the
  model's default limit from the battery table, and where it has none, the number of cells times
  the level of their kind (1.1 V per alkaline cell, so 1.10 V for 1× AA and 2.20 V for 2× AA;
  *from the battery table*). The device page names the source after the value; the forecast and
  the shopping list use the same level. A self-built device whose firmware has a limit of its own
  that it does not offer as `LOW_BAT_LIMIT` gets that limit as its own *low level*, for itself or
  for every device of its type. So a device whose own flag has a limit that does not fit its
  cells, or that never raises it, is still found - also when it was at that voltage before the
  addon was installed. The device page then says that the low level is reached and the device
  itself reports no low battery.

A device that is unreachable shows that instead; one on a power supply unit is never low. A
voltage below half the low level is none a battery gives: some devices (self-built HB-Sec-RHS-3,
for one) report 0-0.5 V and *Battery low* while the battery is out and until their first status
message after it is back in. Such a value does not count as low - the device page says "no
battery measured", the status is *Unknown* - and it feeds neither the forecast nor the voltage
curve.

## Detecting a battery change

A device restart (`BOOTED`), a voltage jump to the fresh level, the low-battery flag clearing, or
a voltage that comes back above the one before after a value no battery gives makes a
*candidate*. Re-seating the same half-used cells looks the same for a while - their voltage
recovers once the load is off - so a candidate is checked for a day: when the voltage still holds
the fresh level then, the detection is confirmed, and so it is when, after a low-battery flag, a
restart or a time without a connection, it holds a full step above the old one and close to the
fresh level (some devices read new cells a little below it); otherwise it is logged as a boot. A restart after
which the voltage is no higher than before - a firmware update, a reset - is logged as a boot at
once. The candidate
is in the **inbox** already while it is being checked, marked "still being checked until …".
Nothing is booked on its own: you confirm a detection, reject it, or say it was another day - right
away or after the check. Your answer stands; the check no longer changes it. Devices that report only
a low-battery flag are detected when the flag clears after it stood for an hour at least - weak
cells report low while they transmit and take it back a minute later, which is no change; for
those, and for any other device,
*Changed…* records a change by hand. [docs/detection.md](docs/detection.md) has the rules.

## The batteries and what they cost

With every change you can say what went in, per slot: the vendor ("Varta"), the product line
("Power on Demand"), whether they are rechargeable, and the price of one battery. Vendor and
product line are suggested from what was recorded before, so one vendor is not written three
ways; the price is prefilled with the last one paid for that vendor and line. A *life* is the time
between two confirmed changes of a device; the statistics are built from the lives, the running
one counts in no average. The device pictures are the platform's own (the WebUI's catalogue,
which openccu-lite ships too).

## The API

Everything the page does goes through the addon's API at `/addons/battery/api/v1/`, behind the
system's login: devices with their battery profiles, pictures and lives, the changes (list,
record, confirm, edit, delete), bulk imports of past changes (JSON or CSV, with a dry run,
deduplicated and merged with what the detector found), voltage series, a detection run over
imported history, value suggestions, the last price, the statistics and exports.
[docs/api.md](docs/api.md) explains it with a curl recipe; [docs/openapi.json](docs/openapi.json)
specifies it.

## On openccu-lite

Install the addon from the catalogue (*Addons*), or the package from the releases page through the
Addons page. The addon runs
confined as its own user, reads the system's APIs with its own token (`rpc:read`, `meta:read`) and
serves its page at `/addons/battery/`, embedded in the system's shell with its theme and language;
its settings page is `/addons/battery-config/`. Updates come from the system's Addons page.

### Where the database lives

The database is one SQLite file, `battery.db`. By default it is in the addon's own directory on
the user partition, `/usr/local/addons/battery/var/`. It can be moved to a USB stick the system has
mounted (the settings page) - a stick without a label too: the addon knows a stick by its label,
without one by the UUID of its filesystem, and where the system tells neither (piVCCU), by where it
is mounted. Network shares are not offered: SQLite needs local file locking, which NFS and SMB do
not give.

**In the system's backups** the database is a checked copy, wherever it lives - the stick
included: before every backup the system runs the addon's snapshot (`VACUUM INTO` into
`/usr/local/addons/battery/backup/`, then `integrity_check` on the copy; openccu-lite from
1.3.0-beta.0), and the backup takes that copy instead of the live file, which could be torn while
the addon writes. The system's Backup page shows it under *Addon data in the backup* and can switch
it off for this addon; the database is then in no backup. After a restore the copy goes back where
the database lives, unless the file there is newer; a stick that is not plugged in then gets the
database on the user partition, and the settings page says so. On an older openccu-lite the addon
keeps a copy in the same place itself, renewed daily or - a choice on the settings page - weekly,
and only what changed: the copy of the database only when the database itself changed, otherwise
the small copy of its change log, and nothing when nothing changed.

**Writing to the SD card:** the addon writes as little as it can. It keeps new values in memory and,
every 6 hours by default, appends only the new ones to a small change log beside the database (one
short line per value); the database itself takes the log in rarely - after 30 days, at the next
start and before an export - because every write into the database rewrites whole 4 KB pages for a
few bytes. In a simulation of 100 battery devices this is about 4 KB an hour, against 53 KB with
1.5.10. The settings page (*Database*) offers 1, 5, 10, 30 or 60 minutes and 3, 6 or 12 hours. At a
power cut the voltage readings of at most one interval are lost, nothing else: a line of the log
that a power cut cut off is dropped on its own. Battery changes, your entries and the settings are
always written at once. A report that only repeats the same values writes nothing, and neither does
a short 0.1 V flip of the voltage that goes back (above, *What it records*).

The move is safe: the writers pause (new values wait in memory), the pending rows are written, a
consistent copy is made with `VACUUM INTO`, the copy is verified (`integrity_check`, the row count
of every table), the setting is switched, the addon reopens on the new file, and the old file is
kept or removed as you chose. If any step fails, nothing changes. When a stick with the database
is pulled, the addon keeps the new values in memory (up to 20,000 rows), says so on its page and in
the journal, and goes on where it was once the stick is back - it never starts a fresh database
somewhere else on its own.

The settings are `storage`, `write_interval` (minutes) and `backup_copy_days` in
`/usr/local/addons/battery/etc/battery.json`
(`{"storage": {"location": "usb:<label>", "folder": "battery"}, "write_interval": 360}`; a stick without a
label is `usb-uuid:<uuid>` or `usb-path:/media/usb<N>` there). Where the system cannot read a stick's label
or UUID (piVCCU, for some sticks), the addon recognises its stick by the database in the chosen folder on it; the details are in
[docs/storage.md](docs/storage.md).

**The stick is suddenly "not present" (piVCCU):** the message names what the system has mounted instead
of the stick, and "nothing is mounted at /media/usb<N>" means the system no longer mounts it. On piVCCU with a
Debian 13 (trixie) host this happens about ten days after piVCCU's start: piVCCU keeps the CCU's mount points
in the host's `/tmp`, and Debian 13 removes what in `/tmp` has not been used for ten days, taking the stick
out of the CCU. It shows at the latest at the addon's next update. The remedy, on the Raspberry Pi (the host,
not inside the CCU), then restart piVCCU once:

```sh
echo 'x /tmp/pivccu-*' | sudo tee /etc/tmpfiles.d/pivccu.conf
sudo systemctl restart pivccu
```

### Uninstall

Removes the program and keeps `/usr/local/addons/battery/etc` (the settings), `var` (the
database) and `backup` (its copy) for a reinstall. Remove that directory by hand to be rid of the data.

## On a CCU3 or OpenCCU

The same package installs as a classic addon (*Einstellungen → Systemsteuerung → Zusatzsoftware*,
or `/bin/install_addon` on OpenCCU). There is one package per architecture: `armv7l` for the CCU3,
`aarch64` for OpenCCU on a Raspberry Pi 3, 4 or 5, `x86_64` for the OVA and Intel machines -
`uname -m` says which. A package for another architecture is refused by the installation
(OpenCCU says *Error (13)*), and the installed version keeps running unchanged; the update hint on
the Zusatzsoftware page leads straight to the matching package. There the daemon records from the interface processes
themselves - it registers for their events over XML-RPC on the loopback (port 8292), lists the
devices and reads the Homematic IP channel 0 from the process's cache every quarter of an hour -
and takes the names and rooms from ReGaHSS; the WebUI's *Einstellungen* button of the addon opens
the settings page (service, log, database, notifications, version), whose *Open Battery* button
opens the app with the WebUI's session. Nothing but the web server faces the network. The
settings and the database live in `/usr/local/addons/battery/etc` and `var`; the addon keeps a
checked copy of the database at most a day (or, as chosen, a week) old in `backup/`, which the CCU's backup takes - also
when the database is on a USB stick. `Deinstallieren` keeps them, as above. Tested on OpenCCU 3.89 (x86_64) and on a CCU3 with eQ-3's
firmware 3.89.11 (`armv7l`), there so far without paired battery devices - feedback is welcome.

## Development

```sh
go test -race ./...                      # the store, the recorder, the detector, the changes, the statistics, the API, the package files
python3 data/check.py                    # the battery table
(cd ui && npm ci && npm run check && npm test && npm run build)   # the app and the settings page
(cd ui && npx playwright test)           # the device page in a browser against the real API (internal/e2eserver, after the build)
VERSION=1.7.10 scripts/build.sh           # dist/battery-<arch>-<version>.tar.gz for aarch64, x86_64, armv7l
scripts/install-test.sh 1.7.10            # the packages installed in a busybox container (docker, x86_64)
```

A release is a tag `v<version>` on `main`: [release.yml](.github/workflows/release.yml) checks that
the manifest has that version and the changelog a section for it, runs the checks, builds the three
packages with their `.sha256` files and makes the release (title = the tag, marked Latest). Its notes
are `release-notes/<version>.md` when that file exists, otherwise the changelog's section.

The Go side uses [ccu-addon-kit](https://github.com/hobbyquaker/ccu-addon-kit)'s `addonkit`
(session, CSRF, token, manifest) and `litesource` (the event stream with resume, the state store,
the metadata API); the web app is Svelte 5 on [occulite-ui](https://github.com/hobbyquaker/occulite-ui)
with [uPlot](https://github.com/leeoniya/uPlot) for the voltage curve; the settings page is the
kit's frame with the addon's own tab, vendored into the package by `ccu-addon-kit vendor` from
[addon/kit.json](addon/kit.json). The daemon takes `-no-session-check` and `-token-file` for
development against a system other than the one it runs on:

```sh
go run ./cmd/battery -addon-dir /tmp/battery -www ui/dist -system http://<system> -token-file ./token -no-session-check
```

## Licence

MIT; the battery table (`data/batteries.json` and its schema) is CC0-1.0.
