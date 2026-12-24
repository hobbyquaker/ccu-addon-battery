// Package detect is the battery change detector: pure, no I/O, no clock. It takes one device's
// reports in time order (Observe) and the passing of time (Tick) and answers what it found.
//
// A trigger - BOOTED going true (rule A), a voltage jump over the 30-day maximum to the fresh
// level (B), the low-battery flag clearing (C), the first report at a fresh level after days of
// silence (D), the voltage coming back from a reading no battery gives (F: the battery was out) -
// makes a *candidate*. Re-seating the same half-used cells sets BOOTED and lifts
// their voltage for a while (2.8 -> 3.1 V measured on an HmIP-WRC2), so a candidate is only
// offered when the voltage still holds the fresh level a confirmation window later; otherwise it
// is discarded as a boot or a recovery. A device without a voltage is offered when its
// low-battery flag stayed clear through the window. Nothing here books a change: the user
// answers a candidate (already while it is being checked) or an offered one in the inbox, and an
// answer ends the candidate (Drop). docs/detection.md describes the rules.
package detect

import (
	"math"
	"strings"
	"time"

	"github.com/hobbyquaker/ccu-addon-battery/internal/batteries"
)

// Params are the detector's windows.
type Params struct {
	// Window is how long after the last trigger the voltage must still hold the fresh level
	// (24 h by default). A device reporting once a day is decided at its first report after it.
	Window time.Duration
	// Debounce: one change per device per Debounce (24 h); a trigger within it of an offered
	// change is ignored, a trigger while a candidate is open attaches to it.
	Debounce time.Duration
	// Expire: a voltage device with no reading after the window is offered anyway after Expire
	// (7 days), with low confidence and the reason "unconfirmed".
	Expire time.Duration
	// Silence is rule D's "days without a report" (2 days).
	Silence time.Duration
	// GapBefore: an UNREACH gap that ended within GapBefore of a jump makes it high confidence
	// (1 h).
	GapBefore time.Duration
	// MaxSpan is the span of the voltage maximum rule B compares with (30 days).
	MaxSpan time.Duration
	// MinLow: rule C fires only when the low-battery flag was set for at least MinLow (1 h). Weak
	// cells set the flag under the load of a transmission and clear it a minute later; that is
	// no change.
	MinLow time.Duration
}

// DefaultParams are the defaults named above.
func DefaultParams() Params {
	return Params{Window: 24 * time.Hour, Debounce: 24 * time.Hour, Expire: 7 * 24 * time.Hour, Silence: 48 * time.Hour, GapBefore: time.Hour, MaxSpan: 30 * 24 * time.Hour, MinLow: time.Hour}
}

func (p Params) withDefaults() Params {
	d := DefaultParams()
	if p.Window <= 0 {
		p.Window = d.Window
	}
	if p.Debounce <= 0 {
		p.Debounce = d.Debounce
	}
	if p.Expire <= 0 {
		p.Expire = d.Expire
	}
	if p.Expire < p.Window {
		p.Expire = p.Window
	}
	if p.Silence <= 0 {
		p.Silence = d.Silence
	}
	if p.GapBefore <= 0 {
		p.GapBefore = d.GapBefore
	}
	if p.MaxSpan <= 0 {
		p.MaxSpan = d.MaxSpan
	}
	if p.MinLow <= 0 {
		p.MinLow = d.MinLow
	}
	return p
}

// Levels are the device's pack levels (from its battery profile). Fresh 0 means the device
// reports no voltage the detector can use; only rules A and C run then.
type Levels struct {
	Fresh float64 `json:"fresh,omitempty"`
	Step  float64 `json:"step,omitempty"`
	// Low is the pack's low level (0: not known); a reading below half of it is no battery's
	// (batteries.NoBattery).
	Low float64 `json:"-"`
}

// Obs is one report of a device: the fields that came, nil for the others. Seed marks a value
// that was read or restored rather than reported live (the start-up read, a sweep, an entry the
// system restored): it updates the state and can confirm a candidate, but never triggers one.
type Obs struct {
	TS      int64 // Unix ms
	Voltage *float64
	LowBat  *bool
	Booted  *bool
	Unreach *bool
	Seed    bool
}

