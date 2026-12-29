package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func (a *App) startAnalyze(root string) error {
	full, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return err
	}
	stat, err := os.Stat(full)
	if err != nil {
		return err
	}
	if !stat.IsDir() {
		return errors.New("path is not a directory")
	}
	a.analyzerMu.Lock()
	if a.analyzerProgress.Running {
		a.analyzerMu.Unlock()
		return errors.New("an analysis is already running")
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.analyzerCancel = cancel
	a.analyzerProgress = AnalyzeProgress{Running: true, Phase: "scanning", Path: full, Started: time.Now(), Updated: time.Now()}
	a.analyzerResult = nil
	a.analyzerMu.Unlock()
	go a.walkAnalyze(ctx, full)
	return nil
}

func (a *App) walkAnalyze(ctx context.Context, root string) {
	p := a.analyzerStatus()
	r := &AnalyzeResult{Root: root}
	folderMap := map[string]int64{}
	typeMap := map[string]*TypeInfo{}
	last := time.Now()
	oldBefore := time.Now().AddDate(-1, 0, 0)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, e error) error {
		if ctx.Err() != nil {
			return ErrCancelled
		}
		if e != nil {
			p.Errors++
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if isReparseDirEntry(d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			p.Folders++
			folderMap[path] += 0
			return nil
		}
		if !d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				p.Errors++
				return nil
			}
			if !info.Mode().IsRegular() {
				return nil
			}
		}
		info, err := d.Info()
		if err != nil {
			p.Errors++
			return nil
		}
		if info.Size() < 0 {
			p.Errors++
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		cat := category(ext)
		f := AnalyzedFile{Path: path, Name: d.Name(), Size: info.Size(), Modified: info.ModTime(), Extension: ext, Category: cat}
		r.Files = append(r.Files, f)
		p.Files++
		p.Bytes += f.Size
		if info.ModTime().Before(oldBefore) {
			r.OldBytes += f.Size
			r.OldCount++
		}
		if typeMap[cat] == nil {
			typeMap[cat] = &TypeInfo{Category: cat}
		}
		typeMap[cat].Bytes += f.Size
		typeMap[cat].Count++
		for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
			folderMap[dir] += f.Size
			if dir == root || dir == filepath.Dir(dir) {
				break
			}
		}
		if time.Since(last) > 130*time.Millisecond {
			p.Path = path
			p.Updated = time.Now()
			a.analyzerUpdate(p)
			last = time.Now()
		}
		return nil
	})
	if errors.Is(err, ErrCancelled) {
		p.Phase = "cancelled"
		a.analyzerFinish(p, nil)
		return
	}
	if err != nil {
		p.Errors++
		p.Phase = "error: " + err.Error()
		a.analyzerFinish(p, nil)
		return
	}
	r.TotalBytes = p.Bytes
	r.FileCount = p.Files
	r.FolderCount = p.Folders
	r.Finished = time.Now()
	for path, size := range folderMap {
		if path == root {
			continue
		}
		r.Folders = append(r.Folders, AnalyzedFolder{Path: path, Name: filepath.Base(path), Size: size})
	}
	sort.Slice(r.Folders, func(i, j int) bool { return r.Folders[i].Size > r.Folders[j].Size })
	for _, typ := range typeMap {
		r.Types = append(r.Types, *typ)
	}
	sort.Slice(r.Types, func(i, j int) bool { return r.Types[i].Bytes > r.Types[j].Bytes })
	sort.Slice(r.Files, func(i, j int) bool { return r.Files[i].Size > r.Files[j].Size })
	p.Phase = "complete"
	p.Path = root
	a.analyzerFinish(p, r)
}

func (a *App) analyzerUpdate(p AnalyzeProgress) {
	a.analyzerMu.Lock()
	a.analyzerProgress = p
	a.analyzerMu.Unlock()
}

func (a *App) analyzerFinish(p AnalyzeProgress, r *AnalyzeResult) {
	a.analyzerMu.Lock()
	defer a.analyzerMu.Unlock()
	p.Running = false
	p.Updated = time.Now()
	a.analyzerProgress = p
	a.analyzerCancel = nil
	a.analyzerResult = r
}

func (a *App) analyzerStatus() AnalyzeProgress {
	a.analyzerMu.RLock()
	defer a.analyzerMu.RUnlock()
	return a.analyzerProgress
}

func (a *App) analyzerSummary() *AnalyzeResult {
	a.analyzerMu.RLock()
	defer a.analyzerMu.RUnlock()
	if a.analyzerResult == nil {
		return nil
	}
	result := *a.analyzerResult
	result.Files = nil
	result.Folders = nil
	result.Types = append([]TypeInfo(nil), a.analyzerResult.Types...)
	result.Duplicates = append([]Duplicate(nil), a.analyzerResult.Duplicates...)
	return &result
}

func (a *App) analyzerSnapshot() *AnalyzeResult {
	a.analyzerMu.RLock()
	defer a.analyzerMu.RUnlock()
	return a.analyzerResult
}

