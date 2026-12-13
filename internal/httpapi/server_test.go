package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hobbyquaker/ccu-addon-battery/docs"
	"github.com/hobbyquaker/ccu-addon-battery/internal/changes"
	"github.com/hobbyquaker/ccu-addon-battery/internal/devimg"
	"github.com/hobbyquaker/ccu-addon-battery/internal/forecast"
	"github.com/hobbyquaker/ccu-addon-battery/internal/notify"
	"github.com/hobbyquaker/ccu-addon-battery/internal/recorder"
	"github.com/hobbyquaker/ccu-addon-battery/internal/settings"
	"github.com/hobbyquaker/ccu-addon-battery/internal/snapshot"
	"github.com/hobbyquaker/ccu-addon-battery/internal/stats"
	"github.com/hobbyquaker/ccu-addon-battery/internal/store"
	"github.com/hobbyquaker/ccu-addon-kit/go/addonkit"
	"github.com/hobbyquaker/ccu-addon-kit/go/litesource"
	"github.com/hobbyquaker/ccu-addon-kit/go/litesource/fakelite"
)

func TestMain(m *testing.M) {
	dir, err := filepath.Abs(filepath.Join("..", "..", ".testtmp", "httpapi"))
	if err == nil && os.MkdirAll(dir, 0o755) == nil {
		os.Setenv("TMPDIR", dir)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

const user, admin = "USERUSERUSERUSERUSERUSERUS", "ADMINADMINADMINADMINADMINA"

func server(t *testing.T) (http.Handler, *store.Store, *fakelite.Server, string) {
	t.Helper()
	o, st, s, addon := serverOptions(t)
	return New(o), st, s, addon
}

func serverOptions(t *testing.T) (Options, *store.Store, *fakelite.Server, string) {
	t.Helper()
	s := fakelite.New()
	t.Cleanup(s.Close)
	s.Sessions[user] = fakelite.Session{User: "alice", Level: "configure"}
	s.Sessions[admin] = fakelite.Session{User: "root", Level: "administer"}
	addon := t.TempDir()
	www := filepath.Join(addon, "www")
	os.MkdirAll(filepath.Join(www, "assets"), 0o755)
	os.WriteFile(filepath.Join(www, "index.html"), []byte("<html>app</html>"), 0o644)
	os.WriteFile(filepath.Join(www, "assets", "a.js"), []byte("js"), 0o644)
	st, err := store.Open(store.Config{AddonDir: addon, Log: t.Logf, Mounts: func() []store.Mount {
		// a named stick, and one without a label (the system tells its UUID)
		return []store.Mount{{Path: filepath.Join(addon, "stick"), Label: "STICK"}, {Path: filepath.Join(addon, "stick2"), UUID: "5E7A-01FF"}}
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	chg := changes.New(changes.Options{Store: st, Log: t.Logf})
	rec := recorder.New(recorder.Options{Source: litesource.New(s.URL, nil), Store: st, Observer: chg, Log: t.Logf})
	checker := addonkit.NewChecker(addonkit.SessionOptions{Base: s.URL, Platform: func() addonkit.Kind { return addonkit.OpenccuLite }})
	devdb := filepath.Join(addon, "DEVDB.tcl")
	os.WriteFile(devdb, []byte(`array set DEV_PATHS {HmIP-WRC2 {{50 /config/img/devices/50/112_hmip-wrc2_thumb.png} {250 /config/img/devices/250/112_hmip-wrc2.png}}}`), 0o644)
	sf := settings.Fallback(filepath.Join(addon, "etc", "battery.json"))
	notifier := notify.New(func() settings.Notify { return sf.Get().Notify }, st)
	o := Options{BasePath: "/addons/battery", WWW: www, Store: st, Recorder: rec, Changes: chg, Images: &devimg.Catalog{Path: devdb}, Settings: sf, Notifier: notifier, Session: checker, Version: "test", Started: time.Now()}
	return o, st, s, addon
}

func call(h http.Handler, method, path, sid, body string, hdr ...string) *httptest.ResponseRecorder {
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	} else {
		rd = strings.NewReader("")
	}
	r := httptest.NewRequest(method, "http://ccu.local"+path, rd)
	r.Host = "ccu.local"
	if sid != "" {
		r.Header.Set(addonkit.HeaderSession, sid)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestRoutes(t *testing.T) {
	h, _, _, addon := server(t)
	if w := call(h, "GET", "/addons/battery/", "", ""); w.Code != 401 {
		t.Fatalf("no session: %d", w.Code)
	}
	if w := call(h, "GET", "/addons/battery/", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "app") {
		t.Fatalf("index: %d %s", w.Code, w.Body)
	} else if w.Header().Get("ETag") == "" || w.Header().Get("Last-Modified") != "" || w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("index validators (a content ETag, no mtime): %v", w.Header())
	}
	if w := call(h, "GET", "/addons/battery/devices", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "app") {
		t.Fatalf("app route falls back to index: %d", w.Code)
	}
	if w := call(h, "GET", "/addons/battery/assets/a.js", user, ""); w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("asset: %d %s", w.Code, w.Header())
	}
	if w := call(h, "GET", "/addons/battery/../etc/passwd", user, ""); w.Code != 404 {
		t.Fatalf("an unclean path is 404, never a redirect: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/x/../index.html", user, ""); w.Code != 404 {
		t.Fatalf("an unclean path is 404: %d", w.Code)
	}
	w := call(h, "GET", "/addons/battery/api/v1/health", user, "")
	var health map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &health) != nil || health["ok"] != true || health["version"] != "test" {
		t.Fatalf("health: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/devices?lang=en", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"devices":[]`) || !strings.Contains(w.Body.String(), `"filters":{"service_messages":false}`) {
		t.Fatalf("devices: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/nope", user, ""); w.Code != 404 {
		t.Fatalf("unknown api: %d", w.Code)
	}
	w = call(h, "GET", "/addons/battery/api/v1/storage", user, "")
	var storage struct {
		Health     store.Health      `json:"health"`
		Candidates []store.Candidate `json:"candidates"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &storage) != nil || storage.Health.State != "ok" || !storage.Health.InBackup || len(storage.Candidates) != 3 || !storage.Candidates[0].Current || storage.Candidates[1].ID != "usb:STICK" ||
		storage.Candidates[2].ID != "usb-uuid:5E7A-01FF" || storage.Candidates[2].Kind != "uuid" || !storage.Candidates[2].Allowed || storage.Candidates[2].Reason != "" {
		t.Fatalf("storage: %d %s", w.Code, w.Body)
	}
	// writes: CSRF header, then the level
	move := `{"location":"usb:STICK","keep_old":true}`
	if w := call(h, "POST", "/addons/battery/api/v1/storage/move", admin, move); w.Code != 403 || !strings.Contains(w.Body.String(), "csrf") {
		t.Fatalf("no CSRF header: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/storage/move", user, move, addonkit.HeaderRequest, "1"); w.Code != 403 || !strings.Contains(w.Body.String(), "administrator") {
		t.Fatalf("a user may not move: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/storage/check", user, move, addonkit.HeaderRequest, "1"); w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) || !strings.Contains(w.Body.String(), `"in_backup":false`) {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/storage/check", user, `{"location":"share:nas"}`, addonkit.HeaderRequest, "1"); w.Code != 422 {
		t.Fatalf("a share is refused: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/storage/move", admin, move, addonkit.HeaderRequest, "1"); w.Code != 200 {
		t.Fatalf("move: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(addon, "stick", "battery", store.FileName)); err != nil {
		t.Fatal("moved file missing")
	}
	if _, err := os.Stat(filepath.Join(addon, "var", store.FileName)); err != nil {
		t.Fatal("keep_old did not keep the old file")
	}
	if w := call(h, "POST", "/addons/battery/api/v1/storage/move", admin, `{"location":"usb:NOPE"}`, addonkit.HeaderRequest, "1"); w.Code != 409 || !strings.Contains(w.Body.String(), "not-present") {
		t.Fatalf("absent stick: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/storage/move", admin, `{"location":"usb:STICK"}`, addonkit.HeaderRequest, "1"); w.Code != 409 {
		t.Fatalf("move onto itself: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/storage", user, ""); !strings.Contains(w.Body.String(), `"in_backup":false`) {
		t.Fatalf("after the move: %s", w.Body)
	}
	// a stick without a label can be checked and moved to, by its UUID; a failure says why
	nameless := `{"location":"usb-uuid:5E7A-01FF","keep_old":true}`
	if w := call(h, "POST", "/addons/battery/api/v1/storage/check", user, nameless, addonkit.HeaderRequest, "1"); w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("check of a stick without a label: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/storage/check", user, `{"location":"usb-path:/media/usb7"}`, addonkit.HeaderRequest, "1"); w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":false`) || !strings.Contains(w.Body.String(), "no stick is mounted at /media/usb7") {
		t.Fatalf("check of an empty mount point: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/storage/move", admin, `{"location":"usb-uuid:FFFF-0000"}`, addonkit.HeaderRequest, "1"); w.Code != 409 || !strings.Contains(w.Body.String(), "not-present") || !strings.Contains(w.Body.String(), "no stick with the UUID FFFF-0000") {
		t.Fatalf("absent stick by UUID: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/storage/move", admin, `{"location":"usb:"}`, addonkit.HeaderRequest, "1"); w.Code != 422 || !strings.Contains(w.Body.String(), "not named") {
		t.Fatalf("a stick id without a name: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/storage/move", admin, nameless, addonkit.HeaderRequest, "1"); w.Code != 200 || !strings.Contains(w.Body.String(), `"location":"usb-uuid:5E7A-01FF"`) {
		t.Fatalf("move to a stick without a label: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(addon, "stick2", "battery", store.FileName)); err != nil {
		t.Fatal("the file is not on the stick without a label")
	}
}

func TestStorageBackupCopy(t *testing.T) {
	o, _, _, addon := serverOptions(t)
	t.Setenv("INVOCATION_ID", "")
	r := &snapshot.Runner{AddonDir: addon, Log: t.Logf}
	r.Init()
	o.Backup, o.BackupCopy = r.Status, r.SetCopyDays
	h := New(o)
	if w := call(h, "GET", "/addons/battery/api/v1/storage", user, ""); !strings.Contains(w.Body.String(), `"copy_days":1`) {
		t.Fatalf("the default: %s", w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/storage/backup-copy", user, `{"days":7}`, addonkit.HeaderRequest, "1"); w.Code != 403 {
		t.Fatalf("a user: %d %s", w.Code, w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/storage/backup-copy", admin, `{"days":3}`, addonkit.HeaderRequest, "1"); w.Code != 422 {
		t.Fatalf("3 days: %d %s", w.Code, w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/storage/backup-copy", admin, `{"days":7}`, addonkit.HeaderRequest, "1"); w.Code != 200 || !strings.Contains(w.Body.String(), `"copy_days":7`) {
		t.Fatalf("7 days: %d %s", w.Code, w.Body)
	}
}

func TestStorageInterval(t *testing.T) {
	h, st, _, addon := server(t)
	if w := call(h, "GET", "/addons/battery/api/v1/storage", user, ""); !strings.Contains(w.Body.String(), `"interval_minutes":360`) {
		t.Fatalf("the default interval: %s", w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/storage/interval", user, `{"minutes":60}`, addonkit.HeaderRequest, "1"); w.Code != 403 || !strings.Contains(w.Body.String(), "administrator") {
		t.Fatalf("a user may not change it: %d %s", w.Code, w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/storage/interval", admin, `{"minutes":7}`, addonkit.HeaderRequest, "1"); w.Code != 422 || !strings.Contains(w.Body.String(), "invalid-interval") {
		t.Fatalf("7 minutes: %d %s", w.Code, w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/storage/interval", admin, `{"minutes":60,"x":1}`, addonkit.HeaderRequest, "1"); w.Code != 400 {
		t.Fatalf("an unknown field: %d %s", w.Code, w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/storage/interval", admin, `{"minutes":60}`, addonkit.HeaderRequest, "1"); w.Code != 200 || !strings.Contains(w.Body.String(), `"interval_minutes":60`) {
		t.Fatalf("60 minutes: %d %s", w.Code, w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/storage/backup-copy", admin, `{"days":7}`, addonkit.HeaderRequest, "1"); w.Code != 409 {
		t.Fatalf("no backup status: %d %s", w.Code, w.Body)
	}
	if st.Interval() != time.Hour {
		t.Fatalf("the store's interval: %s", st.Interval())
	}
	if b, err := os.ReadFile(filepath.Join(addon, "etc", "battery.json")); err != nil || !strings.Contains(string(b), `"write_interval": 60`) {
		t.Fatalf("the setting: %v %s", err, b)
	}
}

// Every route the API serves is in docs/openapi.json with its method, and nothing more.
func TestOpenAPICoversRoutes(t *testing.T) {
	server(t)
	var doc struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(docs.OpenAPI, &doc); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range Routes {
		method, path, _ := strings.Cut(r, " ")
		ops, ok := doc.Paths[path]
		if !ok || ops[strings.ToLower(method)] == nil {
			t.Errorf("%s is not in openapi.json", r)
		}
		seen[strings.ToLower(method)+" "+path] = true
	}
	for path, ops := range doc.Paths {
		for m := range ops {
			if !seen[m+" "+path] {
				t.Errorf("openapi.json has %s %s, the API does not", m, path)
			}
		}
	}
}

func TestChangesAPI(t *testing.T) {
	h, st, _, _ := server(t)
	st.UpsertDevice(store.Device{Interface: "HmIP-RF", Address: "WRC2", Model: "HmIP-WRC2", VoltageDP: "0/OPERATING_VOLTAGE", LowBatDP: "0/LOW_BAT", FirstSeen: 1, LastSeen: 1})
	st.UpsertDevice(store.Device{Interface: "BidCos-RF", Address: "SC", Model: "HM-Sec-SC-2", LowBatDP: "0/LOWBAT", FirstSeen: 1, LastSeen: 1})
	st.Flush()
	csrf := []string{addonkit.HeaderRequest, "1"}
	if w := call(h, "POST", "/addons/battery/api/v1/changes", user, `{"device":"WRC2","at":"2026-01-10"}`); w.Code != 403 {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	w := call(h, "POST", "/addons/battery/api/v1/changes", user, `{"device":"WRC2","at":"2026-01-10","batteries":[{"count":2,"type":"AAA","vendor":"Varta","price_cents":80}]}`, csrf...)
	var out changes.Outcome
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Status != "created" {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/changes", user, `{"device":"WRC2","at":"2026-01-11"}`, csrf...); w.Code != 200 || !strings.Contains(w.Body.String(), `"duplicate"`) {
		t.Fatalf("duplicate: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/changes", user, `{"device":"NOPE","at":"2026-01-11"}`, csrf...); w.Code != 422 || !strings.Contains(w.Body.String(), "unknown-device") {
		t.Fatalf("unknown: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/changes", user, `{"device":"WRC2","at":"2026-01-11","colour":"red"}`, csrf...); w.Code != 400 {
		t.Fatalf("unknown field: %d %s", w.Code, w.Body)
	}
	// bulk CSV with an Idempotency-Key: the retry is replayed, not run again
	csv := "address,at,count,type,chemistry,rechargeable,vendor,product,price_cents,note,external_id\nSC,2025-05-01,2,LR44,,,,,,,r1\nSC,2025-09-01,2,LR44,,,,,,,r2\n"
	idem := append([]string{"Content-Type", "text/csv", "Idempotency-Key", "k1"}, csrf...)
	w = call(h, "POST", "/addons/battery/api/v1/changes:bulk", user, csv, idem...)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"created":2`) {
		t.Fatalf("bulk: %d %s", w.Code, w.Body)
	}
	w = call(h, "POST", "/addons/battery/api/v1/changes:bulk", user, csv, idem...)
	if w.Code != 200 || w.Header().Get("Idempotent-Replayed") != "true" || !strings.Contains(w.Body.String(), `"created":2`) {
		t.Fatalf("replay: %d %s %v", w.Code, w.Body, w.Header())
	}
	if w := call(h, "POST", "/addons/battery/api/v1/changes:bulk", user, csv+"SC,2024-01-01,,,,,,,,,r3\n", idem...); w.Code != 409 {
		t.Fatalf("key reused: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/changes:bulk?dry_run=true", user, `[{"device":"SC","at":"2024-01-01"}]`, csrf...); w.Code != 200 || !strings.Contains(w.Body.String(), `"applied":false`) {
		t.Fatalf("dry json bulk: %d %s", w.Code, w.Body)
	}
	// list, edit, delete
	w = call(h, "GET", "/addons/battery/api/v1/changes?device=SC&status=accepted", user, "")
	var l struct {
		Changes []changes.Change `json:"changes"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &l) != nil || len(l.Changes) != 2 {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/changes?status=maybe", user, ""); w.Code != 422 {
		t.Fatalf("bad status: %d", w.Code)
	}
	id := strconv.FormatInt(l.Changes[0].ID, 10)
	if w := call(h, "PATCH", "/addons/battery/api/v1/changes/"+id, user, `{"note":"Keller","status":"rejected"}`, csrf...); w.Code != 200 || !strings.Contains(w.Body.String(), `"rejected"`) {
		t.Fatalf("patch: %d %s", w.Code, w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/changes/by-external-id/r1", user, `{"note":"x"}`, csrf...); w.Code != 200 {
		t.Fatalf("by external id: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/changes/"+id, user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Keller") {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	if w := call(h, "DELETE", "/addons/battery/api/v1/changes/"+id, user, "", csrf...); w.Code != 204 {
		t.Fatalf("delete: %d", w.Code)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/changes/"+id, user, ""); w.Code != 404 {
		t.Fatalf("deleted: %d", w.Code)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/changes/abc", user, ""); w.Code != 404 {
		t.Fatalf("bad id: %d", w.Code)
	}
	// samples, detect
	var samples []map[string]any
	for i := 0; i < 20; i++ {
		samples = append(samples, map[string]any{"device": "WRC2", "ts": int64(1767225600000) + int64(i)*86400000, "voltage": 2.5})
	}
	samples = append(samples, map[string]any{"device": "WRC2", "ts": int64(1767225600000) + 20*86400000, "voltage": 3.2}, map[string]any{"device": "WRC2", "ts": int64(1767225600000) + 21*86400000 + 3600000, "voltage": 3.15})
	b, _ := json.Marshal(samples)
	if w := call(h, "POST", "/addons/battery/api/v1/samples:bulk", user, string(b), csrf...); w.Code != 200 || !strings.Contains(w.Body.String(), `"stored":22`) {
		t.Fatalf("samples: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/samples?device=WRC2", user, ""); w.Code != 200 {
		t.Fatalf("samples get: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/samples", user, ""); w.Code != 422 {
		t.Fatalf("samples without a device: %d", w.Code)
	}
	w = call(h, "POST", "/addons/battery/api/v1/detect?device=WRC2&from=2026-01-01&to=2026-03-01", user, "", csrf...)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"created"`) {
		t.Fatalf("detect: %d %s", w.Code, w.Body)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/detect?from=yesterday", user, "", csrf...); w.Code != 422 {
		t.Fatalf("detect bad time: %d", w.Code)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/suggestions?field=vendor&q=v", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Varta") {
		t.Fatalf("suggestions: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/health", user, ""); !strings.Contains(w.Body.String(), `"inbox":1`) {
		t.Fatalf("inbox count: %s", w.Body)
	}
	// exports
	if w := call(h, "GET", "/addons/battery/api/v1/export.csv", user, ""); w.Code != 200 || !strings.HasPrefix(w.Body.String(), "interface,address,at") {
		t.Fatalf("csv: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/export.json", user, ""); w.Code != 200 || !json.Valid(w.Body.Bytes()) {
		t.Fatalf("json: %d %s", w.Code, w.Body)
	}
	// the table and the overrides
	if w := call(h, "GET", "/addons/battery/api/v1/models/hmip-wrc2", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"in_table":true`) {
		t.Fatalf("model: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/models/NOPE", user, ""); w.Code != 404 {
		t.Fatalf("unknown model: %d", w.Code)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/models/HmIP-WRC2/override", user, `{"slots":[{"count":2,"type":"AA"}]}`, csrf...); w.Code != 200 {
		t.Fatalf("model override: %d %s", w.Code, w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/models/HmIP-WRC2/override", user, `{"power":"solar"}`, csrf...); w.Code != 422 {
		t.Fatalf("bad override: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/models", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"types":["9V","AA","AAA",`) || !strings.Contains(w.Body.String(), `"chemistries":["alkaline",`) || !strings.Contains(w.Body.String(), `"powers":["battery",`) {
		t.Fatalf("models: %d %s", w.Code, w.Body)
	}
	// a model the table lacks (a self-built HB device): its override makes it known
	if w := call(h, "PUT", "/addons/battery/api/v1/models/HB-UNI-Sen-TEMP-DS18B20/override", user, `{"power":"battery","slots":[{"count":2,"type":"AA"}],"outdoor":true}`, csrf...); w.Code != 200 {
		t.Fatalf("unknown model override: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/models/hb-uni-sen-temp-ds18b20", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"in_table":false`) || !strings.Contains(w.Body.String(), `"source":"override"`) || !strings.Contains(w.Body.String(), `"slots":[{"count":2,"type":"AA"}]`) {
		t.Fatalf("unknown model with override: %d %s", w.Code, w.Body)
	}
	if w := call(h, "DELETE", "/addons/battery/api/v1/models/HB-UNI-Sen-TEMP-DS18B20/override", user, "", csrf...); w.Code != 204 {
		t.Fatalf("unknown model override delete: %d", w.Code)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/models/HB-UNI-Sen-TEMP-DS18B20", user, ""); w.Code != 404 {
		t.Fatalf("unknown model after reset: %d", w.Code)
	}
	if w := call(h, "DELETE", "/addons/battery/api/v1/models/HmIP-WRC2/override", user, "", csrf...); w.Code != 204 {
		t.Fatalf("model override delete: %d", w.Code)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/devices/HmIP-RF/WRC2/override", user, `{"rechargeable":true}`, csrf...); w.Code != 200 {
		t.Fatalf("device override: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/devices/HmIP-RF/WRC2/override", user, ""); !strings.Contains(w.Body.String(), `"rechargeable":true`) {
		t.Fatalf("device override get: %s", w.Body)
	}
	if w := call(h, "DELETE", "/addons/battery/api/v1/devices/HmIP-RF/WRC2/override", user, "", csrf...); w.Code != 204 {
		t.Fatalf("device override delete: %d", w.Code)
	}
	// the table stand: offered by the row, listed with the table, set per device and per model
	if w := call(h, "GET", "/addons/battery/api/v1/models", user, ""); !strings.Contains(w.Body.String(), `"presets":{"eq3-table-stand":{"name":{"de":"Im Tischaufsteller (2× AA)"`) {
		t.Fatalf("models: presets: %s", w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/models/HmIP-WRC2", user, ""); !strings.Contains(w.Body.String(), `"presets":["eq3-table-stand"]`) || !strings.Contains(w.Body.String(), `"presets":{"eq3-table-stand":{"name":{"de":"Im Tischaufsteller (2× AA)","en":"In the table stand (2× AA)"},"label":{"de":"Tischaufsteller","en":"table stand"},`) {
		t.Fatalf("model: presets: %s", w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/devices/HmIP-RF/WRC2/override", user, `{"preset":"eq3-table-stand"}`, csrf...); w.Code != 200 {
		t.Fatalf("device preset: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/devices/HmIP-RF/WRC2/override", user, ""); !strings.Contains(w.Body.String(), `"override":{"preset":"eq3-table-stand"}`) {
		t.Fatalf("device preset get: %s", w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/models/HmIP-WRC2/override", user, `{"preset":"eq3-table-stand"}`, csrf...); w.Code != 200 {
		t.Fatalf("model preset: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/models/HmIP-WRC2", user, ""); !strings.Contains(w.Body.String(), `"override":{"preset":"eq3-table-stand"}`) || !strings.Contains(w.Body.String(), `"slots":[{"count":2,"type":"AA"}],"fresh"`) || !strings.Contains(w.Body.String(), `"preset":"eq3-table-stand"}`) {
		t.Fatalf("model with the preset: %s", w.Body)
	}
	for _, body := range []string{`{"preset":"nope"}`, `{"preset":"eq3-table-stand","slots":[{"count":2,"type":"AA"}]}`} {
		if w := call(h, "PUT", "/addons/battery/api/v1/devices/HmIP-RF/WRC2/override", user, body, csrf...); w.Code != 422 {
			t.Fatalf("bad preset %s: %d", body, w.Code)
		}
	}
	for _, path := range []string{"devices/HmIP-RF/WRC2/override", "models/HmIP-WRC2/override"} {
		if w := call(h, "DELETE", "/addons/battery/api/v1/"+path, user, "", csrf...); w.Code != 204 {
			t.Fatalf("preset reset %s: %d", path, w.Code)
		}
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/devices/HmIP-RF/NOPE/override", user, `{}`, csrf...); w.Code != 422 {
		t.Fatalf("unknown device override: %d", w.Code)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/settings", user, ""); !strings.Contains(w.Body.String(), `"window_hours":24`) {
		t.Fatalf("settings: %s", w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/openapi.json", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"openapi"`) {
		t.Fatalf("openapi: %d", w.Code)
	}
}

// The statistics and the price prefill over a few recorded changes.
func TestStatsAPI(t *testing.T) {
	h, st, _, _ := server(t)
	st.UpsertDevice(store.Device{Interface: "HmIP-RF", Address: "WRC2", Model: "HmIP-WRC2", VoltageDP: "0/OPERATING_VOLTAGE", LowBatDP: "0/LOW_BAT", FirstSeen: 1, LastSeen: 1})
	st.UpsertDevice(store.Device{Interface: "BidCos-RF", Address: "SC", Model: "HM-Sec-SC-2", LowBatDP: "0/LOWBAT", FirstSeen: 1, LastSeen: 1})
	st.Flush()
	csrf := []string{addonkit.HeaderRequest, "1"}
	w := call(h, "GET", "/addons/battery/api/v1/stats", user, "")
	var empty struct {
		Stats stats.Stats `json:"stats"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &empty) != nil || len(empty.Stats.Lives) != 0 || len(empty.Stats.Batteries) != 0 {
		t.Fatalf("empty stats: %d %s", w.Code, w.Body)
	}
	csv := "address,at,count,type,chemistry,rechargeable,vendor,product,price_cents,note,external_id\nSC,2025-05-01,1,LR44,,,Varta,Power on Demand,90,,r1\nSC,2025-09-01,1,LR44,,,Varta,Power on Demand,95,,r2\n"
	if w := call(h, "POST", "/addons/battery/api/v1/changes:bulk", user, csv, append([]string{"Content-Type", "text/csv"}, csrf...)...); w.Code != 200 || !strings.Contains(w.Body.String(), `"created":2`) {
		t.Fatalf("bulk: %d %s", w.Code, w.Body)
	}
	w = call(h, "GET", "/addons/battery/api/v1/stats?lang=de", user, "")
	var got struct {
		Stats stats.Stats                  `json:"stats"`
		Names map[string]map[string]string `json:"names"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("stats: %d %s", w.Code, w.Body)
	}
	sc := got.Stats.Devices["BidCos-RF.SC"]
	if sc.Count != 1 || sc.AvgDays != 123 || sc.RunningSince == 0 {
		t.Fatalf("SC life: %+v", sc)
	}
	if len(got.Stats.Lives) != 2 || len(got.Stats.Batteries) != 1 || got.Stats.Batteries[0].Key != "varta|power on demand|lr44" || got.Stats.Batteries[0].Total != 2 || got.Stats.Batteries[0].LastPriceCents != 95 {
		t.Fatalf("batteries: %+v", got.Stats.Batteries)
	}
	if len(got.Stats.Models) != 1 || got.Stats.Models[0].Model != "HM-Sec-SC-2" || len(got.Stats.Models[0].Batteries) != 1 {
		t.Fatalf("models: %+v", got.Stats.Models)
	}
	// the last price, matched without regard to case; none for an unknown vendor
	if w := call(h, "GET", "/addons/battery/api/v1/prices/last?vendor=VARTA&type=lr44", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"price_cents":95`) {
		t.Fatalf("last price: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/prices/last?vendor=nobody", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"found":false`) {
		t.Fatalf("no price: %d %s", w.Code, w.Body)
	}
	// products narrowed by the vendor
	if w := call(h, "GET", "/addons/battery/api/v1/suggestions?field=product&vendor=varta", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Power on Demand") {
		t.Fatalf("products: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/suggestions?field=product&vendor=duracell", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"suggestions":[]`) {
		t.Fatalf("products of another vendor: %d %s", w.Code, w.Body)
	}
	// the picture lookup behind the devices view
	o := Options{Images: &devimg.Catalog{Path: filepath.Join(filepath.Dir(st.Path()), "..", "DEVDB.tcl")}}
	if o.image("hmip-wrc2") != "/config/img/devices/250/112_hmip-wrc2.png" || o.image("HM-Sec-SC-2") != "" || (Options{}).image("HmIP-WRC2") != "" {
		t.Fatal("image lookup")
	}
}

// The forecast, the shopping list, the settings and a test notice against a local sink.
func TestForecastAndSettingsAPI(t *testing.T) {
	h, _, _, addon := server(t)
	csrf := []string{addonkit.HeaderRequest, "1"}
	// no devices known to the recorder: empty lists, not errors
	if w := call(h, "GET", "/addons/battery/api/v1/forecast?days=30", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"devices":[]`) {
		t.Fatalf("forecast: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/shopping", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"items":[]`) || !strings.Contains(w.Body.String(), `"days":90`) {
		t.Fatalf("shopping: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/settings", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"writable":true`) || !strings.Contains(w.Body.String(), `"channel":""`) {
		t.Fatalf("settings: %d %s", w.Code, w.Body)
	}
	// a local sink takes the notices
	var mu sync.Mutex
	var got []string
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 4096)
		n, _ := r.Body.Read(b)
		mu.Lock()
		got = append(got, r.URL.Path+" "+string(b[:n]))
		mu.Unlock()
	}))
	defer sink.Close()
	if w := call(h, "POST", "/addons/battery/api/v1/notify/test", user, "", csrf...); w.Code != 502 {
		t.Fatalf("test without a channel: %d %s", w.Code, w.Body)
	}
	body := `{"shopping":{"days":60,"stock":{"AA":4}},"notify":{"channel":"webhook","url":"` + sink.URL + `/hook","events":["low","inbox"],"language":"en"}}`
	if w := call(h, "PUT", "/addons/battery/api/v1/settings", user, body); w.Code != 403 {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	w := call(h, "PUT", "/addons/battery/api/v1/settings", user, body, csrf...)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"days":60`) || !strings.Contains(w.Body.String(), `"channel":"webhook"`) {
		t.Fatalf("put settings: %d %s", w.Code, w.Body)
	}
	if b, err := os.ReadFile(filepath.Join(addon, "etc", "battery.json")); err != nil || !strings.Contains(string(b), `"shopping"`) || !strings.Contains(string(b), `"notify"`) {
		t.Fatalf("settings file: %s %v", b, err)
	}
	// the kind in stock per size: saved, kept by a PUT without kinds, cleared one by one and with {}
	w = call(h, "PUT", "/addons/battery/api/v1/settings", user, `{"shopping":{"days":60,"stock":{"AA":4},"kinds":{"AA":{"vendor":"Varta","product":"Longlife","price_cents":45},"CR2032":{"vendor":"Renata"}}}}`, csrf...)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"kinds":{"AA":{"vendor":"Varta","product":"Longlife","price_cents":45},"CR2032":{"vendor":"Renata"}}`) {
		t.Fatalf("put kinds: %d %s", w.Code, w.Body)
	}
	w = call(h, "PUT", "/addons/battery/api/v1/settings", user, `{"shopping":{"days":60,"stock":{"AA":5}}}`, csrf...)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"vendor":"Varta"`) || !strings.Contains(w.Body.String(), `"AA":5`) {
		t.Fatalf("a PUT without kinds keeps them: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/shopping", user, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"types":["AA","CR2032"]`) || !strings.Contains(w.Body.String(), `"product":"Longlife"`) {
		t.Fatalf("shopping with kinds: %d %s", w.Code, w.Body)
	}
	w = call(h, "PUT", "/addons/battery/api/v1/settings", user, `{"shopping":{"days":60,"stock":{"AA":5},"kinds":{"AA":{"vendor":"Varta","product":"Longlife","price_cents":45},"CR2032":{}}}}`, csrf...)
	if w.Code != 200 || strings.Contains(w.Body.String(), "Renata") || !strings.Contains(w.Body.String(), "Varta") {
		t.Fatalf("clear one kind: %d %s", w.Code, w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/settings", user, `{"shopping":{"days":60,"kinds":{"AA":{"price_cents":-1}}}}`, csrf...); w.Code != 422 {
		t.Fatalf("a negative price: %d %s", w.Code, w.Body)
	}
	w = call(h, "PUT", "/addons/battery/api/v1/settings", user, `{"shopping":{"days":60,"stock":{"AA":5},"kinds":{}}}`, csrf...)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"kinds":{}`) {
		t.Fatalf("clear all kinds: %d %s", w.Code, w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/settings", user, `{"notify":{"channel":"ntfy","url":"https://ntfy.sh"}}`, csrf...); w.Code != 422 {
		t.Fatalf("ntfy without a topic: %d %s", w.Code, w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/settings", user, `{"colour":"red"}`, csrf...); w.Code != 400 {
		t.Fatalf("unknown field: %d", w.Code)
	}
	if w := call(h, "POST", "/addons/battery/api/v1/notify/test", user, "", csrf...); w.Code != 200 {
		t.Fatalf("test notice: %d %s", w.Code, w.Body)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || !strings.HasPrefix(got[0], "/hook ") || !strings.Contains(got[0], `"kind":"test"`) || !strings.Contains(got[0], "The Battery addon") {
		t.Fatalf("sink: %v", got)
	}
}

// A detection still being checked is in the inbox (the list with status=candidate,pending, the
// health count) with check_until, can be answered at once, and sends no inbox notice: that stays
// with a detection that passed the check (pending).
func TestCandidateInInbox(t *testing.T) {
	o, st, _, _ := serverOptions(t)
	h := New(o)
	csrf := []string{addonkit.HeaderRequest, "1"}
	st.UpsertDevice(store.Device{Interface: "HmIP-RF", Address: "WRC2", Model: "HmIP-WRC2", VoltageDP: "0/OPERATING_VOLTAGE", LowBatDP: "0/LOW_BAT", FirstSeen: 1, LastSeen: 1})
	st.Flush()
	at := time.Now().Add(-2 * time.Hour).UnixMilli()
	ev := `{"triggers":["A","B"],"voltage_before":2.8,"voltage_after":3.1,"booted":true,"fresh":2.96,"step":0.24,"window_s":86400,"last_trigger":` + strconv.FormatInt(at, 10) + `}`
	var ids []int64
	err := st.Write(context.Background(), func(tx *sql.Tx) error {
		for i := 0; i < 2; i++ {
			res, err := tx.Exec(`INSERT INTO changes (interface, address, at, kind, rule, status, evidence, batteries, source, created_by, created_at, updated_at)
VALUES ('HmIP-RF', 'WRC2', ?, 'detected', 'A+B', 'candidate', ?, '[]', 'detector', 'detector', ?, ?)`, at-int64(i)*86400000*5, ev, at, at)
			if err != nil {
				return err
			}
			id, _ := res.LastInsertId()
			ids = append(ids, id)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var l struct {
		Changes []changes.Change `json:"changes"`
	}
	w := call(h, "GET", "/addons/battery/api/v1/changes?status=candidate,pending", user, "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &l) != nil || len(l.Changes) != 2 || l.Changes[0].Status != "candidate" || l.Changes[0].CheckUntil != at+86400000 {
		t.Fatalf("the inbox: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/health", user, ""); !strings.Contains(w.Body.String(), `"inbox":2`) {
		t.Fatalf("inbox count: %s", w.Body)
	}
	for _, e := range o.Events(context.Background()) {
		if e.Kind == "inbox" {
			t.Fatalf("an inbox notice for a candidate: %+v", e)
		}
	}
	a, b := strconv.FormatInt(ids[0], 10), strconv.FormatInt(ids[1], 10)
	if w := call(h, "PATCH", "/addons/battery/api/v1/changes/"+a, user, `{"status":"pending"}`, csrf...); w.Code != 422 {
		t.Fatalf("pending for a candidate: %d %s", w.Code, w.Body)
	}
	w = call(h, "PATCH", "/addons/battery/api/v1/changes/"+a, user, `{"status":"accepted","at":"2026-01-10","batteries":[{"count":2,"type":"AAA"}]}`, csrf...)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"accepted"`) || strings.Contains(w.Body.String(), "check_until") {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	if w := call(h, "PATCH", "/addons/battery/api/v1/changes/"+b, user, `{"status":"rejected"}`, csrf...); w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"rejected"`) {
		t.Fatalf("reject: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/health", user, ""); !strings.Contains(w.Body.String(), `"inbox":0`) {
		t.Fatalf("inbox count after the answers: %s", w.Body)
	}
	// a detection that passed the check still rings
	if err := st.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO changes (interface, address, at, kind, rule, confidence, status, evidence, batteries, source, created_by, created_at, updated_at)
VALUES ('HmIP-RF', 'WRC2', ?, 'detected', 'A+B', 'high', 'pending', ?, '[]', 'detector', 'detector', ?, ?)`, at-86400000*20, ev, at, at)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range o.Events(context.Background()) {
		if e.Kind == "inbox" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("inbox notices for a pending detection: %d", n)
	}
}

// PUT/DELETE devices/{iface}/{address}/ignore; an ignored device is flagged in GET devices
// and left out of the forecast (and with it the shopping list and the notices). A model the
// table lacks that reports a voltage without LOW_BAT is mains.
func TestIgnoreAPI(t *testing.T) {
	o, _, s, _ := serverOptions(t)
	s.Interfaces = []string{"HmIP-RF"}
	s.Devices["HmIP-RF"] = []map[string]any{
		{"ADDRESS": "WRC2", "TYPE": "HmIP-WRC2", "FIRMWARE": "1.2", "VERSION": 1, "CHILDREN": []string{"WRC2:0"}},
		{"ADDRESS": "WRC2:0", "TYPE": "MAINTENANCE", "PARENT": "WRC2"},
		{"ADDRESS": "ACT", "TYPE": "ELV-SH-NEW", "FIRMWARE": "1.0", "VERSION": 1, "CHILDREN": []string{"ACT:0"}},
		{"ADDRESS": "ACT:0", "TYPE": "MAINTENANCE", "PARENT": "ACT"},
	}
	s.Paramsets["HmIP-RF/HmIP-WRC2/1.2/1/MAINTENANCE/VALUES"] = map[string]any{"OPERATING_VOLTAGE": map[string]any{"TYPE": "FLOAT"}, "LOW_BAT": map[string]any{"TYPE": "BOOL"}, "UNREACH": map[string]any{"TYPE": "BOOL"}}
	s.Paramsets["HmIP-RF/ELV-SH-NEW/1.0/1/MAINTENANCE/VALUES"] = map[string]any{"OPERATING_VOLTAGE": map[string]any{"TYPE": "FLOAT"}, "UNREACH": map[string]any{"TYPE": "BOOL"}}
	s.Values["HmIP-RF/WRC2:0/VALUES"] = map[string]any{"OPERATING_VOLTAGE": 2.9, "LOW_BAT": false, "UNREACH": false}
	s.Values["HmIP-RF/ACT:0/VALUES"] = map[string]any{"OPERATING_VOLTAGE": 3.1, "UNREACH": false}
	h := New(o)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go o.Recorder.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for len(o.Recorder.Devices("en")) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("recorder: %s", o.Recorder.State())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/devices", user, ""); w.Code != 200 || strings.Contains(w.Body.String(), `"ignored"`) ||
		!strings.Contains(w.Body.String(), `"model":"ELV-SH-NEW","firmware":"1.0","power":"mains"`) {
		t.Fatalf("devices: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/forecast", user, ""); !strings.Contains(w.Body.String(), `"address":"WRC2"`) || strings.Contains(w.Body.String(), `"address":"ACT"`) {
		t.Fatalf("forecast: %s", w.Body)
	}
	csrf := []string{addonkit.HeaderRequest, "1"}
	if w := call(h, "PUT", "/addons/battery/api/v1/devices/HmIP-RF/WRC2/ignore", user, ""); w.Code != 403 {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/devices/HmIP-RF/NOPE/ignore", user, "", csrf...); w.Code != 404 || !strings.Contains(w.Body.String(), "unknown-device") {
		t.Fatalf("unknown: %d %s", w.Code, w.Body)
	}
	if w := call(h, "PUT", "/addons/battery/api/v1/devices/HmIP-RF/WRC2/ignore", user, "", csrf...); w.Code != 200 || !strings.Contains(w.Body.String(), `"ignored":true`) {
		t.Fatalf("ignore: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/devices", user, ""); !strings.Contains(w.Body.String(), `"ignored":true`) {
		t.Fatalf("devices: %s", w.Body)
	}
	for _, p := range []string{"forecast", "shopping"} {
		if w := call(h, "GET", "/addons/battery/api/v1/"+p, user, ""); w.Code != 200 || strings.Contains(w.Body.String(), `"address":"WRC2"`) {
			t.Fatalf("%s: %s", p, w.Body)
		}
	}
	if w := call(h, "DELETE", "/addons/battery/api/v1/devices/HmIP-RF/WRC2/ignore", user, "", csrf...); w.Code != 200 || !strings.Contains(w.Body.String(), `"ignored":false`) {
		t.Fatalf("back on: %d %s", w.Code, w.Body)
	}
	if w := call(h, "GET", "/addons/battery/api/v1/forecast", user, ""); !strings.Contains(w.Body.String(), `"address":"WRC2"`) {
		t.Fatalf("forecast: %s", w.Body)
	}
}

// A device whose voltage is at or below its low level is low although its own flag is clear: in
// GET devices (voltage_low), in the forecast (state low) and in the notice, which then names the
// voltage and the level instead of saying the device reported it.
func TestVoltageLowAPI(t *testing.T) {
	o, _, s, _ := serverOptions(t)
	s.Interfaces = []string{"HmIP-RF"}
	s.Devices["HmIP-RF"] = []map[string]any{
		{"ADDRESS": "WRC2", "TYPE": "HmIP-WRC2", "FIRMWARE": "1.2", "VERSION": 1, "CHILDREN": []string{"WRC2:0"}},
		{"ADDRESS": "WRC2:0", "TYPE": "MAINTENANCE", "PARENT": "WRC2"},
		{"ADDRESS": "OK", "TYPE": "HmIP-WRC2", "FIRMWARE": "1.2", "VERSION": 1, "CHILDREN": []string{"OK:0"}},
		{"ADDRESS": "OK:0", "TYPE": "MAINTENANCE", "PARENT": "OK"},
	}
	s.Paramsets["HmIP-RF/HmIP-WRC2/1.2/1/MAINTENANCE/VALUES"] = map[string]any{"OPERATING_VOLTAGE": map[string]any{"TYPE": "FLOAT"}, "LOW_BAT": map[string]any{"TYPE": "BOOL"}, "UNREACH": map[string]any{"TYPE": "BOOL"}}
	s.Values["HmIP-RF/WRC2:0/VALUES"] = map[string]any{"OPERATING_VOLTAGE": 2.0, "LOW_BAT": false, "UNREACH": false}
	s.Values["HmIP-RF/OK:0/VALUES"] = map[string]any{"OPERATING_VOLTAGE": 2.9, "LOW_BAT": false, "UNREACH": false}
	h := New(o)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go o.Recorder.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	ready := func() bool {
		n := 0
		for _, d := range o.Recorder.Devices("en") {
			if d.Voltage != nil {
				n++
			}
		}
		return n == 2
	}
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("recorder: %s", o.Recorder.State())
		}
		time.Sleep(5 * time.Millisecond)
	}
	var dl struct {
		Devices []struct {
			Address    string `json:"address"`
			LowBat     *bool  `json:"low_bat"`
			VoltageLow bool   `json:"voltage_low"`
		} `json:"devices"`
	}
	w := call(h, "GET", "/addons/battery/api/v1/devices", user, "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &dl) != nil || len(dl.Devices) != 2 {
		t.Fatalf("devices: %d %s", w.Code, w.Body)
	}
	for _, d := range dl.Devices {
		if d.VoltageLow != (d.Address == "WRC2") || d.LowBat == nil || *d.LowBat {
			t.Fatalf("devices: %+v in %s", d, w.Body)
		}
	}
	var fl struct {
		Devices []DeviceForecast `json:"devices"`
	}
	w = call(h, "GET", "/addons/battery/api/v1/forecast", user, "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &fl) != nil || len(fl.Devices) != 2 {
		t.Fatalf("forecast: %d %s", w.Code, w.Body)
	}
	for _, d := range fl.Devices {
		if (d.Forecast.State == "low") != (d.Address == "WRC2") || d.LowBat || d.VoltageLow != (d.Address == "WRC2") {
			t.Fatalf("forecast: %+v", d)
		}
	}
	var low []string
	for _, e := range o.Events(context.Background()) {
		if e.Kind == "low" {
			low = append(low, e.Device+": "+e.Text)
		}
	}
	if len(low) != 1 || !strings.HasPrefix(low[0], "WRC2: ") || !strings.Contains(low[0], "2.00 V") && !strings.Contains(low[0], "2,00 V") {
		t.Fatalf("low notices: %q", low)
	}
}

// A reading no battery gives with the device's flag set (forum, Werner: an HB-Sec-RHS-3 says
// 0.5 V and LOWBAT while the battery is out, until its first cyclic message): no_battery in GET
// devices, not low in the forecast, no "low" notice.
func TestNoBatteryAPI(t *testing.T) {
	o, _, s, _ := serverOptions(t)
	s.Interfaces = []string{"HmIP-RF"}
	s.Devices["HmIP-RF"] = []map[string]any{
		{"ADDRESS": "WRC2", "TYPE": "HmIP-WRC2", "FIRMWARE": "1.2", "VERSION": 1, "CHILDREN": []string{"WRC2:0"}},
		{"ADDRESS": "WRC2:0", "TYPE": "MAINTENANCE", "PARENT": "WRC2"},
	}
	s.Paramsets["HmIP-RF/HmIP-WRC2/1.2/1/MAINTENANCE/VALUES"] = map[string]any{"OPERATING_VOLTAGE": map[string]any{"TYPE": "FLOAT"}, "LOW_BAT": map[string]any{"TYPE": "BOOL"}, "UNREACH": map[string]any{"TYPE": "BOOL"}}
	s.Values["HmIP-RF/WRC2:0/VALUES"] = map[string]any{"OPERATING_VOLTAGE": 0.5, "LOW_BAT": true, "UNREACH": false}
	h := New(o)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go o.Recorder.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for {
		l := o.Recorder.Devices("en")
		if len(l) == 1 && l[0].Voltage != nil && l[0].LowBat != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("recorder: %s", o.Recorder.State())
		}
		time.Sleep(5 * time.Millisecond)
	}
	w := call(h, "GET", "/addons/battery/api/v1/devices", user, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"no_battery":true`) || strings.Contains(w.Body.String(), `"voltage_low":true`) {
		t.Fatalf("devices: %d %s", w.Code, w.Body)
	}
	var fl struct {
		Devices []DeviceForecast `json:"devices"`
	}
	w = call(h, "GET", "/addons/battery/api/v1/forecast", user, "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &fl) != nil || len(fl.Devices) != 1 || fl.Devices[0].Forecast.State == "low" || fl.Devices[0].LowBat {
		t.Fatalf("forecast: %d %s", w.Code, w.Body)
	}
	for _, e := range o.Events(context.Background()) {
		if e.Kind == "low" {
			t.Fatalf("a low notice: %+v", e)
		}
	}
}

// A due or soon notice is keyed by the device and its current batteries, not by the date: the
// trend's date moved with every evaluation, and each new key rang again (the forum's thermostat,
// "due in 48 days" nearly every hour). A new set of batteries is a new notice.
func TestDeviceEventKey(t *testing.T) {
	d := DeviceForecast{Interface: "HmIP-RF", Address: "TRV", Name: "TH Kueche unten", Model: "HmIP-eTRV-B-2 R4M", Forecast: forecast.Result{State: forecast.StateSoon, DueAt: 1000, DaysLeft: 48}}
	a, ok := deviceEvent("de", "/addons/battery", d)
	if !ok || a.Kind != "soon" || !strings.Contains(a.Text, "48 Tagen") {
		t.Fatalf("soon: %+v", a)
	}
	d.Forecast.DueAt, d.Forecast.DaysLeft = 2000, 47.9
	if b, _ := deviceEvent("de", "/addons/battery", d); b.Key != a.Key {
		t.Fatalf("the key moved with the date: %q -> %q", a.Key, b.Key)
	}
	d.since = 5000
	if c, _ := deviceEvent("de", "/addons/battery", d); c.Key == a.Key {
		t.Fatalf("new batteries kept the key: %q", c.Key)
	}
	d.Forecast.State = forecast.StateDue
	if e, _ := deviceEvent("en", "/addons/battery", d); e.Kind != "due" || e.Key != "HmIP-RF.TRV|5000" {
		t.Fatalf("due: %+v", e)
	}
	for _, s := range []string{forecast.StateOK, forecast.StateUnknown} {
		d.Forecast.State = s
		if _, ok := deviceEvent("en", "", d); ok {
			t.Fatalf("a notice for %s", s)
		}
	}
	// through the notifier: four evaluations with a moving date send one notice
	var mu sync.Mutex
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		posts++
		mu.Unlock()
	}))
	defer srv.Close()
	n := notify.New(func() settings.Notify {
		return settings.Notify{Channel: "webhook", URL: srv.URL, Events: []string{"soon"}, Language: "de"}
	}, nil)
	d.Forecast.State = forecast.StateSoon
	for i := 0; i < 4; i++ {
		d.Forecast.DueAt += 15 * 60 * 1000
		e, _ := deviceEvent("de", "", d)
		n.Dispatch(context.Background(), []notify.Event{e})
	}
	mu.Lock()
	defer mu.Unlock()
	if posts != 1 {
		t.Fatalf("%d notices for one forecast", posts)
	}
}
