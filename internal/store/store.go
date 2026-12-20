// Package store is the addon's SQLite store (modernc.org/sqlite, pure Go): devices, their
// current values, downsampled voltage samples, evidence events and - from P1 - the battery
// changes. Reports are held in RAM and written at an interval and at stop, to spare an SD card:
// the device rows into the database, only where they changed, and the histories (samples,
// events, current rows) as new lines of an append-only change log that the database takes in
// rarely (delta.go). A write that fails keeps the rows in RAM and the store reports itself
// degraded, never silently starting over elsewhere. Where the file lives is the user's choice
// (storage.go).
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// The downsampling of samples, live and imported: a row when the voltage moved by SampleStep or
// more since the last row, the low-battery flag changed, or SampleMaxGap passed.
const (
	SampleStep   = 0.01
	SampleMaxGap = 24 * time.Hour
)

// FileName is the database file's name at every location.
const FileName = "battery.db"

// Store is the open store, or one that waits for its location.
type Store struct {
	cfg  Config
	logf func(string, ...any)
	mu   sync.Mutex
	db   *sql.DB
	path string
	loc  Location
	err  error // why the store is not available or the last flush failed
	// byContent is the mount point of the stick the open database is on when the stick was
	// recognised by the database it holds (the system could not read its label or UUID); "" else.
	// lastFindErr is the last such recognition that failed, logged once.
	byContent   string
	lastFindErr string
	// queue holds the device rows to write (devices, slots, retirements); a row of the same
	// device and kind replaces the one waiting (qidx), so the write takes only the last
	queue []qent
	qidx  map[string]int
	qdead int
	// hist holds the history rows not in the database yet: hist[:appended] are in the change
	// log, the rest only in RAM; curRAM finds a device's current row among the latter
	hist     []rec
	appended int
	curRAM   map[string]int
	delta    deltaState
	drop     int64 // rows dropped from RAM because they could not be written for too long
	paused   bool
	last     time.Time
	flushN   int64
	// lastMerge and merges: when and how often the database took the change log in
	lastMerge time.Time
	merges    int64
	maxQ      int
	// every is the write interval (the user's setting, IntervalDefault without one); fixed
	// overrides it (the -flush flag); reset tells Run that it changed
	every time.Duration
	fixed time.Duration
	reset chan struct{}
}

// The write interval: how long reports wait in RAM before they are written - the new rows
// appended to the change log, the device rows that changed into the database. A longer one costs
// fewer writes on the SD card and loses more of the voltage readings at a power cut (the system's
// values come back at the next start; changes, edits and settings are written at once either
// way). Six hours by default.
var (
	IntervalChoices = []int{1, 5, 10, 30, 60, 180, 360, 720} // minutes
	IntervalDefault = 6 * time.Hour
)

// ValidInterval says whether minutes is one of IntervalChoices.
func ValidInterval(minutes int) bool {
	for _, m := range IntervalChoices {
		if m == minutes {
			return true
		}
	}
	return false
}

type op func(tx *sql.Tx) error

// qent is one queued device row: key names the device and the kind ("" for none), dead marks
// one a later row of the same key replaced.
type qent struct {
	key  string
	op   op
	dead bool
}

// Config says where the addon keeps things.
type Config struct {
	// AddonDir is /usr/local/addons/battery: etc/battery.json holds the settings, var/ the
	// default database location.
	AddonDir string
	// MaxQueue caps the batch held in RAM while the file cannot be written (20,000 rows by
	// default; the oldest are dropped beyond it and counted).
	MaxQueue int
	// Log receives one line per noteworthy event.
	Log func(string, ...any)
	// Mounts lists the external media; DefaultMounts when nil.
	Mounts func() []Mount
	// MergeAge and MergeBytes say when the change log is taken into the database: when its
	// first rows are that old or it is that long (MergeAgeDefault, MergeBytesDefault).
	MergeAge   time.Duration
	MergeBytes int64
	// Now is the clock of the change log's age (time.Now when nil; a test's own).
	Now func() time.Time
}

