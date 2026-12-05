package changes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
)

// The stock at home: a battery change the user records takes its batteries off the stock of
// their size, and deleting it gives them back. Which changes take:
//
//   - a change recorded by hand (POST changes, source manual) and a detection the user confirms
//     (status accepted from the inbox, or a manual entry merged into it) take when they become
//     accepted - from then on the change "keeps" what it took;
//   - imports (source import, the CSV and bulk backfill) never take: they are history;
//   - changes accepted before the deduction existed (1.7.5) never take, also when edited later;
//   - a change that keeps a take gives it back when it is deleted or no longer accepted
//     (rejected, back to pending), and an edit of its batteries moves the take (another size,
//     another count).
//
// What a change takes is its batteries per slot: count x size, a slot without a count one
// battery; a change without batteries takes what the device's profile has (the battery table, or
// the user's own setting); a size that is not known ("", fixed cells, a pack) takes nothing. The
// stock never goes below 0 (a size not counted is 0, and taking from it takes nothing); the change
// keeps what was really taken, so giving back never adds more than it took.
//
// The take is kept per change in the meta table ("stock_taken/<id>", JSON size -> count), not in a
// column of changes: an older addon opens the same database.

// Stock is where the batteries are taken from: the shopping settings' stock per size.
type Stock interface {
	// AdjustStock adds delta per size (negative takes) and answers what was applied.
	AdjustStock(delta map[string]int) (map[string]int, error)
}

const stockTakenKey = "stock_taken/"

// SetStock gives the service the stock to take from; without one nothing is taken.
func (s *Service) SetStock(st Stock) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stock = st
}

// wantedStock is what an accepted change takes: count per size.
func (s *Service) wantedStock(c Change) map[string]int {
	out := map[string]int{}
	add := func(t string, n int) {
		t = strings.TrimSpace(t)
		if t == "" || strings.EqualFold(t, "fixed") || strings.EqualFold(t, "pack") {
			return
		}
		if n <= 0 {
			n = 1
		}
		out[t] += n
	}
	if len(c.Batteries) > 0 {
		for _, b := range c.Batteries {
			add(b.Type, b.Count)
		}
		return out
	}
	if x := s.devs[key(c.Interface, c.Address)]; x != nil {
		for _, sl := range x.profile.Slots {
			if sl.Replaceable != nil && !*sl.Replaceable {
				continue
			}
			add(sl.Type, sl.Count)
		}
	}
	return out
}

// readTaken answers what a change keeps; managed is false for a change that never took.
func readTaken(q querier, id int64) (map[string]int, bool, error) {
	var v string
	err := q.QueryRow(`SELECT value FROM meta WHERE key = ?`, stockTakenKey+strconv.FormatInt(id, 10)).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	m := map[string]int{}
	if err := json.Unmarshal([]byte(v), &m); err != nil {
		return map[string]int{}, true, nil // unreadable: keeps nothing, still managed
	}
	return m, true, nil
}

// settleStockLocked brings what change id keeps in line with what it should keep now, after its
// row was written (c is the row as it is now; gone says it was deleted). start says the change
// became accepted by this write (recorded, confirmed) and may begin to take; a change that never
// took and does not start is left alone. Called with s.mu held, after the commit.
func (s *Service) settleStockLocked(ctx context.Context, id int64, c Change, gone, start bool) {
	if s.stock == nil || id <= 0 {
		return
	}
	db, err := s.o.Store.DB()
	if err != nil {
		s.logf("changes: stock: %v", err)
		return
	}
	taken, managed, err := readTaken(db, id)
	if err != nil {
		s.logf("changes: stock of change %d: %v", id, err)
		return
	}
	if !managed && !start {
		return
	}
	want := map[string]int{}
	if !gone && c.Status == StatusAccepted && c.Source != KindImport {
		want = s.wantedStock(c)
	}
	// give back what it keeps, take what it should keep: one delta per size
	delta := map[string]int{}
	for t, n := range taken {
		delta[t] += n
	}
	for t, n := range want {
		delta[t] -= n
	}
	applied := map[string]int{}
	if len(delta) > 0 {
		applied, err = s.stock.AdjustStock(delta)
		if err != nil {
			s.logf("changes: stock of change %d: %v (not changed)", id, err)
			return
		}
	}
	// what it keeps now: what it kept, less what came back, plus what was taken
	keep := map[string]int{}
	for t := range union(taken, want) {
		if n := taken[t] - applied[t]; n > 0 {
			keep[t] = n
		}
	}
	if len(applied) > 0 {
		s.logf("changes: %s %s: stock %s", c.Interface, c.Address, describeDelta(applied))
	}
	k := stockTakenKey + strconv.FormatInt(id, 10)
	err = s.o.Store.Write(ctx, func(tx *sql.Tx) error {
		if gone {
			_, err := tx.Exec(`DELETE FROM meta WHERE key = ?`, k)
			return err
		}
		b, _ := json.Marshal(keep)
		_, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, string(b))
		return err
	})
	if err != nil {
		s.logf("changes: stock of change %d: keeping the take: %v", id, err)
	}
}

// TakenStock answers what a change keeps taken from the stock (empty: nothing).
func (s *Service) TakenStock(ctx context.Context, id int64) (map[string]int, error) {
	db, err := s.o.Store.DB()
	if err != nil {
		return nil, err
	}
	m, _, err := readTaken(db, id)
	if m == nil {
		m = map[string]int{}
	}
	return m, err
}

func union(a, b map[string]int) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

func describeDelta(d map[string]int) string {
	keys := make([]string, 0, len(d))
	for k := range d {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		n := d[k]
		sign := "+"
		if n < 0 {
			sign = ""
		}
		parts = append(parts, sign+strconv.Itoa(n)+" "+k)
	}
	return strings.Join(parts, ", ")
}
