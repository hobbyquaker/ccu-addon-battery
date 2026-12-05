// battery is the ccu-addon-battery daemon: it records the battery datapoints of every device -
// from openccu-lite's APIs, or on a classic CCU from the interface processes and ReGaHSS - into
// its SQLite store and serves its web app and API on the loopback, behind lighttpd's proxy of
// /addons/battery/.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hobbyquaker/ccu-addon-battery/internal/changes"
	"github.com/hobbyquaker/ccu-addon-battery/internal/detect"
	"github.com/hobbyquaker/ccu-addon-battery/internal/devimg"
	"github.com/hobbyquaker/ccu-addon-battery/internal/httpapi"
	"github.com/hobbyquaker/ccu-addon-battery/internal/notify"
	"github.com/hobbyquaker/ccu-addon-battery/internal/recorder"
	"github.com/hobbyquaker/ccu-addon-battery/internal/rega"
	"github.com/hobbyquaker/ccu-addon-battery/internal/settings"
	"github.com/hobbyquaker/ccu-addon-battery/internal/snapshot"
	"github.com/hobbyquaker/ccu-addon-battery/internal/store"
	"github.com/hobbyquaker/ccu-addon-kit/go/addonkit"
	"github.com/hobbyquaker/ccu-addon-kit/go/addonkit/ccuauth"
	"github.com/hobbyquaker/ccu-addon-kit/go/ccusource"
	"github.com/hobbyquaker/ccu-addon-kit/go/litesource"
)

// version is set by the build (-ldflags "-X main.version=…").
var version = "dev"

func main() {
	log.SetFlags(0) // the journal adds the time
	addonDir := flag.String("addon-dir", "/usr/local/addons/battery", "the addon's directory (etc/, var/, app/)")
	id := flag.String("id", "battery", "the addon id (token file, base path)")
	port := flag.Int("port", 8291, "the loopback port lighttpd proxies to")
	base := flag.String("system", "http://127.0.0.1", "openccu-lite's URL")
	basePath := flag.String("base-path", "", "the path the app is served at (/addons/<id> by default)")
	www := flag.String("www", "", "the built web app (<addon-dir>/app by default; www/ holds the settings page)")
	tokenFile := flag.String("token-file", "", "a token file for the system's API (the addon's own token by default)")
	flush := flag.Duration("flush", 0, "how often the RAM batch is written, overriding the setting (0: the setting, 6 h by default)")
	noSession := flag.Bool("no-session-check", false, "serve without the session check (development on a system that is not openccu-lite)")
	platform := flag.String("platform", "", "openccu-lite, openccu or ccu3; detected from the system by default")
	callbackPort := flag.Int("callback-port", 8292, "classic CCU: the loopback port the interface processes send events to")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	switch flag.Arg(0) {
	case "":
	case "backup-snapshot", "backup-restore":
		os.Exit(backupCommand(flag.Arg(0), *addonDir, *port))
	default:
		log.Fatalf("battery: unknown command %q (backup-snapshot, backup-restore)", flag.Arg(0))
	}
	if *basePath == "" {
		*basePath = "/addons/" + *id
	}
	if *www == "" {
		*www = filepath.Join(*addonDir, "app")
	}
	kind := addonkit.Kind(*platform)
	if kind == "" {
		kind = addonkit.Platform()
	}
	if err := run(*addonDir, *id, *port, *base, *basePath, *www, *tokenFile, *flush, *noSession, kind, *callbackPort); err != nil {
		log.Fatalf("battery: %v", err)
	}
}