// Evidence is what the detector saw, kept with the change.
type Evidence struct {
	Triggers         []string `json:"triggers"`
	VoltageBefore    *float64 `json:"voltage_before,omitempty"`
	MaxBefore        *float64 `json:"max_before,omitempty"`
	VoltageAfter     *float64 `json:"voltage_after,omitempty"`
	VoltageConfirmed *float64 `json:"voltage_confirmed,omitempty"`
	ConfirmedAt      int64    `json:"confirmed_at,omitempty"`
	LowBatBefore     *bool    `json:"low_bat_before,omitempty"`
	Booted           bool     `json:"booted,omitempty"`
	UnreachGapS      int64    `json:"unreach_gap_s,omitempty"`
	SilenceS         int64    `json:"silence_s,omitempty"`
	Fresh            float64  `json:"fresh,omitempty"`
	Step             float64  `json:"step,omitempty"`
	WindowS          int64    `json:"window_s,omitempty"`
	LastTrigger      int64    `json:"last_trigger"`
	// Reason says why a candidate was discarded (boot, recovered, low-again) or offered
	// without a confirmation (unconfirmed).
	Reason string `json:"reason,omitempty"`
}

// Candidate is a possible change waiting for its confirmation.
type Candidate struct {
	At       int64    `json:"at"`
	Evidence Evidence `json:"evidence"`
}

// Kinds of results.
const (
	Opened    = "candidate" // a new candidate opened
	Attached  = "attached"  // a trigger attached to the open candidate
	Offered   = "pending"   // the candidate goes into the inbox
	Discarded = "discarded" // logged as a boot or a recovery, not a change
)

// Result is what Observe and Tick found.
type Result struct {
	Kind       string
	Candidate  Candidate
	Rule       string // the rules that fired, "A+B"
	Confidence string // high | medium | low, on Offered
}

// Detector is one device's detector.
type Detector struct {
	P Params
	L Levels

	hist         []point
	lastV        *float64
	lastVTS      int64
	lastVLive    bool // lastV was reported, not read (Obs.Seed)
	lowBat       *bool
	lowBatPrev   *bool // the flag before its last change, and when it changed (a dip takes it back)
	lowBatTS     int64 // since when the flag stands
	lowPrevTS    int64 // since when the flag before it stood
	booted       *bool
	unreach      *bool
	unreachSince int64
	gapEnd       int64
	gapS         int64
	lastReport   int64
	burst        int64 // the first report after a silence, and its silence
	burstSilence int64
	dipAt        int64 // a reading no battery gives came (the battery was out), 0: none since the last real one
	open         *Candidate
	lastChange   int64
}

type point struct {
	ts int64
	v  float64
}

// burstSpan: the fields of one status report arrive as separate events within this span.
const burstSpan = 10_000

const eps = 1e-6

// New makes a detector.
func New(p Params, l Levels) *Detector { return &Detector{P: p.withDefaults(), L: l} }

// Open is the open candidate, nil when none.
func (d *Detector) Open() *Candidate {
	if d.open == nil {
		return nil
	}
	c := *d.open
	return &c
}

// Restore sets what a restart would have lost: the open candidate and the time of the last
// change (for the debounce). The reports since then are replayed by Observe with Seed set.
func (d *Detector) Restore(open *Candidate, lastChange int64) {
	if open != nil {
		c := *open
		d.open = &c
	}
	d.lastChange = lastChange
}

// SetLastChange tells the detector about a change the user or an import recorded, so the
// debounce counts from it.
func (d *Detector) SetLastChange(at int64) {
	if at > d.lastChange {
		d.lastChange = at
	}
}

// Drop forgets the open candidate (the user decided it, or a manual change took its place).
func (d *Detector) Drop() { d.open = nil }

func (d *Detector) max30(ts int64) *float64 {
	var m *float64
	for _, p := range d.hist {
		if p.ts < ts-d.P.MaxSpan.Milliseconds() || p.ts >= ts {
			continue
		}
		if m == nil || p.v > *m {
			v := p.v
			m = &v
		}
	}
	return m
}

