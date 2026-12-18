package recorder

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hobbyquaker/ccu-addon-battery/internal/store"
	"github.com/hobbyquaker/ccu-addon-kit/go/addonkit"
	"github.com/hobbyquaker/ccu-addon-kit/go/litesource"
)

func TestNotReady(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"lite-rpc still starting", &litesource.RPCError{Code: -32000, Message: "HmIP-RF is still starting"}, true},
		{"lite-rpc down, wrapped", fmt.Errorf("read: %w", &litesource.RPCError{Code: -32000, Message: "HmIP-RF is down"}), true},
		{"a process fault of the device", &litesource.RPCError{Code: -2, Message: "Unknown instance"}, false},
		{"a refused tier", &litesource.RPCError{Code: -32601, Message: "refused"}, false},
		{"connection refused (errno)", &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, true},
		{"connection refused (text)", errors.New("dial tcp 127.0.0.1:2010: connect: connection refused"), true},
		{"deadline", fmt.Errorf("post: %w", context.DeadlineExceeded), true},
		{"net timeout", &net.DNSError{Err: "i/o timeout", IsTimeout: true}, true},
		{"ccusource not answering yet", errors.New("ccusource: HmIP-RF does not answer (yet)"), true},
		{"a device's own error", errors.New("fault -2: Unknown instance"), false},
		{"an http error", &litesource.HTTPError{Status: 404, Code: "not-found"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := notReady(c.err); got != c.want {
				t.Fatalf("notReady(%v) = %v, want %v", c.err, got, c.want)
			}
		})
	}
}

