package snapshot

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hobbyquaker/ccu-addon-battery/internal/store"
	"github.com/hobbyquaker/ccu-addon-kit/go/addonkit/backup"
)

func quiet(string, ...any) {}

func noMounts() []store.Mount { return nil }

// fill opens the store at addonDir, writes one device and closes it.
func fill(t *testing.T, addonDir string, mounts func() []store.Mount, model string) *store.Store {
	t.Helper()
	st, err := store.Open(store.Config{AddonDir: addonDir, Log: quiet, Mounts: mounts})
	if err != nil {
		t.Fatal(err)
	}
	st.UpsertDevice(store.Device{Interface: "HmIP-RF", Address: "000A", Model: model, Power: "battery"})
	if err := st.Flush(); err != nil {
		t.Fatal(err)
	}
	return st
}

func model(t *testing.T, path string) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var m string
	if err := db.QueryRow("SELECT model FROM devices WHERE address = '000A'").Scan(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestHookAndRestore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	// nothing yet: no snapshot, no error
	if msg, err := Hook(ctx, dir, noMounts, nil); err != nil || !strings.Contains(msg, "no database yet") {
		t.Fatal(msg, err)
	}
	st := fill(t, dir, noMounts, "HmIP-SWDO")
	defer st.Close()
	// the hook runs while the daemon has the file open (WAL)
	msg, err := Hook(ctx, dir, noMounts, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := For(dir)
	if !strings.Contains(msg, "snapshot of") || model(t, s.Path()) != "HmIP-SWDO" || !s.Tagged() {
		t.Fatalf("%s, tagged %v", msg, s.Tagged())
	}
	if _, by, ok := s.Own(); !ok || by != backup.ByHook {
		t.Fatal("the hook's own snapshot")
	}
	// the restore program leaves the system's own snapshot alone (a backup may be taking it)
	if r, err := Restore(dir, noMounts, true, quiet); r != backup.Mine || err != nil {
		t.Fatal(r, err)
	}
	st.Close()

	// a restore onto a new system: var/ was not in the backup, the staging was
	fresh := t.TempDir()
	os.MkdirAll(filepath.Join(fresh, Staging), 0o750)
	copyFile(t, s.Path(), filepath.Join(fresh, Staging, store.FileName))
	if r, err := Restore(fresh, noMounts, true, quiet); r != backup.Restored || err != nil {
		t.Fatal(r, err)
	}
	if model(t, filepath.Join(fresh, "var", store.FileName)) != "HmIP-SWDO" {
		t.Fatal("restored")
	}
	if _, err := os.Stat(filepath.Join(fresh, Staging, store.FileName)); err == nil {
		t.Fatal("the restore program empties the staging")
	}
}

func TestRestoreNewerLiveAndDaemon(t *testing.T) {
	dir := t.TempDir()
	s := For(dir)
	os.MkdirAll(s.Staging, 0o750)
	os.WriteFile(s.Path(), []byte("old snapshot"), 0o600)
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(s.Path(), old, old)
	st := fill(t, dir, noMounts, "HmIP-WTH-2")
	st.Close()
	// the daemon's own call keeps the snapshot (the daily copy elsewhere); the live file is newer
	if r, err := Restore(dir, noMounts, false, quiet); r != backup.Kept || err != nil {
		t.Fatal(r, err)
	}
	if _, err := os.Stat(s.Path()); err != nil {
		t.Fatal("the daemon keeps the snapshot")
	}
	if model(t, filepath.Join(dir, "var", store.FileName)) != "HmIP-WTH-2" {
		t.Fatal("the live file stays")
	}
}

func TestRestoreStickMissing(t *testing.T) {
	ctx := context.Background()
	dir, stick := t.TempDir(), t.TempDir()
	mounts := func() []store.Mount { return []store.Mount{{Path: stick, Label: "STICK"}} }
	if err := store.SaveLocation(settingsPath(dir), store.Location{ID: "usb:STICK", Folder: "battery"}); err != nil {
		t.Fatal(err)
	}
	st := fill(t, dir, mounts, "HM-Sec-SC-2")
	if _, err := Hook(ctx, dir, mounts, nil); err != nil {
		t.Fatal(err)
	}
	st.Close()
	// a restore onto a system without the stick: the snapshot comes back, the marker does not
	fresh := t.TempDir()
	os.MkdirAll(filepath.Join(fresh, Staging), 0o750)
	os.MkdirAll(filepath.Join(fresh, "etc"), 0o750)
	copyFile(t, For(dir).Path(), filepath.Join(fresh, Staging, store.FileName))
	copyFile(t, settingsPath(dir), settingsPath(fresh))
	if r, err := Restore(fresh, noMounts, true, quiet); r != backup.Restored || err != nil {
		t.Fatal(r, err)
	}
	loc, _ := store.LoadLocation(settingsPath(fresh))
	if loc.ID != "userfs" || model(t, filepath.Join(fresh, "var", store.FileName)) != "HM-Sec-SC-2" {
		t.Fatalf("the database is on the user partition now: %+v", loc)
	}
	var n Notice
	b, _ := os.ReadFile(noticePath(fresh))
	if json.Unmarshal(b, &n) != nil || n.Label != "STICK" {
		t.Fatalf("notice %s", b)
	}
	r := &Runner{AddonDir: fresh, Log: quiet}
	r.Init()
	if st := r.Status(); st.Notice == nil || st.Notice.Label != "STICK" {
		t.Fatalf("status %+v", st)
	}
}

func TestRunnerModes(t *testing.T) {
	ctx := context.Background()
	t.Run("daily", func(t *testing.T) {
		t.Setenv("INVOCATION_ID", "")
		dir := t.TempDir()
		st := fill(t, dir, noMounts, "HmIP-SMI")
		defer st.Close()
		r := &Runner{AddonDir: dir, Store: st, Log: quiet}
		r.Init()
		if r.Status().Mode != "daily" || For(dir).Tagged() {
			t.Fatalf("%+v", r.Status())
		}
		r.Check(ctx, 24*time.Hour)
		s := For(dir)
		if r.Status().Last == nil || !s.Tagged() || model(t, s.Path()) != "HmIP-SMI" {
			t.Fatalf("%+v", r.Status())
		}
		// fresh enough: no new copy
		fi, _ := os.Stat(s.Path())
		r.Check(ctx, 24*time.Hour)
		fi2, _ := os.Stat(s.Path())
		if !fi.ModTime().Equal(fi2.ModTime()) {
			t.Fatal("a snapshot younger than a day stays")
		}
		// the RAM batch is in the daemon's copy: it writes the batch first
		st.UpsertDevice(store.Device{Interface: "HmIP-RF", Address: "000A", Model: "HmIP-SMI55", Power: "battery"})
		r.Check(ctx, 0)
		if model(t, s.Path()) != "HmIP-SMI55" {
			t.Fatal("the batch was not in the snapshot")
		}
		// a restart: the own snapshot counts, the tag stays
		r2 := &Runner{AddonDir: dir, Store: st, Log: quiet}
		r2.Init()
		if r2.Status().Last == nil || !s.Tagged() {
			t.Fatal("restart")
		}
	})
	t.Run("system", func(t *testing.T) {
		dir := t.TempDir()
		st := fill(t, dir, noMounts, "HmIP-SMI")
		defer st.Close()
		// a daily copy from before the system took over
		t.Setenv("INVOCATION_ID", "")
		(&Runner{AddonDir: dir, Store: st, Log: quiet}).Check(ctx, 0)
		t.Setenv("INVOCATION_ID", "1234")
		if r, err := Restore(dir, noMounts, true, quiet); err != nil || r != backup.Mine {
			t.Fatal(r, err)
		}
		r := &Runner{AddonDir: dir, Store: st, Log: quiet}
		r.Init()
		s := For(dir)
		if r.Status().Mode != "system" || !s.Tagged() {
			t.Fatalf("%+v", r.Status())
		}
		if _, err := os.Stat(s.Path()); err == nil {
			t.Fatal("the addon's own daily copy goes once the system takes the snapshots")
		}
		r.Run(ctx) // returns at once
	})
	t.Run("restored untags", func(t *testing.T) {
		t.Setenv("INVOCATION_ID", "")
		dir := t.TempDir()
		s := For(dir)
		s.Tag()
		r := &Runner{AddonDir: dir, Log: quiet}
		r.Init()
		if s.Tagged() {
			t.Fatal("no snapshot of the addon's own covers the database: untagged")
		}
	})
}

// The age of the addon's own copy is the user's: 1 day by default, 7 for a weekly copy; the
// setting keeps the file's other keys.
func TestCopyDays(t *testing.T) {
	t.Setenv("INVOCATION_ID", "")
	dir := t.TempDir()
	if err := store.SaveLocation(settingsPath(dir), store.Location{ID: "userfs"}); err != nil {
		t.Fatal(err)
	}
	r := &Runner{AddonDir: dir, Log: quiet}
	r.Init()
	if st := r.Status(); st.CopyDays != 1 || r.maxAge() != 24*time.Hour {
		t.Fatalf("default: %+v %s", st, r.maxAge())
	}
	if err := r.SetCopyDays(3); err == nil {
		t.Fatal("3 days accepted")
	}
	if err := r.SetCopyDays(7); err != nil {
		t.Fatal(err)
	}
	if st := r.Status(); st.CopyDays != 7 || r.maxAge() != 7*24*time.Hour {
		t.Fatalf("weekly: %+v %s", st, r.maxAge())
	}
	r2 := &Runner{AddonDir: dir, Log: quiet}
	r2.Init()
	if r2.Status().CopyDays != 7 {
		t.Fatalf("after a restart: %+v", r2.Status())
	}
	if loc, err := store.LoadLocation(settingsPath(dir)); err != nil || loc.ID != "userfs" {
		t.Fatalf("the location: %v %v", loc, err)
	}
	if (&Runner{AddonDir: dir, MaxAge: time.Hour}).maxAge() != time.Hour {
		t.Fatal("MaxAge wins")
	}
	os.WriteFile(settingsPath(dir), []byte(`{"backup_copy_days": 5}`), 0o640)
	if loadCopyDays(dir) != 1 {
		t.Fatal("5 days is not a choice: the default")
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// histStore opens a store at dir with a device in the database and samples in the change log.
func histStore(t *testing.T, dir string) *store.Store {
	t.Helper()
	st := fill(t, dir, noMounts, "HmIP-SWDO")
	for i := 0; i < 3; i++ {
		st.AddSample(store.Sample{Interface: "HmIP-RF", Address: "000A", TS: int64(1000 + i), Voltage: ptr(1.4), Source: "live"})
	}
	if err := st.Persist(); err != nil {
		t.Fatal(err)
	}
	return st
}

func ptr(v float64) *float64 { return &v }

func samples(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM samples").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The hook asks the daemon for its RAM rows, copies the change log first and the database next;
// a restore brings both back, and the start takes the log in.
func TestHookCarriesTheChangeLog(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st := histStore(t, dir)
	defer st.Close()
	st.AddSample(store.Sample{Interface: "HmIP-RF", Address: "000A", TS: 2000, Voltage: ptr(1.3), Source: "live"})
	asked := 0
	msg, err := Hook(ctx, dir, noMounts, func(context.Context) error { asked++; return st.Persist() })
	if err != nil || asked != 1 || !strings.Contains(msg, "change log") {
		t.Fatal(msg, err, asked)
	}
	if samples(t, For(dir).Path()) != 0 {
		t.Fatal("the snapshot of the database took the log in")
	}
	d, err := os.ReadFile(stagedDelta(dir))
	if err != nil || strings.Count(string(d), "\n") != 5 { // header and four samples
		t.Fatalf("the log's copy: %v %q", err, d)
	}
	// a daemon that does not answer: the snapshot is made all the same, and says so
	msg, err = Hook(ctx, dir, noMounts, func(context.Context) error { return os.ErrDeadlineExceeded })
	if err != nil || !strings.Contains(msg, "did not write its RAM rows") {
		t.Fatal(msg, err)
	}
	// a restore onto a new system: both files come back, the start takes the log in
	fresh := t.TempDir()
	os.MkdirAll(filepath.Join(fresh, Staging), 0o750)
	copyFile(t, For(dir).Path(), filepath.Join(fresh, Staging, store.FileName))
	copyFile(t, stagedDelta(dir), stagedDelta(fresh))
	if r, err := Restore(fresh, noMounts, true, quiet); r != backup.Restored || err != nil {
		t.Fatal(r, err)
	}
	live := filepath.Join(fresh, "var", store.FileName)
	if _, err := os.Stat(store.DeltaPath(live)); err != nil {
		t.Fatal("the log did not come back beside the database")
	}
	if _, err := os.Stat(stagedDelta(fresh)); !os.IsNotExist(err) {
		t.Fatal("the staging keeps the log's copy after the restore")
	}
	st2, err := store.Open(store.Config{AddonDir: fresh, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if c, _ := st2.Counts(ctx); c["samples"] != 4 {
		t.Fatalf("after the start: %v", c)
	}
}

// A restore without a log's copy removes the log of the database it replaces; a live log newer
// than the snapshot keeps the live data.
func TestRestoreAndTheLiveLog(t *testing.T) {
	dir := t.TempDir()
	st := histStore(t, dir)
	if _, err := Hook(context.Background(), dir, noMounts, nil); err != nil {
		t.Fatal(err)
	}
	st.Close()
	live := filepath.Join(dir, "var", store.FileName)
	snap := For(dir).Path()
	// the live log is newer than the snapshot: the live data stays
	os.Remove(For(dir).DataDir + "/.snapshot-" + store.FileName + ".json") // as after a restore: not our own
	old := time.Now().Add(-time.Hour)
	os.Chtimes(snap, old, old)
	os.Chtimes(live, old.Add(-time.Hour), old.Add(-time.Hour))
	os.Remove(live + "-wal")
	if r, err := Restore(dir, noMounts, false, quiet); r != backup.Kept || err != nil {
		t.Fatal(r, err)
	}
	if _, err := os.Stat(store.DeltaPath(live)); err != nil {
		t.Fatal("the live log went")
	}
	// the snapshot is newer than both, and has no log: the live log goes with the database
	os.Remove(stagedDelta(dir))
	older := time.Now().Add(-3 * time.Hour)
	os.Chtimes(store.DeltaPath(live), older, older)
	os.Chtimes(live, older, older)
	if r, err := Restore(dir, noMounts, true, quiet); r != backup.Restored || err != nil {
		t.Fatal(r, err)
	}
	if _, err := os.Stat(store.DeltaPath(live)); !os.IsNotExist(err) {
		t.Fatal("the replaced database's log stays")
	}
}

// Where the addon keeps its own copy, a check renews only what changed: nothing when nothing
// changed, the log's copy alone when only readings came, the database's when it changed.
func TestRunnerRenewsWhatChanged(t *testing.T) {
	t.Setenv("INVOCATION_ID", "")
	ctx := context.Background()
	dir := t.TempDir()
	st := histStore(t, dir)
	defer st.Close()
	r := &Runner{AddonDir: dir, Store: st, Log: quiet}
	r.Init()
	r.Check(ctx, 0)
	s := For(dir)
	dbT, logT := mtime(s.Path()), mtime(stagedDelta(dir))
	if dbT.IsZero() || logT.IsZero() {
		t.Fatal("the first copy holds both")
	}
	// nothing changed: nothing is written, however old the copy
	time.Sleep(20 * time.Millisecond)
	r.Check(ctx, 0)
	if !mtime(s.Path()).Equal(dbT) || !mtime(stagedDelta(dir)).Equal(logT) {
		t.Fatal("an unchanged store was copied again")
	}
	// readings only: the log's copy is renewed, the database's stays
	st.AddSample(store.Sample{Interface: "HmIP-RF", Address: "000A", TS: 5000, Voltage: ptr(1.2), Source: "live"})
	r.Check(ctx, time.Hour)
	if !mtime(stagedDelta(dir)).Equal(logT) {
		t.Fatal("the log's copy was renewed before it was an hour old")
	}
	r.Check(ctx, 0)
	if !mtime(s.Path()).Equal(dbT) || mtime(stagedDelta(dir)).Equal(logT) {
		t.Fatal("readings alone: only the log's copy is renewed")
	}
	if d, _ := os.ReadFile(stagedDelta(dir)); !strings.Contains(string(d), "5000") {
		t.Fatal("the RAM row is not in the log's copy")
	}
	// the database changed (a device row): its copy is renewed
	time.Sleep(20 * time.Millisecond)
	st.UpsertDevice(store.Device{Interface: "HmIP-RF", Address: "000A", Model: "HmIP-SWDO-2", Power: "battery"})
	r.Check(ctx, 0)
	if mtime(s.Path()).Equal(dbT) || model(t, s.Path()) != "HmIP-SWDO-2" {
		t.Fatal("the changed database was not copied")
	}
	// the log taken in: the database's copy follows, the log's copy goes
	time.Sleep(20 * time.Millisecond)
	st.Flush()
	r.Check(ctx, 0)
	if samples(t, s.Path()) != 4 {
		t.Fatal("the copy after the intake lacks the log's rows")
	}
	if _, err := os.Stat(stagedDelta(dir)); !os.IsNotExist(err) {
		t.Fatal("the log's copy stays after the intake")
	}
}