// Observe takes one report and answers what it found (most often nothing).
func (d *Detector) Observe(o Obs) []Result {
	var out []Result
	// a silence before this report starts a burst rule D looks at
	if d.lastReport > 0 && o.TS-d.lastReport >= d.P.Silence.Milliseconds() {
		d.burst, d.burstSilence = o.TS, o.TS-d.lastReport
	}
	// a reading no battery gives (batteries.NoBattery: 0-0.5 V of a 3 V cell, while it is out or
	// just back in) is no level of the cells: it neither triggers, nor decides, nor becomes the
	// voltage before a trigger or a part of the 30-day maximum; the next real one may be rule F
	noBat := o.Voltage != nil && batteries.NoBattery(*o.Voltage, d.L.Fresh, d.L.Low)
	var trig []string
	if !o.Seed && d.lastReport > 0 && !noBat {
		if o.Booted != nil && *o.Booted && d.booted != nil && !*d.booted {
			trig = append(trig, "A")
		}
		if o.Voltage != nil && d.L.Fresh > 0 {
			v := *o.Voltage
			if m := d.max30(o.TS); m != nil && v >= *m+d.L.Step-eps && v >= d.L.Fresh-eps {
				trig = append(trig, "B")
			} else if d.burst > 0 && o.TS-d.burst <= burstSpan && d.lastV != nil && v >= d.L.Fresh-eps && v >= *d.lastV+d.L.Step/2-eps {
				trig = append(trig, "D")
			}
			if d.dipAt > 0 && (d.lastV == nil || v >= *d.lastV+d.L.Step/2-eps) {
				// back from "no battery" above the voltage before it: other cells went in (the
				// same cells re-seated come back at their level and trigger nothing)
				trig = append(trig, "F")
			}
		}
		if o.LowBat != nil && !*o.LowBat && d.lowBat != nil && *d.lowBat && o.TS-d.lowBatTS >= d.P.MinLow.Milliseconds() {
			// a flag that stood for less than MinLow is a flap of weak cells under load
			trig = append(trig, "C")
		}
	}
	if d.open != nil && o.LowBat != nil && *o.LowBat && !o.Seed && d.dipAt == 0 {
		// the flag came back: whatever lifted the voltage, it was not fresh cells
		out = append(out, d.decide(o.TS, nil, "low-again"))
	}
	if len(trig) > 0 {
		out = append(out, d.trigger(o, trig)...)
	}
	if d.open != nil && o.Voltage != nil && !noBat && !o.Seed && d.open.Evidence.VoltageAfter == nil && o.TS >= d.open.At {
		// the first reading after a trigger that came without one (BOOTED before the voltage);
		// a value that was read, not reported, may be the one from before the trigger
		v := *o.Voltage
		d.open.Evidence.VoltageAfter = &v
		out = append(out, Result{Kind: Attached, Candidate: *d.open, Rule: strings.Join(d.open.Evidence.Triggers, "+")})
	}
	// the state
	if noBat && d.dipAt == 0 {
		d.dipAt = o.TS
		if d.lowBatTS > 0 && o.TS >= d.lowBatTS && o.TS-d.lowBatTS <= burstSpan && d.lowBat != nil && *d.lowBat {
			// the flag came with the dip, just before it: it is the dip's, not the cells'
			d.lowBat, d.lowBatTS = copyB(d.lowBatPrev), d.lowPrevTS
		}
	}
	if o.Voltage != nil && !noBat {
		d.dipAt = 0
		v := *o.Voltage
		d.lastV, d.lastVTS, d.lastVLive = &v, o.TS, !o.Seed
		d.hist = append(d.hist, point{o.TS, v})
		cut := o.TS - d.P.MaxSpan.Milliseconds()
		i := 0
		for i < len(d.hist) && d.hist[i].ts < cut {
			i++
		}
		d.hist = d.hist[i:]
	}
	if o.LowBat != nil && !(*o.LowBat && d.dipAt > 0) {
		// a flag set while the voltage says "no battery" is the dip's, not the cells': rule C
		// looks at the flag of the cells before it
		b := *o.LowBat
		if d.lowBat == nil || *d.lowBat != b {
			d.lowBatPrev, d.lowPrevTS, d.lowBatTS = copyB(d.lowBat), d.lowBatTS, o.TS
		}
		d.lowBat = &b
	}
	if o.Booted != nil {
		b := *o.Booted
		d.booted = &b
	}
	if o.Unreach != nil {
		b := *o.Unreach
		if b && (d.unreach == nil || !*d.unreach) {
			d.unreachSince = o.TS
		}
		if !b && d.unreach != nil && *d.unreach && d.unreachSince > 0 {
			d.gapEnd, d.gapS = o.TS, (o.TS-d.unreachSince)/1000
		}
		d.unreach = &b
	}
	if o.TS > d.lastReport {
		d.lastReport = o.TS
	}
	// a reading after the window decides a voltage candidate
	if d.open != nil && d.L.Fresh > 0 && o.Voltage != nil && !noBat && o.TS >= d.open.Evidence.LastTrigger+d.P.Window.Milliseconds() {
		v := *o.Voltage
		out = append(out, d.decide(o.TS, &v, ""))
	}
	if d.noLift(o.TS) {
		out = append(out, d.decide(o.TS, nil, "boot"))
	}
	return out
}

