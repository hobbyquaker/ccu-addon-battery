package recorder

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/hobbyquaker/ccu-addon-kit/go/litesource"
)

// WaitingLogEvery is how often an interface that keeps saying it is still starting is said in
// the log again; the first time is said at once.
const WaitingLogEvery = 10 * time.Minute

// readErrNames is how many devices a summarised read error names before it only counts.
const readErrNames = 20

// notReady says whether a read failed because the interface process does not answer yet, not
// because of the one device: openccu-lite's lite-rpc answers -32000 ("HmIP-RF is still
// starting") while hmipserver starts; on a classic CCU the process refuses the connection or
// does not answer in time, and ccusource refuses a radio process that has not answered yet. Such
// an error would come for every device of the interface, so the sweep stops there.
func notReady(err error) bool {
	if err == nil {
		return false
	}
	var re *litesource.RPCError
	if errors.As(err, &re) {
		return re.Code == -32000
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	s := err.Error()
	for _, sub := range []string{"connection refused", "still starting", "does not answer"} {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// sweep is one round of :0 reads: the interfaces it covers (nil: all), the ones found still
// starting, how many devices each answered for, and the per-device errors.
type sweep struct {
	only map[string]bool
	down map[string]bool
	read map[string]int
	errs readErrs
}

func newSweep(only []string) *sweep {
	sw := &sweep{down: map[string]bool{}, read: map[string]int{}}
	if only != nil {
		sw.only = map[string]bool{}
		for _, n := range only {
			sw.only[n] = true
		}
	}
	return sw
}

// covers says whether the sweep reads the interface.
func (sw *sweep) covers(iface string) bool {
	return sw.only == nil || sw.only[iface]
}

// readErrs collects the per-device read errors of a sweep, so one error that many devices give
// is one line with all of them (counted, the first readErrNames named), not a line per device.
type readErrs struct {
	order []string
	by    map[string]*readErr
}

type readErr struct {
	iface, err string
	addrs      []string
}

func (e *readErrs) add(iface, address string, err error) {
	if e.by == nil {
		e.by = map[string]*readErr{}
	}
	k := iface + "\x00" + err.Error()
	x := e.by[k]
	if x == nil {
		x = &readErr{iface: iface, err: err.Error()}
		e.by[k] = x
		e.order = append(e.order, k)
	}
	x.addrs = append(x.addrs, address)
}

// lines are the log lines, one per distinct error, in the order the errors came.
func (e *readErrs) lines() []string {
	var out []string
	for _, k := range e.order {
		x := e.by[k]
		if len(x.addrs) == 1 {
			out = append(out, fmt.Sprintf("recorder: %s %s:0 VALUES: %s", x.iface, x.addrs[0], x.err))
			continue
		}
		addrs := append([]string(nil), x.addrs...)
		sort.Strings(addrs)
		names := addrs
		more := ""
		if len(names) > readErrNames {
			more = fmt.Sprintf(" and %d more", len(names)-readErrNames)
			names = names[:readErrNames]
		}
		out = append(out, fmt.Sprintf("recorder: %s :0 VALUES of %d devices: %s (%s%s)", x.iface, len(addrs), x.err, strings.Join(names, ", "), more))
	}
	return out
}

func (e *readErrs) log(logf func(string, ...any)) {
	for _, l := range e.lines() {
		logf("%s", l)
	}
}

// wait marks an interface whose :0 reads said it is still starting: said in the log once (and
// every WaitingLogEvery while it lasts), read again with the learning backoff. Only the Run loop
// calls it.
func (r *Recorder) wait(name string, err error) {
	now := r.o.Now()
	u := r.waiting[name]
	if u == nil {
		u = &unlearned{since: now}
		r.waiting[name] = u
	}
	u.attempts++
	if _, said := r.unlearned[name]; said {
		return // its listDevices failure is in the log already, with the same backoff
	}
	if !u.logged.IsZero() && now.Sub(u.logged) < WaitingLogEvery {
		return
	}
	u.logged = now
	if u.attempts == 1 {
		r.logf("recorder: %s is still starting, retrying in %s (%v)", name, r.backoff(u.attempts), err)
		return
	}
	r.logf("recorder: %s is still starting since %s (attempt %d), retrying in %s (%v)", name, u.since.Format("15:04:05"), u.attempts, r.backoff(u.attempts), err)
}

// ready clears an interface from the waiting ones and says so, with how many devices it
// answered for.
func (r *Recorder) ready(name string, read int) {
	u := r.waiting[name]
	if u == nil {
		return
	}
	delete(r.waiting, name)
	devices := "devices"
	if read == 1 {
		devices = "device"
	}
	r.logf("recorder: %s answers: %d %s read (it was starting since %s, %d attempts)", name, read, devices, u.since.Format("15:04:05"), u.attempts)
}

func (r *Recorder) waitingNames() []string {
	out := make([]string, 0, len(r.waiting))
	for n := range r.waiting {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// reread reads the :0 VALUES of the waiting interfaces named again.
func (r *Recorder) reread(ctx context.Context, names []string) {
	if err := r.readZero(ctx, names); err != nil && ctx.Err() == nil {
		r.logf("recorder: reading %s again: %v", strings.Join(names, ", "), err)
	}
}
