# The database and where it lives

The addon keeps everything in one SQLite file, `battery.db` (pure Go `modernc.org/sqlite`, WAL
mode, `synchronous=FULL`), and the readings of the last weeks in an append-only change log beside
it, `battery.db-delta`. This document is the design of the writes, the configurable location and
the move.

## Tables

| Table | Holds |
| --- | --- |
| `meta` | key/value: the per-device switches (`ignored/…`, `supply/…`), the notifier's state, `delta_applied` (the change log the database took in last) |
| `devices` | every tracked device: `interface`, `address` (the key), `model`, `firmware`, `power` (`battery`, `mains`, `external`, `fixed`, `unknown`), `voltage_dp` (`0/OPERATING_VOLTAGE`, `4/BATTERY_STATE`, for a self-built device e.g. `1/OPERATING_VOLTAGE` or `5/BATTERY_VOLTAGE`, or empty), `lowbat_dp` (`0/LOW_BAT`, `0/LOWBAT` or empty), `first_seen`, `last_seen`, `retired_at`, `profile_override` (JSON, phase 1) |
| `slots` | the device's battery slots (count, type, chemistry, rechargeable) - phase 1 fills them |
| `current` | the last values per device: voltage and its time, `voltage_status`, `low_bat` and since when, `unreach` and since when, `booted`, `last_report` |
| `samples` | the downsampled voltage series: `ts`, `voltage`, `low_bat`, `source` (`live`, `seed`, `import`) |
| `events` | the evidence trail: `LOW_BAT`/`LOWBAT` and `UNREACH` transitions, `BOOTED` - live reports only |
| `changes` | the battery changes (phase 1): kind, confidence, rule, status, evidence, batteries, note, source, `external_id` |

Times are Unix milliseconds. The schema version is `PRAGMA user_version`; `Open` applies the
migrations above it.

## Writes

Reports are applied to the in-memory current values at once and queued in RAM. At the **write
interval** (six hours by default) and at stop (SIGTERM) the queue is written - and only what is
new or changed:

- **device rows** (`devices`, `slots`, retirements) go into the database in one transaction - at
  the interval, and right after the recorder learnt the devices (a start, a device added or
  removed) - and only those that changed: a device learnt again with the same model, firmware, power and
  datapoints writes nothing (its `last_seen` at most once a day), its slots only when they differ.
  A second row of the same device waiting in RAM replaces the first;
- **the histories** (`samples`, `events`, the `current` rows) are **appended to the change log**,
  `battery.db-delta` beside the database: one line per row, about 60 to 120 bytes, one `write` and
  one `fsync` per interval. A device's current row waiting in RAM is replaced by its newer one.

The database takes the change log in - one transaction for all its rows, then the log is removed -
only when the log is **30 days** old or holds **2 MiB**, at the **next start**, and before a move,
an export of the readings (`GET export.json`), an import (`POST samples:bulk`) and a detection run
(`POST detect`). Between those the store answers every read from the database and the log's rows in
RAM together, so every page and API sees all readings.

**Why.** SQLite rewrites a whole 4 KiB page for a row of some 30 bytes, and every device's samples
sit on pages of their own: a daily row of each of 100 devices costs 100 pages in the WAL and again
at the checkpoint, whatever the interval. The change log costs the rows' own bytes; the intake costs
about a page per device (more where a page splits), however many rows it brings - so a rare one is
the cheap one.

**Crash safety.** The log's first line names it (a random id); every line carries the CRC-32 of
its payload. A power cut during an append leaves a line cut off; the next start reads up to the
last intact line and drops the rest - never the lines before it, never the database. An append
that fails is cut back to the last intact line (or, where that fails too, the log is taken into
the database at the next write instead of appended to). The intake records the log's id in
`meta.delta_applied` in the same transaction, committed with `synchronous=FULL` before the file is
removed; a log whose removal a power cut prevented is recognised at the next start and not taken in
twice. So a power cut loses at most the rows of one write interval, which were still in RAM.