// noLift says whether the open candidate is a restart and nothing else: BOOTED alone opened it,
// the status report it came with is through (burstSpan, so a low-battery flag clearing in the
// same report has attached), and the voltage of that report is not half a step above the one
// before. A device restarts after a firmware update or a reset with the cells it had; cells that
// read no higher than before are not fresh ones, and waiting for the window would only leave a
// "change from 2.7 V to 2.7 V" in the inbox for a day.
func (d *Detector) noLift(ts int64) bool {
	if d.open == nil || d.L.Fresh <= 0 {
		return false
	}
	ev := d.open.Evidence
	if len(ev.Triggers) != 1 || ev.Triggers[0] != "A" || ev.VoltageBefore == nil || ev.VoltageAfter == nil {
		return false
	}
	return ts >= ev.LastTrigger+burstSpan && *ev.VoltageAfter < *ev.VoltageBefore+d.L.Step/2-eps
}

func (d *Detector) trigger(o Obs, trig []string) []Result {
	if d.open != nil {
		ev := &d.open.Evidence
		for _, t := range trig {
			if !has(ev.Triggers, t) {
				ev.Triggers = append(ev.Triggers, t)
			}
		}
		if has(trig, "A") {
			ev.Booted = true
		}
		if ev.VoltageAfter == nil && o.Voltage != nil {
			ev.VoltageAfter = copyF(o.Voltage)
		}
		if o.TS-d.open.At <= d.P.Debounce.Milliseconds() && o.TS > ev.LastTrigger {
			ev.LastTrigger = o.TS
		}
		return []Result{{Kind: Attached, Candidate: *d.open, Rule: strings.Join(ev.Triggers, "+")}}
	}
	if d.lastChange > 0 && o.TS-d.lastChange < d.P.Debounce.Milliseconds() && o.TS >= d.lastChange {
		return nil
	}
	before, after := copyF(d.lastV), copyF(o.Voltage)
	if n := len(d.hist); after == nil && d.lastV != nil && d.lastVLive && o.TS >= d.lastVTS && o.TS-d.lastVTS <= burstSpan && n >= 2 && d.hist[n-1].ts == d.lastVTS {
		// the voltage of this very status report came before its BOOTED or low-battery flag:
		// it is the reading after the trigger, and the one before it is the reading before
		after, before = copyF(d.lastV), copyF(&d.hist[n-2].v)
	}
	ev := Evidence{Triggers: trig, VoltageBefore: before, MaxBefore: d.max30(o.TS), LowBatBefore: copyB(d.lowBat),
		Booted: has(trig, "A"), Fresh: d.L.Fresh, Step: d.L.Step, WindowS: int64(d.P.Window / time.Second), LastTrigger: o.TS, VoltageAfter: after}
	if d.gapEnd > 0 && o.TS-d.gapEnd <= d.P.GapBefore.Milliseconds() {
		ev.UnreachGapS = d.gapS
	}
	if d.burst > 0 && o.TS-d.burst <= burstSpan {
		ev.SilenceS = d.burstSilence / 1000
	}
	d.open = &Candidate{At: o.TS, Evidence: ev}
	return []Result{{Kind: Opened, Candidate: *d.open, Rule: strings.Join(trig, "+")}}
}

// Tick lets time pass: a device without a voltage is offered when the window passed without the
// low-battery flag coming back; a voltage device with no reading after the window is offered,
// unconfirmed, after Expire.
func (d *Detector) Tick(now int64) []Result {
	if d.open == nil {
		return nil
	}
	ev := d.open.Evidence
	if d.noLift(now) {
		return []Result{d.decide(now, nil, "boot")}
	}
	if d.L.Fresh == 0 && now >= ev.LastTrigger+d.P.Window.Milliseconds() {
		return []Result{d.decide(now, nil, "")}
	}
	if d.L.Fresh > 0 && now >= ev.LastTrigger+d.P.Expire.Milliseconds() {
		return []Result{d.decide(now, nil, "unconfirmed")}
	}
	return nil
}