// Open reads the settings, resolves the location and opens the file there. A location that is
// not present (a stick that is not plugged in) is not an error: the store starts unavailable,
// buffers in RAM and Retry opens it later. A file that is missing at a present location is
// created - that is the explicit location, and the log says so.
func Open(cfg Config) (*Store, error) {
	if cfg.Log == nil {
		cfg.Log = log.Printf
	}
	if cfg.MaxQueue <= 0 {
		cfg.MaxQueue = 20000
	}
	if cfg.Mounts == nil {
		cfg.Mounts = DefaultMounts
	}
	if cfg.MergeAge <= 0 {
		cfg.MergeAge = MergeAgeDefault
	}
	if cfg.MergeBytes <= 0 {
		cfg.MergeBytes = MergeBytesDefault
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	s := &Store{cfg: cfg, logf: cfg.Log, maxQ: cfg.MaxQueue, reset: make(chan struct{}, 1), qidx: map[string]int{}, curRAM: map[string]int{}}
	loc, err := LoadLocation(cfg.settingsPath())
	if err != nil {
		return nil, err
	}
	s.loc = loc
	s.every = LoadInterval(cfg.settingsPath(), s.logf)
	s.Retry()
	return s, nil
}

func (c Config) settingsPath() string { return filepath.Join(c.AddonDir, "etc", "battery.json") }

// Retry tries to open the configured location when the store is unavailable; true when open.
func (s *Store) Retry() bool {
	s.mu.Lock()
	if s.db != nil {
		s.mu.Unlock()
		return true
	}
	s.mu.Unlock()
	// the mounts outside the lock: blkid may take seconds for a sleeping stick, and the
	// recorder's writes into RAM must not wait for it
	mounts := s.cfg.Mounts()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return true
	}
	dir, byContent, err := s.loc.Find(s.cfg.AddonDir, mounts)
	if err != nil {
		s.err = err
		// once per change: what is mounted instead belongs in the journal for a report
		if err.Error() != s.lastFindErr {
			s.logf("store: %v", err)
		}
		s.lastFindErr = err.Error()
		return false
	}
	s.lastFindErr = ""
	path := filepath.Join(dir, FileName)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if strings.HasPrefix(s.loc.ID, prefixPath) {
			// a stick known only by where it is mounted: whatever is plugged in there would
			// pass for it, so a stick without the database is taken for another one - the
			// rows wait in RAM as for a stick that is away, and no new database is begun
			s.err = fmt.Errorf("%w: the stick mounted at %s holds no database at %s - another stick?", ErrNotPresent, strings.TrimPrefix(s.loc.ID, prefixPath), path)
			return false
		}
		s.logf("store: no database at %s yet, creating one", path)
	}
	db, err := openFile(path)
	if err != nil {
		s.err = fmt.Errorf("%s: %w", path, err)
		s.logf("store: cannot open %s: %v", path, err)
		return false
	}
	// a change log the last run left (a stop, a power cut) goes into the database first
	if err := s.replayLocked(db, path); err != nil {
		db.Close()
		s.err = fmt.Errorf("%s: %w", path, err)
		s.logf("store: cannot take the change log into %s: %v", path, err)
		return false
	}
	s.db, s.path, s.err, s.delta = db, path, nil, deltaState{}
	s.byContent = ""
	if byContent != nil {
		s.byContent = byContent.Path
		s.logf("store: the system cannot read the label or UUID of the stick at %s (%s); it holds the database in %s, so it is taken for %s",
			byContent.Path, byContent.Device, dir, s.loc.Stick())
	}
	s.logf("store: open %s (%s)", path, s.loc)
	if s.pendingLocked() > 0 {
		s.persistLocked()
	}
	return true
}

func openFile(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_time_format=sqlite&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=foreign_keys(ON)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("database version %d is newer than this addon (%d)", version, len(migrations))
	}
	for v := version; v < len(migrations); v++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", v+1, err)
		}
		if _, err := tx.Exec("PRAGMA user_version = " + strconv.Itoa(v+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Close writes what waits - the device rows into the database, the histories into the change
// log, which the next start takes in - and closes.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return s.err
	}
	if err := s.flushSQLLocked(); err == nil {
		if err := s.appendLocked(); err != nil {
			s.fail(err)
		}
	}
	err := s.db.Close()
	s.db = nil
	return err
}

// Pending counts the rows only in RAM: device rows for the database, history rows for the change
// log.
func (s *Store) Pending() (devices, histories int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue) - s.qdead, len(s.hist) - s.appended
}

// Available says whether the file is open and the last flush succeeded.
func (s *Store) Available() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db != nil && s.err == nil
}