**What is written at once** (`synchronous=FULL`, the RAM rows first - the device rows into the
database, the histories into the change log): everything a user or a script changes - a battery
change, an edit, an override, a detection's state (the detector's own candidates included), a
device's "do not monitor" switch, the supply detection, the notifier's state - and the settings
file (`etc/battery.json`, written atomically and only when its content changes). A battery change
is the addon's record and cannot be read back from the system; the readings that led to it are made
as safe as the change by the same step.

A failed write keeps the rows in RAM for the next try. The RAM queue is capped at 20,000 rows; beyond
it the oldest rows are dropped and counted (`dropped` in the health).

What reaches the queue at all is only what changed:

- a **sample** row when the voltage moved by 0.01 V or more since the device's last row (through
  the flap filter below), its low-battery flag changed, or 24 hours passed;
- a device's **current** row when one of its values changed or a sample was written. A report that
  repeats the values moves only the row's timestamps (`voltage_ts`, `last_report`), and a voltage
  the flap filter holds back is treated the same; those are kept in RAM (the pages show them at
  once) and written at most once a day and at stop - the system hands them back at the next
  start anyway;
- an **event** for a low-battery, unreachable or boot transition.

**The flap filter** (always on). The devices report their voltage in steps of 0.1 V, and a voltage
near a step flips between the two values with the load (a thermostat's motor) and the temperature
(day and night), for days while a pack drains past it. The history no longer records such short
flips:

- a change of **more than 0.1 V** from the last recorded value is recorded at once - a battery
  change, a pack giving out;
- a change of **at most 0.1 V** is recorded only once it held: every report for **12 hours** stayed
  on the same side of the recorded value, and at least two reports came. It is then recorded at the
  time it first came, so the chart shows it where it happened. A report back at the recorded value
  before ends the wait and leaves nothing; a report on the other side starts a new wait;
- a **low-battery** transition is recorded at once, with the voltage it came with;
- the **daily row** keeps the recorded value while a change waits;
- after a restart the filter compares with the last recorded row.

Half a day leaves out the motor's dips and the night's, and a falling pack's next step is still
recorded within a day of the time it is reached for good (with the time it came). Only the history
is filtered: the current values, the change detection (it sees every report live), the low-battery
warnings and the device's own status see every report as it comes. History recorded before is left
as it is.

**The write interval** is the user's choice on the settings page (*Database* tab), the key
`write_interval` (minutes) of `etc/battery.json`: 1, 5, 10, 30 or 60 minutes, 3, 6 (the default)
or 12 hours. `PUT api/v1/storage/interval {"minutes": 360}` sets it (an administrator's session)
and takes effect at once (the queue is written first); `GET api/v1/storage` answers it as the
health's `interval_minutes`, with `interval_choices` and `interval_default`. The daemon's `-flush`
flag overrides it (`interval_fixed` in the health). A setting saved before 1.6.0 stays as it was.
At a power cut the voltage readings of at most one interval are lost; the system's current values
come back at the next start. The health also answers `pending` (rows in RAM), `delta_rows` and
`delta_bytes` (the change log), `last_merge` and `merges` (the intakes of this run).

**Measured** with the recorder test `TestWriteLoadMeasure` (bytes handed to `write`/`pwrite`, from
`/proc/self/io`; 100 battery devices - 30 HmIP thermostats every 3 minutes, 50 other HmIP devices
every 20 minutes, 20 BidCos thermostats every 3 minutes, the voltage flipping by 0.1 V in 3 % of
the reports - on a database grown to 9.7 MB, 60 days after a day of warm-up; the database's WAL and
its checkpoints, the change log, the `-shm`):

| | writes/h | written/h |
| --- | --- | --- |
| 1.5.10: rows into the database, 30 minutes | 2 | 52.6 KB |
| 1.5.10 with a 6-hour interval | 0.17 | 38.3 KB |
| 1.6.0: the change log, 6 hours (the default) | 0.17 | 4.3 KB |
| 1.6.0: the change log, 30 minutes | 1.6 | 4.4 KB |

Of the 4.3 KB/h about 1 KB is the change log's appends and the rest the two intakes of the 60 days
with their checkpoints. These are the bytes handed to the kernel; a file system writes whole 4 KiB
blocks and its own journal, so each small append costs about two blocks on the card - about 1 KB/h
at 6 hours, but some 16 KB/h at 30 minutes and megabytes a day at 1 minute. The interval decides
how much a power cut loses, and below an hour the bytes as well. (Measured
under `strace` before 1.3.0, 24 hours: 308 KB/h with every report's current row and a 10-minute
interval.)

Where the addon keeps its own copy for the firmware's backup (below), a renewed copy of the
database is a full write of the file - 9.7 MB here; from 1.6.0 it is renewed only when the database
changed, and the readings in between come with the change log's small copy.

The WAL is checkpointed into the file by SQLite every 1,000 pages and when the daemon stops; the WAL
file keeps its size and is reused.

## The location

The setting is the `storage` object of `/usr/local/addons/battery/etc/battery.json`:

```json
{"storage": {"location": "userfs"}}
{"storage": {"location": "usb:STICK", "folder": "battery"}}
{"storage": {"location": "usb-uuid:1A2B-3C4D", "folder": "battery"}}
```

A location is stored as an id and a folder - the way the system's own location picker stores a
choice, so a stick that comes back at another mount point is still found. A stick is named by what
identifies it best: its label, without a label its filesystem's UUID, and only where the system
tells neither, its mount point:

| id | Where | In the system's backups |
| --- | --- | --- |
| `userfs` (the default) | `/usr/local/addons/battery/var/battery.db` | as its snapshot (below) |
| `usb:<label>` | `<mount>/<folder>/battery.db` on the stick whose filesystem label is `<label>`, wherever the system mounted it (`/media/usb1`…`8`); `folder` defaults to `battery`, up to four levels of letters, digits, `. _ -` | as its snapshot (below) |
| `usb-uuid:<uuid>` | the same, on the stick without a label whose filesystem has that UUID (a FAT volume id such as `1A2B-3C4D`). A stick that gets a label later is still found by its UUID | as its snapshot (below) |
| `usb-path:/media/usb<N>` | the same, on whatever stick is mounted at that mount point - for a system that tells neither label nor UUID (a container without udev's `/dev/disk` whose `blkid` cannot read the device). Weaker than a name: see below | as its snapshot (below) |
| `share:<name>` | refused | SQLite's locking is not reliable on NFS and SMB; the system keeps its own database off them for the same reason |

The addon learns the sticks from `/proc/mounts` (a mount at `/media/usb0`…`9`; a CCU3, OpenCCU and
openccu-lite mount at `usb1`…`8`), and their labels and UUIDs from udev's `/dev/disk/by-label` and
`/dev/disk/by-uuid`. Where udev does not know a device it asks `blkid <device>`; a stick neither
can name is still offered, by its mount point. Every mounted stick can be chosen, with or without
a label (until 1.3.0 a stick without one could not, and on a system without `/dev/disk/by-label`
that was every stick). A stick known only by its mount point gets one extra rule, because any stick
plugged in there would pass for it: when the database file is missing on it, the addon takes it for
another stick, begins no database there and waits - the store is unavailable as for a stick that is
away - until the stick with the database is back.

A stick named by its label or UUID whose label and UUID the system cannot read at the moment
(a container without udev, where `blkid` cannot read every stick, or a sleeping stick
does not answer in time) is still found: a mounted stick that tells neither label nor UUID is
taken for the location's stick when the location's folder on it holds the addon's database -
`battery.db` or its change log `battery.db-delta`. The journal names the mount and the reason once,
the health carries the mount point as `by_content`, and the settings page says that the stick was
recognised by its database. No database is ever begun on such a stick, and when two such sticks
both hold one, the addon refuses with an error that names both mount points rather than guess.
`blkid` gets 10 s per device; a device it could not read is asked again after a minute, not at
every retry. The manifest declares the group
`usbstorage` and the path `/media`, which is what a confined addon needs to write a stick (the
handbook, chapter 11); without them the sticks are read-only to the addon and the check says so.

A target is validated before anything happens: the directory exists or can be made, it is
writable (a probe file), it is not on tmpfs, ramfs, a network or a pseudo filesystem, it is not
mounted read-only, and it has room for twice the file plus 16 MiB.

## In the system's backups

The system's backup is a tar of `/usr/local` that skips directories tagged `.nobackup`: a database
on a stick is never in it, and a live file on the user partition can be copied while the daemon
writes. So the backup takes a **snapshot** instead, in `/usr/local/addons/battery/backup/battery.db`
(ccu-addon-kit's `addonkit/backup`):

- **openccu-lite from 1.3.0-beta.0:** the manifest's `backup` block names `bin/backup-snapshot` as
  the hook. Before every backup the system runs it as the addon's user: a process of its own asks
  the daemon on the loopback (`POST http://127.0.0.1:8291/internal/persist`, outside the proxied
  `/addons/battery/`, so lighttpd never forwards it) to append its RAM rows to the change log,
  copies the change log to `backup/battery.db-delta` (a temporary file, fsync, rename), then writes
  `VACUUM INTO backup/battery.db.tmp` (one read transaction, consistent while the daemon writes),
  checks the copy with `PRAGMA integrity_check` and renames it into place. The log first: a log the
  database takes in between is named in the copy's `meta.delta_applied` and skipped when it comes
  back, so the pair is consistent either way. A daemon that does not answer only costs the RAM rows
  (the hook's line says so). The database is not rewritten for the backup. The tar takes both
  files, the system empties `backup/` afterwards. The Backup page can switch it off for this addon
  (`size_hint_mb` 20: on by default).
- **Everywhere else** (a CCU3, OpenCCU, an older openccu-lite, or one whose stored manifest predates
  the block - an addon installed on 1.2.x until it is updated): the daemon keeps the same pair
  itself for the firmware's backup and renews, checked hourly, **only what changed**: the change
  log's copy when the log changed and its copy is older than the copy age; the database's copy
  (a full copy of the file, the largest single write of the addon on these systems) only when the
  database itself changed - a battery change, an edit, a device row, the log taken in - and its
  copy is that old, or the log's copy is renewed at the same time (so an intake in between leaves
  no gap), or there is none of the addon's own. When nothing changed nothing is written, however
  old the copy. The copy age is the user's choice: 1 day (the default) or 7, the key
  `backup_copy_days` of `etc/battery.json`, set on the settings page or with
  `PUT api/v1/storage/backup-copy {"days": 7}` (an administrator's session; refused with 409 where
  the system runs the hook).
- **Which of the two** the daemon learns from the system: `bin/backup-restore`, the manifest's
  `restore`, runs before every start of the unit exactly when the system knows the block, and leaves
  the start's `INVOCATION_ID` in `var/`; the daemon started by the same start finds it.
- **`var/` is tagged `.nobackup`** while a snapshot covers the database: always where the system
  runs the hook (switched off on the Backup page, the database is then in no backup - the user's
  choice), elsewhere after the daemon's first snapshot. A snapshot that fails removes the tag, so the
  backup then takes the live file as it lies; the hook exits 1 and the Backup page names it.
- **After a restore** the snapshot is back in `backup/`, `var/` is not. `backup-restore` (and the
  daemon's start, where nothing runs it) copies it to the configured location unless the file there
  is newer (its `-wal` and its change log count), removing the old `-wal` and `-shm`, and puts the
  change log's copy beside it (a change log of the replaced database is removed); the start takes
  the log in; a stick that is not plugged in
  gets it on the user partition, the setting follows, and the settings page shows a notice for two
  weeks. A marker in `var/` names the snapshot the system wrote last, so a restart during a backup
  never takes it for a restored one. On openccu-lite `backup/` is emptied afterwards; elsewhere it
  stays as the daily copy.
- By hand: `rc.d backup-prepare` and `rc.d backup-restore`.

`GET api/v1/storage` answers `backup: {mode: "system" | "daily", last?, error?, notice?, copy_days?}`; the
settings page says which.

## The move

`POST api/v1/storage/move {location, folder?, keep_old}` (an administrator's session, the kit's
CSRF header):

1. validate the target; refuse a target that is the current location or already holds a
   `battery.db`;
2. pause the writers - reports go on into the RAM queue - and take the change log and the rows in
   RAM into the current file, so the copy holds everything;
3. `VACUUM INTO <target>/battery.db.moving`: a consistent, compacted copy made by SQLite itself;
4. verify the copy: `PRAGMA integrity_check` is `ok`, and every table's row count equals the
   source's;
5. rename the copy to `battery.db` (atomic within the target filesystem), then write the setting
   atomically (temporary file, fsync, rename) - **the switch point**;
6. close the old file, open the new one; if that fails, write the old setting back, remove the
   copy, reopen the old file, and report the error;
7. remove the old file (and its `-wal`/`-shm`/`-delta`) when `keep_old` is false - only now, after
   the new one is open;
8. resume the writers; the queue lands in the new file's change log.

Any failure before step 5 leaves everything exactly as it was (the temporary copy is removed).
`POST api/v1/storage/check` runs step 1 alone, for the page's *Check* button. The page asks before
the move through the kit's dialog (never `window.confirm`), with *Keep the old file* as a choice.

## When the location disappears

**When the error says "nothing is mounted at /media/usb<N>"**: the system does not mount the stick any
more - it was pulled, or its mount is gone. A "not present" error names what the system has mounted at
`/media/usb<N>` instead (a stick with another label or UUID, or one whose label and UUID cannot be read), and
the journal has it once per change. A known case is **piVCCU on a host with Debian 13 (trixie)**: piVCCU
keeps the container's mount points (`/tmp/pivccu-media`, bound as the CCU's `/media`) and its `/var`
(`/tmp/pivccu-var`) in the host's `/tmp`, and Debian 13 cleans `/tmp` (`systemd-tmpfiles`, entries unused for
10 days). On the host the stick's mount point is an empty directory nobody uses, so about ten days after
piVCCU's start it is removed, and with it the stick's mount inside the CCU. The running addon goes on through
its open file until its next write finds the path gone (*degraded*, below); after a restart - an update - it
finds no stick. Exclude piVCCU's directories from the cleanup on the host and restart piVCCU once:

```sh
echo 'x /tmp/pivccu-*' | sudo tee /etc/tmpfiles.d/pivccu.conf
sudo systemctl restart pivccu
```

A stick with the database is pulled, or a user deletes the file:

- the next write finds the path gone (the file is stat'ed before every write, because an unlinked
  file still accepts writes through the open handle and nothing of that would ever be read again)
  and fails; the store is **degraded**: the queue is kept, the health says why, the page shows a
  banner, the journal has one line;
- at the next start, a location that is not present (no stick with that label or UUID and none
  that tells neither but holds the database, nothing
  mounted at that mount point, or - for a stick known by its mount point - a stick without the
  database) leaves the store
  **unavailable**: reports are queued in RAM, the page says so, and every 30 s the addon looks
  again; when the stick is back the file is opened and the queue written;
- the addon **never** creates a fresh database at another location on its own. A file missing at a
  location that *is* present is created (that is the explicit setting), with a line in the journal -
  except on a stick known only by its mount point, as said above.

## Not in phase 0

Moving while the store is degraded or unavailable (the move needs the source); a `VACUUM INTO`
download of the file; an export. The phase 1 API (`docs/api.md`) adds them.