func (d *Detector) decide(ts int64, v *float64, reason string) Result {
	c := *d.open
	d.open = nil
	ev := &c.Evidence
	ev.ConfirmedAt = ts
	rule := strings.Join(ev.Triggers, "+")
	if reason == "low-again" || reason == "boot" {
		ev.Reason = reason
		return Result{Kind: Discarded, Candidate: c, Rule: rule}
	}
	if reason == "unconfirmed" {
		ev.Reason = reason
		d.lastChange = c.At
		return Result{Kind: Offered, Candidate: c, Rule: rule, Confidence: "low"}
	}
	lowBefore := ev.LowBatBefore != nil && *ev.LowBatBefore
	if v == nil {
		// no voltage: the flag stayed clear through the window
		d.lastChange = c.At
		conf := "low"
		if has(ev.Triggers, "A") && lowBefore {
			conf = "high"
		}
		return Result{Kind: Offered, Candidate: c, Rule: rule, Confidence: conf}
	}
	vv := *v
	ev.VoltageConfirmed = &vv
	before := ev.VoltageBefore
	if before == nil {
		before = ev.MaxBefore
	}
	held := vv >= d.L.Fresh-eps && (before == nil || vv >= *before+d.L.Step/2-eps)
	if !held && has(ev.Triggers, "F") && ev.VoltageBefore != nil && vv >= *ev.VoltageBefore+d.L.Step-eps {
		// the battery was out and the voltage still holds a full step above the one before: new
		// cells, even where the device reads them below the table's fresh level (a self-built
		// HB-Sec-RHS-3 says 2.8-2.9 V for a new CR2477, the table 2.95 V)
		held = true
	}
	if !held && ev.VoltageBefore != nil && vv >= *ev.VoltageBefore+d.L.Step-eps && vv >= d.L.Fresh-2*d.L.Step-eps &&
		(lowBefore || ev.Booted || ev.UnreachGapS > 0 || ev.SilenceS > 0) {
		// the cells were low, or the device was off or away, and a window later the voltage still
		// holds a full step above the one before and comes within two steps of the fresh level:
		// new cells the device reads below the table's fresh level (an HmIP-SWDM says 2.8 V for
		// new AAA cells a day after the change, the table 2.96 V). The same cells re-seated fall
		// back to their level within the window; a recovery of low cells stays far below fresh.
		held = true
	}
	if !held {
		ev.Reason = "recovered"
		if has(ev.Triggers, "A") && !has(ev.Triggers, "B") && !has(ev.Triggers, "D") && !has(ev.Triggers, "F") {
			ev.Reason = "boot"
		}
		// the readings of the recovery were no level of the cells: out of the maximum rule B
		// compares with, or they would mask a real change in the next 30 days
		kept := d.hist[:0]
		for _, p := range d.hist {
			if p.ts < c.At || p.ts >= ts {
				kept = append(kept, p)
			}
		}
		d.hist = kept
		return Result{Kind: Discarded, Candidate: c, Rule: rule}
	}
	d.lastChange = c.At
	jump := before == nil || vv >= *before+d.L.Step-eps
	conf := "low"
	switch {
	case has(ev.Triggers, "A") && (jump || lowBefore):
		conf = "high"
	case has(ev.Triggers, "B") && ev.UnreachGapS > 0:
		conf = "high"
	case has(ev.Triggers, "A"), has(ev.Triggers, "B"), has(ev.Triggers, "C"), has(ev.Triggers, "F"):
		conf = "medium"
	}
	return Result{Kind: Offered, Candidate: c, Rule: rule, Confidence: conf}
}

func has(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func copyF(f *float64) *float64 {
	if f == nil {
		return nil
	}
	v := *f
	return &v
}

func copyB(b *bool) *bool {
	if b == nil {
		return nil
	}
	v := *b
	return &v
}

// Round rounds a voltage to the 0.01 V the devices report, for display.
func Round(v float64) float64 { return math.Round(v*100) / 100 }
