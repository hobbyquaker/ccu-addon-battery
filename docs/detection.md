# Detecting a battery change

The addon never books a change on its own. It watches every battery device's reports, and when
they look like fresh batteries it puts a **detection into the inbox** at once, marked as still
being checked; the user confirms it, rejects it, or gives another date - right away or after the
check. This page describes the rules (`internal/detect`).

## The signals

| Signal | Devices | Used for |
| --- | --- | --- |
| `OPERATING_VOLTAGE` (channel 0) | every Homematic IP device | the voltage rules |
| `BATTERY_STATE` (the thermostat channel) | HM-CC-RT-DN, HM-TC-IT-WM-W-EU | the voltage rules |
| `OPERATING_VOLTAGE`, else `BATTERY_VOLTAGE` (the first channel with it, a FLOAT in volts) | self-built devices (HB-…) without a voltage on channel 0 | the voltage rules |
| `BOOTED` (channel 0) | Homematic IP | rule A: true in the first report after a power-up, and in later reports for a while |
| `LOW_BAT` / `LOWBAT` (channel 0) | all, self-built devices (HB-…) included | rule C; the only signal of most BidCos sensors and remotes. The same key on another channel (several HB devices repeat it on a sensor or contact channel) is not used |
| `UNREACH` | all | an UNREACH gap that ended in the hour before a jump raises its confidence |

What a device takes (count, type, chemistry) comes from the battery table
([data/batteries.json](../data/README.md)), changed by a per-model or per-device override. The
table also gives the **levels** the voltage rules compare with: the pack's *fresh* level and the
*step* of a jump, both `count × per-cell` of the slot's chemistry (2× alkaline: fresh 2.96 V,
step 0.24 V; 2× NiMH: 2.66 V and 0.12 V; outdoor models get 0.1 V more step for the temperature
swing). Mains, bus and externally powered devices (`OPERATING_VOLTAGE_STATUS` `EXTERNAL`) and
devices with fixed cells are not watched.

The **low level** (the device page's *leer*, the forecast's trend target, the shopping list's
*low* state) comes, in this order, from:

| Source (`profile.low_source`) | Level |
| --- | --- |
| `user` | the user's own low level (*Leer-Schwelle* under *Batterien bearbeiten…*, per device or per model) |
| `device` | the `LOW_BAT_LIMIT` set on the device (the WebUI's *Low-Bat.-Schwelle*) |
| `override` | the user's own slots or chemistry (per device or per model): `count × per-cell` of them |
| `table` | the model's `LOW_BAT_LIMIT` default from the battery table, else `count × per-cell` |

The device's own setting wins over the level of the user's own batteries: those name the cells,
not the level at which the device reports them low (`profile.low_override` then carries the
cells' level beside it). A self-built device whose firmware has a limit of its own that the
interface does not tell (no `LOW_BAT_LIMIT` in its description, such as the HB-Sec-RHS-3) gets
that limit as an own low level.

The device's own value is read from its `MASTER` paramset - `<address>:0` on Homematic IP, the
device itself (`<address>`) on BidCos (HM-CC-RT-DN, HM-TC-IT-WM-W-EU, HM-Sec-SFA-SM) - with
`getParamset`, which both interface processes answer from their cache (nothing goes on air). It is
read for every battery device with a voltage when it is learned, once a day, and when the device's
`CONFIG_PENDING` goes from true to false (it took a new configuration, which is when a changed
limit reaches it). Only a value that changed is written to the database (a meta row), so a
restart knows it before the first read. A read that fails - the process does not answer, rfd has
not cached the device's `MASTER` - keeps the value known; a device without the parameter, or with
0 V set, takes the table's (or the level of the user's own batteries).

## Candidates

A **trigger** opens a candidate:

| Rule | Trigger |
| --- | --- |
| **A** | `BOOTED` goes from false to true |
| **B** | the voltage exceeds the highest value of the last 30 days by the step **and** reaches the fresh level |
| **C** | the low-battery flag goes from true to false after it stood for an hour at least |
| **D** | the first report after two days of silence is at the fresh level and half a step above the last one |
| **F** | after a reading no battery gives (see below), the voltage comes back at least half a step above the last real reading before it |
| **E** | the user (or a script) records the change: not a detection, booked as given |

Values the addon *read* rather than received (its start-up read, the system's sweep, entries
the system restored after a restart) never trigger. A second trigger while a candidate is open
attaches to it (its evidence lists both). Once a change is offered or recorded, triggers within
the next 24 h are ignored (the debounce).

## A reading no battery gives

A voltage below half the pack's low level (`batteries.NoBatteryShare`; half the fresh level where
that is lower or the low level unknown: 1.1 V for 2× AA, or a CR2477 with a low level of 2.2 V) is
no level of any cells: a device stops working long before. Some
devices report it while the battery is out or just back in - a self-built HB-Sec-RHS-3 says 0-0.5 V
with its low-battery flag until its first cyclic status message brings the new cell's voltage.
Such a reading

- triggers nothing, decides no candidate, is not the voltage before a trigger and not part of the
  30-day maximum; a low-battery flag that comes with it (in the same report, before or after it)
  is not taken as the cells' flag, so its clearing is no rule C;
- makes the next real reading a rule F trigger when that is half a step above the last real one
  before the dip: other cells went in. The same cells re-seated come back at their level and
  trigger nothing;
