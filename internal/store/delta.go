package store

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"
)

// The change log. The histories - samples, evidence events and the current rows - are not
// written into the database at every write interval: SQLite rewrites a whole 4 KiB page for a row
// of some 30 bytes, and every device's samples sit on a page of their own, so a daily row of each
// of 100 devices costs 100 pages (and again at the checkpoint) whatever the interval. Instead,
// each write interval appends only the new rows to a small file beside the database
// (battery.db-delta), and the database takes them in one transaction rarely: when the log is 30
// days old or holds 2 MiB, at the next start, and before a move, an export of the readings, an
// import or a detection run - not before a backup, whose snapshot carries a copy of the log
// (internal/snapshot). Between those the store reads the log's rows from RAM, so every page and
// API sees them. Each intake costs about a page per device (more where a page splits), however
// many rows it brings, so a rare one is the cheap one.
//
// The log is append-only. Its first line names it (a random id), every line carries the CRC-32
// of its payload, and every append is one write followed by fsync. A line that is cut off (a
// power cut during an append) or does not match its CRC ends the log: what follows it is dropped,
// never the lines before it and never the database. The transaction that takes the log into the
// database also records the log's id in meta (delta_applied), with synchronous=FULL, before the
// file is removed; a power cut between the commit and the removal leaves a log that the next
// start recognises as taken and removes. So a power cut loses at most the rows of one write
// interval, which are still in RAM.

// DeltaSuffix is the change log's suffix to the database file's name.
const DeltaSuffix = "-delta"

// DeltaPath is the change log beside the database file at path.
func DeltaPath(path string) string { return path + DeltaSuffix }

// When the change log is taken into the database (Config.MergeAge, Config.MergeBytes).
const (
	MergeAgeDefault   = 30 * 24 * time.Hour
	MergeBytesDefault = 2 << 20
)

// metaDeltaApplied is the meta key that names the change log the database took last.
const metaDeltaApplied = "delta_applied"

// rec is one row of the histories: a sample, an event or a device's current row.
type rec struct {
	kind byte // 's', 'e', 'c'
	s    Sample
	e    Event
	c    Current
}

func (r rec) device() string {
	switch r.kind {
	case 's':
		return r.s.Interface + "." + r.s.Address
	case 'e':
		return r.e.Interface + "." + r.e.Address
	}
	return r.c.Interface + "." + r.c.Address
}

// encode is the record as a compact JSON array.
func (r rec) encode() []byte {
	var v []any
	switch r.kind {
	case 's':
		v = []any{"s", r.s.Interface, r.s.Address, r.s.TS, r.s.Voltage, r.s.LowBat, r.s.Source}
	case 'e':
		v = []any{"e", r.e.Interface, r.e.Address, r.e.TS, r.e.Key, r.e.Value}
	default:
		c := r.c
		v = []any{"c", c.Interface, c.Address, c.Voltage, c.VoltageTS, c.VoltageStatus, c.LowBat, c.LowBatSince, c.Unreach, c.UnreachSince, c.Booted, c.LastReport}
	}
	b, _ := json.Marshal(v) // strings, numbers, nil and bools only
	return b
}

var errRecord = errors.New("not a record")

func decodeRec(b []byte) (rec, error) {
	var a []json.RawMessage
	if err := json.Unmarshal(b, &a); err != nil || len(a) == 0 {
		return rec{}, errRecord
	}
	var kind string
	if json.Unmarshal(a[0], &kind) != nil {
		return rec{}, errRecord
	}
	into := func(want int, dst ...any) error {
		if len(a) != want {
			return errRecord
		}
		for i, d := range dst {
			if err := json.Unmarshal(a[i+1], d); err != nil {
				return errRecord
			}
		}
		return nil
	}
	var r rec
	var err error
	switch kind {
	case "s":
		r.kind = 's'
		s := &r.s
		err = into(7, &s.Interface, &s.Address, &s.TS, &s.Voltage, &s.LowBat, &s.Source)
	case "e":
		r.kind = 'e'
		e := &r.e
		err = into(6, &e.Interface, &e.Address, &e.TS, &e.Key, &e.Value)
	case "c":
		r.kind = 'c'
		c := &r.c
		err = into(12, &c.Interface, &c.Address, &c.Voltage, &c.VoltageTS, &c.VoltageStatus, &c.LowBat, &c.LowBatSince, &c.Unreach, &c.UnreachSince, &c.Booted, &c.LastReport)
	default:
		err = errRecord
	}
	if err == nil && r.device() == "." {
		err = errRecord
	}
	return r, err
}