// Health is what the API shows.
type Health struct {
	State    string   `json:"state"` // ok | degraded | unavailable
	Error    string   `json:"error,omitempty"`
	Path     string   `json:"path"`
	Location Location `json:"location"`
	// Pending counts the rows only in RAM; Delta the rows in the change log (DeltaBytes long)
	// that the database has not taken in yet.
	Pending    int        `json:"pending"`
	Delta      int        `json:"delta_rows"`
	DeltaBytes int64      `json:"delta_bytes"`
	Dropped    int64      `json:"dropped"`
	LastFlush  *time.Time `json:"last_flush,omitempty"`
	Flushes    int64      `json:"flushes"`
	// LastMerge is when the database last took the change log in, Merges how often in this run.
	LastMerge *time.Time `json:"last_merge,omitempty"`
	Merges    int64      `json:"merges"`
	// Interval is the write interval in minutes; Fixed says the daemon's -flush flag sets it
	// and the setting has no effect.
	Interval int  `json:"interval_minutes"`
	Fixed    bool `json:"interval_fixed,omitempty"`
	// IntervalChoices and IntervalDefault are the setting's choices and default, in minutes.
	IntervalChoices []int `json:"interval_choices"`
	IntervalDefault int   `json:"interval_default"`
	SizeBytes       int64 `json:"size_bytes"`
	InBackup        bool  `json:"in_backup"`
	// ByContent is the mount point of the stick the database is on when the system cannot read
	// the stick's label or UUID and it was recognised by the database it holds; "" otherwise.
	ByContent string `json:"by_content,omitempty"`
}

// Health answers the store's state.
func (s *Store) Health() Health {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := Health{State: "ok", Path: s.path, Location: s.loc, Pending: s.pendingLocked(), Delta: s.appended, DeltaBytes: s.delta.size, Dropped: s.drop,
		Flushes: s.flushN, InBackup: s.loc.InBackup(), Interval: int(s.intervalLocked() / time.Minute), Fixed: s.fixed > 0,
		IntervalChoices: IntervalChoices, IntervalDefault: int(IntervalDefault / time.Minute), ByContent: s.byContent}
	if !s.last.IsZero() {
		last := s.last
		h.LastFlush = &last
	}
	if !s.lastMerge.IsZero() {
		lm := s.lastMerge
		h.LastMerge = &lm
	}
	h.Merges = s.merges
	if s.db == nil {
		h.State = "unavailable"
	} else if s.err != nil {
		h.State = "degraded"
	}
	if s.err != nil {
		h.Error = s.err.Error()
	}
	if s.path != "" {
		if st, err := os.Stat(s.path); err == nil {
			h.SizeBytes = st.Size()
		}
	}
	return h
}

// pendingLocked counts the rows only in RAM.
func (s *Store) pendingLocked() int {
	return len(s.queue) - s.qdead + len(s.hist) - s.appended
}

// enqueue adds one device row to the batch; a row with the key of one waiting replaces it.
func (s *Store) enqueue(key string, o op) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if key != "" {
		if i, ok := s.qidx[key]; ok && !s.queue[i].dead {
			s.queue[i].dead = true
			s.qdead++
		}
	}
	if len(s.queue)-s.qdead >= s.maxQ {
		for i := range s.queue {
			if !s.queue[i].dead {
				s.queue[i].dead = true
				s.qdead++
				s.drop++
				break
			}
		}
	}
	if s.qdead > 64 && s.qdead > len(s.queue)/2 {
		live := s.queue[:0]
		for _, e := range s.queue {
			if !e.dead {
				live = append(live, e)
			}
		}
		s.queue, s.qdead = live, 0
		s.qidx = map[string]int{}
		for i, e := range s.queue {
			if e.key != "" {
				s.qidx[e.key] = i
			}
		}
	}
	s.queue = append(s.queue, qent{key: key, op: o})
	if key != "" {
		s.qidx[key] = len(s.queue) - 1
	}
}

// Flush takes everything into the database: the device rows, the change log and the history
// rows in RAM, in one transaction, and removes the log. The store does it when the log is due, at
// a start, before a backup's copy, a move, an export, an import and a detection run; tests call
// it to read what they wrote with SQL. An error leaves everything in place for the next try and
// marks the store degraded.
func (s *Store) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mergeLocked()
}

// WriteDevices writes the device rows that wait (devices, slots, retirements) into the database
// now, without the histories: the recorder calls it after a learn, which is rare and changes the
// rows the statistics and the API read with SQL. Nothing waiting, nothing written.
func (s *Store) WriteDevices() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paused {
		return nil
	}
	if s.db == nil {
		return s.unavailable()
	}
	return s.flushSQLLocked()
}

// Persist is the write interval's write: the device rows that changed into the database, the new
// history rows appended to the change log, and the log into the database when it is due
// (Config.MergeAge, Config.MergeBytes, or an append that left it in doubt).
func (s *Store) Persist() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persistLocked()
}

func (s *Store) persistLocked() error {
	if s.paused {
		return nil
	}
	if s.db == nil {
		return s.unavailable()
	}
	due := s.delta.broken || s.delta.size >= s.cfg.MergeBytes ||
		s.delta.since > 0 && s.cfg.Now().UnixMilli()-s.delta.since >= s.cfg.MergeAge.Milliseconds()
	if due {
		return s.mergeLocked()
	}
	if s.pendingLocked() == 0 {
		return nil
	}
	if err := s.checkPathLocked(); err != nil {
		return err
	}
	if err := s.flushSQLLocked(); err != nil {
		return err
	}
	if err := s.appendLocked(); err != nil {
		return s.fail(err)
	}
	s.done()
	if s.delta.size >= s.cfg.MergeBytes {
		return s.mergeLocked()
	}
	return nil
}

