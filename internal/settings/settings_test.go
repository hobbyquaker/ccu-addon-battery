package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "etc", "battery.json")
	f, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if d := f.Get(); d.Shopping.Days != 90 || len(d.Notify.Events) != 3 || d.Notify.Channel != "" {
		t.Fatalf("defaults: %+v", d)
	}
	// other keys of the file survive a save
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(`{"storage": {"location": "userfs"}, "detection": {"window_hours": 24}}`), 0o644)
	s := Defaults()
	s.Shopping.Days = 30
	s.Shopping.Stock = map[string]int{"AA": 4, "AAA": 0}
	s.Notify = Notify{Channel: "ntfy", URL: "https://ntfy.sh/", Topic: "home", Events: []string{"due", "low", "low"}, Language: "en"}
	if err := f.Set(s); err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	b, _ := os.ReadFile(p)
	if json.Unmarshal(b, &doc) != nil || doc["storage"] == nil || doc["detection"] == nil || doc["shopping"] == nil || doc["notify"] == nil {
		t.Fatalf("file: %s", b)
	}
	g := f.Get()
	if g.Shopping.Days != 30 || g.Shopping.Stock["AA"] != 4 || len(g.Shopping.Stock) != 1 || g.Notify.URL != "https://ntfy.sh" || strings.Join(g.Notify.Events, ",") != "due,low" {
		t.Fatalf("saved: %+v", g)
	}
	// re-read
	f2, err := Open(p)
	if err != nil || f2.Get().Notify.Topic != "home" || f2.Get().Shopping.Days != 30 {
		t.Fatalf("reopen: %+v %v", f2.Get(), err)
	}
	// a copy, not the inside
	g.Shopping.Stock["AA"] = 99
	if f.Get().Shopping.Stock["AA"] != 4 {
		t.Fatal("Get must copy")
	}
}

func TestValidate(t *testing.T) {
	bad := []Settings{
		{Shopping: Shopping{Days: 0}},
		{Shopping: Shopping{Days: 10, Stock: map[string]int{"": 1}}},
		{Shopping: Shopping{Days: 10, Stock: map[string]int{"AA": -1}}},
		{Shopping: Shopping{Days: 10}, Notify: Notify{Channel: "sms"}},
		{Shopping: Shopping{Days: 10}, Notify: Notify{Channel: "webhook", URL: "ftp://x"}},
		{Shopping: Shopping{Days: 10}, Notify: Notify{Channel: "webhook", URL: "not a url"}},
		{Shopping: Shopping{Days: 10}, Notify: Notify{Channel: "ntfy", URL: "https://ntfy.sh"}},
		{Shopping: Shopping{Days: 10}, Notify: Notify{Channel: "ntfy", URL: "https://ntfy.sh", Topic: "a/b"}},
		{Shopping: Shopping{Days: 10}, Notify: Notify{Channel: "webhook", URL: "https://x", Headers: map[string]string{"Bad Name": "v"}}},
		{Shopping: Shopping{Days: 10}, Notify: Notify{Events: []string{"boom"}}},
		{Shopping: Shopping{Days: 10, Kinds: map[string]Kind{"": {Vendor: "Varta"}}}},
		{Shopping: Shopping{Days: 10, Kinds: map[string]Kind{"AA": {Vendor: strings.Repeat("x", 81)}}}},
		{Shopping: Shopping{Days: 10, Kinds: map[string]Kind{"AA": {Product: strings.Repeat("x", 81)}}}},
		{Shopping: Shopping{Days: 10, Kinds: map[string]Kind{"AA": {PriceCents: ptr(-1)}}}},
		{Shopping: Shopping{Days: 10, Kinds: map[string]Kind{"AA": {PriceCents: ptr(MaxPriceCents + 1)}}}},
	}
	for i, s := range bad {
		if err := s.Validate(); err == nil {
			t.Errorf("case %d passed: %+v", i, s)
		}
	}
	ok := Settings{Shopping: Shopping{Days: 10}, Notify: Notify{Channel: "webhook", URL: "http://127.0.0.1:8099/hook/", Language: "fr"}}
	if err := ok.Validate(); err != nil || ok.Notify.URL != "http://127.0.0.1:8099/hook" || ok.Notify.Language != "de" || len(ok.Notify.Events) != 0 {
		t.Errorf("ok: %+v %v", ok, err)
	}
}

func ptr(n int) *int { return &n }

