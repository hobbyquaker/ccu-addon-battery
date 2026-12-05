package main

import (
	"context"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/hobbyquaker/ccu-addon-battery/internal/ifaces"
	"github.com/hobbyquaker/ccu-addon-kit/go/ccusource"
	"github.com/hobbyquaker/ccu-addon-kit/go/litesource"
)

// On a classic CCU the kit's source probes every interface process once, for two seconds, when
// it first lists the interfaces, and leaves a radio process that did not answer then out for the
// rest of the run: its devices are never learned and no event of it is taken, without a word in
// the log. A BidCos-RF that is slow at the addon's start (rfd busy at boot, lighttpd's port 2001
// not proxied yet) would so be missing until the addon restarts. Until the kit probes again
// later, the addon waits for the radio processes the system names before it builds the source,
// and says in the log which interfaces it records.

// radioURL is the XML-RPC endpoint the kit's source uses for a radio interface of
// InterfacesList.xml: xmlrpc:// as http://, a binrpc URL the process's XML-RPC port.
func radioURL(name, raw string) string {
	scheme, rest, ok := strings.Cut(strings.TrimSpace(raw), "://")
	if !ok {
		return ""
	}
	switch strings.ToLower(scheme) {
	case "xmlrpc", "http":
		return "http://" + rest
	case "xmlrpc_bin", "binrpc":
		switch name {
		case "BidCos-RF":
			return "http://127.0.0.1:2001"
		case "HmIP-RF":
			return "http://127.0.0.1:2010"
		}
	}
	return ""
}

// namedRadios are the radio interfaces the addon records that the system's interface list
// names, with their endpoints; none when the file cannot be read.
func namedRadios(path string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	m, err := ccusource.ParseInterfacesList(b)
	if err != nil {
		return out
	}
	for name, raw := range m {
		if !ifaces.IsSupported(name) {
			continue
		}
		if u := radioURL(name, raw); u != "" {
			out[name] = u
		}
	}
	return out
}

// awaitRadios waits until every radio process of the interface list answers within two seconds,
// at most max, and answers the ones that did not (sorted).
func awaitRadios(ctx context.Context, path string, max time.Duration, every time.Duration, logf func(string, ...any)) []string {
	pending := namedRadios(path)
	deadline := time.Now().Add(max)
	logged := false
	for {
		for name, u := range pending {
			c := &ccusource.Client{URL: u, Client: &http.Client{Timeout: 2 * time.Second}}
			cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_, err := c.Call(cctx, "system.listMethods")
			cancel()
			if err == nil {
				delete(pending, name)
			}
		}
		if len(pending) == 0 || ctx.Err() != nil || !time.Now().Before(deadline) {
			break
		}
		if !logged {
			logf("battery: waiting for %s to answer", strings.Join(sortedKeys(pending), ", "))
			logged = true
		}
		select {
		case <-ctx.Done():
		case <-time.After(every):
		}
	}
	return sortedKeys(pending)
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// logRadios says which radio interfaces the source records, and warns about one the system's
// interface list names that the source left out: its devices stay unrecorded until the addon
// restarts.
func logRadios(ctx context.Context, src interface {
	Interfaces(context.Context) ([]litesource.Interface, error)
}, path string, logf func(string, ...any)) []string {
	list, err := src.Interfaces(ctx)
	if err != nil {
		logf("battery: the interfaces: %v", err)
		return nil
	}
	have := map[string]bool{}
	var recorded []string
	for _, i := range list {
		if ifaces.IsSupported(i.Name) {
			have[i.Name] = true
			recorded = append(recorded, i.Name)
		}
	}
	sort.Strings(recorded)
	if len(recorded) == 0 {
		logf("battery: no radio interface to record (%s)", strings.Join(ifaces.Supported, ", "))
	} else {
		logf("battery: recording the interfaces %s", strings.Join(recorded, ", "))
	}
	var missing []string
	for _, name := range sortedKeys(namedRadios(path)) {
		if !have[name] {
			missing = append(missing, name)
			logf("battery: %s is in %s but did not answer at the start: its devices are not recorded until the addon is restarted", name, path)
		}
	}
	return missing
}
