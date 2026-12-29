package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func fixture(t *testing.T, dir, name string, age time.Duration) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("disposable storage monitor test fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
	return path
}

func testApp(t *testing.T) (*App, Rule) {
	t.Helper()
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	a, err := newApp(dir, profile)
	if err != nil {
		t.Fatal(err)
	}
	a.host = "127.0.0.1:8765"
	path := filepath.Join(profile, "cache")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	rule := Rule{ID: identifier(path), Name: "Test cache", Path: path, Pattern: "*", Kind: "custom", Custom: true}
	a.config.Rules = []Rule{rule}
	a.config.IntervalMinutes = 0
	a.config.DiscoveryHours = 0
	a.open = func(string) error { return nil }
	return a, rule
}

func request(t *testing.T, a *App, method, path string, payload any, authorized bool) *httptest.ResponseRecorder {
	t.Helper()
	var b []byte
	if payload != nil {
		var err error
		b, err = json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, "http://"+a.host+path, bytes.NewReader(b))
	if authorized {
		r.Header.Set("X-Monitor-Token", a.token)
	}
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, r)
	return w
}

func decodeResponse(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestScanEligibilityAndPendingUpdates(t *testing.T) {
	a, rule := testApp(t)
	old := fixture(t, rule.Path, "old.DMP", 72*time.Hour)
	fixture(t, rule.Path, "fresh.dmp", 0)
	fixture(t, rule.Path, "other.txt", 72*time.Hour)
	fixture(t, rule.Path, filepath.Join("pending", "update.dmp"), 72*time.Hour)
	rule.Pattern = "*.dmp"
	rule.MinAgeDays = 1
	g := scanRule(rule, nil, time.Now())
	if g.Count != 3 || g.EligibleCount != 1 {
		t.Fatalf("unexpected scan: count=%d eligible=%d", g.Count, g.EligibleCount)
	}
	g = scanRule(rule, map[string]bool{identifier(old): true}, time.Now())
	if g.EligibleCount != 0 {
		t.Fatal("kept or pending files became eligible")
	}
	rule.ReadOnly = true
	g = scanRule(rule, nil, time.Now())
	if g.EligibleCount != 0 {
		t.Fatal("read-only rule became eligible")
	}
	_ = a
}

func TestChangedLockedAndKeptFilesAreRejected(t *testing.T) {
	_, rule := testApp(t)
	path := fixture(t, rule.Path, "cache.bin", 48*time.Hour)
	g := scanRule(rule, nil, time.Now())
	planned := PlannedFile{File: g.Files[0], RuleID: rule.ID}
	if err := validatePlanned(planned, rule, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := validatePlanned(planned, rule, map[string]bool{planned.ID: true}, time.Now()); err == nil {
		t.Fatal("kept file accepted")
	}
	p, _ := syscall.UTF16PtrFromString(path)
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := validatePlanned(planned, rule, nil, time.Now()); err == nil {
		syscall.CloseHandle(h)
		t.Fatal("locked file accepted")
	}
	syscall.CloseHandle(h)
	if err := os.WriteFile(path, []byte("changed contents with a different size"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validatePlanned(planned, rule, nil, time.Now()); err == nil {
		t.Fatal("changed file accepted")
	}
}

func TestPathBoundariesAndProtectedCustomRules(t *testing.T) {
	a, rule := testApp(t)
	if within(rule.Path+"-other", rule.Path) {
		t.Fatal("prefix sibling accepted as descendant")
	}
	if err := validateCustom(a.profile, a.profile, true); err == nil {
		t.Fatal("entire user profile accepted for recycling")
	}
	if err := validateCustom(filepath.Dir(a.profile), a.profile, true); err == nil {
		t.Fatal("outside user profile accepted for recycling")
	}
	if err := validateCustom(rule.Path, a.profile, true); err != nil {
		t.Fatal(err)
	}
	if err := validatePath(`C:\Users\Amir\file:stream`); err == nil {
		t.Fatal("alternate data stream accepted")
	}
	if err := validatePath(`\\server\share\file`); err == nil {
		t.Fatal("network path accepted")
	}
	if _, err := newApp(`C:\StorageMonitor-not-created`, a.profile); err == nil {
		t.Fatal("state directory on C accepted")
	}
}

func TestJunctionsAreRejected(t *testing.T) {
	a, rule := testApp(t)
	outside := filepath.Join(a.baseDir, "outside")
	if err := os.MkdirAll(outside, 0700); err != nil {
		t.Fatal(err)
	}
	fixture(t, outside, "important.txt", 48*time.Hour)
	link := filepath.Join(rule.Path, "junction")
	if err := os.Symlink(outside, link); err != nil {
		// Directory junctions do not require the symbolic-link privilege.
		command := "New-Item -ItemType Junction -Path '" + strings.ReplaceAll(link, "'", "''") + "' -Target '" + strings.ReplaceAll(outside, "'", "''") + "' | Out-Null"
		if output, e := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", command).CombinedOutput(); e != nil {
			t.Skipf("junction unavailable: %s: %v", output, e)
		}
	}
	if err := validatePath(filepath.Join(link, "important.txt")); err == nil {
		t.Fatal("link ancestor accepted")
	}
	g := scanRule(rule, nil, time.Now())
	if g.Count != 0 {
		t.Fatal("scan followed a link")
	}
}

func TestHTTPGuardsAndNoImplicitDeletion(t *testing.T) {
	a, rule := testApp(t)
	path := fixture(t, rule.Path, "keep.bin", 48*time.Hour)
	a.groups = []Group{scanRule(rule, nil, time.Now())}
	called := false
	a.recycle = func([]string) error { called = true; return nil }
	if w := request(t, a, "GET", "/api/state", nil, false); w.Code != 403 {
		t.Fatalf("missing token: %d", w.Code)
	}
	r := httptest.NewRequest("GET", "http://evil.example/api/state", nil)
	r.Header.Set("X-Monitor-Token", a.token)
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("untrusted Host accepted")
	}
	r = httptest.NewRequest("POST", "http://"+a.host+"/api/preview", strings.NewReader(`{}`))
	r.Header.Set("X-Monitor-Token", a.token)
	r.Header.Set("Origin", "https://evil.example")
	w = httptest.NewRecorder()
	a.routes().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("cross-origin request accepted")
	}
	w = request(t, a, "POST", "/api/recycle", map[string]string{"plan": "anything", "confirmation": ""}, true)
	if w.Code != 400 {
		t.Fatal("missing confirmation accepted")
	}
	if called {
		t.Fatal("recycle called without review and confirmation")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("fixture changed")
	}
}

func TestReviewTokenSelectionAndReplay(t *testing.T) {
	a, rule := testApp(t)
	first := fixture(t, rule.Path, "first.bin", 48*time.Hour)
	second := fixture(t, rule.Path, "second.bin", 48*time.Hour)
	a.groups = []Group{scanRule(rule, nil, time.Now())}
	var received []string
	a.recycle = func(paths []string) error {
		received = append(received, paths...)
		return fmt.Errorf("test recycler deliberately leaves fixture in place")
	}
	w := request(t, a, "POST", "/api/preview", map[string]any{"selections": []selection{{Group: rule.ID, IDs: []string{identifier(first)}}}}, true)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	p := decodeResponse(t, w)
	if p["count"].(float64) != 1 {
		t.Fatal("preview selected extra files")
	}
	w = request(t, a, "POST", "/api/recycle", map[string]string{"plan": p["plan"].(string), "confirmation": "RECYCLE"}, true)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if len(received) != 1 || received[0] != first {
		t.Fatalf("incorrect recycle selection: %v", received)
	}
	if _, err := os.Stat(second); err != nil {
		t.Fatal("unselected file touched")
	}
	w = request(t, a, "POST", "/api/recycle", map[string]string{"plan": p["plan"].(string), "confirmation": "RECYCLE"}, true)
	if w.Code != 400 {
		t.Fatal("review token replay accepted")
	}
}

func TestExpiredAndReadOnlyPreviews(t *testing.T) {
	a, rule := testApp(t)
	fixture(t, rule.Path, "a.bin", 48*time.Hour)
	rule.ReadOnly = true
	a.groups = []Group{scanRule(rule, nil, time.Now())}
	w := request(t, a, "POST", "/api/preview", map[string]any{"selections": []selection{{Group: rule.ID, All: true}}}, true)
	if w.Code != 400 {
		t.Fatal("read-only cleanup accepted")
	}
	a.plans = map[string]Plan{"expired": {Created: time.Now().Add(-6 * time.Minute)}}
	w = request(t, a, "POST", "/api/recycle", map[string]string{"plan": "expired", "confirmation": "RECYCLE"}, true)
	if w.Code != 400 {
		t.Fatal("expired review accepted")
	}
}

func TestCustomWatchPersistenceAndExportStayOnD(t *testing.T) {
	a, rule := testApp(t)
	a.mu.Lock()
	a.persistLocked()
	a.mu.Unlock()
	restored, err := newApp(a.baseDir, a.profile)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.config.Rules) != 1 || restored.config.Rules[0].Path != rule.Path {
		t.Fatal("custom watch did not persist")
	}
	w := request(t, a, "POST", "/api/export", map[string]any{}, true)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	p := decodeResponse(t, w)["path"].(string)
	if !within(p, a.baseDir) {
		t.Fatal("report saved outside D state directory")
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal(err)
	}
}