func run(addonDir, id string, port int, base, basePath, www, tokenFile string, flush time.Duration, noSession bool, kind addonkit.Kind, callbackPort int) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// a snapshot a restore brought back goes where the database lives before it is opened (the
	// system's restore program did that already where there is one; then this finds nothing)
	if _, err := snapshot.Restore(addonDir, store.DefaultMounts, false, log.Printf); err != nil {
		log.Printf("battery: backup: restoring the snapshot: %v", err)
	}
	st, err := store.Open(store.Config{AddonDir: addonDir, Log: log.Printf})
	if err != nil {
		return err
	}
	defer st.Close()
	go st.Run(ctx, flush)
	snaps := &snapshot.Runner{AddonDir: addonDir, Store: st, Log: log.Printf}
	snaps.Init()
	go snaps.Run(ctx)

	// the system: openccu-lite's APIs, or on a classic CCU the interface processes and ReGa
	var src litesource.Source
	// serviceOff: a classic CCU's per-device switch of the service messages; nil on openccu-lite
	var serviceOff func(context.Context) (map[string]bool, error)
	wrap := func(h http.Handler) http.Handler { return h }
	if kind == addonkit.OpenccuLite {
		var token addonkit.TokenSource
		if tokenFile != "" {
			token = &addonkit.FileToken{Path: tokenFile}
		} else {
			token = addonkit.AddonToken(id)
		}
		lite := litesource.New(base, token)
		lite.Log = func(format string, args ...any) { log.Printf("battery: "+format, args...) }
		// wait for the system: at boot its web server answers 503 "starting" until occulited is
		// up, and the token may not exist yet. On openccu-lite (the platform rule, not the flag)
		// that is never a reason to give up - the wait goes on, with a log line a minute; only
		// elsewhere is "not openccu-lite" the end.
		if _, err := lite.Await(ctx, addonkit.IsOpenccuLite()); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("%s is not openccu-lite", base)
		}
		src = lite
		if !noSession {
			c := addonkit.NewChecker(addonkit.SessionOptions{Base: base, Need: addonkit.LevelUser, AddonID: id, OnRefused: func(r *http.Request, reason string) {
				log.Printf("battery: refused %s %s: %s", r.Method, r.URL.Path, reason)
			}})
			wrap = c.Handler
		}
	} else {
		// the radio processes the system names first (radios.go): the source leaves out for good
		// one that does not answer when it first lists them
		if late := awaitRadios(ctx, ccusource.DefaultInterfacesList, 90*time.Second, 5*time.Second, log.Printf); len(late) > 0 {
			log.Printf("battery: %s did not answer within 90 seconds", strings.Join(late, ", "))
		}
		ccu := ccusource.New(ccuOptions(id, callbackPort))
		for {
			if err := ccu.Probe(ctx); err == nil {
				break
			}
			log.Printf("battery: waiting for an interface process of the CCU")
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(10 * time.Second):
			}
		}
		src = ccu
		logRadios(ctx, ccu, ccusource.DefaultInterfacesList, log.Printf)
		serviceOff = func(ctx context.Context) (map[string]bool, error) {
			out, err := ccu.Rega(ctx, rega.ServiceOffScript)
			if err != nil {
				return nil, err
			}
			return rega.ParseServiceOff(out), nil
		}
		if !noSession {
			c := ccuauth.New(id, ccuauth.Options{Need: addonkit.LevelUser, OnRefused: func(r *http.Request, reason string) {
				log.Printf("battery: refused %s %s: %s", r.Method, r.URL.Path, reason)
			}})
			wrap = c.Handler
		}
	}
	log.Printf("battery: platform %s", kind)

	params, merge := detectionSettings(filepath.Join(addonDir, "etc", "battery.json"))
	chg := changes.New(changes.Options{Store: st, Params: params, MergeWindow: merge, Log: log.Printf})
	go chg.Run(ctx)
	log.Printf("battery: detection window %s, merge window %s", params.Window, merge)

	rec := recorder.New(recorder.Options{Source: src, Store: st, Observer: chg, Log: log.Printf, ServiceOff: serviceOff})
	// recDone: the recorder (and its source) returned - on a classic CCU the source unregisters
	// its callback from the interface processes on the way out, so the stop waits for it
	recDone := make(chan struct{})
	go func() {
		defer close(recDone)
		if err := rec.Run(ctx); err != nil && ctx.Err() == nil {
			log.Printf("battery: recorder ended: %v", err)
		}
	}()

	sf, err := settings.Open(filepath.Join(addonDir, "etc", "battery.json"))
	if err != nil {
		log.Printf("battery: %v (defaults until the settings are saved again)", err)
		sf = settings.Fallback(filepath.Join(addonDir, "etc", "battery.json"))
	}
	notifier := notify.New(func() settings.Notify { return sf.Get().Notify }, st)
	notifier.Log = log.Printf

	opts := httpapi.Options{BasePath: basePath, WWW: www, Store: st, Recorder: rec, Changes: chg, Images: &devimg.Catalog{}, Settings: sf, Notifier: notifier, Backup: snaps.Status, BackupCopy: snaps.SetCopyDays, Wrap: wrap, Version: version, Started: time.Now()}
	h := internalRoutes(st, httpapi.New(opts))
	go notifier.Run(ctx, 15*time.Minute, opts.Events)
	l, err := addonkit.Listen(port, "")
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	log.Printf("battery %s: serving %s on %s, store %s", version, basePath, l.Addr(), st.Health().State)
	if err := srv.Serve(l); err != nil && err != http.ErrServerClosed {
		return err
	}
	select {
	case <-recDone:
	case <-time.After(5 * time.Second):
		log.Printf("battery: the recorder did not end within 5 s")
	}
	log.Printf("battery: stopping, writing the batch")
	if err := st.Close(); err != nil {
		log.Printf("battery: closing the store: %v", err)
	}
	os.Stdout.Sync()
	return nil
}