// unavailable is the error of a write while there is no open file: why, or ErrUnavailable.
func (s *Store) unavailable() error {
	if s.err != nil {
		return s.err
	}
	return ErrUnavailable
}

func (s *Store) done() {
	s.err = nil
	s.last = time.Now()
	s.flushN++
}

// checkPathLocked: an unlinked file (a stick pulled, a user who deleted it) still takes writes
// through the open handle; nothing of that would ever be read again, so the path is checked first.
func (s *Store) checkPathLocked() error {
	if _, err := os.Stat(s.path); err != nil {
		return s.fail(err)
	}
	return nil
}

// flushSQLLocked writes the queued device rows in one transaction.
func (s *Store) flushSQLLocked() error {
	if len(s.queue) == s.qdead {
		s.queue, s.qdead, s.qidx = nil, 0, map[string]int{}
		return nil
	}
	if err := s.checkPathLocked(); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return s.fail(err)
	}
	if err := s.queueOps(tx); err != nil {
		tx.Rollback()
		return s.fail(err)
	}
	if err := tx.Commit(); err != nil {
		return s.fail(err)
	}
	s.queue, s.qdead, s.qidx = nil, 0, map[string]int{}
	return nil
}

func (s *Store) queueOps(tx *sql.Tx) error {
	for _, e := range s.queue {
		if e.dead {
			continue
		}
		if err := e.op(tx); err != nil {
			return err
		}
	}
	return nil
}

// mergeLocked takes the device rows, the change log and the history rows in RAM into the
// database in one transaction that also records the log's id, then removes the log.
func (s *Store) mergeLocked() error {
	if s.paused {
		return nil
	}
	if s.db == nil {
		return s.unavailable()
	}
	if s.pendingLocked() == 0 && s.delta.id == "" {
		return nil
	}
	if err := s.checkPathLocked(); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return s.fail(err)
	}
	if err := s.queueOps(tx); err != nil {
		tx.Rollback()
		return s.fail(err)
	}
	for _, r := range s.hist {
		if err := r.apply(tx); err != nil {
			tx.Rollback()
			return s.fail(err)
		}
	}
	if s.delta.id != "" {
		if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, metaDeltaApplied, s.delta.id); err != nil {
			tx.Rollback()
			return s.fail(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return s.fail(err)
	}
	s.queue, s.qdead, s.qidx = nil, 0, map[string]int{}
	s.hist, s.appended, s.curRAM = nil, 0, map[string]int{}
	if s.delta.id != "" {
		dpath := DeltaPath(s.path)
		if err := os.Remove(dpath); err != nil && !errors.Is(err, os.ErrNotExist) {
			// taken in all the same (meta names it): the next append starts the file anew
			s.logf("store: removing the change log %s: %v", dpath, err)
		}
		syncDir(filepath.Dir(dpath))
	}
	s.delta = deltaState{}
	s.done()
	s.lastMerge = s.last
	s.merges++
	return nil
}

func (s *Store) fail(err error) error {
	if s.err == nil || s.err.Error() != err.Error() {
		s.logf("store: write failed, %d rows kept in RAM: %v", s.pendingLocked(), err)
	}
	s.err = err
	// the file may be gone (a stick pulled): the next flush says so again, the handle stays
	if _, serr := os.Stat(s.path); serr != nil {
		s.err = fmt.Errorf("%s is not there any more: %w", s.path, serr)
	}
	return s.err
}

// Run flushes at the write interval until ctx ends, then once more; it also retries an
// unavailable location every 30 s. fixed > 0 is the interval regardless of the setting (the
// daemon's -flush flag); 0 follows the setting, also when it changes.
func (s *Store) Run(ctx context.Context, fixed time.Duration) {
	s.mu.Lock()
	s.fixed = fixed
	every := s.intervalLocked()
	s.mu.Unlock()
	t := time.NewTicker(every)
	defer t.Stop()
	retry := time.NewTicker(30 * time.Second)
	defer retry.Stop()
	for {
		select {
		case <-ctx.Done():
			s.Persist()
			return
		case <-t.C:
			s.Persist()
		case <-s.reset:
			// the new interval counts from now; what waits is written first, so a shorter
			// interval never leaves rows older than it in RAM
			s.Persist()
			s.mu.Lock()
			every = s.intervalLocked()
			s.mu.Unlock()
			t.Reset(every)
		case <-retry.C:
			s.Retry()
		}
	}
}

