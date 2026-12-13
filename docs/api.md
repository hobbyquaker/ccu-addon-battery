# The API

The addon serves its API under its own path, `/addons/battery/api/v1/`, behind the system's
session gate - the same gate as its page. [openapi.json](openapi.json) specifies every route
(served at `api/v1/openapi.json`); this page explains them and the rules behind them.

## Access

- **A browser** that shows the addon's page has the gate cookie already.
- **A script** logs in first and keeps the cookie:

```sh
SYS=http://<system>
curl -sc jar -H 'Content-Type: application/json' \
     -d '{"username":"admin","password":"…"}' $SYS/api/auth/v1/login
curl -sb jar $SYS/addons/battery/api/v1/devices
curl -sb jar -H 'X-CCU-Addon-Request: 1' -H 'Content-Type: text/csv' \
     --data-binary @changes.csv "$SYS/addons/battery/api/v1/changes:bulk?dry_run=true"
```

- **Every writing request** (POST, PUT, PATCH, DELETE) carries the header `X-CCU-Addon-Request`
  (any value): a page of another site cannot set it, so it cannot write in the user's name.
- **A program with an API token** (openccu-lite): make one under *System → Remote access → API
  tokens* with the scope `addon:battery` (listed under *Addons*) and send it as
  `Authorization: Bearer olt_…`, no login, no cookie. The token's `ips` restriction applies at the
  gate as for the system's API:

```sh
curl -s -H 'Authorization: Bearer olt_…' $SYS/addons/battery/api/v1/devices
```

