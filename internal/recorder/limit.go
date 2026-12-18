package recorder

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"time"

	"github.com/hobbyquaker/ccu-addon-battery/internal/store"
)

// The LOW_BAT_LIMIT set on a device. A Homematic IP device keeps it in the MASTER paramset of its
// maintenance channel (<address>:0), a BidCos device that has one (HM-CC-RT-DN, HM-TC-IT-WM-W-EU,
// HM-Sec-SFA-SM) in the MASTER paramset of the device (<address>). It is the level at which the
// device reports a low battery itself, and the user may have changed it in the WebUI: it wins over
// the table's default and over the level the addon computes from the user's own batteries, for the
// low level, the forecast and the shopping list (batteries.Seen). Self-built BidCos devices
// (HB-...) that have the parameter keep it in the device's MASTER paramset as well.
//
// Both interface processes answer MASTER from their own cache, so the read costs nothing on air.
// It is read for every battery device with a voltage once it is learned, again every LimitRefresh
// (it changes only when the user edits the device), and after a CONFIG_PENDING report went from
// true to false (the device took a new configuration). Only a value that changed is written; a
// read that fails (a device whose MASTER the process has not cached, a process that does not
// answer) keeps the value known, quietly.

// LimitRefresh is how often the LOW_BAT_LIMIT of every device is read again.
const LimitRefresh = 24 * time.Hour

// LimitKey is the parameter read.
const LimitKey = "LOW_BAT_LIMIT"

// limitAddress is the channel whose MASTER paramset holds the LOW_BAT_LIMIT of a device.
func limitAddress(d *device) string {
	if d.hmip {
		return d.Address + ":0"
	}
	return d.Address
}

// wantLimit asks for a read of the device's LOW_BAT_LIMIT soon (key: interface + "." + address;
// "" reads what is due). The caller may hold the lock.
func (r *Recorder) wantLimit(key string) {
	if key != "" {
		r.limitWant[key] = true
	}
	select {
	case r.limitWake <- struct{}{}:
	default:
	}
}

// followLimits reads the LOW_BAT_LIMIT of the devices that are due: never read in this run, read
// LimitRefresh ago, or asked for (wantLimit).
func (r *Recorder) followLimits(ctx context.Context) {
	for {
		next := r.readLimits(ctx)
		t := time.NewTimer(next)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-r.limitWake:
			t.Stop()
		case <-t.C:
		}
	}
}

// readLimits reads the due devices and answers when the next one is due.
func (r *Recorder) readLimits(ctx context.Context) time.Duration {
	now := r.o.Now()
	r.mu.Lock()
	var todo []*device
	next := LimitRefresh
	for k, d := range r.devs {
		if !d.tracked || d.VoltageDP == "" {
			continue // without a voltage the device has no low level to compare
		}
		switch d.profile.Power {
		case "mains", "bus", "host":
			continue // no batteries, no low level
		}
		at, read := r.limitRead[k]
		age := now.Sub(at)
		if !read || r.limitWant[k] || age >= LimitRefresh {
			todo = append(todo, d)
			continue
		}
		if left := LimitRefresh - age; left < next {
			next = left
		}
	}
	r.mu.Unlock()
	sort.Slice(todo, func(i, j int) bool { return todo[i].Address < todo[j].Address })
	changed := 0
	r.mu.Lock()
	ifs := make([]string, len(todo)) // a learn may replace a device's row meanwhile
	for i, d := range todo {
		ifs[i] = d.Interface
	}
	r.mu.Unlock()
	down := map[string]bool{} // the interfaces still starting: their devices stay due
	readOne := false
	for i, d := range todo {
		if down[ifs[i]] {
			continue
		}
		if readOne {
			select {
			case <-ctx.Done():
				return next
			case <-time.After(r.o.ReadPause):
			}
		}
		r.mu.Lock()
		k := d.Interface + "." + d.Address
		addr := limitAddress(d)
		delete(r.limitWant, k)
		r.limitRead[k] = r.o.Now()
		r.mu.Unlock()
		readOne = true
		vals, err := r.o.Source.Read(ctx, d.Interface, addr, "MASTER")
		if err != nil {
			if notReady(err) {
				// the interface process is still starting: none of its devices would answer.
				// This one and the rest stay due and are read once the process answers.
				r.mu.Lock()
				delete(r.limitRead, k)
				r.mu.Unlock()
				down[ifs[i]] = true
				continue
			}
			continue // not cached, not reachable: the value known stays
		}
		v := 0.0
		if raw, ok := vals[LimitKey]; ok {
			var f float64
			if json.Unmarshal(raw, &f) != nil {
				continue // not a number: leave what is known
			}
			v = math.Round(f*100) / 100
		}
		if r.setLimit(ctx, d, v) {
			changed++
		}
	}
	if changed > 0 {
		if err := r.o.Store.WriteDevices(); err != nil {
			r.logf("recorder: writing the LOW_BAT_LIMIT values: %v (kept for the next write)", err)
		}
	}
	if len(todo) > 0 && next > LimitRefresh {
		next = LimitRefresh
	}
	if len(down) > 0 && next > r.o.LearnRetryMax {
		next = r.o.LearnRetryMax
	}
	return next
}

// setLimit takes the LOW_BAT_LIMIT read from a device (0: it has none, or set 0 - the table's
// level then) and answers whether it changed; a change goes into the store's queue and the
// device's profile.
func (r *Recorder) setLimit(ctx context.Context, d *device, v float64) bool {
	if v < 0 {
		v = 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if math.Abs(d.LowBatLimit-v) < 1e-9 {
		return false
	}
	was := d.LowBatLimit
	d.LowBatLimit, d.LowBatLimitAt = v, r.o.Now().UnixMilli()
	if v == 0 {
		d.LowBatLimitAt = 0
		r.o.Store.PutLowBatLimit(d.Interface, d.Address, nil)
	} else {
		r.o.Store.PutLowBatLimit(d.Interface, d.Address, &store.LowBatLimit{Value: v, At: d.LowBatLimitAt, Source: "device"})
	}
	tableLow := d.profile.Low
	if d.profile.LowSource == "device" && d.profile.LowTable > 0 {
		tableLow = d.profile.LowTable
	}
	if d.profile.LowSource == "device" && d.profile.LowOverride > 0 {
		tableLow = d.profile.LowOverride
	}
	r.profileLocked(ctx, d, false)
	switch {
	case v == 0:
		r.logf("recorder: %s %s (%s): no LOW_BAT_LIMIT set on the device any more (was %.2f V)", d.Interface, d.Address, d.Model, was)
	case was == 0 && (tableLow == 0 || math.Abs(tableLow-v) < 1e-9):
		// the first read of a device that keeps its default: not worth a line
	default:
		r.logf("recorder: %s %s (%s): LOW_BAT_LIMIT %.2f V set on the device (low level %.2f V, %s)", d.Interface, d.Address, d.Model, v, d.profile.Low, d.profile.LowSource)
	}
	return true
}