func (s *Store) intervalLocked() time.Duration {
	if s.fixed > 0 {
		return s.fixed
	}
	if s.every <= 0 {
		return IntervalDefault
	}
	return s.every
}

// Interval answers the write interval in effect.
func (s *Store) Interval() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.intervalLocked()
}

// SetInterval saves the write interval (minutes, one of IntervalChoices) in etc/battery.json and
// lets Run take it at once.
func (s *Store) SetInterval(minutes int) error {
	if !ValidInterval(minutes) {
		return fmt.Errorf("the write interval is one of %v minutes", IntervalChoices)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := SaveSetting(s.cfg.settingsPath(), "write_interval", minutes); err != nil {
		return err
	}
	s.every = time.Duration(minutes) * time.Minute
	select {
	case s.reset <- struct{}{}:
	default:
	}
	return nil
}

// LoadInterval reads the write interval from etc/battery.json (the key write_interval, in
// minutes); a missing file or key, or a value that is not one of IntervalChoices, is the default.
func LoadInterval(path string, logf func(string, ...any)) time.Duration {
	b, err := os.ReadFile(path)
	if err != nil {
		return IntervalDefault
	}
	var f struct {
		Minutes *int `json:"write_interval"`
	}
	if json.Unmarshal(b, &f) != nil || f.Minutes == nil {
		return IntervalDefault
	}
	if !ValidInterval(*f.Minutes) {
		if logf != nil {
			logf("store: write_interval %d is not one of %v minutes, using %s", *f.Minutes, IntervalChoices, IntervalDefault)
		}
		return IntervalDefault
	}
	return time.Duration(*f.Minutes) * time.Minute
}

// ---- rows ----------------------------------------------------------------------------------

// Device is one row of devices.
type Device struct {
	Interface string `json:"interface"`
	Address   string `json:"address"`
	Model     string `json:"model"`
	Firmware  string `json:"firmware"`
	Power     string `json:"power"`
	VoltageDP string `json:"voltage_dp"`
	LowBatDP  string `json:"lowbat_dp"`
	FirstSeen int64  `json:"first_seen"`
	LastSeen  int64  `json:"last_seen"`
	RetiredAt int64  `json:"retired_at,omitempty"`
	// Ignored: the user switched the device's monitoring off ("do not monitor"); kept in the
	// meta table (IgnoredKey), never written by UpsertDevice.
	Ignored bool `json:"ignored,omitempty"`
	// OnSupply: a device that runs on batteries or a power supply unit (battery-or-dc) was
	// found on its supply by its voltage, since when (Unix ms; 0: on its batteries). Kept in the
	// meta table (SupplyKey), never written by UpsertDevice.
	OnSupply int64 `json:"on_supply,omitempty"`
	// LowBatLimit is the LOW_BAT_LIMIT set on the device (its MASTER paramset; 0: not known or
	// none), LowBatLimitAt since when the addon knows that value (Unix ms). Kept in the meta
	// table (LowBatLimitKey), never written by UpsertDevice.
	LowBatLimit   float64 `json:"low_bat_limit,omitempty"`
	LowBatLimitAt int64   `json:"low_bat_limit_at,omitempty"`
}

// Current is one row of current: the last values of a device.
type Current struct {
	Interface     string   `json:"interface"`
	Address       string   `json:"address"`
	Voltage       *float64 `json:"voltage"`
	VoltageTS     int64    `json:"voltage_ts,omitempty"`
	VoltageStatus string   `json:"voltage_status,omitempty"`
	LowBat        *bool    `json:"low_bat"`
	LowBatSince   int64    `json:"low_bat_since,omitempty"`
	Unreach       *bool    `json:"unreach"`
	UnreachSince  int64    `json:"unreach_since,omitempty"`
	Booted        *bool    `json:"booted,omitempty"`
	LastReport    int64    `json:"last_report,omitempty"`
}

// Sample is one row of samples.
type Sample struct {
	Interface string
	Address   string
	TS        int64
	Voltage   *float64
	LowBat    *bool
	Source    string
}

// Event is one row of events.
type Event struct {
	Interface string
	Address   string
	TS        int64
	Key       string
	Value     string
}

// UpsertDevice queues a device row; an existing row keeps its first_seen and override.
func (s *Store) UpsertDevice(d Device) {
	s.enqueue("d/"+d.Interface+"/"+d.Address, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO devices (interface, address, model, firmware, power, voltage_dp, lowbat_dp, first_seen, last_seen, retired_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)
ON CONFLICT (interface, address) DO UPDATE SET model = excluded.model, firmware = excluded.firmware, power = excluded.power,
  voltage_dp = excluded.voltage_dp, lowbat_dp = excluded.lowbat_dp, last_seen = excluded.last_seen, retired_at = NULL`,
			d.Interface, d.Address, d.Model, d.Firmware, d.Power, d.VoltageDP, d.LowBatDP, d.FirstSeen, d.LastSeen)
		return err
	})
}

// RetireDevice queues the retirement of a device that left the system.
func (s *Store) RetireDevice(iface, address string, at int64) {
	s.enqueue("", func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE devices SET retired_at = ? WHERE interface = ? AND address = ? AND retired_at IS NULL`, at, iface, address)
		return err
	})
}