// The kind in stock per size: trimmed, an empty one cleared, saved and read back, copied by Get.
func TestKinds(t *testing.T) {
	p := filepath.Join(t.TempDir(), "etc", "battery.json")
	f, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if k := f.Get().Shopping.Kinds; k == nil || len(k) != 0 {
		t.Fatalf("defaults: %#v", k)
	}
	s := f.Get()
	s.Shopping.Kinds = map[string]Kind{
		"AA":  {Vendor: " Varta ", Product: " Longlife Power", PriceCents: ptr(45)},
		"AAA": {},                   // empty: cleared
		"CR2": {PriceCents: ptr(0)}, // a price of 0 is a price
	}
	if err := f.Set(s); err != nil {
		t.Fatal(err)
	}
	g := f.Get()
	if len(g.Shopping.Kinds) != 2 || g.Shopping.Kinds["AA"].Vendor != "Varta" || g.Shopping.Kinds["AA"].Product != "Longlife Power" || *g.Shopping.Kinds["AA"].PriceCents != 45 || *g.Shopping.Kinds["CR2"].PriceCents != 0 {
		t.Fatalf("saved: %#v", g.Shopping.Kinds)
	}
	*g.Shopping.Kinds["AA"].PriceCents = 99
	g.Shopping.Kinds["AA"] = Kind{Vendor: "x"}
	if k := f.Get().Shopping.Kinds["AA"]; k.Vendor != "Varta" || *k.PriceCents != 45 {
		t.Fatalf("Get must copy: %#v", k)
	}
	// a restart reads them back
	f2, err := Open(p)
	if err != nil || f2.Get().Shopping.Kinds["AA"].Product != "Longlife Power" {
		t.Fatalf("reopen: %#v %v", f2.Get().Shopping.Kinds, err)
	}
	// a file of an older version has no kinds: none, not an error
	os.WriteFile(p, []byte(`{"shopping": {"days": 30, "stock": {"AA": 2}}}`), 0o644)
	f3, err := Open(p)
	if err != nil || f3.Get().Shopping.Kinds == nil || len(f3.Get().Shopping.Kinds) != 0 || f3.Get().Shopping.Stock["AA"] != 2 {
		t.Fatalf("old file: %#v %v", f3.Get().Shopping, err)
	}
}

func TestAdjustStock(t *testing.T) {
	p := filepath.Join(t.TempDir(), "etc", "battery.json")
	f, _ := Open(p)
	s := Defaults()
	s.Shopping.Stock = map[string]int{"LR44": 6, "AA": 2}
	s.Shopping.Kinds = map[string]Kind{"AA": {Vendor: "Varta"}}
	if err := f.Set(s); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		delta   map[string]int
		applied map[string]int
		stock   map[string]int
	}{
		{"a take", map[string]int{"LR44": -4}, map[string]int{"LR44": -4}, map[string]int{"LR44": 2, "AA": 2}},
		{"never below 0", map[string]int{"LR44": -4, "AA": -1}, map[string]int{"LR44": -2, "AA": -1}, map[string]int{"AA": 1}},
		{"a size not in stock takes nothing", map[string]int{"CR2032": -1}, map[string]int{}, map[string]int{"AA": 1}},
		{"a give", map[string]int{"LR44": 2, "CR2032": 1}, map[string]int{"LR44": 2, "CR2032": 1}, map[string]int{"AA": 1, "LR44": 2, "CR2032": 1}},
		{"at most 10000", map[string]int{"AA": 20000}, map[string]int{"AA": 9999}, map[string]int{"AA": 10000, "LR44": 2, "CR2032": 1}},
		{"nothing, a bad type", map[string]int{"": 3, "AA": 0}, map[string]int{}, map[string]int{"AA": 10000, "LR44": 2, "CR2032": 1}},
	} {
		got, err := f.AdjustStock(c.delta)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !sameInts(got, c.applied) || !sameInts(f.Get().Shopping.Stock, c.stock) {
			t.Fatalf("%s: applied %v, stock %v", c.name, got, f.Get().Shopping.Stock)
		}
	}
	// saved, the kinds and the rest kept
	f2, err := Open(p)
	if err != nil || !sameInts(f2.Get().Shopping.Stock, map[string]int{"AA": 10000, "LR44": 2, "CR2032": 1}) || f2.Get().Shopping.Kinds["AA"].Vendor != "Varta" {
		t.Fatalf("reopen: %+v %v", f2.Get().Shopping, err)
	}
	// a file that cannot be written: an error, nothing changed
	f.Path = filepath.Join(t.TempDir(), "missing", "\x00", "battery.json")
	if _, err := f.AdjustStock(map[string]int{"AA": -1}); err == nil || f.Get().Shopping.Stock["AA"] != 10000 {
		t.Fatalf("unwritable: %v %v", err, f.Get().Shopping.Stock)
	}
}

func sameInts(a, b map[string]int) bool {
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