- is not *Battery low*: the device list's status is *Unknown*, the device page says "no battery
  measured" (`no_battery` on `GET devices`), and neither the voltage nor the device's flag makes
  the forecast's state `low` or sends the low notice;
- is stored as it came, but left out of the forecast's trend and the device page's chart (with
  the flag it came with).

A candidate of rule F is offered when the reading after the window holds the fresh level as
usual, **or** a full step above the voltage before the dip: a device may read new cells below the
table's fresh level (the HB-Sec-RHS-3 says 2.8-2.9 V for a new CR2477, the table 2.95 V), and
rule B alone, which needs the fresh level, never fired for it. Confidence medium (high with
`BOOTED` and a jump).

## Why a candidate is checked first

Re-seating the *same* half-used cells sets `BOOTED` and lifts their voltage for a while: on an
HmIP-WRC2 we measured 2.8 → 3.1 V, which meets rules A and B. A cell that recovered after the
load was taken off falls back over the next hours; fresh cells stay up. So a candidate waits for
a **confirmation window** (24 h by default, measured from its last trigger) and is decided by the
first voltage reading after it:

- **offered** (`pending`: the check passed) when that reading is still at the fresh level and at
  least half a step above the voltage before the trigger;
- **offered** as well when that reading is a full step above the voltage before the trigger and
  within two steps of the fresh level, and the cells were low before (the low-battery flag), or the
  device restarted (`BOOTED`), or it was unreachable or silent before the trigger: some devices read
  new cells below the table's fresh level (an HmIP-SWDM says 3.0 V right after the change and 2.8 V
  a day later for new AAA cells, the table 2.96 V). Re-seated half-used cells fall back to their
  level within the window, and low cells that recovered stay far below the fresh level, so neither
  passes;
- **discarded** otherwise, with the reason `boot` (`BOOTED` opened the candidate and no jump came)
  or `recovered`. The readings of a discarded candidate are dropped from the 30-day maximum, so the
  recovery does not hide a real change in the following weeks.

A candidate that `BOOTED` alone opened is not kept for the window when the voltage of that very
report is known and less than half a step above the reading before it: the device restarted with
the cells it had (a firmware update, a reset), and it is discarded as a `boot` once the status
report is through (ten seconds, so a low-battery flag clearing in the same report still counts as
a trigger of its own), at the next tick of the detector. The fields of one report may come in any
order: a voltage that arrived just before its `BOOTED` is taken as the reading after the trigger
and the one before it as the reading before. A value the addon read rather than received is never
taken for the reading after a trigger.

A low-battery flag that stood for less than an hour clears without a trigger: weak cells set it
under the load of a transmission and clear it a minute later, and for a device without a voltage
nothing would tell that from a change (a door contact did it twice within three days). A change
made within the hour of the flag is recorded by hand. A flag that the reading no battery gives
brought along does not count; the time of the cells' own flag before it does.

A low-battery flag that comes back during the window discards the candidate (`low-again`). A
device without a voltage (rule C alone) is offered when the window passed without the flag coming
back. A voltage device that sends no reading for a week after the trigger is offered anyway,
with low confidence and the reason `unconfirmed`. Discarded candidates stay in the database as
evidence (`status: discarded`); they leave the inbox.

A device that stops being watched because it is not battery-powered after all - the battery table
was corrected in an update, or an override now says mains, a bus or fixed cells - takes its open
detections along: its candidates and the detections still waiting in the inbox are discarded with
the reason `not-battery`. Accepted, rejected, manual and imported changes stay, as do its
readings.

## Answering while it is being checked

A candidate shows in the inbox from the moment it opens, marked *still being checked until* the
end of its window (`check_until` on the API: the last trigger plus the window; a voltage device is
decided by its first reading after that, so the mark can stay a little longer). The user can
answer it at once, like an offered detection: confirm it (with the batteries that went in, and
another date if it was another day) or reject it. **The answer is final:** the detector forgets
the candidate, and the reading after the window no longer turns a confirmed change into a boot or
a recovery, nor a rejected one into an offer. A confirmed candidate starts the debounce like any
change; a rejected one does not, as with a rejected offer. A candidate nobody answers is decided
as described above. The inbox notification is sent only for an offered (`pending`) detection,
never for a candidate still being checked.

## Confidence

| Confidence | When |
| --- | --- |
| high | rule A with a full step of a jump (or after a low-battery phase); rule B with an UNREACH gap in the hour before |
| medium | rule A with half a step; rule B; rule C confirmed by the voltage; rule F |
| low | rule D; rule C on a device without a voltage; `unconfirmed` |

Whatever the confidence, the detection waits in the inbox. A candidate still being checked has no
confidence yet; it gets one when the check offers it.

## The windows

Set in `/usr/local/addons/battery/etc/battery.json`, read at the start:

```json
{"detection": {"window_hours": 24, "expire_hours": 168, "merge_window_hours": 48}}
```

`window_hours` is the confirmation window. 24 h fits a device that reports once a day (most HmIP
sensors); a longer window decides later but rules out slower recoveries. `merge_window_hours` is
the window of the merge rules in [api.md](api.md). `GET api/v1/settings` answers the values in
force.

## Over imported history

`POST api/v1/detect` runs the same detector over the stored samples of a span (imported ones
included) and files what it offers as pending changes. Imported series rarely carry `BOOTED`, so
there rule B (the jump) and rule C do the work.