// Slot is one row of slots: what a device takes, from its profile (the battery table and the
// overrides).
type Slot struct {
	Count        int    `json:"count"`
	Type         string `json:"type"`
	Chemistry    string `json:"chemistry,omitempty"`
	Rechargeable bool   `json:"rechargeable,omitempty"`
}

// PutSlots queues the slots of a device, replacing what was there.
func (s *Store) PutSlots(iface, address string, slots []Slot) {
	s.enqueue("s/"+iface+"/"+address, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM slots WHERE interface = ? AND address = ?`, iface, address); err != nil {
			return err
		}
		for i, sl := range slots {
			r := 0
			if sl.Rechargeable {
				r = 1
			}
			if _, err := tx.Exec(`INSERT INTO slots (interface, address, slot, count, type, chemistry, rechargeable) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				iface, address, i+1, sl.Count, sl.Type, sl.Chemistry, r); err != nil {
				return err
			}
		}
		return nil
	})
}

// PutCurrent queues the current row of a device; one still waiting in RAM is replaced.
func (s *Store) PutCurrent(c Current) { s.addRec(rec{kind: 'c', c: c}) }

// AddSample queues a sample row; a second row at the same millisecond replaces the first.
func (s *Store) AddSample(r Sample) { s.addRec(rec{kind: 's', s: r}) }

// AddEvent queues an evidence event.
func (s *Store) AddEvent(e Event) { s.addRec(rec{kind: 'e', e: e}) }

func nz(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

func boolInt(b *bool) any {
	if b == nil {
		return nil
	}
	if *b {
		return 1
	}
	return 0
}

// ErrUnavailable is answered by a read while the file is not open.
var ErrUnavailable = errors.New("the database is not available")

func (s *Store) reader() (*sql.DB, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, s.err)
	}
	return s.db, nil
}

// ErrBusy is answered by a write while the database is being moved.
var ErrBusy = errors.New("the database is being moved; try again in a moment")

// Write runs fn in a transaction now, not in the batch: what the user or a script changes is on
// disk when the answer goes out (synchronous=FULL). What waits in RAM is written first - the
// device rows into the database, so fn sees them, the histories into the change log, so the
// readings that led to a battery change are as safe as the change. fn does not see the change
// log's rows in SQL; a caller that reads histories with SQL calls Flush first.
func (s *Store) Write(ctx context.Context, fn func(tx *sql.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, s.err)
	}
	if s.paused {
		return ErrBusy
	}
	if err := s.persistLocked(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Snapshot runs fn on the open database and the file's path with the writers held, after writing
// what waits in RAM (Persist): the database and its change log (DeltaPath) then hold every row
// reported so far, and neither changes while fn copies them. The change log is not taken in: that
// would cost the writes it saves. ErrUnavailable while there is no file, ErrBusy while it is
// being moved.
func (s *Store) Snapshot(ctx context.Context, fn func(db *sql.DB, path string) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, s.err)
	}
	if s.paused {
		return ErrBusy
	}
	if err := s.persistLocked(); err != nil {
		return err
	}
	return fn(s.db, s.path)
}

// DB is the open database for reads, ErrUnavailable while there is none.
func (s *Store) DB() (*sql.DB, error) { return s.reader() }