func TestReadErrLines(t *testing.T) {
	type rec struct{ iface, addr, err string }
	many := make([]rec, 0, 23)
	for i := 0; i < 23; i++ {
		many = append(many, rec{"HmIP-RF", fmt.Sprintf("DEV%02d", 22-i), "rpc -2: Unknown instance"})
	}
	for _, c := range []struct {
		name string
		in   []rec
		want []string
	}{
		{"none", nil, nil},
		{"one", []rec{{"HmIP-RF", "A", "rpc -2: x"}}, []string{"recorder: HmIP-RF A:0 VALUES: rpc -2: x"}},
		{"the same error twice: one line, both named", []rec{{"HmIP-RF", "B", "rpc -2: x"}, {"HmIP-RF", "A", "rpc -2: x"}},
			[]string{"recorder: HmIP-RF :0 VALUES of 2 devices: rpc -2: x (A, B)"}},
		{"different errors and interfaces stay apart, in the order they came", []rec{
			{"HmIP-RF", "A", "rpc -2: x"}, {"BidCos-RF", "C", "rpc -2: x"}, {"HmIP-RF", "B", "rpc -3: y"}, {"HmIP-RF", "D", "rpc -2: x"}},
			[]string{
				"recorder: HmIP-RF :0 VALUES of 2 devices: rpc -2: x (A, D)",
				"recorder: BidCos-RF C:0 VALUES: rpc -2: x",
				"recorder: HmIP-RF B:0 VALUES: rpc -3: y",
			}},
		{"many: counted, the first 20 named", many, []string{
			"recorder: HmIP-RF :0 VALUES of 23 devices: rpc -2: Unknown instance (DEV00, DEV01, DEV02, DEV03, DEV04, DEV05, DEV06, DEV07, DEV08, DEV09, DEV10, DEV11, DEV12, DEV13, DEV14, DEV15, DEV16, DEV17, DEV18, DEV19 and 3 more)",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var e readErrs
			for _, x := range c.in {
				e.add(x.iface, x.addr, errors.New(x.err))
			}
			got := e.lines()
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Fatalf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

// starting is a source whose HmIP-RF answers every read with lite-rpc's -32000 while starting is
// set, as openccu-lite does while hmipserver starts (B-53), and whose devices in fail answer
// their own error once it is up.
type starting struct {
	litesource.Source
	mu       sync.Mutex
	starting bool
	fail     map[string]error // by address
	reads    map[string]int   // VALUES reads, by interface
}

func (f *starting) Read(ctx context.Context, iface, address, paramset string) (map[string]litesource.RawValue, error) {
	f.mu.Lock()
	if paramset == "VALUES" {
		f.reads[iface]++
	}
	down := f.starting && iface == "HmIP-RF"
	ferr := f.fail[strings.TrimSuffix(address, ":0")]
	f.mu.Unlock()
	if down {
		return nil, &litesource.RPCError{Code: -32000, Message: "HmIP-RF is still starting"}
	}
	if ferr != nil && paramset == "VALUES" {
		return nil, ferr
	}
	return f.Source.Read(ctx, iface, address, paramset)
}

func (f *starting) set(on bool) {
	f.mu.Lock()
	f.starting = on
	f.mu.Unlock()
}

func (f *starting) readsOf(iface string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads[iface]
}

// B-53: while hmipserver starts, the HmIP :0 sweep stops at the first "still starting" answer
// and says so once - not a line (and a read) for every device; it reads again with the
// backoff, and the values arrive once the interface answers. A device's own error after that
// stays in the log, one line for all devices that give the same.
func TestStillStartingOneLine(t *testing.T) {
	for _, how := range []string{"backoff", "interface up"} {
		t.Run(how, func(t *testing.T) {
			s := system(t)
			// more HmIP devices, so a per-device sweep would show
			for i := 0; i < 8; i++ {
				a := fmt.Sprintf("SWDO%d", i)
				s.Devices["HmIP-RF"] = append(s.Devices["HmIP-RF"],
					map[string]any{"ADDRESS": a, "TYPE": "HmIP-WRC2", "FIRMWARE": "1.2", "VERSION": 1, "CHILDREN": []string{a + ":0"}},
					map[string]any{"ADDRESS": a + ":0", "TYPE": "MAINTENANCE", "PARENT": a})
				s.Values["HmIP-RF/"+a+":0/VALUES"] = map[string]any{"OPERATING_VOLTAGE": 2.8, "LOW_BAT": false}
			}
			st, err := store.Open(store.Config{AddonDir: t.TempDir(), Log: t.Logf})
			if err != nil {
				t.Fatal(err)
			}
			c := litesource.New(s.URL, addonkit.StaticToken("olt_test"))
			c.Reconnect.Min, c.Reconnect.Max = 10*time.Millisecond, 50*time.Millisecond
			c.Log = t.Logf
			dupErr := &litesource.RPCError{Code: -2, Message: "Unknown instance"}
			src := &starting{Source: c, starting: true, reads: map[string]int{},
				fail: map[string]error{"SWDO1": dupErr, "SWDO2": dupErr, "SWDO3": errors.New("rpc -5: other")}}
			l := &logs{t: t}
			retry := 30 * time.Millisecond
			if how == "interface up" {
				retry = time.Hour
			}
			r := New(Options{Source: src, Store: st, Log: l.logf, ReadPause: time.Millisecond, LearnRetry: retry, LearnRetryMax: 4 * retry})
			ctx, cancel := context.WithCancel(context.Background())
			go r.Run(ctx)
			t.Cleanup(func() { cancel(); st.Close() })
			waitFor(t, func() bool { return r.State() == "live" && s.Streams() > 0 })

			if how == "backoff" {
				waitFor(t, func() bool { return src.readsOf("HmIP-RF") >= 3 }) // retried, still starting
			}
			if n := l.count("still starting"); n != 1 {
				t.Fatalf("still starting: %d lines, want 1: %v", n, l.lines)
			}
			if n := l.count("HmIP-RF is still starting, retrying in"); n != 1 {
				t.Fatalf("the line: %v", l.lines)
			}
			if n := l.count(":0 VALUES"); n != 0 {
				t.Fatalf("per-device lines while starting: %v", l.lines)
			}
			// one read per sweep while starting (the first answer stops it)
			if n := src.readsOf("HmIP-RF"); how == "interface up" && n != 1 {
				t.Fatalf("reads of 10 devices while starting, without a retry: %d", n)
			}
			if v := find(r.Devices("de"), "WRC2"); v == nil || v.Voltage != nil {
				t.Fatalf("WRC2 while starting: %+v", v)
			}

			src.set(false)
			if how == "interface up" {
				s.Push("interface", map[string]any{"interface": "HmIP-RF", "state": "up", "ts": time.Now().UTC().Format(time.RFC3339Nano)})
			}
			waitFor(t, func() bool {
				v := find(r.Devices("de"), "WRC2")
				w := find(r.Devices("de"), "SWDO7")
				return v != nil && v.Voltage != nil && *v.Voltage == 2.9 && w != nil && w.Voltage != nil
			})
			waitFor(t, func() bool { return l.count("HmIP-RF answers:") == 1 })
			if n := l.count("HmIP-RF answers: 7 devices read"); n != 1 { // WRC2, BBL, SWDO0, 4..7
				t.Fatalf("the answers line: %v", l.lines)
			}
			if n := l.count("recorder: HmIP-RF :0 VALUES of 2 devices: rpc -2: Unknown instance (SWDO1, SWDO2)"); n != 1 {
				t.Fatalf("the summarised device error: %v", l.lines)
			}
			if n := l.count("recorder: HmIP-RF SWDO3:0 VALUES: rpc -5: other"); n != 1 {
				t.Fatalf("the single device error: %v", l.lines)
			}
			// up: no more retries
			if how == "backoff" {
				n := src.readsOf("HmIP-RF")
				time.Sleep(10 * retry)
				if src.readsOf("HmIP-RF") != n {
					t.Fatalf("read again after it answered: %d -> %d", n, src.readsOf("HmIP-RF"))
				}
			}
		})
	}
}

// A BidCos-RF that does not answer yet (a classic CCU's rfd refusing the connection) is one
// waiting interface as well.
func TestWaitingBidCos(t *testing.T) {
	r := New(Options{LearnRetry: time.Second, LearnRetryMax: 4 * time.Second, Log: func(string, ...any) {}})
	l := &logs{t: t}
	r.logf = l.logf
	refused := errors.New("dial tcp 127.0.0.1:2001: connect: connection refused")
	for i := 0; i < 3; i++ {
		r.wait("BidCos-RF", refused)
	}
	if l.count("BidCos-RF is still starting, retrying in 1s") != 1 || len(l.lines) != 1 {
		t.Fatalf("lines: %v", l.lines)
	}
	if d := r.retryDelay(); d != 4*time.Second {
		t.Fatalf("retry after 3 attempts: %s", d)
	}
	// said again after WaitingLogEvery
	now := time.Now().Add(WaitingLogEvery)
	r.o.Now = func() time.Time { return now }
	r.wait("BidCos-RF", refused)
	if l.count("still starting since") != 1 {
		t.Fatalf("lines: %v", l.lines)
	}
	// an interface whose listDevices failure is said already is not said twice
	r.unlearned["HmIP-RF"] = &unlearned{}
	r.wait("HmIP-RF", refused)
	if l.count("HmIP-RF") != 0 {
		t.Fatalf("lines: %v", l.lines)
	}
	r.ready("BidCos-RF", 1)
	r.ready("BidCos-RF", 1)
	if l.count("BidCos-RF answers: 1 device read (") != 1 {
		t.Fatalf("lines: %v", l.lines)
	}
	if got := r.waitingNames(); len(got) != 1 || got[0] != "HmIP-RF" {
		t.Fatalf("waiting: %v", got)
	}
}
