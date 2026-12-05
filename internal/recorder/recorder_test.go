package recorder

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hobbyquaker/ccu-addon-battery/internal/batteries"
	"github.com/hobbyquaker/ccu-addon-battery/internal/changes"
	"github.com/hobbyquaker/ccu-addon-battery/internal/store"
	"github.com/hobbyquaker/ccu-addon-kit/go/addonkit"
	"github.com/hobbyquaker/ccu-addon-kit/go/litesource"
	"github.com/hobbyquaker/ccu-addon-kit/go/litesource/fakelite"
)

func TestMain(m *testing.M) {
	dir, err := filepath.Abs(filepath.Join("..", "..", ".testtmp", "recorder"))
	if err == nil && os.MkdirAll(dir, 0o755) == nil {
		os.Setenv("TMPDIR", dir)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// a system with one HmIP remote (voltage + LOW_BAT), one BidCos thermostat (BATTERY_STATE on
// channel 4, LOWBAT on :0), one BidCos contact (LOWBAT only) and one HmIP mains actuator
// (OPERATING_VOLTAGE, no LOW_BAT) - and a VirtualDevices group and a BidCos-Wired actuator that
// report a low-battery flag but belong to interfaces the addon never records.
func system(t *testing.T) *fakelite.Server {
	s := fakelite.New()
	t.Cleanup(s.Close)
	s.Token = "olt_test"
	s.Interfaces = []string{"HmIP-RF", "BidCos-RF", "VirtualDevices", "BidCos-Wired"}
	s.Devices["HmIP-RF"] = []map[string]any{
		{"ADDRESS": "WRC2", "TYPE": "HmIP-WRC2", "FIRMWARE": "1.2", "VERSION": 1, "CHILDREN": []string{"WRC2:0", "WRC2:1", "WRC2:2"}},
		{"ADDRESS": "WRC2:0", "TYPE": "MAINTENANCE", "PARENT": "WRC2"},
		{"ADDRESS": "WRC2:1", "TYPE": "KEY_TRANSCEIVER", "PARENT": "WRC2"},
		{"ADDRESS": "BBL", "TYPE": "HmIP-BBL", "FIRMWARE": "1.0", "VERSION": 1, "CHILDREN": []string{"BBL:0", "BBL:3"}},
		{"ADDRESS": "BBL:0", "TYPE": "MAINTENANCE", "PARENT": "BBL"},
	}
	s.Devices["BidCos-RF"] = []map[string]any{
		{"ADDRESS": "RTDN", "TYPE": "HM-CC-RT-DN", "FIRMWARE": "1.4", "VERSION": 1, "CHILDREN": []string{"RTDN:0", "RTDN:4"}},
		{"ADDRESS": "RTDN:0", "TYPE": "MAINTENANCE", "PARENT": "RTDN"},
		{"ADDRESS": "RTDN:4", "TYPE": "CLIMATECONTROL_RT_TRANSCEIVER", "PARENT": "RTDN"},
		{"ADDRESS": "SC", "TYPE": "HM-Sec-SC-2", "FIRMWARE": "2.4", "VERSION": 1, "CHILDREN": []string{"SC:0", "SC:1"}},
		{"ADDRESS": "SC:0", "TYPE": "MAINTENANCE", "PARENT": "SC"},
	}
	s.Devices["VirtualDevices"] = []map[string]any{
		{"ADDRESS": "INT0001", "TYPE": "HmIP-HEATING", "FIRMWARE": "1.0", "VERSION": 1, "CHILDREN": []string{"INT0001:0", "INT0001:1"}},
		{"ADDRESS": "INT0001:0", "TYPE": "MAINTENANCE", "PARENT": "INT0001"},
	}
	s.Devices["BidCos-Wired"] = []map[string]any{
		{"ADDRESS": "HMW1", "TYPE": "HMW-IO-12-Sw7-DR", "FIRMWARE": "1.0", "VERSION": 1, "CHILDREN": []string{"HMW1:0"}},
		{"ADDRESS": "HMW1:0", "TYPE": "MAINTENANCE", "PARENT": "HMW1"},
	}
	s.Paramsets["VirtualDevices/HmIP-HEATING/1.0/1/MAINTENANCE/VALUES"] = map[string]any{"LOW_BAT": map[string]any{"TYPE": "BOOL"}, "UNREACH": map[string]any{"TYPE": "BOOL"}}
	s.Paramsets["BidCos-Wired/HMW-IO-12-Sw7-DR/1.0/1/MAINTENANCE/VALUES"] = map[string]any{"LOWBAT": map[string]any{"TYPE": "BOOL"}, "UNREACH": map[string]any{"TYPE": "BOOL"}}
	s.Paramsets["HmIP-RF/HmIP-WRC2/1.2/1/MAINTENANCE/VALUES"] = map[string]any{"OPERATING_VOLTAGE": map[string]any{"TYPE": "FLOAT"}, "OPERATING_VOLTAGE_STATUS": map[string]any{"TYPE": "ENUM"}, "LOW_BAT": map[string]any{"TYPE": "BOOL"}, "UNREACH": map[string]any{"TYPE": "BOOL"}, "BOOTED": map[string]any{"TYPE": "BOOL"}}
	s.Paramsets["HmIP-RF/HmIP-BBL/1.0/1/MAINTENANCE/VALUES"] = map[string]any{"OPERATING_VOLTAGE": map[string]any{"TYPE": "FLOAT"}, "OPERATING_VOLTAGE_STATUS": map[string]any{"TYPE": "ENUM"}, "UNREACH": map[string]any{"TYPE": "BOOL"}}
	s.Paramsets["BidCos-RF/HM-CC-RT-DN/1.4/1/MAINTENANCE/VALUES"] = map[string]any{"LOWBAT": map[string]any{"TYPE": "BOOL"}, "UNREACH": map[string]any{"TYPE": "BOOL"}}
	s.Paramsets["BidCos-RF/HM-CC-RT-DN/1.4/1/CLIMATECONTROL_RT_TRANSCEIVER/VALUES"] = map[string]any{"BATTERY_STATE": map[string]any{"TYPE": "FLOAT"}, "ACTUAL_TEMPERATURE": map[string]any{"TYPE": "FLOAT"}}
	s.Paramsets["BidCos-RF/HM-Sec-SC-2/2.4/1/MAINTENANCE/VALUES"] = map[string]any{"LOWBAT": map[string]any{"TYPE": "BOOL"}, "UNREACH": map[string]any{"TYPE": "BOOL"}}
	s.Values["HmIP-RF/WRC2:0/VALUES"] = map[string]any{"OPERATING_VOLTAGE": 2.9, "OPERATING_VOLTAGE_STATUS": 0, "LOW_BAT": false, "UNREACH": false, "BOOTED": false, "RSSI_DEVICE": -60}
	s.Values["HmIP-RF/BBL:0/VALUES"] = map[string]any{"OPERATING_VOLTAGE": 230.0, "OPERATING_VOLTAGE_STATUS": 0, "UNREACH": false}
	// rfd's cache: read for RTDN (its LOWBAT is unknown after the state store), never for SC (seeded)
	s.Values["BidCos-RF/RTDN:0/VALUES"] = map[string]any{"LOWBAT": false, "UNREACH": false, "RSSI_DEVICE": -65535}
	s.Values["BidCos-RF/SC:0/VALUES"] = map[string]any{"LOWBAT": false, "UNREACH": false}
	s.State = []map[string]any{
		{"interface": "BidCos-RF", "address": "SC:0", "datapoint": "LOWBAT", "value": true, "ts": "2026-10-27T10:00:00Z", "lc": "2026-10-20T08:00:00Z", "confirmed": false, "source": "restored"},
		{"interface": "BidCos-RF", "address": "RTDN:0", "datapoint": "UNREACH", "value": false, "ts": "2026-10-27T10:00:00Z", "confirmed": true, "source": "event"},
	}
	s.EventID = "boot1-0"
	s.Meta["enums"] = map[string]any{"room": map[string]any{"name": map[string]string{"en": "Rooms"}, "tree": []map[string]any{{"id": "kueche", "name": map[string]string{"de": "Küche", "en": "Kitchen"}}}}}
	s.SetName("HmIP-RF.WRC2", "Taster Küche", "room/kueche")
	s.SetName("BidCos-RF.SC:1", "Fenster", "room/kueche") // the room on the channel, as openccu-lite keeps it
	return s
}

func start(t *testing.T, s *fakelite.Server) (*Recorder, *store.Store, context.CancelFunc) {
	t.Helper()
	st, err := store.Open(store.Config{AddonDir: t.TempDir(), Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	c := litesource.New(s.URL, addonkit.StaticToken("olt_test"))
	c.Reconnect.Min, c.Reconnect.Max = 10*time.Millisecond, 50*time.Millisecond
	c.Log = t.Logf
	r := New(Options{Source: c, Store: st, Log: t.Logf, ReadPause: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	go r.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	// live, and the stream open: a push before the subscription would only reach the ring
	for r.State() != "live" || s.Streams() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("recorder not live: %s, streams %d", r.State(), s.Streams())
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Cleanup(func() { cancel(); st.Close() })
	return r, st, cancel
}

// rpcCalls serves the fake's JSON-RPC requests (which append to its Calls) under a lock and
// answers a function that copies Calls under that lock. Call it before the first request.
func rpcCalls(s *fakelite.Server) func() []string {
	var mu sync.Mutex
	h := s.Config.Handler
	s.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/rpc/v1/json/") {
			mu.Lock()
			defer mu.Unlock()
		}
		h.ServeHTTP(w, r)
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), s.Calls...)
	}
}

func find(views []View, addr string) *View {
	for i := range views {
		if views[i].Address == addr {
			return &views[i]
		}
	}
	return nil
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestLearnSeedRecord(t *testing.T) {
	s := system(t)
	// the recorder keeps calling (the LOW_BAT_LIMIT reads run in their own goroutine) while the
	// test reads the fake's call list: the JSON-RPC requests are served under a lock of the test's
	calls := rpcCalls(s)
	r, st, _ := start(t, s)
	ctx := context.Background()
	views := r.Devices("de")
	if len(views) != 4 {
		t.Fatalf("tracked devices: %+v", views)
	}
	wrc := find(views, "WRC2")
	if wrc == nil || wrc.VoltageDP != "0/OPERATING_VOLTAGE" || wrc.LowBatDP != "0/LOW_BAT" || wrc.Name != "Taster Küche" || len(wrc.Rooms) != 1 || wrc.Rooms[0] != "Küche" {
		t.Fatalf("WRC2: %+v", wrc)
	}
	if wrc.Voltage == nil || *wrc.Voltage != 2.9 || wrc.LowBat == nil || *wrc.LowBat || wrc.VoltageStatus != "NORMAL" {
		t.Fatalf("WRC2 seeded from the HmIP cache: %+v", wrc)
	}
	rt := find(views, "RTDN")
	if rt == nil || rt.VoltageDP != "4/BATTERY_STATE" || rt.LowBatDP != "0/LOWBAT" || rt.Unreach == nil || *rt.Unreach {
		t.Fatalf("RT-DN: %+v", rt)
	}
	// RT-DN's LOWBAT from rfd's cache, which is no report: the last report stays the state store's
	if rt.LowBat == nil || *rt.LowBat || rt.LastReport != time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("RT-DN LOWBAT from the cache: %+v", rt)
	}
	sc := find(views, "SC")
	if sc == nil || sc.VoltageDP != "" || sc.LowBatDP != "0/LOWBAT" || sc.LowBat == nil || !*sc.LowBat || sc.LowBatSince != time.Date(2026, 10, 20, 8, 0, 0, 0, time.UTC).UnixMilli() || sc.Name != "Fenster" || len(sc.Rooms) != 1 || sc.Rooms[0] != "Küche" {
		t.Fatalf("SC (LOWBAT only, restored seed, named and roomed by its channel): %+v", sc)
	}
	if bbl := find(views, "BBL"); bbl == nil || bbl.LowBatDP != "" || *bbl.Voltage != 230 {
		t.Fatalf("BBL: %+v", bbl)
	}
	if find(views, "INT0001") != nil || find(views, "HMW1") != nil {
		t.Fatal("VirtualDevices and BidCos-Wired are never recorded")
	}
	made := calls()
	for _, c := range made {
		// (RT-DN's MASTER is its LOW_BAT_LIMIT, from rfd's cache as well)
		if strings.Contains(c, "BidCos-RF getParamset") && !strings.Contains(c, "RTDN:0") && !strings.Contains(c, "RTDN MASTER") {
			t.Fatalf("a BidCos value was read that the state store had: %v", made)
		}
		if strings.HasPrefix(c, "VirtualDevices ") || strings.HasPrefix(c, "BidCos-Wired ") {
			t.Fatalf("an interface the addon does not record was asked: %v", made)
		}
	}
	// the stream is asked for the recorded interfaces only
	if q := s.Queries(); len(q) == 0 || !strings.Contains(q[0], "interface=BidCos-RF%2CHmIP-RF") {
		t.Fatalf("stream query: %v", q)
	}
	// and an event that names another interface anyway changes nothing
	r.apply(litesource.Event{Interface: "VirtualDevices", Address: "INT0001:0", Key: "LOW_BAT", Value: []byte("true"), Confirmed: true, Source: "event"}, true)
	if find(r.Devices("de"), "INT0001") != nil {
		t.Fatal("an event of VirtualDevices made a device")
	}
	// the English rooms
	if en := find(r.Devices("en"), "WRC2"); en.Rooms[0] != "Kitchen" {
		t.Fatalf("rooms en: %v", en.Rooms)
	}

	// live events: the voltage moves within the step - no new row; a step - a row; a transition
	// of LOW_BAT - a row and an evidence event; a BOOTED true - an event
	st.Flush()
	c0, _ := st.Counts(ctx)
	// a pause between the pushes: two reports in one millisecond share one row by design
	push := func(iface, addr, key string, v any) {
		s.PushEvent(iface, addr, key, v)
		time.Sleep(3 * time.Millisecond)
	}
	push("HmIP-RF", "WRC2:0", "OPERATING_VOLTAGE", 2.905)
	push("HmIP-RF", "WRC2:0", "OPERATING_VOLTAGE", 2.7)
	push("HmIP-RF", "WRC2:0", "LOW_BAT", true)
	push("HmIP-RF", "WRC2:0", "BOOTED", true)
	push("BidCos-RF", "RTDN:4", "BATTERY_STATE", 2.7)
	push("BidCos-RF", "RTDN:0", "UNREACH", true)
	push("HmIP-RF", "WRC2:0", "RSSI_DEVICE", -70) // not subscribed
	waitFor(t, func() bool {
		v := find(r.Devices("de"), "RTDN")
		return v.Unreach != nil && *v.Unreach
	})
	st.Flush()
	c1, _ := st.Counts(ctx)
	// seed rows: WRC2 (voltage), SC (lowbat only), BBL, RTDN none (no voltage yet, UNREACH is no sample) = 3
	if c0["samples"] != 3 {
		t.Fatalf("seed samples: %v", c0)
	}
	// + WRC2 2.7 (beyond the flap band), WRC2 LOW_BAT true (same voltage, flag changed), RTDN 2.7 = 3 more
	if c1["samples"] != 6 {
		rows, _ := st.Samples(ctx, "HmIP-RF", "WRC2", 0, 0)
		t.Fatalf("live samples: %v %+v", c1, rows)
	}
	// events: LOW_BAT false→true, BOOTED true, UNREACH false→true = 3; the seed made none
	if c1["events"] != 3 || c0["events"] != 0 {
		t.Fatalf("events: %v %v", c0, c1)
	}
	wrc = find(r.Devices("de"), "WRC2")
	if *wrc.Voltage != 2.7 || !*wrc.LowBat {
		t.Fatalf("WRC2 after events: %+v", wrc)
	}
	rows, _ := st.Samples(ctx, "HmIP-RF", "WRC2", 0, 0)
	if rows[0].Source != "seed" || rows[len(rows)-1].Source != "live" {
		t.Fatalf("sources: %+v", rows)
	}
}

func TestResyncAndRestart(t *testing.T) {
	s := system(t)
	r, st, cancel := start(t, s)
	s.PushEvent("HmIP-RF", "WRC2:0", "OPERATING_VOLTAGE", 2.5)
	waitFor(t, func() bool { v := find(r.Devices("de"), "WRC2"); return v.Voltage != nil && *v.Voltage == 2.5 })
	// a reboot of the system: the recorder re-seeds from the cache (2.9 again) without a crash
	s.Values["HmIP-RF/WRC2:0/VALUES"]["OPERATING_VOLTAGE"] = 2.95
	s.Reboot("boot2")
	waitFor(t, func() bool { v := find(r.Devices("de"), "WRC2"); return v.Voltage != nil && *v.Voltage == 2.95 })
	// a device leaves (the process does not list it any more) and another arrives
	s.Devices["BidCos-RF"] = s.Devices["BidCos-RF"][:3]
	s.Push("deleteDevices", map[string]any{"interface": "BidCos-RF", "addresses": []string{"SC", "SC:0", "SC:1"}})
	waitFor(t, func() bool { return find(r.Devices("de"), "SC") == nil })
	s.Devices["HmIP-RF"] = append(s.Devices["HmIP-RF"],
		map[string]any{"ADDRESS": "NEW", "TYPE": "HmIP-WRC2", "FIRMWARE": "1.2", "VERSION": 1, "CHILDREN": []string{"NEW:0"}},
		map[string]any{"ADDRESS": "NEW:0", "TYPE": "MAINTENANCE", "PARENT": "NEW"})
	s.Push("newDevices", map[string]any{"interface": "HmIP-RF", "addresses": []string{"NEW", "NEW:0"}})
	waitFor(t, func() bool { return find(r.Devices("de"), "NEW") != nil })
	// the store survives a restart of the recorder: the devices and current values come back
	cancel()
	st.Flush()
	devs, _ := st.Devices(context.Background())
	retired := 0
	for _, d := range devs {
		if d.RetiredAt != 0 {
			retired++
		}
	}
	if len(devs) != 5 || retired != 1 {
		t.Fatalf("devices in the store: %+v", devs)
	}
	c := litesource.New(s.URL, addonkit.StaticToken("olt_test"))
	r2 := New(Options{Source: c, Store: st, Log: t.Logf, ReadPause: time.Millisecond})
	r2.loadStore(context.Background())
	if v := find(r2.Devices("de"), "WRC2"); v == nil || v.Voltage == nil || *v.Voltage != 2.95 {
		t.Fatalf("after restart: %+v", v)
	}
	if find(r2.Devices("de"), "SC") != nil {
		t.Fatal("a retired device is not loaded")
	}
}

func TestDailyRow(t *testing.T) {
	s := system(t)
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	st, _ := store.Open(store.Config{AddonDir: t.TempDir(), Log: t.Logf})
	defer st.Close()
	c := litesource.New(s.URL, addonkit.StaticToken("olt_test"))
	r := New(Options{Source: c, Store: st, Log: t.Logf, ReadPause: time.Millisecond, Now: func() time.Time { return now }})
	ctx := context.Background()
	if _, _, err := r.learnDevices(ctx, nil); err != nil {
		t.Fatal(err)
	}
	ev := func(ts time.Time, v float64) {
		r.apply(litesource.Event{Interface: "HmIP-RF", Address: "WRC2:0", Key: "OPERATING_VOLTAGE", Value: []byte(strconv.FormatFloat(v, 'f', -1, 64)), TS: ts, Confirmed: true, Source: "event"}, true)
	}
	ev(now, 2.9)
	ev(now.Add(time.Hour), 2.9)      // same value: no row
	ev(now.Add(23*time.Hour), 2.905) // within the step: no row
	ev(now.Add(25*time.Hour), 2.905) // a day passed: a row
	ev(now.Add(25*time.Hour), 2.905) // the same millisecond: no second row
	ev(now.Add(26*time.Hour), 2.795) // more than the flap band down from the last row (2.905): a row
	st.Flush()
	rows, _ := st.Samples(ctx, "HmIP-RF", "WRC2", 0, 0)
	if len(rows) != 3 {
		t.Fatalf("rows: %+v", rows)
	}
}

// With the change keeper as the Observer: the table gives power and slots, an EXTERNAL status
// overrides the power, and live reports reach the detector (a BOOTED with a jump opens a
// candidate row).
func TestObserverProfilesAndDetection(t *testing.T) {
	s := system(t)
	st, err := store.Open(store.Config{AddonDir: t.TempDir(), Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	chg := changes.New(changes.Options{Store: st, Log: t.Logf})
	c := litesource.New(s.URL, addonkit.StaticToken("olt_test"))
	c.Reconnect.Min, c.Reconnect.Max = 10*time.Millisecond, 50*time.Millisecond
	r := New(Options{Source: c, Store: st, Observer: chg, Log: t.Logf, ReadPause: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.Run(ctx)
	waitFor(t, func() bool { return r.State() == "live" && s.Streams() > 0 })
	views := r.Devices("en")
	want := map[string][2]string{"WRC2": {"battery", "2× AAA"}, "BBL": {"mains", ""}, "RTDN": {"battery", "2× AA"}, "SC": {"battery", "2× LR44"}}
	for addr, w := range want {
		v := find(views, addr)
		if v == nil || v.Power != w[0] || batteries.Describe(v.Profile.Slots) != w[1] {
			t.Errorf("%s: %+v", addr, v)
		}
	}
	st.Flush()
	db, _ := st.DB()
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM slots WHERE address = 'WRC2' AND count = 2 AND type = 'AAA'`).Scan(&n)
	if n != 1 {
		t.Fatalf("slots rows: %d", n)
	}
	// the WRC2 on a desk stand reports an external supply
	s.PushEvent("HmIP-RF", "WRC2:0", "OPERATING_VOLTAGE_STATUS", 3)
	waitFor(t, func() bool { return find(r.Devices("en"), "WRC2").Power == "external" })
	s.PushEvent("HmIP-RF", "WRC2:0", "OPERATING_VOLTAGE_STATUS", 0)
	waitFor(t, func() bool { return find(r.Devices("en"), "WRC2").Power == "battery" })
	// a re-seat: BOOTED and a jump from the seeded 2.9 V; a candidate row, not an inbox entry
	s.PushEvent("HmIP-RF", "WRC2:0", "BOOTED", true)
	time.Sleep(3 * time.Millisecond)
	s.PushEvent("HmIP-RF", "WRC2:0", "OPERATING_VOLTAGE", 3.2)
	var l []changes.Change
	waitFor(t, func() bool {
		l, _ = chg.List(context.Background(), changes.Filter{Statuses: []string{changes.StatusCandidate}})
		return len(l) == 1 && l[0].Rule == "A+B"
	})
	if len(l) != 1 || !strings.Contains(string(l[0].Evidence), `"voltage_after":3.2`) {
		t.Fatalf("%+v", l)
	}
	// an override (rechargeables) is written into the slots by Reprofile
	tr := true
	if err := chg.SetDeviceOverride(context.Background(), "HmIP-RF", "WRC2", &batteries.Override{Rechargeable: &tr}); err != nil {
		t.Fatal(err)
	}
	r.Reprofile(context.Background())
	if v := find(r.Devices("en"), "WRC2"); v.Profile.Source != "override" || v.Profile.Slots[0].Chemistry != "nimh" {
		t.Fatalf("%+v", v.Profile)
	}
	st.Flush()
	db.QueryRow(`SELECT COUNT(*) FROM slots WHERE address = 'WRC2' AND rechargeable = 1`).Scan(&n)
	if n != 1 {
		t.Fatal("the override's slots were not written")
	}
}

// Devices of VirtualDevices or BidCos-Wired that an older version recorded are retired at the
// start (kept, never deleted) and not loaded; the supported ones stay.
func TestUnsupportedInterfacesRetired(t *testing.T) {
	s := system(t)
	dir := t.TempDir()
	st, err := store.Open(store.Config{AddonDir: dir, Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.UpsertDevice(store.Device{Interface: "VirtualDevices", Address: "INT0001", Model: "HmIP-HEATING", LowBatDP: "0/LOW_BAT", FirstSeen: 1, LastSeen: 1})
	st.UpsertDevice(store.Device{Interface: "BidCos-Wired", Address: "HMW1", Model: "HMW-IO-12-Sw7-DR", LowBatDP: "0/LOWBAT", FirstSeen: 1, LastSeen: 1})
	st.UpsertDevice(store.Device{Interface: "HmIP-RF", Address: "WRC2", Model: "HmIP-WRC2", VoltageDP: "0/OPERATING_VOLTAGE", LowBatDP: "0/LOW_BAT", FirstSeen: 1, LastSeen: 1})
	st.AddSample(store.Sample{Interface: "VirtualDevices", Address: "INT0001", TS: 1, Source: "live"})
	st.Flush()
	c := litesource.New(s.URL, addonkit.StaticToken("olt_test"))
	r := New(Options{Source: c, Store: st, Log: t.Logf, ReadPause: time.Millisecond})
	r.loadStore(context.Background())
	if v := r.Devices("de"); len(v) != 1 || v[0].Address != "WRC2" {
		t.Fatalf("loaded: %+v", v)
	}
	st.Flush()
	devs, _ := st.Devices(context.Background())
	got := map[string]bool{}
	for _, d := range devs {
		got[d.Interface+"."+d.Address] = d.RetiredAt != 0
	}
	if len(got) != 3 || !got["VirtualDevices.INT0001"] || !got["BidCos-Wired.HMW1"] || got["HmIP-RF.WRC2"] {
		t.Fatalf("retired: %v", got)
	}
	if n, _ := st.Counts(context.Background()); n["samples"] != 1 {
		t.Fatalf("the imported rows stay: %v", n)
	}
}

// refusing is a source whose interface process refuses listDevices while down is set, as
// hmipserver does at boot before it listens.
type refusing struct {
	litesource.Source
	mu    sync.Mutex
	iface string
	down  bool
	calls int
}

func (f *refusing) Devices(ctx context.Context, iface string) ([]litesource.DeviceDescription, error) {
	f.mu.Lock()
	down := f.down && iface == f.iface
	if iface == f.iface {
		f.calls++
	}
	f.mu.Unlock()
	if down {
		return nil, errors.New("dial tcp 127.0.0.1:32010: connect: connection refused")
	}
	return f.Source.Devices(ctx, iface)
}

func (f *refusing) set(down bool) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
	return f.calls
}

type logs struct {
	mu    sync.Mutex
	lines []string
	t     *testing.T
}

func (l *logs) logf(f string, a ...any) {
	l.mu.Lock()
	l.lines = append(l.lines, fmt.Sprintf(f, a...))
	l.mu.Unlock()
	l.t.Logf(f, a...)
}

func (l *logs) count(sub string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, s := range l.lines {
		if strings.Contains(s, sub) {
			n++
		}
	}
	return n
}

func startRefusing(t *testing.T, s *fakelite.Server, retry time.Duration) (*Recorder, *refusing, *logs) {
	t.Helper()
	st, err := store.Open(store.Config{AddonDir: t.TempDir(), Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	c := litesource.New(s.URL, addonkit.StaticToken("olt_test"))
	c.Reconnect.Min, c.Reconnect.Max = 10*time.Millisecond, 50*time.Millisecond
	c.Log = t.Logf
	src := &refusing{Source: c, iface: "HmIP-RF", down: true}
	l := &logs{t: t}
	r := New(Options{Source: src, Store: st, Log: l.logf, ReadPause: time.Millisecond, LearnRetry: retry, LearnRetryMax: 4 * retry})
	ctx, cancel := context.WithCancel(context.Background())
	go r.Run(ctx)
	t.Cleanup(func() { cancel(); st.Close() })
	waitFor(t, func() bool { return r.State() == "live" && s.Streams() > 0 })
	return r, src, l
}

// B-8: the addon starts before hmipserver at boot. The interface that refuses listDevices is
// learned again with a backoff, without a restart; the failure is logged once (not at every
// retry); once learned, the state is seeded again, so what the state store kept meanwhile
// (LOW_BAT) and hmipserver's cache (the voltage) are attributed to its devices.
func TestLearnsAnInterfaceThatComesUpLate(t *testing.T) {
	s := system(t)
	// the flag only in the state store (it came while the interface was unlearned), the voltage
	// only in hmipserver's cache
	s.State = append(s.State, map[string]any{"interface": "HmIP-RF", "address": "WRC2:0", "datapoint": "LOW_BAT", "value": true, "ts": "2026-10-28T09:33:40Z", "confirmed": true, "source": "event"})
	delete(s.Values["HmIP-RF/WRC2:0/VALUES"], "LOW_BAT")
	r, src, l := startRefusing(t, s, 20*time.Millisecond)
	if find(r.Devices("de"), "WRC2") != nil || find(r.Devices("de"), "RTDN") == nil {
		t.Fatalf("at the start: BidCos-RF learned, HmIP-RF not: %+v", r.Devices("de"))
	}
	// a live report of the unlearned interface has no device to go to yet
	s.PushEvent("HmIP-RF", "WRC2:0", "LOW_BAT", true)
	waitFor(t, func() bool { return src.set(true) >= 4 }) // retried, still refused
	if n := l.count("HmIP-RF: listDevices"); n != 1 {
		t.Fatalf("the refusal is said once, not at every retry: %d", n)
	}
	src.set(false)
	waitFor(t, func() bool {
		v := find(r.Devices("de"), "WRC2")
		return v != nil && v.Voltage != nil && v.LowBat != nil
	})
	wrc := find(r.Devices("de"), "WRC2")
	if *wrc.Voltage != 2.9 || !*wrc.LowBat || wrc.VoltageDP != "0/OPERATING_VOLTAGE" {
		t.Fatalf("WRC2 after the late learn: %+v", wrc)
	}
	if find(r.Devices("de"), "BBL") == nil || l.count("HmIP-RF: devices learned") != 1 {
		t.Fatalf("BBL / the learned line: %+v %v", r.Devices("de"), l.lines)
	}
	// learned: no more retries
	calls := src.set(false)
	time.Sleep(200 * time.Millisecond)
	if c := src.set(false); c != calls {
		t.Fatalf("retried after learning: %d → %d", calls, c)
	}
	// and a live event now lands
	s.PushEvent("HmIP-RF", "WRC2:0", "OPERATING_VOLTAGE", 2.7)
	waitFor(t, func() bool { v := find(r.Devices("de"), "WRC2"); return *v.Voltage == 2.7 })
}

// The stream's interface message (up) learns the interface at once, without waiting for the
// backoff; so does a resync.
func TestLearnsOnInterfaceUpAndResync(t *testing.T) {
	for _, how := range []string{"interface up", "resync"} {
		t.Run(how, func(t *testing.T) {
			s := system(t)
			r, src, _ := startRefusing(t, s, time.Hour)
			if find(r.Devices("de"), "WRC2") != nil {
				t.Fatal("learned while refused")
			}
			src.set(false)
			if how == "resync" {
				s.Resync("gap")
			} else {
				s.Push("interface", map[string]any{"interface": "HmIP-RF", "state": "up", "ts": time.Now().UTC().Format(time.RFC3339Nano)})
			}
			waitFor(t, func() bool {
				v := find(r.Devices("de"), "WRC2")
				return v != nil && v.Voltage != nil && *v.Voltage == 2.9
			})
		})
	}
}

// The backoff: 5 s doubling to a minute.
func TestBackoff(t *testing.T) {
	r := New(Options{LearnRetry: 5 * time.Second, LearnRetryMax: time.Minute})
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, time.Minute, time.Minute}
	for i, w := range want {
		if d := r.backoff(i + 1); d != w {
			t.Errorf("attempt %d: %s, want %s", i+1, d, w)
		}
	}
	if r.retryDelay() != 0 {
		t.Fatal("nothing unlearned: no retry")
	}
}

// "do not monitor" - the flag is kept per device across a restart and a re-learn, the view
// carries it, the detector stops for the device, and it can be switched back.
func TestIgnoredDevice(t *testing.T) {
	s := system(t)
	st, err := store.Open(store.Config{AddonDir: t.TempDir(), Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	run := func() (*Recorder, *changes.Service, context.CancelFunc) {
		chg := changes.New(changes.Options{Store: st, Log: t.Logf})
		c := litesource.New(s.URL, addonkit.StaticToken("olt_test"))
		c.Reconnect.Min, c.Reconnect.Max = 10*time.Millisecond, 50*time.Millisecond
		r := New(Options{Source: c, Store: st, Observer: chg, Log: t.Logf, ReadPause: time.Millisecond})
		ctx, cancel := context.WithCancel(context.Background())
		go r.Run(ctx)
		waitFor(t, func() bool { return r.State() == "live" && s.Streams() > 0 })
		return r, chg, cancel
	}
	r, chg, cancel := run()
	ctx := context.Background()
	if err := r.SetIgnored(ctx, "HmIP-RF", "NOPE", true); !errors.Is(err, ErrNoDevice) {
		t.Fatalf("unknown device: %v", err)
	}
	if err := r.SetIgnored(ctx, "HmIP-RF", "WRC2", true); err != nil {
		t.Fatal(err)
	}
	if v := find(r.Devices("en"), "WRC2"); v == nil || !v.Ignored || v.Power != "battery" {
		t.Fatalf("%+v", v)
	}
	// a re-seat of an ignored device opens nothing
	s.PushEvent("HmIP-RF", "WRC2:0", "BOOTED", true)
	time.Sleep(3 * time.Millisecond)
	s.PushEvent("HmIP-RF", "WRC2:0", "OPERATING_VOLTAGE", 3.2)
	waitFor(t, func() bool { v := find(r.Devices("en"), "WRC2"); return v.Voltage != nil && *v.Voltage == 3.2 })
	if l, _ := chg.List(ctx, changes.Filter{Statuses: []string{changes.StatusCandidate, changes.StatusPending}}); len(l) != 0 {
		t.Fatalf("detected while ignored: %+v", l)
	}
	// still recorded
	st.Flush()
	if rows, _ := st.Samples(ctx, "HmIP-RF", "WRC2", 0, 0); len(rows) < 2 {
		t.Fatalf("samples: %+v", rows)
	}
	cancel()
	// a restart (and its re-learn) keeps the flag
	r2, _, cancel2 := run()
	defer cancel2()
	if v := find(r2.Devices("en"), "WRC2"); v == nil || !v.Ignored {
		t.Fatalf("after the restart: %+v", v)
	}
	if v := find(r2.Devices("en"), "BBL"); v == nil || v.Ignored {
		t.Fatalf("another device: %+v", v)
	}
	if err := r2.SetIgnored(ctx, "HmIP-RF", "WRC2", false); err != nil {
		t.Fatal(err)
	}
	if v := find(r2.Devices("en"), "WRC2"); v.Ignored {
		t.Fatalf("switched back: %+v", v)
	}
	if ign, _ := st.Ignored(ctx); len(ign) != 0 {
		t.Fatalf("store: %v", ign)
	}
}