// Devices reads every device row, retired ones included.
func (s *Store) Devices(ctx context.Context) ([]Device, error) {
	db, err := s.reader()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT interface, address, model, firmware, power, voltage_dp, lowbat_dp, first_seen, last_seen, COALESCE(retired_at, 0) FROM devices ORDER BY interface, address`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		var d Device
		if err := rows.Scan(&d.Interface, &d.Address, &d.Model, &d.Firmware, &d.Power, &d.VoltageDP, &d.LowBatDP, &d.FirstSeen, &d.LastSeen, &d.RetiredAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ign, err := s.Ignored(ctx)
	if err != nil {
		return nil, err
	}
	sup, err := s.OnSupply(ctx)
	if err != nil {
		return nil, err
	}
	lim, err := s.LowBatLimits(ctx)
	if err != nil {
		return nil, err
	}
	for i := range out {
		k := out[i].Interface + "." + out[i].Address
		_, out[i].Ignored = ign[k]
		out[i].OnSupply = sup[k]
		if l, ok := lim[k]; ok {
			out[i].LowBatLimit, out[i].LowBatLimitAt = l.Value, l.At
		}
	}
	return out, nil
}

// LowBatLimitKey is the meta key of the LOW_BAT_LIMIT set on a device; its value is JSON,
// LowBatLimit. A row in meta like IgnoredKey: no migration, and an older version reads the
// database as before.
func LowBatLimitKey(iface, address string) string { return "lowbatlimit/" + iface + "/" + address }

// LowBatLimit is the LOW_BAT_LIMIT read from a device: the value in volts and since when the
// addon knows it (Unix ms); Source is where it was read ("device": the device's MASTER paramset).
type LowBatLimit struct {
	Value  float64 `json:"value"`
	At     int64   `json:"at"`
	Source string  `json:"source"`
}

// LowBatLimits answers the LOW_BAT_LIMIT values known, by interface + "." + address.
func (s *Store) LowBatLimits(ctx context.Context) (map[string]LowBatLimit, error) {
	db, err := s.reader()
	if err != nil {
		return nil, err
	}
	const prefix = "lowbatlimit/"
	rows, err := db.QueryContext(ctx, `SELECT key, value FROM meta WHERE key LIKE ?`, prefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]LowBatLimit{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		iface, address, ok := strings.Cut(strings.TrimPrefix(k, prefix), "/")
		var l LowBatLimit
		if !ok || json.Unmarshal([]byte(v), &l) != nil || l.Value <= 0 {
			continue
		}
		out[iface+"."+address] = l
	}
	return out, rows.Err()
}

// PutLowBatLimit queues the LOW_BAT_LIMIT of a device with the device rows (nil: the device has
// none, the row goes); WriteDevices or the write interval writes it. The caller queues only a
// value that changed: the SD card is not written for a re-read that found the same value.
func (s *Store) PutLowBatLimit(iface, address string, l *LowBatLimit) {
	key := LowBatLimitKey(iface, address)
	s.enqueue("l/"+iface+"/"+address, func(tx *sql.Tx) error {
		if l == nil {
			_, err := tx.Exec(`DELETE FROM meta WHERE key = ?`, key)
			return err
		}
		b, err := json.Marshal(l)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, string(b))
		return err
	})
}

// IgnoredKey is the meta key that marks a device as not monitored; its value is when the user
// switched it off (Unix ms). A row in meta, not a column: no migration, and an older version
// that does not know it reads the database as before.
func IgnoredKey(iface, address string) string { return "ignored/" + iface + "/" + address }

// Ignored answers the devices the user does not monitor, by interface + "." + address, with
// since when.
func (s *Store) Ignored(ctx context.Context) (map[string]int64, error) {
	return s.deviceMeta(ctx, "ignored/")
}

// SetIgnored switches a device's monitoring off (on true, since at) or back on.
func (s *Store) SetIgnored(ctx context.Context, iface, address string, on bool, at int64) error {
	return s.setDeviceMeta(ctx, IgnoredKey(iface, address), on, at)
}

// SupplyKey is the meta key that marks a battery-or-dc device as found on its power supply by
// its voltage; its value is since when (Unix ms). A row in meta like IgnoredKey.
func SupplyKey(iface, address string) string { return "supply/" + iface + "/" + address }

// OnSupply answers the devices found on their power supply by their voltage, by interface + "."
// + address, with since when.
func (s *Store) OnSupply(ctx context.Context) (map[string]int64, error) {
	return s.deviceMeta(ctx, "supply/")
}

// SetOnSupply records a device as found on its power supply (on true, since at) or back on its
// batteries.
func (s *Store) SetOnSupply(ctx context.Context, iface, address string, on bool, at int64) error {
	return s.setDeviceMeta(ctx, SupplyKey(iface, address), on, at)
}

// deviceMeta reads the per-device meta rows under prefix ("<prefix><iface>/<address>" = Unix ms),
// by interface + "." + address.
func (s *Store) deviceMeta(ctx context.Context, prefix string) (map[string]int64, error) {
	db, err := s.reader()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT key, value FROM meta WHERE key LIKE ?`, prefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		iface, address, ok := strings.Cut(strings.TrimPrefix(k, prefix), "/")
		if !ok {
			continue
		}
		at, _ := strconv.ParseInt(v, 10, 64)
		out[iface+"."+address] = at
	}
	return out, rows.Err()
}

