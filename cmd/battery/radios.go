package main

import (
	"context"
	"sort"
	"strings"

	"github.com/hobbyquaker/ccu-addon-battery/internal/ifaces"
	"github.com/hobbyquaker/ccu-addon-kit/go/litesource"
)

// logRadios says on a classic CCU which radio interfaces the addon records. The kit's source keeps
// a radio process the system's InterfacesList.xml names but that does not answer yet (rfd busy at
// boot, lighttpd's 2001 not proxied yet), probes it again and announces it once it answers; the
// recorder then learns its devices. Such a one is named as not answering yet.
func logRadios(ctx context.Context, src interface {
	Interfaces(context.Context) ([]litesource.Interface, error)
}, logf func(string, ...any)) (waiting []string) {
	list, err := src.Interfaces(ctx)
	if err != nil {
		logf("battery: the interfaces: %v", err)
		return nil
	}
	var recorded []string
	for _, i := range list {
		if !ifaces.IsSupported(i.Name) {
			continue
		}
		if i.Running {
			recorded = append(recorded, i.Name)
		} else {
			recorded = append(recorded, i.Name+" (not answering yet)")
			waiting = append(waiting, i.Name)
		}
	}
	sort.Strings(recorded)
	sort.Strings(waiting)
	if len(recorded) == 0 {
		logf("battery: no radio interface to record (%s)", strings.Join(ifaces.Supported, ", "))
	} else {
		logf("battery: recording the interfaces %s", strings.Join(recorded, ", "))
	}
	return waiting
}
