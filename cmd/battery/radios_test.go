package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hobbyquaker/ccu-addon-kit/go/ccusource"
	"github.com/hobbyquaker/ccu-addon-kit/go/litesource"
)

func TestRadioURL(t *testing.T) {
	for _, c := range []struct{ name, raw, want string }{
		{"BidCos-RF", "xmlrpc_bin://127.0.0.1:32001", "http://127.0.0.1:2001"},
		{"HmIP-RF", "xmlrpc://127.0.0.1:32010", "http://127.0.0.1:32010"},
		{"HmIP-RF", "binrpc://127.0.0.1:32010", "http://127.0.0.1:2010"},
		{"VirtualDevices", "xmlrpc_bin://127.0.0.1:39292", ""},
		{"BidCos-RF", "127.0.0.1:2001", ""},
		{"BidCos-RF", "ftp://x", ""},
	} {
		if got := radioURL(c.name, c.raw); got != c.want {
			t.Errorf("radioURL(%q, %q) = %q, want %q", c.name, c.raw, got, c.want)
		}
	}
}

// a fake interface process: answers system.listMethods once ready says so
func fakeProcess(t *testing.T, ready *atomic.Bool) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ready.Load() {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		out, _ := ccusource.MarshalResponse([]any{"init"})
		w.Header().Set("Content-Type", "text/xml")
		w.Write(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func interfacesList(t *testing.T, entries map[string]string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8" ?><interfaces v="1.0">`)
	for n, u := range entries {
		fmt.Fprintf(&b, "<ipc><name>%s</name><url>%s</url></ipc>", n, u)
	}
	b.WriteString("</interfaces>")
	p := filepath.Join(t.TempDir(), "InterfacesList.xml")
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAwaitRadios(t *testing.T) {
	var bidReady, ipReady atomic.Bool
	ipReady.Store(true)
	bid, ip := fakeProcess(t, &bidReady), fakeProcess(t, &ipReady)
	path := interfacesList(t, map[string]string{
		"BidCos-RF":      "xmlrpc://" + strings.TrimPrefix(bid.URL, "http://"),
		"HmIP-RF":        "xmlrpc://" + strings.TrimPrefix(ip.URL, "http://"),
		"VirtualDevices": "xmlrpc://127.0.0.1:1/groups", // never waited for
	})
	var logs []string
	logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }

	// BidCos-RF comes up after a while: the wait ends when it answers
	time.AfterFunc(150*time.Millisecond, func() { bidReady.Store(true) })
	start := time.Now()
	if late := awaitRadios(context.Background(), path, 5*time.Second, 20*time.Millisecond, logf); len(late) != 0 {
		t.Fatalf("late = %v", late)
	}
	if d := time.Since(start); d < 100*time.Millisecond || d > 3*time.Second {
		t.Errorf("waited %v", d)
	}
	if len(logs) != 1 || logs[0] != "battery: waiting for BidCos-RF to answer" {
		t.Errorf("logs = %q", logs)
	}

	// one that never answers is named after the wait
	bidReady.Store(false)
	if late := awaitRadios(context.Background(), path, 100*time.Millisecond, 20*time.Millisecond, logf); strings.Join(late, ",") != "BidCos-RF" {
		t.Errorf("late = %v", late)
	}

	// no interface list (not a CCU, a test machine): nothing to wait for
	if late := awaitRadios(context.Background(), filepath.Join(t.TempDir(), "none.xml"), time.Second, time.Millisecond, logf); len(late) != 0 {
		t.Errorf("late = %v", late)
	}
}

type fakeIfaces []litesource.Interface

func (f fakeIfaces) Interfaces(context.Context) ([]litesource.Interface, error) { return f, nil }

type failIfaces struct{}

func (failIfaces) Interfaces(context.Context) ([]litesource.Interface, error) {
	return nil, fmt.Errorf("boom")
}

func TestLogRadios(t *testing.T) {
	path := interfacesList(t, map[string]string{"BidCos-RF": "xmlrpc_bin://127.0.0.1:32001", "HmIP-RF": "xmlrpc://127.0.0.1:32010", "VirtualDevices": "xmlrpc://127.0.0.1:39292/groups"})
	var logs []string
	logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }

	// the source left BidCos-RF out: said in the log
	missing := logRadios(context.Background(), fakeIfaces{{Name: "HmIP-RF"}, {Name: "VirtualDevices"}}, path, logf)
	if strings.Join(missing, ",") != "BidCos-RF" {
		t.Errorf("missing = %v", missing)
	}
	if len(logs) != 2 || logs[0] != "battery: recording the interfaces HmIP-RF" || !strings.Contains(logs[1], "BidCos-RF is in ") {
		t.Errorf("logs = %q", logs)
	}

	logs = nil
	if missing := logRadios(context.Background(), fakeIfaces{{Name: "HmIP-RF"}, {Name: "BidCos-RF"}}, path, logf); len(missing) != 0 {
		t.Errorf("missing = %v", missing)
	}
	if len(logs) != 1 || logs[0] != "battery: recording the interfaces BidCos-RF, HmIP-RF" {
		t.Errorf("logs = %q", logs)
	}

	logs = nil
	if missing := logRadios(context.Background(), fakeIfaces{{Name: "VirtualDevices"}}, filepath.Join(t.TempDir(), "none.xml"), logf); len(missing) != 0 {
		t.Errorf("missing = %v", missing)
	}
	if len(logs) != 1 || logs[0] != "battery: no radio interface to record (BidCos-RF, HmIP-RF)" {
		t.Errorf("logs = %q", logs)
	}

	logs = nil
	if missing := logRadios(context.Background(), failIfaces{}, path, logf); missing != nil || len(logs) != 1 {
		t.Errorf("missing = %v, logs = %q", missing, logs)
	}
}
