package main

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

func (a *App) drivesHandler(w http.ResponseWriter, r *http.Request) {
	drives := []Drive{}
	for c := 'C'; c <= 'Z'; c++ {
		path := fmt.Sprintf("%c:\\", c)
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			continue
		}
		free, total, err := diskSpaceFor(path)
		if err == nil {
			drives = append(drives, Drive{Path: path, Free: free, Total: total})
		} else {
			drives = append(drives, Drive{Path: path})
		}
	}
	jsonReply(w, 200, map[string]any{"drives": drives, "defaultRoot": `C:\`})
}

func (a *App) analyzeHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		fail(w, 400, "Select a drive or enter a folder path")
		return
	}
	if err := a.startAnalyze(req.Path); err != nil {
		fail(w, 409, err.Error())
		return
	}
	jsonReply(w, 200, map[string]bool{"ok": true})
}

func (a *App) analyzeStatusHandler(w http.ResponseWriter, r *http.Request) {
	progress := a.analyzerStatus()
	summary := a.analyzerSummary()
	jsonReply(w, 200, map[string]any{"progress": progress, "summary": summary})
}

func (a *App) analyzeFilesHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	view := q.Get("view")
	query := q.Get("query")
	limit := parseInt(q.Get("limit"), 1500)
	files := a.listAnalyzeFiles(view, query, limit)
	jsonReply(w, 200, map[string]any{"files": files})
}

func (a *App) analyzeFoldersHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query := q.Get("query")
	limit := parseInt(q.Get("limit"), 500)
	folders := a.listAnalyzeFolders(query, limit)
	jsonReply(w, 200, map[string]any{"folders": folders})
}

func (a *App) analyzeDuplicatesHandler(w http.ResponseWriter, r *http.Request) {
	duplicates := a.listDuplicates()
	jsonReply(w, 200, map[string]any{"duplicates": duplicates})
}

func (a *App) analyzeCancelHandler(w http.ResponseWriter, r *http.Request) {
	cancelled := a.cancelAnalyze()
	jsonReply(w, 200, map[string]bool{"cancelled": cancelled})
}

func (a *App) analyzeVerifyHandler(w http.ResponseWriter, r *http.Request) {
	if err := a.verifyDuplicates(); err != nil {
		fail(w, 409, err.Error())
		return
	}
	jsonReply(w, 200, map[string]bool{"ok": true})
}

func (a *App) analyzeExportHandler(w http.ResponseWriter, r *http.Request) {
	view := r.URL.Query().Get("view")
	if view != "old" && view != "folders" && view != "duplicates" {
		view = "large"
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="storage-monitor-%s.csv"`, view))
	csvw := csv.NewWriter(w)
	switch view {
	case "folders":
		_ = csvw.Write([]string{"Folder", "Bytes"})
		a.analyzerMu.RLock()
		if a.analyzerResult != nil {
			for _, f := range a.analyzerResult.Folders {
				_ = csvw.Write([]string{f.Path, strconv.FormatInt(f.Size, 10)})
			}
		}
		a.analyzerMu.RUnlock()
	case "duplicates":
		_ = csvw.Write([]string{"File", "Bytes", "SHA256"})
		a.analyzerMu.RLock()
		if a.analyzerResult != nil {
			for _, d := range a.analyzerResult.Duplicates {
				for _, p := range d.Paths {
					_ = csvw.Write([]string{p, strconv.FormatInt(d.Size, 10), d.Hash})
				}
			}
		}
		a.analyzerMu.RUnlock()
	default:
		_ = csvw.Write([]string{"File", "Bytes", "Modified UTC", "Category"})
		a.analyzerMu.RLock()
		if a.analyzerResult != nil {
			for _, f := range a.analyzerResult.Files {
				if view == "old" && !isOldFile(f) {
					continue
				}
				_ = csvw.Write([]string{f.Path, strconv.FormatInt(f.Size, 10), f.Modified.UTC().Format("2006-01-02T15:04:05Z"), f.Category})
			}
		}
		a.analyzerMu.RUnlock()
	}
	csvw.Flush()
}

func (a *App) revealHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !a.knownAnalyzePath(req.Path) {
		fail(w, 403, "File is not part of this scan")
		return
	}
	if err := revealInExplorer(req.Path); err != nil {
		fail(w, 500, err.Error())
		return
	}
	jsonReply(w, 200, map[string]bool{"ok": true})
}

func parseInt(s string, def int) int {
	i, _ := strconv.Atoi(s)
	if i < 1 {
		return def
	}
	if i > 3000 {
		return 3000
	}
	return i
}

func isOldFile(f AnalyzedFile) bool {
	return f.Modified.Before(time.Now().AddDate(-1, 0, 0))
}