// setDeviceMeta writes (on, since at; an existing row keeps its time) or deletes a per-device
// meta row.
func (s *Store) setDeviceMeta(ctx context.Context, key string, on bool, at int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		if !on {
			_, err := tx.Exec(`DELETE FROM meta WHERE key = ?`, key)
			return err
		}
		_, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO NOTHING`, key, strconv.FormatInt(at, 10))
		return err
	})
}

// Currents reads every current row.
func (s *Store) Currents(ctx context.Context) ([]Current, error) {
	db, err := s.reader()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT interface, address, voltage, COALESCE(voltage_ts, 0), voltage_status, low_bat, COALESCE(low_bat_since, 0), unreach, COALESCE(unreach_since, 0), booted, COALESCE(last_report, 0) FROM current`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Current
	for rows.Next() {
		var c Current
		var v sql.NullFloat64
		var lb, ur, bt sql.NullInt64
		if err := rows.Scan(&c.Interface, &c.Address, &v, &c.VoltageTS, &c.VoltageStatus, &lb, &c.LowBatSince, &ur, &c.UnreachSince, &bt, &c.LastReport); err != nil {
			return nil, err
		}
		if v.Valid {
			c.Voltage = &v.Float64
		}
		c.LowBat, c.Unreach, c.Booted = nullBool(lb), nullBool(ur), nullBool(bt)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// the current rows not in the database yet win, the newest of a device last
	s.mu.Lock()
	defer s.mu.Unlock()
	at := map[string]int{}
	for i, c := range out {
		at[c.Interface+"."+c.Address] = i
	}
	for _, r := range s.hist {
		if r.kind != 'c' {
			continue
		}
		if i, ok := at[r.device()]; ok {
			out[i] = r.c
			continue
		}
		at[r.device()] = len(out)
		out = append(out, r.c)
	}
	return out, nil
}

func nullBool(n sql.NullInt64) *bool {
	if !n.Valid {
		return nil
	}
	b := n.Int64 != 0
	return &b
}

// LastSample reads the newest sample of a device, nil when none.
func (s *Store) LastSample(ctx context.Context, iface, address string) (*Sample, error) {
	db, err := s.reader()
	if err != nil {
		return nil, err
	}
	var r Sample
	var v sql.NullFloat64
	var lb sql.NullInt64
	err = db.QueryRowContext(ctx, `SELECT interface, address, ts, voltage, low_bat, source FROM samples WHERE interface = ? AND address = ? ORDER BY ts DESC LIMIT 1`, iface, address).
		Scan(&r.Interface, &r.Address, &r.TS, &v, &lb, &r.Source)
	var out *Sample
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return nil, err
	default:
		if v.Valid {
			r.Voltage = &v.Float64
		}
		r.LowBat = nullBool(lb)
		out = &r
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.recSamplesLocked(iface, address, 0, 1<<62-1) {
		if out == nil || p.TS >= out.TS {
			p := p
			out = &p
		}
	}
	return out, nil
}

// Samples reads the samples of a device in a span, oldest first.
func (s *Store) Samples(ctx context.Context, iface, address string, from, to int64) ([]Sample, error) {
	db, err := s.reader()
	if err != nil {
		return nil, err
	}
	if to == 0 {
		to = 1<<62 - 1
	}
	rows, err := db.QueryContext(ctx, `SELECT interface, address, ts, voltage, low_bat, source FROM samples WHERE interface = ? AND address = ? AND ts >= ? AND ts <= ? ORDER BY ts`, iface, address, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Sample
	for rows.Next() {
		var r Sample
		var v sql.NullFloat64
		var lb sql.NullInt64
		if err := rows.Scan(&r.Interface, &r.Address, &r.TS, &v, &lb, &r.Source); err != nil {
			return nil, err
		}
		if v.Valid {
			r.Voltage = &v.Float64
		}
		r.LowBat = nullBool(lb)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	pending := s.recSamplesLocked(iface, address, from, to)
	s.mu.Unlock()
	return mergeSamples(out, pending), nil
}

// Counts answers the row count of every table in the database (for the API and for a move's
// check); rows still in RAM or in the change log are not counted.
func (s *Store) Counts(ctx context.Context) (map[string]int64, error) {
	db, err := s.reader()
	if err != nil {
		return nil, err
	}
	return counts(ctx, db)
}

func counts(ctx context.Context, db *sql.DB) (map[string]int64, error) {
	out := map[string]int64{}
	for _, t := range Tables {
		var n int64
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+t).Scan(&n); err != nil {
			return nil, err
		}
		out[t] = n
	}
	return out, nil
}

// MetaGet reads a key of the meta table ("" when absent).
func (s *Store) MetaGet(ctx context.Context, key string) (string, error) {
	db, err := s.reader()
	if err != nil {
		return "", err
	}
	var v string
	err = db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// MetaSet writes a key of the meta table.
func (s *Store) MetaSet(ctx context.Context, key, value string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
		return err
	})
}