- Reading and writing need a session of level `operate` or above, or a token with `addon:battery`
  (it counts as a user's session); moving the database needs an administrator's session or a token
  with Full access (`*`). On a classic CCU there are no API tokens: a script logs in to the WebUI.

**Times** are Unix milliseconds in every answer. Requests take milliseconds, an RFC 3339 string
(`2024-03-01T08:30:00+01:00`) or a date (`2024-03-01`, noon in the system's time zone). **Errors**
answer `{"error": "<code>", "message": "…"}`: 400 for a body that is not JSON for the route (unknown
fields are refused, so a typo does not pass silently), 404, 422 with a code (`invalid`,
`unknown-device`, `ambiguous-device`), 503 `unavailable` or `busy` (the database is being moved;
`Retry-After`).

## Devices and the battery table

| Route | Does |
| --- | --- |
| `GET devices` | every tracked device: interface, address, the name and rooms from the system, the model, the current voltage and flags, `profile` - power source, slots, the levels the detector uses, and where they came from (`table`, `override`, `guess` - the cell count from a voltage of 0.8-5.0 V -, `datapoints` - mains: the model is not in the table and reports a voltage but no low-battery flag -, `none`), `table_power` (the table row's power before the overrides), `low_source` - where `low` comes from: `user` (the user's own low level, an override's `low`), `device` (the `LOW_BAT_LIMIT` set on the device, read from its `MASTER` paramset), `override` (the user's own slots or chemistry) or `table` (the model's default in the battery table, or count × per-cell), see [detection.md](detection.md) - and `low_table` / `low_override` (the table's level / the level of the user's own slots or chemistry, when the device's own setting differs from it) and `auto: true` when the power was detected automatically (a `battery-or-dc` model such as the HmIP-MP3P whose `OPERATING_VOLTAGE` stayed at 4.9 V or more, above what its cells give, or whose `OPERATING_VOLTAGE_STATUS` stayed `OVERFLOW`, for an hour: `power` is then `external`; back in the cells' range for an hour it is `battery-or-dc` again; an override that names the power wins) -, `voltage_low: true` when the voltage is at or below `profile.low` (absent otherwise; the device counts as low when this or `low_bat` is true - the forecast's state `low`, the shopping list and the low notice follow both), `no_battery: true` when the voltage is one no battery gives - below half `profile.low`, the battery is out or just back in and not measured yet - (absent otherwise; then neither `voltage_low` nor `low_bat` makes the device low, see [detection.md](detection.md)), `ignored: true` for a device the user does not monitor (absent otherwise), `image` (the platform's picture of the model, `/config/img/devices/250/…`, as the WebUI's `DEVDB.tcl` names it; absent without one) and `life` (the device's battery lives: `count`, `min_days`, `max_days`, `avg_days`, `median_days` of the completed ones, `running_since`/`running_days` of the current one, `hint: short` for a low battery well before the device's usual life; absent without an accepted change) and `service_messages_off: true` for a device whose service messages the user switched off in the CCU (the WebUI's per-device checkbox, read from ReGa every ten minutes; absent otherwise). Beside `devices` the answer carries `filters`: `{service_messages}` - whether the system has that switch at all (a CCU3, OpenCCU, piVCCU: true; openccu-lite: false), so a client knows whether a filter by it means anything |
| `GET models` | the models of this installation with their table rows; `?unknown=true` lists the ones the table lacks. `table` carries the table's `version`, `updated`, the number of `models`, and what an override may name: `types` (the slot types), `chemistries`, `powers` and `presets` (by id: `name` and `label` in `de`/`en`, `power`, `slots`, `life_factor`, `holder`; a row's `presets` lists the ids it offers - `eq3-table-stand`, eQ-3's table stand with 2× AA, on the 55 mm battery devices eQ-3 names for it) |
| `GET models/{model}` | one model's row, override and profile, and `presets`: the presets the row offers and the override names, by id (`name`, `label` - the device page's source label -, `power`, `slots`, `life_factor`); the lookup ignores case and knows the aliases. A model the table lacks answers 404 unless it has an override (a self-built device: its override makes it known) |
| `PUT`/`DELETE models/{model}/override` | fix the table for a model locally: `{"slots": [{"count": 2, "type": "AA"}], "power": "battery"}` |
| `GET`/`PUT`/`DELETE devices/{interface}/{address}/override` | one device: `{"rechargeable": true}`, `{"chemistry": "lithium-aa"}`, `{"slots": [...]}` (a remote in a desk stand), `{"power": "external"}` / `{"power": "battery"}` (a model that runs on batteries or a power supply unit, the HmIP-MP3P: set to its 5 V supply or to its cells; without `power` the addon tells it by the voltage), `{"outdoor": true}`, `{"low": 2.2}` (an own low level, 0.5-15 V: it wins over the device's `LOW_BAT_LIMIT` and the slots' level - a self-built device whose firmware has a limit the interface does not tell), `{"preset": "eq3-table-stand"}` (the device sits in eQ-3's table stand: 2× AA instead of its own cells, twice the table's battery life, its own low-battery level kept; not together with `power` or `slots`, and the profile then carries `preset`) |
| `PUT`/`DELETE devices/{interface}/{address}/ignore` | do not monitor the device / monitor it again; no body. Answers `{"ok": true, "interface", "address", "ignored"}`, 404 `unknown-device` |

A device override wins over a model override, which wins over the table.

**Do not monitor.** An ignored device is still recorded - its samples, events and changes stay, and a change can
still be recorded for it - but `GET forecast` and `GET shopping` leave it out, so it gets no notification either,
the detector stops watching it (its open detections go to `discarded` with `evidence.reason` `ignored`) and
`POST detect` skips it. `GET devices` lists it with `ignored: true`; the device list hides it unless *Show ignored*
is ticked. The flag is kept per device (interface and address) in the database and survives an update; switched
back, the device is watched again from its next report.

## Changes

A change is one battery change of one device: `at`, the `batteries` that went in (`count`,
`type`, `chemistry`, `rechargeable`, `vendor`, `product`, `price_cents`, `lot`, per slot), a
`note`, and how it came. **`price_cents` is the price of one battery** of the slot (in cents of
the user's currency), so a slot's cost is `count × price_cents`; `vendor` is the maker ("Varta")
and `product` its product line ("Power on Demand"). How it came: `kind` `detected` (the detector), `confirmed` (detected, and a manual or
imported entry said the same), `manual` or `import`. Its `status`:

| Status | Meaning |
| --- | --- |
| `candidate` | detected, still being checked: its confirmation window runs ([detection.md](detection.md)); in the inbox already, marked as such, and can be answered; `check_until` says when the window ends |
| `pending` | in the inbox, the check passed, waiting for the user |
| `accepted` | a change: confirmed by the user, or recorded by hand or by an import |
| `rejected` | the user said no |
| `discarded` | the detector's own no (a boot, a recovery; `not-battery` when the device turned out not to be battery-powered); kept as evidence |

| Route | Does |
| --- | --- |
| `GET changes?device=&from=&to=&status=&limit=` | the list, newest first; `status` takes a comma-separated list (`candidate,pending` is the inbox) |
| `POST changes` | one change: `{"device": "<address>", "at": "2024-03-01", "batteries": [...], "note": "…", "source": "manual", "external_id": "…"}` → `201 {"status": "created", "id": …}` or `200` with `merged`/`duplicate` |
| `GET`/`PUT`/`PATCH`/`DELETE changes/{id}` | one change; PUT and PATCH take the fields to change: `{"status": "accepted"}` confirms an inbox entry, `"rejected"` rejects it, `{"at": …, "status": "accepted"}` confirms it with another date. A `candidate` is answered the same way while it is still being checked (`accepted` or `rejected`, not `pending`); the answer is final, the check no longer decides it |
| `PUT`/`PATCH changes/by-external-id/{id}?source=import` | the same, for the change a client knows by its own id |
| `POST changes:bulk` | many changes, see below |

**The stock:** a change recorded with `POST changes` (source `manual`, also one merged into a detection) and a
detection confirmed with `status: accepted` take their batteries off `shopping.stock` (count x type per slot; a change
without batteries takes the device profile's slots; `""`, `fixed` and `pack` take nothing; never below 0). An edit of
the batteries moves the take, `DELETE`, `rejected` and `pending` give back what the change took. Imports (`source:
import`, `changes:bulk`) and changes accepted before 1.7.5 never take.

A device the addon has never seen (one that left the system before the install) can be named
with `interface` and `model`; it is created as retired.

### Dedup and merge

- **`external_id`** is the client's own key, unique per `source`. The same id again answers
  `duplicate` with the existing id, so an import can be repeated safely.
- Without one, a manual or imported change **merges into a detected change of the same device
  within ±48 h** (the merge window): the detected change keeps its evidence and its minute, takes
  the batteries and the note, becomes `accepted` and `confirmed`. The answer says `merged` and
  `merged_into`. A pending detection the user has not answered yet counts, and so does a
  candidate still in its window.
- A second manual or imported change of the same device within the window is a `duplicate`.
- The other way round, a detection that comes into the inbox while a manual or imported change of
  the device is within the window merges into that one.

### Bulk

`POST changes:bulk` takes a JSON array of the objects above (`source` defaults to `import`) or
`text/csv` with the header

```
address,at,count,type,chemistry,rechargeable,vendor,product,price_cents,note,external_id
```

(`interface` and `model` may be added). One row per slot, `price_cents` per single battery: rows
with the same `address` and `at` are one change. `rechargeable` takes `true`, `1`, `yes` or `x`. The answer has one line per change
(the CSV line it starts on, or the array index + 1): `created`, `merged`, `duplicate`, or `error`
with a code and a reason, plus the counts.

- `?dry_run=true` answers what would happen and writes nothing.
- By default each row stands alone: a bad row is an error line, the others land. `?atomic=true`
  applies all or nothing.
- An `Idempotency-Key` header makes a retried request safe: the same key with the same body within
  24 h gets the stored answer (`Idempotent-Replayed: true`); the same key with another body is a
  409.

`GET export.csv` writes the accepted changes in this format (with an `interface` column and an
`external_id` for every row), so the file goes back in unchanged.

## Samples and detection over history

| Route | Does |
| --- | --- |
| `GET samples?device=&from=&to=` | a device's stored samples (`source` `live`, `seed` or `import`) |
| `POST samples:bulk` | `[{"device": "<address>", "ts": …, "voltage": 2.91, "low_bat": false}]`: imported samples, downsampled on the way in by the live rule (a row when the voltage moved by 0.01 V, the flag changed or a day passed); a row already stored at that millisecond is kept. `?dry_run=true`; an `Idempotency-Key` as above |
| `POST detect?device=&from=&to=&dry_run=` | runs the detector over the stored samples of the span (all devices, or one) and files what it offers as `pending`: a detection near a manual or imported change merges into it; one near a detected or rejected change is a `duplicate`. The answer lists what it found and counts the candidates it discarded |

So a script with years of recorded values has two ways in: push the changes it knows
(`changes:bulk`, with `external_id` = its own row id), or push the series (`samples:bulk`) and
call `detect`, then go through the inbox. Both end in the same tables.

## Notifications

Every quarter of an hour the addon looks at the forecast and the inbox and sends, over the
channel of `PUT settings`, what the chosen `events` ask for: a device reporting a low battery, a
change that is due or due within the horizon, a detection waiting in the inbox (once it passed the
check: a candidate still being checked sends nothing, and one answered before rings no more). Each notice goes
out once; the same one again only after seven days. A due or a soon notice is the same notice while the
device keeps its batteries (`key` is the device and when its current batteries went in), however the
forecast's date moves; new batteries start over. The webhook body is
`{"kind", "key", "title", "text", "link", "device", "name", "model", "at"}`; ntfy gets the text as the
body with `Title`, `Tags: battery`, `Priority: high` for low and due, and `Click`. The system
itself offers an addon no channel yet; once it does, it becomes a third `channel` here.

## Other routes

| Route | Does |
| --- | --- |
| `GET suggestions?field=vendor\|product\|type\|chemistry&q=&vendor=` | the values recorded for a battery field, most used first, matched case-insensitively; spellings that differ only in case count as one (types and chemistries add the table's); `vendor` narrows the product lines to the ones recorded with that vendor |
| `GET prices/last?vendor=&product=&type=` | the price per battery recorded most recently for that vendor, product line and size (each optional, matched without regard to case): `{found, price_cents, at}` - the editor's prefill |
| `GET stats?lang=` | the lives and the statistics over the accepted changes: `devices` (per `interface.address`, the `life` of `GET devices`), `lives` (each: device, model, `from`, `to` - absent while it runs -, `days`, the batteries that went in), `batteries` (one row per vendor + product line + size: `total` single batteries, `changes`, `devices`, `models`, `life` summary, `avg_price_cents` per battery, `cost_per_year_cents` as the mean over the lives with a price, `last_price_cents`, and `per_model` - the same per device model, since a battery's life depends on the device), `models` (per model: the devices, the life summary, the batteries used in it with their per-model life and cost per year, longest first), `types` (per size), `year` (the last 365 days: changes, batteries, by type, cost where prices exist); `names` maps the devices to name, model and picture. A life is the time between two accepted changes of a device; the running one counts in no average |
| `GET export.json` | everything: devices with their overrides, slots, model overrides, changes, events, samples |
| `GET settings`, `PUT settings` | the detection and merge windows in force (read only), the shopping settings (`days`, the horizon; `stock` per battery type; `kinds`, the battery in stock per type - `{vendor, product, price_cents}`, each optional, one per type and no history, the change dialog's suggestion for a slot of that size; a kind without any field is removed) and the notification channel (`channel` `webhook` - a POST with the notice as JSON - or `ntfy` - a POST to `<url>/<topic>`, `token` as a bearer -, `events` out of `low`, `due`, `soon`, `inbox`, `language`); PUT takes `shopping` and/or `notify` whole, except that a `shopping` without `kinds` keeps the saved kinds (`"kinds": {}` clears them) |
| `GET forecast?days=` | every battery device with its forecast: `expected_days` and its `basis` (`own` - the median of the device's own lives, with fewer than two `model` - the model's lives in this installation -, else `table` - the battery table's typical life), `due_at` = the last change + the expected life - 14 days, pulled forward to the voltage `trend`'s date (a regression over the last 60 days reaching the device's low level, counted from the newest sample; only the current batteries' samples - from the last accepted change on - and no reading no battery gives; only when the window holds at least three different voltages - one 0.1 V step is no trend) where that is earlier, `days_left`, `state` (`low`, `due`, `soon` within the horizon, `ok`, `unknown`); the urgent ones first |
| `GET shopping?days=` | the shopping list: the devices low now or due within the horizon, and per battery type what they need, the stock, and what to buy; beside them `kinds` (as in `settings`) and `types`, every battery type the tracked devices take plus those of the stock and the kinds, sorted - the rows of the Shopping tab's *Batteries in stock* |
| `POST notify/test` | sends a test notice over the saved channel; 502 `send-failed` when it does not take it |
| `GET health` | the addon's state; `inbox` counts the detections in the inbox (pending, and candidates still being checked) |
| `GET storage`, `POST storage/check`, `POST storage/move`, `PUT storage/interval` | the database's location, its change log and the write interval ([storage.md](storage.md); `PUT storage/interval {"minutes": 360}`, one of `interval_choices` in the health: 1, 5, 10, 30, 60, 180, 360 - the default - or 720). `GET storage` lists the `candidates`: the user partition and every mounted stick with `id` (`usb:<label>`, `usb-uuid:<uuid>` for a stick without a label, `usb-path:<mount point>` where the system tells neither), `kind` (`label`, `uuid`, `path`), `name` (the label), `uuid`, `path`, the free space and `allowed` (`reason: read-only` otherwise); a stick whose label and UUID the system cannot read, taken for the current location because it holds the database there, is listed under the location's id with `current` and `by_content: true`, and the health then carries its mount point as `by_content`. A failed check or move says why: `check` answers `{ok: false, error}`, `move` 409 with `error` `not-present` or `move-failed` and the reason as `message` |
| `GET openapi.json` | the specification |
