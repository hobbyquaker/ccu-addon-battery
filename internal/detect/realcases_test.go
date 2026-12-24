package detect

import "testing"

const minute = int64(60_000)

// Levels of the cases below, as the battery table gives them: 2x AAA and 1x AAA alkaline.
var (
	twoAAA = Levels{Fresh: 2.96, Step: 0.24}
	oneAAA = Levels{Fresh: 1.48, Step: 0.12}
)

// Three battery changes and one battery that was not changed, as a system recorded them (other
// timestamps). Two real changes ended as "boot": the devices read new cells below the table's
// fresh level a day later. A door contact without a voltage cleared its low-battery flag a minute
// after setting it, twice, and each time that was offered as a change.
func TestRecordedCases(t *testing.T) {
	cases := []struct {
		name   string
		levels Levels
		steps  []step
		// want is the kind of the last result (Offered, Discarded) or "" for no result at all
		want       string
		rule, conf string
		reason     string
	}{
		{
			// a window contact on 2x AAA: low for days, away for two days, then the new cells.
			// The report that ends the gap still carries the old reading and the cleared flag,
			// BOOTED (true since an earlier boot) comes with 3.0 V two seconds later; a day later
			// the device reads 2.8 V.
			name:   "window contact 2xAAA, low before, 2.0 -> 2.8 V",
			levels: twoAAA,
			steps: seq(
				[]step{
					// the previous change: BOOTED stays true from here, 3.0 V is the 30-day maximum
					{o: Obs{TS: t0 - 18*day, Booted: b(true), Voltage: f(3.0), LowBat: b(false)}},
					{o: Obs{TS: t0 - 17*day, Voltage: f(2.8)}},
					{o: Obs{TS: t0 - 12*day, Voltage: f(2.6)}},
					{o: Obs{TS: t0 - 8*day, Voltage: f(2.4)}},
					{o: Obs{TS: t0 - 6*day, Voltage: f(2.2), LowBat: b(true)}},
					{o: Obs{TS: t0 - 5*day, Voltage: f(2.0), LowBat: b(true)}},
					{o: Obs{TS: t0 - 4*day, Unreach: b(true)}},
					// the system's sweep reads the cached values: no silence for rule D
					{o: Obs{TS: t0 - 2*day, Voltage: f(2.0), LowBat: b(true), Seed: true}},
					{o: Obs{TS: t0 - day, Voltage: f(2.0), LowBat: b(true), Seed: true}},
					{o: Obs{TS: t0, LowBat: b(false), Unreach: b(false)}},
					{o: Obs{TS: t0 + 1, Voltage: f(2.0)}},
					{o: Obs{TS: t0 + 2000, Booted: b(true)}},
					{o: Obs{TS: t0 + 2001, Voltage: f(3.0)}},
					{o: Obs{TS: t0 + 18*h, Voltage: f(2.8)}},
					{o: Obs{TS: t0 + 25*h, Voltage: f(2.8)}},
				},
			),
			want: Offered, rule: "C", conf: "medium",
		},
		{
			// a window contact on one AAA: 1.1-1.2 V for weeks, away for 12.7 h, back with BOOTED
			// and 1.3 V, which holds
			name:   "window contact 1xAAA, unreach gap, 1.1 -> 1.3 V",
			levels: oneAAA,
			steps: seq(
				daily(t0-20*day, 19, 1.2),
				[]step{
					{o: Obs{TS: t0 - day + h, Voltage: f(1.1), Booted: b(false), LowBat: b(false), Unreach: b(false)}},
					{o: Obs{TS: t0 - 12*h - 42*minute, Unreach: b(true)}},
				},
				report(t0, 1.3, false, true),
				report(t0+24*h+5*minute, 1.3, false, false),
			),
			want: Offered, rule: "A", conf: "high",
		},
		{
			// a door contact with nothing but LOWBAT: the flag stands for 17 s, then three days
			// later for 70 s. Weak cells under load, no change.
			name:   "door contact LOWBAT only, two flaps",
			levels: Levels{},
			steps: []step{
				{o: Obs{TS: t0 - 50*day, LowBat: b(false)}},
				{o: Obs{TS: t0, LowBat: b(true)}},
				{o: Obs{TS: t0 + 17_000, LowBat: b(false)}},
				{o: Obs{TS: t0 + 2*day}, tick: true},
				{o: Obs{TS: t0 + 3*day, LowBat: b(true)}},
				{o: Obs{TS: t0 + 3*day + 70_000, LowBat: b(false)}},
				{o: Obs{TS: t0 + 5*day}, tick: true},
			},
			want: "",
		},
		{
			// the same door contact when the cells are changed after a low phase of two days
			name:   "door contact LOWBAT only, change after a low phase",
			levels: Levels{},
			steps: []step{
				{o: Obs{TS: t0 - 50*day, LowBat: b(false)}},
				{o: Obs{TS: t0, LowBat: b(true)}},
				{o: Obs{TS: t0 + 17_000, LowBat: b(false)}},
				{o: Obs{TS: t0 + 3*day, LowBat: b(true)}},
				{o: Obs{TS: t0 + 5*day, LowBat: b(false)}},
				{o: Obs{TS: t0 + 6*day + minute}, tick: true},
			},
			want: Offered, rule: "C", conf: "low",
		},
		{
			// a flap shorter than an hour on a voltage device opens nothing either
			name:   "voltage device, flag for 13 minutes",
			levels: twoAAA,
			steps: seq(daily(t0-10*day, 10, 2.3), []step{
				{o: Obs{TS: t0, Voltage: f(2.2), LowBat: b(true)}},
				{o: Obs{TS: t0 + 13*minute, Voltage: f(2.1), LowBat: b(false)}},
				{o: Obs{TS: t0 + 2*day, Voltage: f(2.1)}},
			}),
			want: "",
		},
		{
			// low cells re-seated: BOOTED and a lift, but a day later far below fresh
			name:   "low cells re-seated stay a boot",
			levels: twoAAA,
			steps: seq(daily(t0-10*day, 5, 2.3), []step{
				{o: Obs{TS: t0 - 5*day, Voltage: f(2.1), LowBat: b(true), Booted: b(false)}},
			},
				report(t0, 2.7, false, true),
				report(t0+25*h, 2.4, false, false),
			),
			want: Discarded, rule: "A+C", reason: "boot",
		},
		{
			// half-used cells re-seated after a short gap: back to their level within the window
			name:   "half-used cells re-seated after a gap stay a boot",
			levels: twoAAA,
			steps: seq(daily(t0-10*day, 10, 2.7), []step{
				{o: Obs{TS: t0 - 10*minute, Booted: b(false), Unreach: b(true)}},
				{o: Obs{TS: t0 - minute, Unreach: b(false)}},
			},
				report(t0, 2.95, false, true),
				report(t0+25*h, 2.75, false, false),
			),
			want: Discarded, rule: "A", reason: "boot",
		},
		{
			// the flag clears but the voltage does not hold: no BOOTED, so not a "boot"
			name:   "flag cleared, voltage falls back",
			levels: twoAAA,
			steps: seq(daily(t0-10*day, 10, 2.3), []step{
				{o: Obs{TS: t0 - 2*day, Voltage: f(2.2), LowBat: b(true)}},
				{o: Obs{TS: t0, Voltage: f(2.3), LowBat: b(false)}},
				{o: Obs{TS: t0 + 25*h, Voltage: f(2.2)}},
			}),
			want: Discarded, rule: "C", reason: "recovered",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := New(DefaultParams(), c.levels)
			rs := run(d, c.steps)
			var final []Result
			for _, r := range rs {
				if r.Kind == Offered || r.Kind == Discarded {
					final = append(final, r)
				}
			}
			if c.want == "" {
				if len(rs) != 0 || d.Open() != nil {
					t.Fatalf("want nothing, got %v (open %v)", kinds(rs), d.Open())
				}
				return
			}
			if len(final) != 1 {
				t.Fatalf("want one decision, got %v", kinds(rs))
			}
			r := final[0]
			if r.Kind != c.want || r.Rule != c.rule || r.Confidence != c.conf || r.Candidate.Evidence.Reason != c.reason {
				t.Fatalf("got %s rule %q conf %q reason %q, evidence %+v", r.Kind, r.Rule, r.Confidence, r.Candidate.Evidence.Reason, r.Candidate.Evidence)
			}
			if d.Open() != nil {
				t.Fatal("still open")
			}
		})
	}
}