func (a *App) cancelAnalyze() bool {
	a.analyzerMu.RLock()
	cancel := a.analyzerCancel
	a.analyzerMu.RUnlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

func (a *App) verifyDuplicates() error {
	a.analyzerMu.Lock()
	if a.analyzerProgress.Running {
		a.analyzerMu.Unlock()
		return errors.New("an analysis is already running")
	}
	if a.analyzerResult == nil {
		a.analyzerMu.Unlock()
		return errors.New("scan a folder first")
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.analyzerCancel = cancel
	p := a.analyzerProgress
	p.Running = true
	p.Phase = "verifying"
	p.VerifiedFiles = 0
	p.VerifyTotal = 0
	a.analyzerProgress = p
	files := a.analyzerResult.Files
	a.analyzerMu.Unlock()
	go a.verifyAnalyze(ctx, files, p)
	return nil
}

func (a *App) verifyAnalyze(ctx context.Context, files []AnalyzedFile, p AnalyzeProgress) {
	bySize := make(map[int64][]AnalyzedFile)
	for _, f := range files {
		if f.Size > 0 {
			bySize[f.Size] = append(bySize[f.Size], f)
		}
	}
	groups := make([][]AnalyzedFile, 0)
	for _, v := range bySize {
		if len(v) > 1 {
			groups = append(groups, v)
			p.VerifyTotal += len(v)
		}
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i][0].Size > groups[j][0].Size })
	a.analyzerUpdate(p)
	var duplicates []Duplicate
	var wasted int64
	last := time.Now()
	for _, g := range groups {
		matched := make(map[string][]string)
		for _, f := range g {
			if ctx.Err() != nil {
				p.Phase = "cancelled"
				a.finishVerify(p, nil, 0)
				return
			}
			h, err := hashFile(ctx, f)
			if err != nil {
				if ctx.Err() != nil {
					p.Phase = "cancelled"
					a.finishVerify(p, nil, 0)
					return
				}
				p.Errors++
			} else {
				matched[h] = append(matched[h], f.Path)
			}
			p.VerifiedFiles++
			if time.Since(last) > 120*time.Millisecond {
				p.Path = f.Path
				p.Updated = time.Now()
				a.analyzerUpdate(p)
				last = time.Now()
			}
		}
		for h, paths := range matched {
			if len(paths) > 1 {
				sort.Strings(paths)
				duplicates = append(duplicates, Duplicate{Size: g[0].Size, Paths: paths, Hash: h})
				wasted += g[0].Size * int64(len(paths)-1)
			}
		}
	}
	sort.Slice(duplicates, func(i, j int) bool {
		return duplicates[i].Size*int64(len(duplicates[i].Paths)-1) > duplicates[j].Size*int64(len(duplicates[j].Paths)-1)
	})
	p.Phase = "complete"
	p.Path = ""
	a.finishVerify(p, duplicates, wasted)
}

func (a *App) finishVerify(p AnalyzeProgress, d []Duplicate, wasted int64) {
	a.analyzerMu.Lock()
	defer a.analyzerMu.Unlock()
	p.Running = false
	p.Updated = time.Now()
	a.analyzerProgress = p
	a.analyzerCancel = nil
	if d != nil && a.analyzerResult != nil {
		a.analyzerResult.Duplicates = d
		a.analyzerResult.DuplicateBytes = wasted
	}
}

func (a *App) listAnalyzeFiles(view, query string, limit int) []AnalyzedFile {
	a.analyzerMu.RLock()
	defer a.analyzerMu.RUnlock()
	if a.analyzerResult == nil {
		return []AnalyzedFile{}
	}
	if limit < 1 || limit > 3000 {
		limit = 3000
	}
	query = strings.ToLower(strings.TrimSpace(query))
	out := make([]AnalyzedFile, 0, min(limit, 3000))
	oldBefore := time.Now().AddDate(-1, 0, 0)
	for _, f := range a.analyzerResult.Files {
		if view == "old" && !f.Modified.Before(oldBefore) {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(f.Path), query) {
			continue
		}
		out = append(out, f)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (a *App) listAnalyzeFolders(query string, limit int) []AnalyzedFolder {
	a.analyzerMu.RLock()
	defer a.analyzerMu.RUnlock()
	if a.analyzerResult == nil {
		return []AnalyzedFolder{}
	}
	if limit < 1 || limit > 1000 {
		limit = 1000
	}
	query = strings.ToLower(strings.TrimSpace(query))
	out := make([]AnalyzedFolder, 0, min(limit, 1000))
	for _, f := range a.analyzerResult.Folders {
		if query == "" || strings.Contains(strings.ToLower(f.Path), query) {
			out = append(out, f)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

func (a *App) listDuplicates() []Duplicate {
	a.analyzerMu.RLock()
	defer a.analyzerMu.RUnlock()
	if a.analyzerResult == nil {
		return []Duplicate{}
	}
	return append([]Duplicate{}, a.analyzerResult.Duplicates...)
}

func (a *App) knownAnalyzePath(path string) bool {
	snap := a.analyzerSnapshot()
	if snap == nil {
		return false
	}
	for _, f := range snap.Files {
		if f.Path == path {
			return true
		}
	}
	for _, f := range snap.Folders {
		if f.Path == path {
			return true
		}
	}
	return false
}

func isReparseDirEntry(d os.DirEntry) bool {
	info, err := d.Info()
	if err != nil {
		return false
	}
	return isReparseInfo(info)
}