// internalPersist is the route the backup hook calls on the loopback before its snapshot: the
// daemon appends the rows it holds in RAM to the change log, so the snapshot has every reading so
// far. It lies outside the base path, so lighttpd's proxy of /addons/<id>/ never reaches it; the
// daemon listens on the loopback only, and the call writes only what the next write interval would.
const internalPersist = "/internal/persist"

// internalRoutes serves internalPersist beside the app's handler.
func internalRoutes(st *store.Store, app http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+internalPersist, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := st.Persist(); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.Handle("/", app)
	return mux
}

// persistVia asks the daemon on the loopback port to write its RAM rows (internalPersist).
func persistVia(port int) snapshot.Persist {
	return func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d%s", port, internalPersist), nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("%s answered %s", internalPersist, resp.Status)
		}
		return nil
	}
}

// ccuOptions are the classic CCU's source: the interface processes and ReGa, whose answers
// (ISO-8859-1, as the WebUI stored the names) the transport turns into UTF-8.
func ccuOptions(id string, callbackPort int) ccusource.Options {
	return ccusource.Options{ID: id, CallbackPort: callbackPort, Log: log.Printf,
		Client: &http.Client{Timeout: 60 * time.Second, Transport: rega.Transport{}}}
}

// backupCommand runs the manifest's backup programs (bin/backup-snapshot, bin/backup-restore, and
// the rc.d verbs backup-prepare and backup-restore): one line of output, exit 0 or 1.
func backupCommand(cmd, addonDir string, port int) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	switch cmd {
	case "backup-snapshot":
		msg, err := snapshot.Hook(ctx, addonDir, store.DefaultMounts, persistVia(port))
		if err != nil {
			fmt.Printf("battery: backup: the snapshot failed: %v\n", err)
			return 1
		}
		fmt.Println("battery: backup: " + msg)
	case "backup-restore":
		res, err := snapshot.Restore(addonDir, store.DefaultMounts, true, log.Printf)
		if err != nil {
			fmt.Printf("battery: backup: the restore failed: %v\n", err)
			return 1
		}
		if res == "nothing" || res == "own" {
			return 0
		}
	}
	return 0
}

// detectionSettings reads the "detection" key of etc/battery.json: {"window_hours": 24,
// "merge_window_hours": 48, "expire_hours": 168}. Absent or zero keys keep the defaults.
func detectionSettings(path string) (detect.Params, time.Duration) {
	p := detect.DefaultParams()
	merge := 48 * time.Hour
	b, err := os.ReadFile(path)
	if err != nil {
		return p, merge
	}
	var f struct {
		Detection struct {
			WindowHours      float64 `json:"window_hours"`
			ExpireHours      float64 `json:"expire_hours"`
			MergeWindowHours float64 `json:"merge_window_hours"`
		} `json:"detection"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		log.Printf("battery: %s: %v (detection defaults)", path, err)
		return p, merge
	}
	hours := func(h float64) time.Duration { return time.Duration(h * float64(time.Hour)) }
	if h := f.Detection.WindowHours; h > 0 {
		p.Window = hours(h)
	}
	if h := f.Detection.ExpireHours; h > 0 {
		p.Expire = hours(h)
	}
	if h := f.Detection.MergeWindowHours; h > 0 {
		merge = hours(h)
	}
	return p, merge
}
