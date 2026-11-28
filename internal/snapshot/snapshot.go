// Package snapshot is the addon's part in the system backup: a consistent copy of battery.db in
// the staging directory the manifest declares (backup/ in the addon's tree), wherever the database
// lives - on the user partition or on a USB stick, which the system's backup never reads.
//
//   - On openccu-lite from 1.3.0-beta.0 the system runs bin/backup-snapshot (Hook) before every
//     backup and empties the staging after the tar; after a restore it runs bin/backup-restore
//     (Restore) before the unit starts.
//   - Anywhere else (a CCU3, OpenCCU, an older openccu-lite) the daemon keeps a snapshot at most a
//     day old in the staging itself (Runner), so the firmware's own backup carries it.
//
// While a snapshot covers the database, var/ (the default location) is tagged .nobackup: the
// backup then holds the consistent copy and not also the live file, which may be torn while the
// daemon writes. A failed snapshot removes the tag again (ccu-addon-kit's addonkit/backup).
//
// The readings of the last weeks are in the store's change log beside the database, not in it
// (store/delta.go). A snapshot is therefore two files: a copy of the change log, made first, and
// the database's copy. A change log the database took in between is named in the copy's meta and
// skipped when it comes back, so the pair is consistent either way; the rows of a log cut off by
// the copy are dropped at their tail like a power cut's. The database is not rewritten for the
// snapshot - taking the log in would cost the very writes the log saves.
package snapshot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hobbyquaker/ccu-addon-battery/internal/store"
	"github.com/hobbyquaker/ccu-addon-kit/go/addonkit/backup"
)

// Staging is the manifest's backup.staging, relative to the addon's directory.
const Staging = "backup"

// For is the database's snapshot in the addon's tree.
func For(addonDir string) backup.SQLite {
	return backup.SQLite{Staging: filepath.Join(addonDir, Staging), Name: store.FileName, DataDir: filepath.Join(addonDir, "var")}
}

func settingsPath(addonDir string) string { return filepath.Join(addonDir, "etc", "battery.json") }

func noticePath(addonDir string) string { return filepath.Join(addonDir, "var", "restore-notice.json") }

// stagedDelta is the change log's copy in the staging.
func stagedDelta(addonDir string) string {
	return filepath.Join(addonDir, Staging, store.FileName+store.DeltaSuffix)
}

// copyDelta copies the change log at live into the staging (a temporary file, fsync, rename), or
// removes the staging's copy when there is no log.
func copyDelta(live, staged string) error {
	in, err := os.Open(live)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.Remove(staged); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(staged), 0o750); err != nil {
		return err
	}
	tmp := staged + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, staged)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// clear empties the staging: the snapshot and the change log's copy.
