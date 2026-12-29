package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"time"
)

func scanRule(rule Rule, ignored map[string]bool, now time.Time) Group {
	g := Group{Rule: rule, Status: "ready", Files: []File{}}
	if err := validatePath(rule.Path); err != nil {
		g.Status = "unavailable"
		g.Error = err.Error()
		g.Errors++
		return g
	}
	if _, err := os.Lstat(rule.Path); os.IsNotExist(err) {
		g.Status = "missing"
		return g
	}
	err := filepath.WalkDir(rule.Path, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			g.Errors++
			if g.Error == "" {
				g.Error = walkErr.Error()
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			g.Errors++
			return nil
		}
		if isReparse(info) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !info.Mode().IsRegular() {
			return nil
		}
		matched, _ := filepath.Match(strings.ToLower(rule.Pattern), strings.ToLower(d.Name()))
		if !matched {
			return nil
		}
		at := lastAccess(info)
		latest := info.ModTime()
		if at.After(latest) {
			latest = at
		}
		f := File{ID: identifier(path), Name: d.Name(), Path: path, Size: info.Size(), Modified: info.ModTime(), Accessed: at, AgeDays: ageDays(latest, now), Info: info}
		if rule.ReadOnly {
			f.Info = nil
		}
		switch {
		case rule.ReadOnly:
			f.Reason = "Review only"
		case ignored[f.ID]:
			f.Reason = "Kept by you"
		case info.ModTime().After(now.Add(-time.Duration(rule.MinAgeDays) * 24 * time.Hour)):
			f.Reason = fmt.Sprintf("Waiting %d days", rule.MinAgeDays)
		case strings.Contains(strings.ToLower(path), string(os.PathSeparator)+"pending"+string(os.PathSeparator)):
			f.Reason = "Pending update"
		default:
			f.Eligible = true
			f.Reason = "Ready for review"
		}
		g.Bytes += f.Size
		g.Count++
		if f.Eligible {
			g.EligibleBytes += f.Size
			g.EligibleCount++
		}
		if f.AgeDays >= 365 {
			g.OldBytes += f.Size
		}
		if f.Modified.After(g.NewestModified) {
			g.NewestModified = f.Modified
		}
		if f.Accessed.After(g.NewestAccessed) {
			g.NewestAccessed = f.Accessed
		}
		g.Files = append(g.Files, f)
		return nil
	})
	if err != nil {
		g.Errors++
		g.Error = err.Error()
	}
	if g.Errors > 0 {
		g.Status = "partial"
	}
	sort.Slice(g.Files, func(i, j int) bool { return g.Files[i].Size > g.Files[j].Size })
	return g
}

func (a *App) startScan(discover bool) bool {
	if !a.work.TryLock() {
		return false
	}
	a.mu.Lock()
	a.busy = true
	a.progress = "Starting scan…"
	rules := append([]Rule(nil), a.config.Rules...)
	ignored := map[string]bool{}
	for k, v := range a.config.Ignored {
		ignored[k] = v
	}
	a.mu.Unlock()
	go func() {
		defer a.work.Unlock()
		defer debug.FreeOSMemory()
		if discover {
			a.runDiscovery(rules)
		} else {
			groups := make([]Group, 0, len(rules))
			now := time.Now()
			for _, r := range rules {
				a.setProgress("Scanning " + r.Name)
				groups = append(groups, scanRule(r, ignored, now))
			}
			a.mu.Lock()
			var bytes int64
			var count, errs int
			for i := range groups {
				g := &groups[i]
				if old, ok := a.config.Previous[g.ID]; ok {
					g.Growth = g.Bytes - old
				}
				a.config.Previous[g.ID] = g.Bytes
				bytes += g.Bytes
				count += g.Count
				errs += g.Errors
			}
			a.groups = groups
			a.lastScan = now
			a.addEventLocked(Event{Time: time.Now(), Action: "scan", Message: fmt.Sprintf("Scanned %d watch locations; %d inaccessible entries.", len(groups), errs), Bytes: bytes, Files: count})
			a.persistLocked()
			a.mu.Unlock()
		}
		a.mu.Lock()
		a.busy = false
		a.progress = ""
		a.mu.Unlock()
	}()
	return true
}

func (a *App) setProgress(s string) { a.mu.Lock(); a.progress = s; a.mu.Unlock() }

func (a *App) runDiscovery(rules []Rule) {
	agg := map[string]*Discovery{}
	large := []Discovery{}
	count, errs := 0, 0
	root := `C:\`
	profile := strings.ToLower(filepath.Clean(a.profile))
	appdata := filepath.Join(profile, "appdata")
	selectDir := func(p string) bool {
		depth := strings.Count(strings.TrimRight(p, `\`), `\`)
		lp := strings.ToLower(p)
		return depth <= 2 || (within(lp, profile) && depth <= 3) || (within(lp, appdata) && depth <= 5)
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			errs++
			return nil
		}
		info, err := d.Info()
		if err != nil {
			errs++
			return nil
		}
		if isReparse(info) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !info.Mode().IsRegular() {
			return nil
		}
		count++
		if count%3000 == 0 {
			a.setProgress(fmt.Sprintf("Discovering C: · %s files screened", formatCount(count)))
		}
		if info.Size() >= 250*1024*1024 {
			large = append(large, Discovery{Path: path, Name: d.Name(), Bytes: info.Size(), Count: 1, Type: "file", Modified: info.ModTime()})
		}
		for p := filepath.Dir(path); p != filepath.Dir(p); p = filepath.Dir(p) {
			if !selectDir(p) {
				continue
			}
			v := agg[p]
			if v == nil {
				v = &Discovery{Path: p, Name: filepath.Base(p), Type: "folder"}
				agg[p] = v
			}
			v.Bytes += info.Size()
			v.Count++
			if info.ModTime().After(v.Modified) {
				v.Modified = info.ModTime()
			}
		}
		return nil
	})
	items := []Discovery{}
	for _, v := range agg {
		if v.Bytes >= 100*1024*1024 {
			items = append(items, *v)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Bytes > items[j].Bytes })
	if len(items) > 160 {
		items = items[:160]
	}
	sort.Slice(large, func(i, j int) bool { return large[i].Bytes > large[j].Bytes })
	if len(large) > 100 {
		large = large[:100]
	}
	items = append(items, large...)
	for i := range items {
		for _, r := range rules {
			if strings.EqualFold(items[i].Path, r.Path) {
				items[i].Watched = true
				break
			}
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.discovery = items
	a.lastDiscovery = time.Now()
	a.discoveryFiles = count
	a.discoveryErrors = errs
	a.addEventLocked(Event{Time: time.Now(), Action: "discovery", Message: fmt.Sprintf("Screened %s files on C:; %d inaccessible entries. Sizes may include hard links.", formatCount(count), errs), Files: count})
	a.persistLocked()
}

func formatCount(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
