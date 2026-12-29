package main

import (
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed web/*
var assets embed.FS

func jsonReply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, message string) {
	jsonReply(w, status, map[string]string{"error": message})
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1024*1024)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		fail(w, 400, "Invalid request: "+err.Error())
		return false
	}
	if err := d.Decode(new(any)); err != io.EOF {
		fail(w, 400, "Only one JSON value is allowed")
		return false
	}
	return true
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Storage-Monitor", "1")
		jsonReply(w, 200, map[string]string{"app": "storage-monitor"})
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		b, _ := assets.ReadFile("web/index.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		a.mu.Lock()
		fontOffset := a.config.FontOffset
		a.mu.Unlock()
		page := strings.ReplaceAll(string(b), "__SESSION_TOKEN__", a.token)
		page = strings.ReplaceAll(page, "__FONT_OFFSET__", strconv.Itoa(fontOffset))
		_, _ = w.Write([]byte(page))
	})
	mux.HandleFunc("GET /app.js", func(w http.ResponseWriter, r *http.Request) {
		b, _ := assets.ReadFile("web/app.js")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(b)
	})
	mux.HandleFunc("GET /style.css", func(w http.ResponseWriter, r *http.Request) {
		b, _ := assets.ReadFile("web/style.css")
		theme, _ := assets.ReadFile("web/theme.css")
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(b)
		_, _ = w.Write([]byte("\n"))
		_, _ = w.Write(theme)
	})
	mux.HandleFunc("GET /theme.css", func(w http.ResponseWriter, r *http.Request) {
		b, _ := assets.ReadFile("web/theme.css")
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(b)
	})
	mux.HandleFunc("GET /api/state", a.state)
	mux.HandleFunc("GET /api/files", a.files)
	mux.HandleFunc("POST /api/scan", a.scan)
	mux.HandleFunc("POST /api/watch", a.addWatch)
	mux.HandleFunc("POST /api/remove-watch", a.removeWatch)
	mux.HandleFunc("POST /api/ignore", a.ignore)
	mux.HandleFunc("POST /api/settings", a.settings)
	mux.HandleFunc("POST /api/open", a.openLocation)
	mux.HandleFunc("POST /api/preview", a.preview)
	mux.HandleFunc("POST /api/recycle", a.recycleSelection)
	mux.HandleFunc("POST /api/export", a.export)
	mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
		if !a.work.TryLock() {
			fail(w, 409, "Wait for the current scan or cleanup")
			return
		}
		a.work.Unlock()
		jsonReply(w, 200, map[string]bool{"stopped": true})
		if a.shutdown != nil {
			go func() { time.Sleep(150 * time.Millisecond); a.shutdown() }()
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if r.Host != a.host {
			fail(w, 403, "Only the local monitor address is allowed")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+a.host {
			fail(w, 403, "Cross-origin requests are blocked")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Monitor-Token")), []byte(a.token)) != 1 {
			fail(w, 403, "Reload the dashboard to reconnect")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (a *App) state(w http.ResponseWriter, r *http.Request) {
	free, total, diskErr := diskSpace()
	a.mu.Lock()
	defer a.mu.Unlock()
	var eligible, watched, old int64
	var count int
	for _, g := range a.groups {
		eligible += g.EligibleBytes
		watched += g.Bytes
		old += g.OldBytes
		count += g.Count
	}
	errorText := ""
	if diskErr != nil {
		errorText = diskErr.Error()
	}
	jsonReply(w, 200, map[string]any{"groups": a.groups, "busy": a.busy, "progress": a.progress, "lastScan": a.lastScan, "lastDiscovery": a.lastDiscovery, "discovery": a.discovery, "discoveryErrors": a.discoveryErrors, "discoveryFiles": a.discoveryFiles, "eligibleBytes": eligible, "watchedBytes": watched, "oldBytes": old, "fileCount": count, "freeBytes": free, "totalBytes": total, "diskError": errorText, "intervalMinutes": a.config.IntervalMinutes, "discoveryHours": a.config.DiscoveryHours, "fontOffset": a.config.FontOffset, "history": a.config.History, "dataDirectory": filepath.Dir(a.statePath), "profile": a.profile})
}

func (a *App) files(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("group")
	query := strings.ToLower(r.URL.Query().Get("q"))
	mode := r.URL.Query().Get("mode")
	order := r.URL.Query().Get("sort")
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	limit := 100
	if v, _ := strconv.Atoi(r.URL.Query().Get("limit")); v > 0 && v <= 500 {
		limit = v
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, g := range a.groups {
		if g.ID != id {
			continue
		}
		items := make([]File, 0)
		for _, f := range g.Files {
			if query != "" && !strings.Contains(strings.ToLower(f.Path), query) {
				continue
			}
			if mode == "eligible" && !f.Eligible {
				continue
			}
			if mode == "old" && f.AgeDays < 365 {
				continue
			}
			if mode == "kept" && f.Reason != "Kept by you" {
				continue
			}
			items = append(items, f)
		}
		switch order {
		case "oldest":
			sort.Slice(items, func(i, j int) bool { return items[i].AgeDays > items[j].AgeDays })
		case "newest":
			sort.Slice(items, func(i, j int) bool { return items[i].Modified.After(items[j].Modified) })
		case "name":
			sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
		}
		total := len(items)
		if offset > total {
			offset = total
		}
		end := offset + limit
		if end > total {
			end = total
		}
		jsonReply(w, 200, map[string]any{"group": g, "files": items[offset:end], "total": total, "offset": offset, "limit": limit})
		return
	}
	fail(w, 404, "Watch location not found; run a scan")
}

func (a *App) scan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Discover bool `json:"discover"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !a.startScan(req.Discover) {
		fail(w, 409, "A scan or cleanup is already running")
		return
	}
	jsonReply(w, 202, map[string]bool{"started": true})
}

func (a *App) addWatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name         string `json:"name"`
		Path         string `json:"path"`
		AllowRecycle bool   `json:"allowRecycle"`
		MinAgeDays   int    `json:"minAgeDays"`
	}
	if !decode(w, r, &req) {
		return
	}
	path := filepath.Clean(strings.TrimSpace(req.Path))
	if err := validateCustom(path, a.profile, req.AllowRecycle); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if req.MinAgeDays < 0 || req.MinAgeDays > 3650 {
		fail(w, 400, "Age must be between 0 and 3650 days")
		return
	}
	if !a.work.TryLock() {
		fail(w, 409, "Wait for the current scan or cleanup")
		return
	}
	defer a.work.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, rule := range a.config.Rules {
		if within(path, rule.Path) || within(rule.Path, path) {
			fail(w, 400, "This folder overlaps an existing watch location: "+rule.Name)
			return
		}
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = filepath.Base(path)
	}
	if len(name) > 120 {
		fail(w, 400, "Name is too long")
		return
	}
	rule := Rule{ID: identifier(path), Name: name, Path: path, Pattern: "*", Kind: "review", Note: "Custom watch folder. Files are never removed automatically.", MinAgeDays: req.MinAgeDays, ReadOnly: !req.AllowRecycle, Custom: true}
	if req.AllowRecycle {
		rule.Kind = "custom"
		rule.Note = "Custom cleanup folder. Review each selection carefully; contents may include personal data."
	}
	a.config.Rules = append(a.config.Rules, rule)
	a.addEventLocked(Event{Time: time.Now(), Action: "watch", Message: "Added watch: " + path})
	a.persistLocked()
	jsonReply(w, 200, rule)
}

func (a *App) removeWatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !a.work.TryLock() {
		fail(w, 409, "Wait for the current scan or cleanup")
		return
	}
	defer a.work.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, v := range a.config.Rules {
		if v.ID == req.ID {
			if !v.Custom {
				fail(w, 400, "Built-in watch locations cannot be removed")
				return
			}
			a.config.Rules = append(a.config.Rules[:i], a.config.Rules[i+1:]...)
			a.persistLocked()
			jsonReply(w, 200, map[string]bool{"removed": true})
			return
		}
	}
	fail(w, 404, "Watch location not found")
}

func (a *App) ignore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Group string `json:"group"`
		ID    string `json:"id"`
		Keep  bool   `json:"keep"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !a.work.TryLock() {
		fail(w, 409, "Wait for the current scan or cleanup")
		return
	}
	defer a.work.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	for gi := range a.groups {
		g := &a.groups[gi]
		if g.ID != req.Group {
			continue
		}
		for fi := range g.Files {
			f := &g.Files[fi]
			if f.ID != req.ID {
				continue
			}
			if req.Keep {
				a.config.Ignored[f.ID] = true
			} else {
				delete(a.config.Ignored, f.ID)
			}
			// Recompute this group so eligibility and totals agree immediately.
			*a.groupByIDLocked(req.Group) = scanRule(g.Rule, a.config.Ignored, time.Now())
			a.persistLocked()
			jsonReply(w, 200, map[string]bool{"saved": true})
			return
		}
	}
	fail(w, 404, "File not found in the current scan")
}

func (a *App) groupByIDLocked(id string) *Group {
	for i := range a.groups {
		if a.groups[i].ID == id {
			return &a.groups[i]
		}
	}
	return nil
}

func (a *App) settings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IntervalMinutes *int `json:"intervalMinutes"`
		DiscoveryHours  *int `json:"discoveryHours"`
		FontOffset      *int `json:"fontOffset"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.IntervalMinutes != nil && (*req.IntervalMinutes < 0 || *req.IntervalMinutes > 1440) {
		fail(w, 400, "Interval must be 0–1440 minutes")
		return
	}
	if req.DiscoveryHours != nil && (*req.DiscoveryHours < 0 || *req.DiscoveryHours > 168) {
		fail(w, 400, "Discovery interval must be 0–168 hours")
		return
	}
	if req.FontOffset != nil && (*req.FontOffset < 0 || *req.FontOffset > 12) {
		fail(w, 400, "Text size adjustment must be 0–12 pixels")
		return
	}
	a.mu.Lock()
	if req.IntervalMinutes != nil {
		a.config.IntervalMinutes = *req.IntervalMinutes
	}
	if req.DiscoveryHours != nil {
		a.config.DiscoveryHours = *req.DiscoveryHours
	}
	if req.FontOffset != nil {
		a.config.FontOffset = *req.FontOffset
	}
	a.persistLocked()
	a.mu.Unlock()
	jsonReply(w, 200, map[string]bool{"saved": true})
}

func (a *App) openLocation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Group         string `json:"group"`
		File          string `json:"file"`
		DiscoveryPath string `json:"discoveryPath"`
	}
	if !decode(w, r, &req) {
		return
	}
	a.mu.Lock()
	path := ""
	if req.DiscoveryPath != "" {
		for _, d := range a.discovery {
			if d.Path == req.DiscoveryPath {
				path = d.Path
				break
			}
		}
	} else {
		if g := a.groupByIDLocked(req.Group); g != nil {
			path = g.Path
			if req.File != "" {
				path = ""
				for _, f := range g.Files {
					if f.ID == req.File {
						path = f.Path
						break
					}
				}
			}
		}
	}
	a.mu.Unlock()
	if path == "" {
		fail(w, 404, "Location not found in the current scan")
		return
	}
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		path = filepath.Dir(path)
	}
	if err := validatePath(path); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if err := a.open(path); err != nil {
		fail(w, 500, err.Error())
		return
	}
	jsonReply(w, 200, map[string]bool{"opened": true})
}

type selection struct {
	Group string   `json:"group"`
	All   bool     `json:"all"`
	IDs   []string `json:"ids"`
}

func (a *App) preview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Selections []selection `json:"selections"`
	}
	if !decode(w, r, &req) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy {
		fail(w, 409, "Wait for the current scan or cleanup")
		return
	}
	plan := Plan{Created: time.Now()}
	seen := map[string]bool{}
	for _, s := range req.Selections {
		g := a.groupByIDLocked(s.Group)
		if g == nil || g.ReadOnly {
			fail(w, 400, "Only cleanup-enabled watch locations can be selected")
			return
		}
		ids := map[string]bool{}
		for _, id := range s.IDs {
			ids[id] = true
		}
		for _, f := range g.Files {
			if f.Eligible && (s.All || ids[f.ID]) && !seen[f.ID] {
				seen[f.ID] = true
				plan.Files = append(plan.Files, PlannedFile{File: f, RuleID: g.ID})
				plan.Bytes += f.Size
			}
		}
	}
	if len(plan.Files) == 0 {
		fail(w, 400, "Select at least one eligible file")
		return
	}
	key := make([]byte, 24)
	if _, err := rand.Read(key); err != nil {
		fail(w, 500, "Could not create review token")
		return
	}
	id := hex.EncodeToString(key)
	if a.plans == nil {
		a.plans = map[string]Plan{}
	}
	for k, p := range a.plans {
		if time.Since(p.Created) > 5*time.Minute {
			delete(a.plans, k)
		}
	}
	if len(a.plans) >= 20 {
		fail(w, 429, "Too many pending previews; wait five minutes")
		return
	}
	a.plans[id] = plan
	samples := []string{}
	for i, f := range plan.Files {
		if i >= 8 {
			break
		}
		samples = append(samples, f.Path)
	}
	jsonReply(w, 200, map[string]any{"plan": id, "bytes": plan.Bytes, "count": len(plan.Files), "samples": samples, "expiresInSeconds": 300})
}

func validatePlanned(f PlannedFile, rule Rule, ignored map[string]bool, now time.Time) error {
	if rule.ReadOnly || rule.ID != f.RuleID || !within(f.Path, rule.Path) || ignored[f.ID] {
		return fmt.Errorf("file is no longer eligible")
	}
	if err := validatePath(f.Path); err != nil {
		return err
	}
	info, err := os.Lstat(f.Path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || isReparse(info) {
		return fmt.Errorf("only regular files can be recycled")
	}
	if f.Info == nil || !os.SameFile(f.Info, info) || info.Size() != f.Size || !info.ModTime().Equal(f.Modified) {
		return fmt.Errorf("file changed since the scan; scan again")
	}
	match, _ := filepath.Match(strings.ToLower(rule.Pattern), strings.ToLower(info.Name()))
	if !match {
		return fmt.Errorf("file no longer matches the watch rule")
	}
	if info.ModTime().After(now.Add(-time.Duration(rule.MinAgeDays) * 24 * time.Hour)) {
		return fmt.Errorf("file is too recent")
	}
	if strings.Contains(strings.ToLower(f.Path), string(os.PathSeparator)+"pending"+string(os.PathSeparator)) {
		return fmt.Errorf("pending update excluded")
	}
	return checkNotInUse(f.Path)
}

func (a *App) recycleSelection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Plan         string `json:"plan"`
		Confirmation string `json:"confirmation"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Confirmation != "RECYCLE" {
		fail(w, 400, "Type RECYCLE to confirm this selection")
		return
	}
	if !a.work.TryLock() {
		fail(w, 409, "A scan or cleanup is already running")
		return
	}
	defer a.work.Unlock()
	a.mu.Lock()
	plan, ok := a.plans[req.Plan]
	delete(a.plans, req.Plan)
	if !ok || time.Since(plan.Created) > 5*time.Minute {
		a.mu.Unlock()
		fail(w, 400, "Review expired; preview the selection again")
		return
	}
	rules := map[string]Rule{}
	for _, rule := range a.config.Rules {
		rules[rule.ID] = rule
	}
	ignored := map[string]bool{}
	for k, v := range a.config.Ignored {
		ignored[k] = v
	}
	a.busy = true
	a.progress = "Validating selected files…"
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.busy = false; a.progress = ""; a.mu.Unlock() }()
	valid := []PlannedFile{}
	skipped := []map[string]string{}
	paths := []string{}
	for _, f := range plan.Files {
		rule, exists := rules[f.RuleID]
		if !exists {
			skipped = append(skipped, map[string]string{"path": f.Path, "reason": "Watch rule removed"})
			continue
		}
		if err := validatePlanned(f, rule, ignored, time.Now()); err != nil {
			skipped = append(skipped, map[string]string{"path": f.Path, "reason": err.Error()})
			continue
		}
		valid = append(valid, f)
		paths = append(paths, f.Path)
	}
	a.setProgress(fmt.Sprintf("Recycling %s selected files…", formatCount(len(valid))))
	var opErr error
	if len(paths) > 0 {
		opErr = a.recycle(paths)
	}
	var movedBytes int64
	var movedCount int
	for _, f := range valid {
		if _, err := os.Lstat(f.Path); os.IsNotExist(err) {
			movedBytes += f.Size
			movedCount++
		} else {
			reason := "Windows left this file in place"
			if opErr != nil {
				reason = opErr.Error()
			}
			skipped = append(skipped, map[string]string{"path": f.Path, "reason": reason})
		}
	}
	message := fmt.Sprintf("Sent %s files to the Recycle Bin; %s files skipped.", formatCount(movedCount), formatCount(len(skipped)))
	a.mu.Lock()
	a.addEventLocked(Event{Time: time.Now(), Action: "recycle", Message: message, Bytes: movedBytes, Files: movedCount})
	a.persistLocked()
	a.mu.Unlock()
	// Refresh snapshots while retaining the operation lock.
	groups := []Group{}
	for _, rule := range rules {
		groups = append(groups, scanRule(rule, ignored, time.Now()))
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Name < groups[j].Name })
	a.mu.Lock()
	a.groups = groups
	a.lastScan = time.Now()
	for _, g := range groups {
		a.config.Previous[g.ID] = g.Bytes
	}
	a.persistLocked()
	a.mu.Unlock()
	errText := ""
	if opErr != nil {
		errText = opErr.Error()
	}
	jsonReply(w, 200, map[string]any{"message": message, "recycledBytes": movedBytes, "recycledCount": movedCount, "skippedCount": len(skipped), "skipped": skipped, "operationError": errText})
}

func (a *App) export(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	report := map[string]any{"generatedAt": time.Now(), "lastScan": a.lastScan, "groups": a.groups, "discovery": a.discovery, "history": a.config.History, "notes": "Logical sizes; nested discovery folders and hard links must not be added together. File timestamps do not prove last human use."}
	dir := filepath.Join(a.baseDir, "data", "reports")
	if err := os.MkdirAll(dir, 0700); err != nil {
		fail(w, 500, err.Error())
		return
	}
	path := filepath.Join(dir, "storage-report-"+time.Now().Format("20060102-150405")+".json")
	b, err := json.MarshalIndent(report, "", "  ")
	if err == nil {
		err = os.WriteFile(path, b, 0600)
	}
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	jsonReply(w, 200, map[string]string{"path": path})
}