// apply writes the record into the database.
func (r rec) apply(tx *sql.Tx) error {
	switch r.kind {
	case 's':
		x := r.s
		_, err := tx.Exec(`INSERT OR REPLACE INTO samples (interface, address, ts, voltage, low_bat, source) VALUES (?, ?, ?, ?, ?, ?)`,
			x.Interface, x.Address, x.TS, x.Voltage, boolInt(x.LowBat), x.Source)
		return err
	case 'e':
		x := r.e
		_, err := tx.Exec(`INSERT INTO events (interface, address, ts, key, value) VALUES (?, ?, ?, ?, ?)`, x.Interface, x.Address, x.TS, x.Key, x.Value)
		return err
	}
	c := r.c
	_, err := tx.Exec(`INSERT INTO current (interface, address, voltage, voltage_ts, voltage_status, low_bat, low_bat_since, unreach, unreach_since, booted, last_report)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (interface, address) DO UPDATE SET voltage = excluded.voltage, voltage_ts = excluded.voltage_ts, voltage_status = excluded.voltage_status,
  low_bat = excluded.low_bat, low_bat_since = excluded.low_bat_since, unreach = excluded.unreach, unreach_since = excluded.unreach_since,
  booted = excluded.booted, last_report = excluded.last_report`,
		c.Interface, c.Address, c.Voltage, nz(c.VoltageTS), c.VoltageStatus, boolInt(c.LowBat), nz(c.LowBatSince), boolInt(c.Unreach), nz(c.UnreachSince), boolInt(c.Booted), nz(c.LastReport))
	return err
}

// frame is one line of the log: the payload's CRC-32 in hex, a space, the payload, a newline.
func frame(payload []byte) []byte {
	out := make([]byte, 0, len(payload)+10)
	out = append(out, fmt.Sprintf("%08x ", crc32.ChecksumIEEE(payload))...)
	out = append(out, payload...)
	return append(out, '\n')
}

// deltaHeader is the log's first line.
type deltaHeader struct {
	Format int    `json:"delta"`
	ID     string `json:"id"`
}

func newDeltaID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

// deltaFile is what readDelta found in a log.
type deltaFile struct {
	ID   string
	Recs []rec
	// Good is the length of the log up to its last intact line; Size the file's length. A
	// difference is the torn tail that was dropped.
	Good, Size int64
}

// readDelta reads a change log, up to its first line that is cut off, does not match its CRC or
// is not a record. A log whose first line is not intact names nothing (ID "") and holds nothing.
func readDelta(path string) (deltaFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return deltaFile{}, err
	}
	out := deltaFile{Size: int64(len(b))}
	var off int64
	for first := true; len(b) > 0; first = false {
		nl := bytes.IndexByte(b, '\n')
		if nl < 0 {
			break // cut off
		}
		line := b[:nl]
		if len(line) < 10 || line[8] != ' ' {
			break
		}
		want, err := strconv.ParseUint(string(line[:8]), 16, 32)
		payload := line[9:]
		if err != nil || uint32(want) != crc32.ChecksumIEEE(payload) {
			break
		}
		if first {
			var h deltaHeader
			if json.Unmarshal(payload, &h) != nil || h.Format != 1 || h.ID == "" {
				break
			}
			out.ID = h.ID
		} else {
			r, err := decodeRec(payload)
			if err != nil {
				break
			}
			out.Recs = append(out.Recs, r)
		}
		off += int64(nl) + 1
		b = b[nl+1:]
	}
	out.Good = off
	if out.ID == "" {
		out.Recs, out.Good = nil, 0
	}
	return out, nil
}

// syncDir makes a new or removed directory entry durable.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

// ---- the store's side ------------------------------------------------------------------------

// deltaState is the store's change log: its id ("" while there is none), its length, when its
// first rows were appended (Unix ms), and whether an append failed in a way that left the file
// in doubt (it is then taken into the database at the next write instead of appended to).
type deltaState struct {
	id     string
	size   int64
	since  int64
	broken bool
}