func TestNativeRecycleDisposableDDriveFixture(t *testing.T) {
	if os.Getenv("STORAGE_MONITOR_NATIVE_TEST") != "1" {
		t.Skip("opt-in native Windows integration test")
	}
	dir := t.TempDir()
	if !strings.EqualFold(filepath.VolumeName(dir), "D:") {
		t.Fatal("native test requires a disposable D: fixture")
	}
	path := fixture(t, dir, "storage-monitor-disposable-test.txt", 48*time.Hour)
	if err := recycleFiles([]string{path}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("Windows did not recycle the fixture")
	}
}

func TestNewFilesAndGrowthAreDetected(t *testing.T) {
	a, rule := testApp(t)
	wait := func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			a.mu.Lock()
			busy := a.busy
			a.mu.Unlock()
			if !busy {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("scan did not finish")
	}
	if !a.startScan(false) {
		t.Fatal("scan could not start")
	}
	wait()
	path := fixture(t, rule.Path, "new-cache.bin", 48*time.Hour)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// The scan releases its work lock after returning unused pages to Windows.
	for !a.startScan(false) {
		time.Sleep(10 * time.Millisecond)
	}
	wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.groups) != 1 || a.groups[0].Count != 1 || a.groups[0].Growth != info.Size() {
		t.Fatalf("new file or growth was not detected: %+v", a.groups)
	}
}

