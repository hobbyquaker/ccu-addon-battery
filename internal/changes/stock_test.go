package changes

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hobbyquaker/ccu-addon-battery/internal/detect"
	"github.com/hobbyquaker/ccu-addon-battery/internal/settings"
)

func stockOf(f *settings.File) map[string]int { return f.Get().Shopping.Stock }

func sameStock(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// A recorded change takes its batteries off the stock of their size; edits move the take,
// deleting or rejecting gives it back; imports and changes from before never take.
func TestStockTakenByRecordedChanges(t *testing.T) {
	s, st, c := setup(t, "")
	ctx := context.Background()
	c.ms = t0 + 10*day
	f, err := settings.Open(filepath.Join(t.TempDir(), "battery.json"))
	if err != nil {
		t.Fatal(err)
	}
	set := f.Get()
	set.Shopping.Stock = map[string]int{"AAA": 5, "LR44": 6}
	if err := f.Set(set); err != nil {
		t.Fatal(err)
	}
	want := func(step string, stock map[string]int) {
		t.Helper()
		if !sameStock(stockOf(f), stock) {
			t.Fatalf("%s: stock %v, want %v", step, stockOf(f), stock)
		}
	}
	taken := func(step string, id int64, keep map[string]int) {
		t.Helper()
		m, err := s.TakenStock(ctx, id)
		if err != nil || !sameStock(m, keep) {
			t.Fatalf("%s: change %d keeps %v (%v), want %v", step, id, m, err, keep)
		}
	}

	// a change from before the deduction existed: accepted, never took
	db, _ := st.DB()
	r, err := db.Exec(`INSERT INTO changes (interface, address, at, kind, rule, status, batteries, source, created_by, created_at, updated_at)
VALUES (?, ?, ?, 'manual', 'E', 'accepted', '[{"count":2,"type":"AAA"}]', 'manual', 'x', 1, 1)`, wrc2.Interface, wrc2.Address, t0-300*day)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := r.LastInsertId()

	s.SetStock(f)
	// recorded by hand: 2 x AAA taken
	o, err := s.Create(ctx, Input{Device: wrc2.Address, At: Time(t0), Batteries: []Battery{{Slot: 1, Count: 2, Type: "AAA"}}}, "alice", false)
	if err != nil || o.Status != "created" {
		t.Fatalf("%+v %v", o, err)
	}
	want("recorded", map[string]int{"AAA": 3, "LR44": 6})
	taken("recorded", o.ID, map[string]int{"AAA": 2})

	// a dry run takes nothing
	if _, err := s.Create(ctx, Input{Device: wrc2.Address, At: Time(t0 - 100*day), Batteries: []Battery{{Count: 2, Type: "AAA"}}}, "alice", true); err != nil {
		t.Fatal(err)
	}
	want("dry run", map[string]int{"AAA": 3, "LR44": 6})

	// edited to 4 x LR44: the AAA come back, the LR44 go
	bat := []Battery{{Slot: 1, Count: 4, Type: "LR44"}}
	if _, err := s.Update(ctx, o.ID, Patch{Batteries: &bat}); err != nil {
		t.Fatal(err)
	}
	want("edited", map[string]int{"AAA": 5, "LR44": 2})
	taken("edited", o.ID, map[string]int{"LR44": 4})

	// a note changes nothing
	if _, err := s.Update(ctx, o.ID, Patch{Note: ptr("x")}); err != nil {
		t.Fatal(err)
	}
	want("note", map[string]int{"AAA": 5, "LR44": 2})

	// more than in stock: the stock goes to 0, the change keeps what was there
	bat = []Battery{{Slot: 1, Count: 2, Type: "LR44"}, {Slot: 2, Count: 2, Type: "LR44"}, {Slot: 3, Count: 3, Type: "LR44"}}
	if _, err := s.Update(ctx, o.ID, Patch{Batteries: &bat}); err != nil {
		t.Fatal(err)
	}
	want("more than in stock", map[string]int{"AAA": 5})
	taken("more than in stock", o.ID, map[string]int{"LR44": 6})

	// a size with no stock, or none known, takes nothing
	bat = []Battery{{Count: 1, Type: "CR2032"}, {Count: 2, Type: ""}, {Count: 1, Type: "fixed"}}
	if _, err := s.Update(ctx, o.ID, Patch{Batteries: &bat}); err != nil {
		t.Fatal(err)
	}
	want("unknown sizes", map[string]int{"AAA": 5, "LR44": 6})
	taken("unknown sizes", o.ID, map[string]int{})

	// deleted: what it keeps comes back
	bat = []Battery{{Count: 2, Type: "AAA"}}
	if _, err := s.Update(ctx, o.ID, Patch{Batteries: &bat}); err != nil {
		t.Fatal(err)
	}
	want("before the delete", map[string]int{"AAA": 3, "LR44": 6})
	if err := s.Delete(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	want("deleted", map[string]int{"AAA": 5, "LR44": 6})
	if m, _ := s.TakenStock(ctx, o.ID); len(m) != 0 {
		t.Fatalf("the deleted change keeps %v", m)
	}

	// an import is history: it takes nothing
	if o, err := s.Create(ctx, Input{Device: wrc2.Address, At: Time(t0 - 200*day), Batteries: []Battery{{Count: 2, Type: "AAA"}}, Source: "import", ExternalID: "r1"}, "script", false); err != nil || o.Status != "created" {
		t.Fatalf("%+v %v", o, err)
	}
	want("import", map[string]int{"AAA": 5, "LR44": 6})

	// the change from before: edited or deleted, it never touches the stock
	bat = []Battery{{Count: 4, Type: "LR44"}}
	if _, err := s.Update(ctx, old, Patch{Batteries: &bat}); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, old); err != nil {
		t.Fatal(err)
	}
	want("old change", map[string]int{"AAA": 5, "LR44": 6})

	// a detection confirmed from the inbox without batteries takes what the device takes (the
	// HmIP-WRC2: 2 x AAA); rejected afterwards, they come back; confirmed again, taken again
	s.Observe(ctx, wrc2, detect.Obs{TS: c.ms, Voltage: f64(3.0)})
	r, err = db.Exec(`INSERT INTO changes (interface, address, at, kind, rule, status, batteries, source, created_by, created_at, updated_at)
VALUES (?, ?, ?, 'detected', 'B', 'pending', '[]', 'detector', '', 1, 1)`, wrc2.Interface, wrc2.Address, t0-50*day)
	if err != nil {
		t.Fatal(err)
	}
	det, _ := r.LastInsertId()
	if _, err := s.Update(ctx, det, Patch{Status: ptr(StatusAccepted)}); err != nil {
		t.Fatal(err)
	}
	want("confirmed", map[string]int{"AAA": 3, "LR44": 6})
	if _, err := s.Update(ctx, det, Patch{Status: ptr(StatusRejected)}); err != nil {
		t.Fatal(err)
	}
	want("rejected", map[string]int{"AAA": 5, "LR44": 6})
	if _, err := s.Update(ctx, det, Patch{Status: ptr(StatusAccepted)}); err != nil {
		t.Fatal(err)
	}
	want("confirmed again", map[string]int{"AAA": 3, "LR44": 6})

	// a manual entry for a detection merges into it: the batteries given replace the profile's
	r, _ = db.Exec(`INSERT INTO changes (interface, address, at, kind, rule, status, batteries, source, created_by, created_at, updated_at)
VALUES (?, ?, ?, 'detected', 'C', 'pending', '[]', 'detector', '', 1, 1)`, contact.Interface, contact.Address, t0-20*day)
	merged, _ := r.LastInsertId()
	if o, err := s.Create(ctx, Input{Device: contact.Address, At: Time(t0 - 20*day + h), Batteries: []Battery{{Count: 1, Type: "LR44"}}}, "alice", false); err != nil || o.Status != "merged" || o.ID != merged {
		t.Fatalf("%+v %v", o, err)
	}
	want("merged", map[string]int{"AAA": 3, "LR44": 5})

	// without a stock to take from (SetStock never called) nothing happens
	s2, _, _ := setup(t, "")
	if o, err := s2.Create(ctx, Input{Device: wrc2.Address, At: Time(t0), Batteries: []Battery{{Count: 2, Type: "AAA"}}}, "alice", false); err != nil || o.Status != "created" {
		t.Fatalf("%+v %v", o, err)
	}
}

func f64(v float64) *float64 { return &v }