// addRec queues a history record; a device's current row replaces the one of it still in RAM.
func (s *Store) addRec(r rec) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.kind == 'c' {
		k := r.device()
		if i, ok := s.curRAM[k]; ok && i >= s.appended && i < len(s.hist) {
			s.hist[i] = r
			return
		}
	}
	if len(s.hist)-s.appended >= s.maxQ {
		// the oldest row only in RAM goes (the store could not write for a long time)
		s.hist = append(s.hist[:s.appended], s.hist[s.appended+1:]...)
		s.drop++
		s.reindexLocked()
	}
	s.hist = append(s.hist, r)
	if r.kind == 'c' {
		s.curRAM[r.device()] = len(s.hist) - 1
	}
}

func (s *Store) reindexLocked() {
	s.curRAM = map[string]int{}
	for i := s.appended; i < len(s.hist); i++ {
		if s.hist[i].kind == 'c' {
			s.curRAM[s.hist[i].device()] = i
		}
	}
}

// appendLocked appends the history rows only in RAM to the change log: one write, fsync.
func (s *Store) appendLocked() error {
	if s.appended >= len(s.hist) {
		return nil
	}
	path := DeltaPath(s.path)
	var buf []byte
	fresh := s.delta.id == ""
	id := s.delta.id
	if fresh {
		id = newDeltaID()
		h, _ := json.Marshal(deltaHeader{Format: 1, ID: id})
		buf = append(buf, frame(h)...)
	}
	for _, r := range s.hist[s.appended:] {
		buf = append(buf, frame(r.encode())...)
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if fresh {
		// a log left behind by a removal that failed was taken into the database already
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o640)
	if err != nil {
		return err
	}
	_, werr := f.Write(buf)
	if werr == nil {
		werr = f.Sync()
	}
	if werr != nil {
		// back to the last intact line, so a later append does not follow a torn one
		if fresh {
			f.Close()
			os.Remove(path)
		} else if terr := f.Truncate(s.delta.size); terr != nil {
			s.delta.broken = true
		}
		f.Close()
		return werr
	}
	if err := f.Close(); err != nil {
		return err
	}
	if fresh {
		syncDir(filepath.Dir(path))
		s.delta = deltaState{id: id, since: s.cfg.Now().UnixMilli()}
	}
	s.delta.size += int64(len(buf))
	s.appended = len(s.hist)
	s.curRAM = map[string]int{}
	return nil
}

// replayLocked takes a change log found beside the database at its opening (the store stopped
// before the log was taken in: a stop, a power cut) into the database and removes it.
func (s *Store) replayLocked(db *sql.DB, path string) error {
	dpath := DeltaPath(path)
	d, err := readDelta(dpath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var applied string
	_ = db.QueryRow(`SELECT value FROM meta WHERE key = ?`, metaDeltaApplied).Scan(&applied)
	switch {
	case d.ID == "":
		s.logf("store: the change log %s holds nothing intact (%d bytes); removed", dpath, d.Size)
	case d.ID == applied:
		// taken in already; the removal did not happen before the stop
	default:
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		for _, r := range d.Recs {
			if err := r.apply(tx); err != nil {
				tx.Rollback()
				return fmt.Errorf("change log %s: %w", dpath, err)
			}
		}
		if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, metaDeltaApplied, d.ID); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if d.Good < d.Size {
			s.logf("store: %d rows of the change log taken into the database; a cut-off tail of %d bytes was dropped", len(d.Recs), d.Size-d.Good)
		} else {
			s.logf("store: %d rows of the change log taken into the database", len(d.Recs))
		}
	}
	if err := os.Remove(dpath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	syncDir(filepath.Dir(dpath))
	return nil
}

// recSamples answers the sample rows of a device in a span that are not in the database yet.
func (s *Store) recSamplesLocked(iface, address string, from, to int64) []Sample {
	var out []Sample
	for _, r := range s.hist {
		if r.kind == 's' && r.s.Interface == iface && r.s.Address == address && r.s.TS >= from && r.s.TS <= to {
			out = append(out, r.s)
		}
	}
	return out
}

// mergeSamples puts the rows not in the database yet over the database's (a row at the same
// millisecond replaces the older one, as the write does), oldest first.
func mergeSamples(db, pending []Sample) []Sample {
	if len(pending) == 0 {
		return db
	}
	at := map[int64]int{}
	for i, r := range db {
		at[r.TS] = i
	}
	for _, r := range pending {
		if i, ok := at[r.TS]; ok {
			db[i] = r
			continue
		}
		at[r.TS] = len(db)
		db = append(db, r)
	}
	sort.Slice(db, func(i, j int) bool { return db[i].TS < db[j].TS })
	return db
}
