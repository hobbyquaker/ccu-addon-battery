package recorder

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/hobbyquaker/ccu-addon-battery/internal/changes"
	"github.com/hobbyquaker/ccu-addon-battery/internal/store"
	"github.com/hobbyquaker/ccu-addon-kit/go/addonkit"
	"github.com/hobbyquaker/ccu-addon-kit/go/litesource"
)

// masterSource answers getParamset MASTER from a map (an address missing: the process failed)
// and records what was read; the recorder's other calls are not made by readLimits.
type masterSource struct {
	litesource.Source
	mu     sync.Mutex
	master map[string]map[string]any // iface/address
	reads  []string
}

func (m *masterSource) Read(ctx context.Context, iface, address, paramset string) (map[string]litesource.RawValue, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reads = append(m.reads, iface+"/"+address+"/"+paramset)
	v, ok := m.master[iface+"/"+address]
	if !ok || paramset != "MASTER" {
		return nil, errors.New("rpc -1: Failure")
	}
	out := map[string]litesource.RawValue{}
	for k, x := range v {
		b, _ := json.Marshal(x)
		out[k] = b
	}
	return out, nil
}

func (m *masterSource) take() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.reads
	m.reads = nil
	sort.Strings(out)
	return out
}

func (m *masterSource) set(addr string, v map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v == nil {
		delete(m.master, addr)
		return
	}
	m.master[addr] = v
}

type limitRig struct {
	t   *testing.T
	now time.Time
	st  *store.Store
	src *masterSource
	r   *Recorder
}

func newLimitRig(t *testing.T, st *store.Store, src *masterSource) *limitRig {
	t.Helper()
	x := &limitRig{t: t, now: time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC), st: st, src: src}
	clock := func() time.Time { return x.now }
	chg := changes.New(changes.Options{Store: st, Log: t.Logf, Now: clock})
	x.r = New(Options{Source: src, Store: st, Observer: chg, Log: t.Logf, Now: clock, ReadPause: time.Microsecond})
	x.r.loadStore(context.Background())
	return x
}

func (x *limitRig) low(addr string) (float64, string, float64) {
	x.t.Helper()
	v := find(x.r.Devices("en"), addr)
	if v == nil {
		x.t.Fatalf("no device %s", addr)
	}
	return v.Profile.Low, v.Profile.LowSource, v.Profile.LowTable
}

func (x *limitRig) wantLow(addr string, low float64, source string, table float64) {
	x.t.Helper()
	if l, s, tb := x.low(addr); l != low || s != source || tb != table {
		x.t.Fatalf("%s: low %v (%s, table %v), want %v (%s, table %v)", addr, l, s, tb, low, source, table)
	}
}

func (x *limitRig) pending(addr string, at time.Duration, v bool) {
	b, _ := json.Marshal(v)
	x.r.apply(litesource.Event{Interface: "HmIP-RF", Address: addr + ":0", Key: "CONFIG_PENDING", Value: b, TS: x.now.Add(at), Confirmed: true, Source: "event"}, true)
}

