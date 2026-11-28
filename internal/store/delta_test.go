package store

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func dev(i int) (string, string) { return "HmIP-RF", "DEV" + string(rune('A'+i)) }

// histRows queues n samples, an event and a current row of one device.
func histRows(s *Store, addr string, from int64, n int, v float64) {
	for i := 0; i < n; i++ {
		s.AddSample(Sample{Interface: "HmIP-RF", Address: addr, TS: from + int64(i), Voltage: f64(v), LowBat: b(false), Source: "live"})
	}
	s.AddEvent(Event{Interface: "HmIP-RF", Address: addr, TS: from, Key: "BOOTED", Value: "true"})
	s.PutCurrent(Current{Interface: "HmIP-RF", Address: addr, Voltage: f64(v), VoltageTS: from + int64(n), LowBat: b(false), LastReport: from + int64(n)})
}

func rowCounts(t *testing.T, s *Store) map[string]int64 {
	t.Helper()
	c, err := s.Counts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A write interval appends the new history rows to the change log - the database does not take
// them - and every reader sees them; the next start takes the log in and removes it.
func TestDeltaAppendAndReplay(t *testing.T) {
	s, dir := testStore(t, nil)
	ctx := context.Background()
	s.UpsertDevice(Device{Interface: "HmIP-RF", Address: "DEVA", Model: "HmIP-WRC2", FirstSeen: 1, LastSeen: 1})
	histRows(s, "DEVA", 1000, 3, 2.9)
	if h := s.Health(); h.Pending != 6 || h.Delta != 0 {
		t.Fatalf("before the write: %+v", h)
	}
	if err := s.Persist(); err != nil {
		t.Fatal(err)
	}
	h := s.Health()
	if h.Pending != 0 || h.Delta != 5 || h.DeltaBytes == 0 || h.Flushes != 1 || h.Merges != 0 {
		t.Fatalf("after the write: %+v", h)
	}
	if c := rowCounts(t, s); c["devices"] != 1 || c["samples"] != 0 || c["events"] != 0 || c["current"] != 0 {
		t.Fatalf("the device row goes into the database, the histories into the log: %v", c)
	}
	st, err := os.Stat(DeltaPath(s.Path()))
	if err != nil || st.Size() != h.DeltaBytes {
		t.Fatalf("the log: %v %v", err, st)
	}
	// the readers see the log's rows
	rows, err := s.Samples(ctx, "HmIP-RF", "DEVA", 0, 0)
	if err != nil || len(rows) != 3 || rows[2].TS != 1002 || *rows[0].LowBat {
		t.Fatalf("samples: %v %+v", err, rows)
	}
	if rows, _ := s.Samples(ctx, "HmIP-RF", "DEVA", 1001, 1001); len(rows) != 1 {
		t.Fatalf("a span: %+v", rows)
	}
	if last, _ := s.LastSample(ctx, "HmIP-RF", "DEVA"); last == nil || last.TS != 1002 {
		t.Fatalf("last sample: %+v", last)
	}
	if cur, _ := s.Currents(ctx); len(cur) != 1 || cur[0].LastReport != 1003 {
		t.Fatalf("currents: %+v", cur)
	}
	// a second write appends only what is new
	histRows(s, "DEVA", 2000, 2, 2.8)
	if err := s.Persist(); err != nil {
		t.Fatal(err)
	}
	if h2 := s.Health(); h2.Delta != 9 || h2.DeltaBytes <= h.DeltaBytes {
		t.Fatalf("the second append: %+v", h2)
	}
	// a write with nothing new writes nothing
	before := s.Health().Flushes
	if err := s.Persist(); err != nil || s.Health().Flushes != before {
		t.Fatal("an empty write wrote")
	}
	// the stop appends the RAM rows; the start takes the log in
	histRows(s, "DEVA", 3000, 1, 2.7)
	s.Close()
	s2, err := Open(Config{AddonDir: dir, Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if c := rowCounts(t, s2); c["samples"] != 6 || c["events"] != 3 || c["current"] != 1 {
		t.Fatalf("after the start: %v", c)
	}
	if _, err := os.Stat(DeltaPath(s2.Path())); !os.IsNotExist(err) {
		t.Fatalf("the log after the start: %v", err)
	}
	if cur, _ := s2.Currents(ctx); len(cur) != 1 || *cur[0].Voltage != 2.7 {
		t.Fatalf("the newest current row wins: %+v", cur)
	}
}

// A power cut during an append leaves a line cut off: the start drops it, and only it.
func TestDeltaTornTail(t *testing.T) {
	for _, tc := range []struct {
		name  string
		harm  func(t *testing.T, path string)
		want  int64 // samples after the start
		event int64
	}{
		{"cut off", func(t *testing.T, path string) {
			b, _ := os.ReadFile(path)
			os.WriteFile(path, b[:len(b)-7], 0o640) // the last line: the second batch's current row
		}, 6, 2},
		{"a bad CRC in the middle", func(t *testing.T, path string) {
			b, _ := os.ReadFile(path)
			lines := bytes.SplitAfter(b, []byte("\n"))
			// header, 3 samples, event, current of the first batch: line 8 is the second batch's third sample
			lines[8][0] ^= 1
			os.WriteFile(path, bytes.Join(lines, nil), 0o640)
		}, 5, 1},
		{"garbage appended", func(t *testing.T, path string) {
			f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			f.WriteString("deadbeef [\"s\"]\nno crc at all\n")
			f.Close()
		}, 6, 2},
		{"a header that is cut off", func(t *testing.T, path string) {
			os.WriteFile(path, []byte("0000"), 0o640)
		}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s, err := Open(Config{AddonDir: dir, Log: t.Logf})
			if err != nil {
				t.Fatal(err)
			}
			histRows(s, "DEVA", 1000, 3, 2.9)
			s.Persist()
			histRows(s, "DEVA", 2000, 3, 2.8)
			s.Persist()
			path := DeltaPath(s.Path())
			s.mu.Lock()
			s.db.Close() // a power cut: nothing more is written
			s.db = nil
			s.mu.Unlock()
			tc.harm(t, path)
			var logged strings.Builder
			s2, err := Open(Config{AddonDir: dir, Log: func(f string, a ...any) { logged.WriteString(f + "\n") }})
			if err != nil {
				t.Fatal(err)
			}
			defer s2.Close()
			c := rowCounts(t, s2)
			if c["samples"] != tc.want || c["events"] != tc.event {
				t.Fatalf("after the start: %v, log %s", c, logged.String())
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("the log stays after the start")
			}
		})
	}
}

// The intake records the log's id with the rows; a log whose removal a power cut prevented is
// recognised at the next start and not taken in twice.
func TestDeltaTakenInOnce(t *testing.T) {
	s, dir := testStore(t, nil)
	histRows(s, "DEVA", 1000, 2, 2.9)
	if err := s.Persist(); err != nil {
		t.Fatal(err)
	}
	path := DeltaPath(s.Path())
	kept, _ := os.ReadFile(path)
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	if h := s.Health(); h.Delta != 0 || h.DeltaBytes != 0 || h.Merges != 1 || h.LastMerge == nil {
		t.Fatalf("after the intake: %+v", h)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the log stays after the intake")
	}
	if c := rowCounts(t, s); c["events"] != 1 || c["samples"] != 2 {
		t.Fatalf("taken in: %v", c)
	}
	s.Close()
	os.WriteFile(path, kept, 0o640) // the removal "did not happen"
	s2, err := Open(Config{AddonDir: dir, Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if c := rowCounts(t, s2); c["events"] != 1 {
		t.Fatalf("the event was taken in twice: %v", c)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the known log was not removed")
	}
	// a new log after the intake gets a new id and a file of its own
	histRows(s2, "DEVA", 5000, 1, 2.9)
	s2.Persist()
	d, err := readDelta(path)
	if err != nil || d.ID == "" || len(d.Recs) != 3 || bytes.HasPrefix(kept, []byte(d.ID)) {
		t.Fatalf("the new log: %v %+v", err, d)
	}
}

// The log is taken in when it is MergeAge old or MergeBytes long, at a write.
func TestDeltaDue(t *testing.T) {
	clock := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	s, err := Open(Config{AddonDir: t.TempDir(), Log: t.Logf, Now: func() time.Time { return clock }, MergeAge: 48 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	histRows(s, "DEVA", 1, 1, 2.9)
	s.Persist()
	clock = clock.Add(47 * time.Hour)
	histRows(s, "DEVA", 2, 1, 2.9)
	s.Persist()
	if h := s.Health(); h.Merges != 0 || h.Delta != 6 {
		t.Fatalf("not due yet: %+v", h)
	}
	clock = clock.Add(time.Hour)
	s.Persist() // nothing new, but the log is due
	if h := s.Health(); h.Merges != 1 || h.Delta != 0 {
		t.Fatalf("due by age: %+v", h)
	}
	if c := rowCounts(t, s); c["samples"] != 2 {
		t.Fatalf("taken in: %v", c)
	}

	s2, err := Open(Config{AddonDir: t.TempDir(), Log: t.Logf, MergeBytes: 300})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	histRows(s2, "DEVA", 1, 5, 2.9)
	s2.Persist()
	if h := s2.Health(); h.Merges != 1 || h.Delta != 0 {
		t.Fatalf("due by length: %+v", h)
	}
	// an append that left the log in doubt: the next write takes it in instead
	histRows(s2, "DEVA", 100, 1, 2.9)
	s2.mu.Lock()
	s2.delta.broken = true
	s2.mu.Unlock()
	if err := s2.Persist(); err != nil || s2.Health().Merges != 2 {
		t.Fatalf("a log in doubt: %v %+v", err, s2.Health())
	}
}

// A device row, a slot list or a current row that waits is replaced by a newer one of the same
// device; the order of the rest holds (a retirement between two upserts stays undone).
func TestQueueReplaces(t *testing.T) {
	s, _ := testStore(t, nil)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		s.UpsertDevice(Device{Interface: "HmIP-RF", Address: "DEVA", Model: "M" + string(rune('0'+i)), FirstSeen: 1, LastSeen: int64(i)})
		s.PutSlots("HmIP-RF", "DEVA", []Slot{{Count: i + 1, Type: "AA"}})
		s.PutCurrent(Current{Interface: "HmIP-RF", Address: "DEVA", Voltage: f64(2.5 + float64(i)/10), LastReport: int64(i)})
	}
	if h := s.Health(); h.Pending != 3 {
		t.Fatalf("one row of each: %+v", h)
	}
	s.RetireDevice("HmIP-RF", "DEVA", 50)
	s.UpsertDevice(Device{Interface: "HmIP-RF", Address: "DEVA", Model: "M9", FirstSeen: 1, LastSeen: 60})
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	devs, _ := s.Devices(ctx)
	if len(devs) != 1 || devs[0].Model != "M9" || devs[0].RetiredAt != 0 {
		t.Fatalf("devices: %+v", devs)
	}
	db, _ := s.DB()
	var n, count int
	db.QueryRow(`SELECT COUNT(*), MAX(count) FROM slots`).Scan(&n, &count)
	if n != 1 || count != 3 {
		t.Fatalf("slots: %d rows, count %d", n, count)
	}
	if cur, _ := s.Currents(ctx); len(cur) != 1 || cur[0].LastReport != 2 {
		t.Fatalf("current: %+v", cur)
	}
	// many replaced rows compact the queue
	for i := 0; i < 300; i++ {
		s.UpsertDevice(Device{Interface: "HmIP-RF", Address: "DEVA", Model: "MX", FirstSeen: 1, LastSeen: int64(i)})
	}
	s.mu.Lock()
	ql := len(s.queue)
	s.mu.Unlock()
	if ql > 200 || s.Health().Pending != 1 {
		t.Fatalf("the queue holds %d entries, pending %d", ql, s.Health().Pending)
	}
	// a cap on the device rows drops the oldest
	s3, err := Open(Config{AddonDir: t.TempDir(), Log: t.Logf, MaxQueue: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close()
	for i := 0; i < 4; i++ {
		_, a := dev(i)
		s3.UpsertDevice(Device{Interface: "HmIP-RF", Address: a, FirstSeen: 1, LastSeen: 1})
	}
	if h := s3.Health(); h.Pending != 2 || h.Dropped != 2 {
		t.Fatalf("capped: %+v", h)
	}
}

// A sample in the log at the millisecond of one in the database replaces it, as the write does.
func TestSamplesOverlay(t *testing.T) {
	s, _ := testStore(t, nil)
	ctx := context.Background()
	s.AddSample(Sample{Interface: "HmIP-RF", Address: "DEVA", TS: 10, Voltage: f64(2.9), Source: "live"})
	s.AddSample(Sample{Interface: "HmIP-RF", Address: "DEVA", TS: 30, Voltage: f64(2.7), Source: "live"})
	s.Flush()
	s.AddSample(Sample{Interface: "HmIP-RF", Address: "DEVA", TS: 20, Voltage: f64(2.8), Source: "live"})
	s.AddSample(Sample{Interface: "HmIP-RF", Address: "DEVA", TS: 30, Voltage: f64(2.6), Source: "live"})
	s.AddSample(Sample{Interface: "HmIP-RF", Address: "DEVB", TS: 40, Voltage: f64(3.0), Source: "live"})
	rows, err := s.Samples(ctx, "HmIP-RF", "DEVA", 0, 0)
	if err != nil || len(rows) != 3 || rows[1].TS != 20 || *rows[2].Voltage != 2.6 {
		t.Fatalf("overlay: %v %+v", err, rows)
	}
	if last, _ := s.LastSample(ctx, "HmIP-RF", "DEVA"); last == nil || *last.Voltage != 2.6 {
		t.Fatalf("last: %+v", last)
	}
	if last, _ := s.LastSample(ctx, "HmIP-RF", "DEVB"); last == nil || last.TS != 40 {
		t.Fatalf("last of a device only in RAM: %+v", last)
	}
	if last, _ := s.LastSample(ctx, "HmIP-RF", "DEVC"); last != nil {
		t.Fatalf("no rows: %+v", last)
	}
}

// A copy of the files taken while the store runs - what a power cut leaves - opens with every row
// of the last write, whatever lay in RAM is lost, and nothing is torn.
func TestPowerCutCopy(t *testing.T) {
	s, dir := testStore(t, nil)
	s.UpsertDevice(Device{Interface: "HmIP-RF", Address: "DEVA", Model: "HmIP-WRC2", FirstSeen: 1, LastSeen: 1})
	histRows(s, "DEVA", 1000, 50, 2.9)
	s.Flush()
	histRows(s, "DEVA", 2000, 5, 2.8)
	s.Persist()
	histRows(s, "DEVA", 3000, 7, 2.7) // in RAM only at the "power cut"
	cut := t.TempDir()
	os.MkdirAll(filepath.Join(cut, "var"), 0o750)
	for _, suffix := range []string{"", "-wal", DeltaSuffix} {
		src := filepath.Join(dir, "var", FileName+suffix)
		in, err := os.Open(src)
		if err != nil {
			if suffix == "-wal" {
				continue
			}
			t.Fatal(err)
		}
		out, _ := os.Create(filepath.Join(cut, "var", FileName+suffix))
		io.Copy(out, in)
		in.Close()
		out.Close()
	}
	s2, err := Open(Config{AddonDir: cut, Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if c := rowCounts(t, s2); c["samples"] != 55 || c["events"] != 2 || c["devices"] != 1 {
		t.Fatalf("after the cut: %v", c)
	}
	db, _ := s2.DB()
	var res string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&res); err != nil || res != "ok" {
		t.Fatalf("integrity: %v %s", err, res)
	}
}

// An append that cannot be made keeps the rows in RAM and marks the store degraded; the next
// write that can, makes it.
func TestDeltaAppendFails(t *testing.T) {
	s, _ := testStore(t, nil)
	histRows(s, "DEVA", 1000, 2, 2.9)
	path := DeltaPath(s.Path())
	os.Mkdir(path, 0o750) // a directory where the log goes
	if err := s.Persist(); err == nil {
		t.Fatal("an append onto a directory succeeded")
	}
	if h := s.Health(); h.State != "degraded" || h.Pending != 4 || h.Delta != 0 {
		t.Fatalf("after the failed append: %+v", h)
	}
	os.Remove(path)
	if err := s.Persist(); err != nil {
		t.Fatal(err)
	}
	if h := s.Health(); h.State != "ok" || h.Pending != 0 || h.Delta != 4 {
		t.Fatalf("after the append: %+v", h)
	}
}

// Every record survives its encoding.
func TestRecordCoding(t *testing.T) {
	for _, r := range []rec{
		{kind: 's', s: Sample{Interface: "HmIP-RF", Address: "A", TS: 5, Voltage: f64(2.95), LowBat: b(true), Source: "seed"}},
		{kind: 's', s: Sample{Interface: "BidCos-RF", Address: "B", TS: 6, Source: "live"}},
		{kind: 'e', e: Event{Interface: "HmIP-RF", Address: "A", TS: 7, Key: "UNREACH", Value: "false"}},
		{kind: 'c', c: Current{Interface: "HmIP-RF", Address: "A", Voltage: f64(3.1), VoltageTS: 9, VoltageStatus: "NORMAL", LowBat: b(false), LowBatSince: 3, Unreach: b(true), UnreachSince: 4, Booted: b(false), LastReport: 10}},
	} {
		got, err := decodeRec(r.encode())
		if err != nil {
			t.Fatal(err)
		}
		if string(got.encode()) != string(r.encode()) {
			t.Fatalf("%s != %s", got.encode(), r.encode())
		}
	}
	for _, bad := range []string{`[]`, `{}`, `["x",1]`, `["s","a"]`, `["e","","",1,"k","v"]`, `[1]`, `["s","a","b","ts",null,null,"live"]`} {
		if _, err := decodeRec([]byte(bad)); err == nil {
			t.Errorf("%s decoded", bad)
		}
	}
}