func TestTextSizePreferencesPersistWithoutChangingSchedules(t *testing.T) {
	a, _ := testApp(t)
	if a.config.FontOffset != 6 {
		t.Fatal("default text enlargement is not +6 px")
	}
	a.config.IntervalMinutes = 30
	a.config.DiscoveryHours = 24
	w := request(t, a, "POST", "/api/settings", map[string]int{"fontOffset": 10}, true)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if a.config.FontOffset != 10 || a.config.IntervalMinutes != 30 || a.config.DiscoveryHours != 24 {
		t.Fatal("text size update changed scan schedules")
	}
	w = request(t, a, "POST", "/api/settings", map[string]int{"intervalMinutes": 15}, true)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if a.config.FontOffset != 10 || a.config.DiscoveryHours != 24 {
		t.Fatal("schedule update reset another preference")
	}
	w = request(t, a, "POST", "/api/settings", map[string]int{"fontOffset": 13}, true)
	if w.Code != 400 {
		t.Fatal("out-of-range text size accepted")
	}
	restored, err := newApp(a.baseDir, a.profile)
	if err != nil {
		t.Fatal(err)
	}
	if restored.config.FontOffset != 10 {
		t.Fatal("text size did not persist")
	}
	w = request(t, a, "GET", "/", nil, false)
	if !strings.Contains(w.Body.String(), "--font-offset:10px") {
		t.Fatal("saved text size was not applied before the first render")
	}
}