func clear(addonDir string) error {
	os.Remove(stagedDelta(addonDir) + ".tmp")
	if err := os.Remove(stagedDelta(addonDir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return For(addonDir).Clear()
}

// mtime is a file's modification time, the zero time when it is missing.
func mtime(path string) time.Time {
	if st, err := os.Stat(path); err == nil {
		return st.ModTime()
	}
	return time.Time{}
}

// Persist asks the running daemon to write its RAM rows into the change log first, so the
// snapshot holds every reading so far; an error when no daemon answered.
type Persist func(ctx context.Context) error

// Hook is the manifest's hook (bin/backup-snapshot): a snapshot of the database at its configured
// location and of its change log, made by a process of its own while the daemon runs. persist
// asks the daemon to append its RAM rows to the change log first (nil, or a daemon that does not
// answer: the snapshot lacks those rows, at most one write interval). A database that does not
// exist yet is nothing to copy: no snapshot, no error.
func Hook(ctx context.Context, addonDir string, mounts func() []store.Mount, persist Persist) (string, error) {
	s := For(addonDir)
	loc, err := store.LoadLocation(settingsPath(addonDir))
	if err != nil {
		s.Untag()
		return "", err
	}
	path, err := loc.Resolve(addonDir, mounts())
	if err != nil {
		s.Untag()
		return "", err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return "no database yet at " + path + ", nothing to copy", nil
	}
	note := ""
	if persist != nil {
		if err := persist(ctx); err != nil {
			note = fmt.Sprintf(" (the daemon did not write its RAM rows first: %v)", err)
		}
	}
	// the change log first: one the database takes in meanwhile is named in the copy's meta
	if err := copyDelta(store.DeltaPath(path), stagedDelta(addonDir)); err != nil {
		s.Untag()
		return "", fmt.Errorf("copying the change log: %w", err)
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(30000)")
	if err != nil {
		s.Untag()
		return "", err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := s.Write(ctx, db, backup.ByHook); err != nil {
		return "", err
	}
	st, _ := os.Stat(s.Path())
	size := int64(0)
	if st != nil {
		size = st.Size()
	}
	if st, err := os.Stat(stagedDelta(addonDir)); err == nil {
		return fmt.Sprintf("snapshot of %s written (%d bytes, change log %d bytes)%s", path, size, st.Size(), note), nil
	}
	return fmt.Sprintf("snapshot of %s written (%d bytes)%s", path, size, note), nil
}

// Notice says that a restore found the stick of the database missing and put the database on the
// user partition instead.
type Notice struct {
	At    time.Time `json:"at"`
	Label string    `json:"label"`
	Path  string    `json:"path"`
}

// Restore puts a snapshot that a restore brought back into the staging where the database lives,
// unless the file there is newer. When the configured stick is not there, the database goes to the
// user partition and the setting follows, with a notice. program is true for the manifest's
// restore program (bin/backup-restore), which the system runs before every start of the unit: it
// marks the start (so the daemon knows the system runs the hook) and empties the staging after a
// restore. The daemon calls it with false at its start, for the systems that run no restore
// program; there the snapshot stays, since it is the daily copy the firmware's backup takes.
func Restore(addonDir string, mounts func() []store.Mount, program bool, logf func(string, ...any)) (backup.Result, error) {
	s := For(addonDir)
	if program {
		if err := s.MarkRestoreRun(); err != nil {
			logf("battery: backup: %v", err)
		}
	}
	if _, err := os.Stat(s.Path()); err != nil {
		return backup.Nothing, nil
	}
	loc, err := store.LoadLocation(settingsPath(addonDir))
	if err != nil {
		return backup.Nothing, err
	}
	live, err := loc.Resolve(addonDir, mounts())
	fallback := false
	if errors.Is(err, store.ErrNotPresent) {
		live, fallback = filepath.Join(addonDir, "var", store.FileName), true
	} else if err != nil {
		return backup.Nothing, err
	}
	// the live change log counts for the age as the database's -wal does (the kit knows the
	// database alone): rows appended after the snapshot was made mean the live data is newer
	var res backup.Result
	if _, _, own := s.Own(); !own && !fallback && mtime(store.DeltaPath(live)).After(mtime(s.Path())) {
		res = backup.Kept
	} else if res, err = s.Restore(live); err != nil {
		return res, err
	}
	switch res {
	case backup.Restored:
		// the change log that belongs to the snapshot goes with it; one that belonged to the
		// replaced database goes
		if err := os.Remove(store.DeltaPath(live)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return res, err
		}
		if _, err := os.Stat(stagedDelta(addonDir)); err == nil {
			if err := copyDelta(stagedDelta(addonDir), store.DeltaPath(live)); err != nil {
				return res, fmt.Errorf("restoring the change log: %w", err)
			}
		}
		logf("battery: backup: the database was restored from the system backup into %s", live)
		if fallback {
			label := loc.Stick()
			if err := store.SaveLocation(settingsPath(addonDir), store.Location{ID: "userfs"}); err != nil {
				return res, err
			}
			b, _ := json.Marshal(Notice{At: time.Now(), Label: label, Path: live})
			os.WriteFile(noticePath(addonDir), b, 0o640)
			logf("battery: backup: the stick %q of the database is not there; the restored database is on the user partition now", label)
		}
	case backup.Kept:
		logf("battery: backup: the database at %s is newer than the restored snapshot and stays", live)
	}
	if program && (res == backup.Restored || res == backup.Kept) {
		if err := clear(addonDir); err != nil {
			logf("battery: backup: emptying the staging: %v", err)
		}
	}
	return res, nil
}

// Status is what the API shows about the database's part in the backup.
type Status struct {
	// Mode: "system" - the system runs the hook before every backup (openccu-lite from
	// 1.3.0-beta.0); "daily" - the addon keeps a snapshot at most CopyDays old for the firmware's
	// own backup.
	Mode string `json:"mode"`
	// Last is when the addon last wrote its own snapshot (daily), Error why the last one failed.
	Last *time.Time `json:"last,omitempty"`
	// CopyDays is how old the addon's own snapshot may get before it is written again (daily
	// mode): 1 or 7, the user's setting.
	CopyDays int    `json:"copy_days,omitempty"`
	Error    string `json:"error,omitempty"`
	// Notice: a restore put the database on the user partition because its stick was missing.
	Notice *Notice `json:"notice,omitempty"`
}

// Runner keeps the daemon's side: the mode, the tag and, where the system runs no hook, the daily
// snapshot.
type Runner struct {
	AddonDir string
	Store    *store.Store
	Log      func(string, ...any)
	// Every is how often the snapshot's age is checked (1 h), MaxAge when it is renewed (the
	// user's setting backup_copy_days, 1 or 7 days, when 0).
	Every, MaxAge time.Duration

	mu     sync.Mutex
	mode   string
	last   *time.Time
	err    string
	notice *Notice
	days   int
}

// CopyChoices are the ages in days the addon's own copy may reach before it is renewed (where the
// system runs no hook), when something changed: the database's copy is a full copy of the file,
// renewed only when the database itself changed (a battery change, an edit, the change log taken
// in); the readings of the days between are in the change log, whose copy is small. A weekly one
// spares the SD card six of seven renewals, and a restored backup then lacks up to a week of
// readings instead of a day.
var CopyChoices = []int{1, 7}

// ValidCopyDays says whether days is one of CopyChoices.
func ValidCopyDays(days int) bool {
	for _, d := range CopyChoices {
		if d == days {
			return true
		}
	}
	return false
}

// loadCopyDays reads backup_copy_days from etc/battery.json; 1 without it.
func loadCopyDays(addonDir string) int {
	b, err := os.ReadFile(settingsPath(addonDir))
	if err != nil {
		return 1
	}
	var f struct {
		Days int `json:"backup_copy_days"`
	}
	if json.Unmarshal(b, &f) != nil || !ValidCopyDays(f.Days) {
		return 1
	}
	return f.Days
}

// SetCopyDays saves how old the addon's own snapshot may get (one of CopyChoices); the next
// hourly check follows it.
func (r *Runner) SetCopyDays(days int) error {
	if !ValidCopyDays(days) {
		return fmt.Errorf("the copy is renewed after one of %v days", CopyChoices)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := store.SaveSetting(settingsPath(r.AddonDir), "backup_copy_days", days); err != nil {
		return err
	}
	r.days = days
	return nil
}

func (r *Runner) maxAge() time.Duration {
	if r.MaxAge > 0 {
		return r.MaxAge
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.days <= 0 {
		r.days = loadCopyDays(r.AddonDir)
	}
	return time.Duration(r.days) * 24 * time.Hour
}

// Status answers the current state.
func (r *Runner) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := Status{Mode: r.mode, Last: r.last, Error: r.err, Notice: r.notice}
	if st.Mode == "" {
		st.Mode = "daily"
	}
	if st.Mode == "daily" {
		if r.days <= 0 {
			r.days = loadCopyDays(r.AddonDir)
		}
		st.CopyDays = r.days
	}
	return st
}

// Init decides the mode, before the daemon serves anything: a system that ran the restore program
// in this start runs the hook (var/ is tagged: the hook covers the database when the user keeps the
// addon's snapshot on, and the user chose to leave it out when it is off; a snapshot of the addon's
// own from before goes), anywhere else the daily snapshot.
func (r *Runner) Init() {
	s := For(r.AddonDir)
	r.mu.Lock()
	defer r.mu.Unlock()
	if b, err := os.ReadFile(noticePath(r.AddonDir)); err == nil {
		var n Notice
		if json.Unmarshal(b, &n) == nil && time.Since(n.At) < 14*24*time.Hour {
			r.notice = &n
		}
	}
	if s.SystemRunsHook() {
		r.mode = "system"
		if err := s.Tag(); err != nil {
			r.Log("battery: backup: %v", err)
		}
		if _, by, ok := s.Own(); ok && by == backup.ByAddon {
			clear(r.AddonDir)
		}
		r.Log("battery: backup: the system takes a snapshot of the database before every backup")
		return
	}
	r.mode = "daily"
	if _, _, ok := s.Own(); !ok && s.Tagged() {
		// no snapshot of ours covers the database (a restore, a staging emptied by hand): the
		// backup takes the live file until the first snapshot
		s.Untag()
	}
	if age, _, ok := s.Own(); ok {
		t := time.Now().Add(-age)
		r.last = &t
	}
}

// Run keeps the daily snapshot until ctx ends; it does nothing where the system runs the hook.
func (r *Runner) Run(ctx context.Context) {
	if r.Status().Mode != "daily" {
		return
	}
	every := r.Every
	if every <= 0 {
		every = time.Hour
	}
	first := time.NewTimer(30 * time.Second)
	defer first.Stop()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first.C:
		case <-t.C:
		}
		r.Check(ctx, r.maxAge())
	}
}

// Check renews the addon's own copy where the system runs no hook, and only what changed: the
// change log's copy when the log changed and its copy is maxAge old, the database's when the
// database changed and its copy is maxAge old - or the log's copy is renewed (a log the database
// took in meanwhile must not leave a gap) - or there is none of the addon's own. Nothing changed:
// nothing is written, however old the copy.
func (r *Runner) Check(ctx context.Context, maxAge time.Duration) {
	s := For(r.AddonDir)
	path := r.Store.Path()
	if path == "" {
		return // the store waits for its location; the copy waits with it
	}
	age, by, ok := s.Own()
	ours := ok && by == backup.ByAddon
	snapT := mtime(s.Path())
	liveT := mtime(path)
	if w := mtime(path + "-wal"); w.After(liveT) {
		liveT = w
	}
	devRows, histRows := r.Store.Pending()
	dbChanged := devRows > 0 || liveT.After(snapT)
	staged, live := stagedDelta(r.AddonDir), store.DeltaPath(path)
	_, liveErr := os.Stat(live)
	stagedT := mtime(staged)
	deltaChanged := histRows > 0 || liveErr == nil && mtime(live).After(stagedT) || liveErr != nil && !stagedT.IsZero()
	deltaDue := deltaChanged && (stagedT.IsZero() || time.Since(stagedT) >= maxAge)
	dbDue := !ours || dbChanged && (age >= maxAge || deltaDue)
	if !dbDue && !deltaDue {
		return
	}
	err := r.Store.Snapshot(ctx, func(db *sql.DB, dbPath string) error {
		if deltaDue || dbDue {
			if err := copyDelta(store.DeltaPath(dbPath), staged); err != nil {
				return fmt.Errorf("copying the change log: %w", err)
			}
		}
		if dbDue {
			return s.Write(ctx, db, backup.ByAddon)
		}
		return nil
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		if r.err != err.Error() {
			r.Log("battery: backup: the daily snapshot failed: %v", err)
		}
		r.err = err.Error()
		return
	}
	now := time.Now()
	r.last, r.err = &now, ""
}