func (x *limitRig) stored() map[string]store.LowBatLimit {
	x.t.Helper()
	l, err := x.st.LowBatLimits(context.Background())
	if err != nil {
		x.t.Fatal(err)
	}
	return l
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// The LOW_BAT_LIMIT set on a device wins over the table's default; it is read where each
// interface keeps it, again after a CONFIG_PENDING fall and every LimitRefresh, written only when
// it changed, and a failed read keeps what is known.
func TestLowBatLimit(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(store.Config{AddonDir: t.TempDir(), Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	t0 := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC).UnixMilli()
	for _, d := range []store.Device{
		// the forum's motion detector: table default 2.4 V, set to 2.1 V on the device
		{Interface: "HmIP-RF", Address: "SMI55", Model: "HmIP-SMI55", VoltageDP: "0/OPERATING_VOLTAGE", LowBatDP: "0/LOW_BAT"},
		// MASTER not answered: the table's level
		{Interface: "HmIP-RF", Address: "WRC2", Model: "HmIP-WRC2", VoltageDP: "0/OPERATING_VOLTAGE", LowBatDP: "0/LOW_BAT"},
		// MASTER without LOW_BAT_LIMIT: the table's level
		{Interface: "HmIP-RF", Address: "SMI", Model: "HmIP-SMI", VoltageDP: "0/OPERATING_VOLTAGE", LowBatDP: "0/LOW_BAT"},
		// BidCos keeps it in the device's own MASTER, not :0
		{Interface: "BidCos-RF", Address: "RTDN", Model: "HM-CC-RT-DN", VoltageDP: "4/BATTERY_STATE", LowBatDP: "0/LOWBAT"},
		// no voltage: no low level to compare, never read
		{Interface: "BidCos-RF", Address: "SC", Model: "HM-Sec-SC-2", LowBatDP: "0/LOWBAT"},
	} {
		d.Power, d.FirstSeen, d.LastSeen = "unknown", t0, t0
		st.UpsertDevice(d)
	}
	st.Flush()
	src := &masterSource{master: map[string]map[string]any{
		"HmIP-RF/SMI55:0": {"LOW_BAT_LIMIT": 2.1, "ROUTER_MODULE_ENABLED": true},
		"HmIP-RF/SMI:0":   {"ROUTER_MODULE_ENABLED": false},
		"BidCos-RF/RTDN":  {"LOW_BAT_LIMIT": 2.3},
	}}
	x := newLimitRig(t, st, src)
	x.wantLow("SMI55", 2.4, "table", 0) // before the first read
	x.r.readLimits(ctx)
	if got, want := src.take(), []string{"BidCos-RF/RTDN/MASTER", "HmIP-RF/SMI55:0/MASTER", "HmIP-RF/SMI:0/MASTER", "HmIP-RF/WRC2:0/MASTER"}; !equal(got, want) {
		t.Fatalf("reads %v, want %v", got, want)
	}
	x.wantLow("SMI55", 2.1, "device", 2.4)
	x.wantLow("WRC2", 2.2, "table", 0)
	x.wantLow("SMI", 2.2, "table", 0)
	x.wantLow("RTDN", 2.3, "device", 2.1)
	l := x.stored()
	if len(l) != 2 || l["HmIP-RF.SMI55"].Value != 2.1 || l["HmIP-RF.SMI55"].Source != "device" || l["HmIP-RF.SMI55"].At != x.now.UnixMilli() || l["BidCos-RF.RTDN"].Value != 2.3 {
		t.Fatalf("stored %+v", l)
	}

	// nothing is due again before LimitRefresh
	if next := x.r.readLimits(ctx); next != LimitRefresh {
		t.Fatalf("next %v", next)
	}
	if got := src.take(); len(got) != 0 {
		t.Fatalf("read again: %v", got)
	}
	x.now = x.now.Add(time.Hour)
	if next := x.r.readLimits(ctx); next != LimitRefresh-time.Hour {
		t.Fatalf("next %v", next)
	}

	// the user sets 2.0 V in the WebUI: CONFIG_PENDING rises and falls, and the device alone is read
	src.set("HmIP-RF/SMI55:0", map[string]any{"LOW_BAT_LIMIT": 2.0})
	x.pending("SMI55", 0, true)
	if got := x.r.readLimits(ctx); got != LimitRefresh-time.Hour || len(src.take()) != 0 {
		t.Fatal("read while CONFIG_PENDING is still true")
	}
	x.pending("SMI55", time.Minute, false)
	x.r.readLimits(ctx)
	if got := src.take(); !equal(got, []string{"HmIP-RF/SMI55:0/MASTER"}) {
		t.Fatalf("reads %v", got)
	}
	x.wantLow("SMI55", 2.0, "device", 2.4)
	changedAt := x.now.UnixMilli()
	if s := x.stored()["HmIP-RF.SMI55"]; s.Value != 2.0 || s.At != changedAt {
		t.Fatalf("stored %+v", s)
	}

	// the same value again is not written
	x.now = x.now.Add(time.Hour)
	x.pending("SMI55", 0, true)
	x.pending("SMI55", time.Minute, false)
	x.r.readLimits(ctx)
	if s := x.stored()["HmIP-RF.SMI55"]; s.At != changedAt {
		t.Fatalf("rewritten: %+v", s)
	}
	// a CONFIG_PENDING that only says false (no rise seen) reads nothing
	x.pending("SMI", 0, false)
	src.take()
	x.r.readLimits(ctx)
	if got := src.take(); len(got) != 0 {
		t.Fatalf("read without a rise: %v", got)
	}

	// a day later every device is read again; one whose MASTER fails keeps its value
	src.set("HmIP-RF/SMI55:0", nil)
	x.now = x.now.Add(LimitRefresh)
	x.r.readLimits(ctx)
	if got := src.take(); len(got) != 4 {
		t.Fatalf("reads %v", got)
	}
	x.wantLow("SMI55", 2.0, "device", 2.4)

	// a restart knows the value before the first read
	y := newLimitRig(t, st, src)
	y.wantLow("SMI55", 2.0, "device", 2.4)
	y.wantLow("RTDN", 2.3, "device", 2.1)

	// the device has none any more (MASTER answers without it): back to the table, the row goes
	src.set("BidCos-RF/RTDN", map[string]any{})
	y.r.readLimits(ctx)
	y.wantLow("RTDN", 2.1, "table", 0)
	if _, ok := y.stored()["BidCos-RF.RTDN"]; ok {
		t.Fatal("RTDN's row stayed")
	}
	// 0 V on the device counts as none: the table's level
	src.set("HmIP-RF/SMI55:0", map[string]any{"LOW_BAT_LIMIT": 0.0})
	y.r.limitWant["HmIP-RF.SMI55"] = true
	y.r.readLimits(ctx)
	y.wantLow("SMI55", 2.4, "table", 0)
}

// A learn keeps the LOW_BAT_LIMIT known: the device row it builds anew carries it over.
func TestLowBatLimitSurvivesLearn(t *testing.T) {
	s := system(t)
	s.Values["HmIP-RF/WRC2:0/MASTER"] = map[string]any{"LOW_BAT_LIMIT": 2.05}
	st, err := store.Open(store.Config{AddonDir: t.TempDir(), Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	chg := changes.New(changes.Options{Store: st, Log: t.Logf})
	c := litesource.New(s.URL, addonkit.StaticToken("olt_test"))
	c.Log = t.Logf
	r := New(Options{Source: c, Store: st, Observer: chg, Log: t.Logf, ReadPause: time.Microsecond})
	ctx := context.Background()
	r.learn(ctx, nil)
	r.readLimits(ctx)
	check := func(when string) {
		t.Helper()
		v := find(r.Devices("en"), "WRC2")
		if v == nil || v.Profile.Low != 2.05 || v.Profile.LowSource != "device" {
			t.Fatalf("%s: %+v", when, v)
		}
	}
	check("after the read")
	r.learn(ctx, nil)
	check("after a second learn")
}
