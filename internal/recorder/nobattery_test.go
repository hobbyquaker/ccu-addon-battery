package recorder

import (
	"context"
	"testing"
	"time"

	"github.com/hobbyquaker/ccu-addon-battery/internal/changes"
)

// A reading no battery gives (forum, Werner, 2026-12-13: an HB-Sec-RHS-3 says 0-0.5 V with its
// low-battery flag while the battery is out and until its first cyclic message after the change):
// the view says no_battery, not low; the voltage back above the one before opens a candidate
// (rule F), and the flag the dip came with is no trigger of its own.
func TestNoBatteryReading(t *testing.T) {
	x := newSupplyRig(t, nil)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		x.report("WRC2", time.Duration(i)*24*time.Hour, "OPERATING_VOLTAGE", 2.5)
		x.report("WRC2", time.Duration(i)*24*time.Hour+time.Millisecond, "LOW_BAT", false)
	}
	out := 5 * 24 * time.Hour
	x.report("WRC2", out, "OPERATING_VOLTAGE", 0.4)
	x.report("WRC2", out+time.Millisecond, "LOW_BAT", true)
	v := x.view("WRC2")
	if !v.NoBattery || v.VoltageLow || v.LowBat == nil || !*v.LowBat {
		t.Fatalf("dip: no_battery %v voltage_low %v low_bat %v", v.NoBattery, v.VoltageLow, v.LowBat)
	}
	if l, _ := x.chg.List(ctx, changes.Filter{Statuses: []string{changes.StatusCandidate}}); len(l) != 0 {
		t.Fatalf("a candidate at the dip: %+v", l)
	}
	x.report("WRC2", out+3*time.Hour, "OPERATING_VOLTAGE", 2.9)
	x.report("WRC2", out+3*time.Hour+time.Millisecond, "LOW_BAT", false)
	v = x.view("WRC2")
	if v.NoBattery || v.VoltageLow {
		t.Fatalf("back: no_battery %v voltage_low %v", v.NoBattery, v.VoltageLow)
	}
	l, _ := x.chg.List(ctx, changes.Filter{Statuses: []string{changes.StatusCandidate}})
	if len(l) != 1 || l[0].Rule != "F" || l[0].At != x.t0.Add(out+3*time.Hour).UnixMilli() {
		t.Fatalf("candidate: %+v", l)
	}
}
