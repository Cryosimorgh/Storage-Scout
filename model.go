package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Rule struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Pattern    string `json:"pattern"`
	Kind       string `json:"kind"`
	Note       string `json:"note"`
	MinAgeDays int    `json:"minAgeDays"`
	ReadOnly   bool   `json:"readOnly"`
	Custom     bool   `json:"custom"`
}

type File struct {
	ID       string      `json:"id"`
	Name     string      `json:"name"`
	Path     string      `json:"path"`
	Size     int64       `json:"size"`
	Modified time.Time   `json:"modified"`
	Accessed time.Time   `json:"accessed"`
	AgeDays  int         `json:"ageDays"`
	Eligible bool        `json:"eligible"`
	Reason   string      `json:"reason"`
	Info     os.FileInfo `json:"-"`
}

type Group struct {
	Rule
	Bytes          int64     `json:"bytes"`
	EligibleBytes  int64     `json:"eligibleBytes"`
	Count          int       `json:"count"`
	EligibleCount  int       `json:"eligibleCount"`
	Growth         int64     `json:"growth"`
	OldBytes       int64     `json:"oldBytes"`
	Errors         int       `json:"errors"`
	Error          string    `json:"error,omitempty"`
	Status         string    `json:"status"`
	NewestModified time.Time `json:"newestModified"`
	NewestAccessed time.Time `json:"newestAccessed"`
	Files          []File    `json:"-"`
}

type Event struct {
	Time    time.Time `json:"time"`
	Action  string    `json:"action"`
	Message string    `json:"message"`
	Bytes   int64     `json:"bytes"`
	Files   int       `json:"files"`
}

type Config struct {
	Rules           []Rule           `json:"rules"`
	IntervalMinutes int              `json:"intervalMinutes"`
	DiscoveryHours  int              `json:"discoveryHours"`
	FontOffset      int              `json:"fontOffset"`
	Ignored         map[string]bool  `json:"ignored"`
	Previous        map[string]int64 `json:"previous"`
	History         []Event          `json:"history"`
}

type Discovery struct {
	Path     string    `json:"path"`
	Name     string    `json:"name"`
	Bytes    int64     `json:"bytes"`
	Count    int       `json:"count"`
	Type     string    `json:"type"`
	Watched  bool      `json:"watched"`
	Modified time.Time `json:"modified"`
}

func identifier(s string) string {
	h := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(s))))
	return hex.EncodeToString(h[:12])
}

func within(path, root string) bool {
	p, r := strings.ToLower(filepath.Clean(path)), strings.ToLower(filepath.Clean(root))
	return p == r || strings.HasPrefix(p, r+string(os.PathSeparator))
}

func ageDays(t time.Time, now time.Time) int {
	if t.IsZero() || t.After(now) {
		return 0
	}
	return int(now.Sub(t).Hours() / 24)
}

func category(ext string) string {
	switch strings.ToLower(ext) {
	case ".zip", ".7z", ".rar", ".tar", ".gz", ".iso", ".img":
		return "Archives"
	case ".mp4", ".mkv", ".mov", ".avi", ".webm", ".wmv":
		return "Videos"
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".tiff", ".raw", ".heic":
		return "Images"
	case ".mp3", ".wav", ".flac", ".ogg", ".m4a":
		return "Audio"
	case ".pdf", ".doc", ".docx", ".pptx", ".xlsx", ".txt", ".md", ".csv":
		return "Documents"
	case ".exe", ".msi", ".dll", ".sys", ".appx", ".msix":
		return "Applications"
	case ".db", ".sqlite", ".sqlite3", ".bak", ".vhd", ".vhdx":
		return "Data & backups"
	case ".go", ".rs", ".zig", ".cpp", ".h", ".cs", ".js", ".ts", ".py", ".json", ".html", ".css":
		return "Code"
	default:
		return "Other"
	}
}

func hashFile(ctx context.Context, original AnalyzedFile) (string, error) {
	info, statErr := os.Stat(original.Path)
	if statErr != nil {
		return "", statErr
	}
	if !info.Mode().IsRegular() || info.Size() != original.Size || !info.ModTime().Equal(original.Modified) {
		return "", errors.New("file changed since scan")
	}
	f, err := os.Open(original.Path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	buf := make([]byte, 1024*1024)
	for {
		if ctx.Err() != nil {
			return "", ErrCancelled
		}
		n, e := f.Read(buf)
		if n > 0 {
			_, _ = hash.Write(buf[:n])
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", e
		}
	}
	after, e := f.Stat()
	if e != nil || after.Size() != original.Size || !after.ModTime().Equal(original.Modified) {
		return "", errors.New("file changed during verification")
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// --- Analyzer types (merged from Storage-Scout) ---

type AnalyzedFile struct {
	Path      string    `json:"path"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	Modified  time.Time `json:"modified"`
	Extension string    `json:"extension"`
	Category  string    `json:"category"`
}

type AnalyzedFolder struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type TypeInfo struct {
	Category string `json:"category"`
	Bytes    int64  `json:"bytes"`
	Count    int    `json:"count"`
}

type Duplicate struct {
	Size  int64    `json:"size"`
	Paths []string `json:"paths"`
	Hash  string   `json:"hash"`
}

type AnalyzeProgress struct {
	Running       bool      `json:"running"`
	Phase         string    `json:"phase"`
	Path          string    `json:"path"`
	Files         int       `json:"files"`
	Folders       int       `json:"folders"`
	Bytes         int64     `json:"bytes"`
	Errors        int       `json:"errors"`
	Started       time.Time `json:"started"`
	Updated       time.Time `json:"updated"`
	VerifiedFiles int       `json:"verifiedFiles"`
	VerifyTotal   int       `json:"verifyTotal"`
}

type AnalyzeResult struct {
	Root           string           `json:"root"`
	TotalBytes     int64            `json:"totalBytes"`
	FileCount      int              `json:"fileCount"`
	FolderCount    int              `json:"folderCount"`
	OldBytes       int64            `json:"oldBytes"`
	OldCount       int              `json:"oldCount"`
	DuplicateBytes int64            `json:"duplicateBytes"`
	Duplicates     []Duplicate      `json:"duplicates"`
	Types          []TypeInfo       `json:"types"`
	Files          []AnalyzedFile   `json:"-"`
	Folders        []AnalyzedFolder `json:"-"`
	Finished       time.Time        `json:"finished"`
}

type Drive struct {
	Path  string `json:"path"`
	Free  uint64 `json:"free"`
	Total uint64 `json:"total"`
}

var ErrCancelled = errors.New("scan cancelled")

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

type App struct {
	mu              sync.Mutex
	work            sync.Mutex
	config          Config
	groups          []Group
	discovery       []Discovery
	busy            bool
	progress        string
	lastScan        time.Time
	lastDiscovery   time.Time
	discoveryErrors int
	discoveryFiles  int
	statePath       string
	baseDir         string
	profile         string
	token           string
	host            string
	stop            chan struct{}
	recycle         func([]string) error
	open            func(string) error
	plans           map[string]Plan
	shutdown        func()
	// Analyzer state
	analyzerMu       sync.RWMutex
	analyzerProgress AnalyzeProgress
	analyzerResult   *AnalyzeResult
	analyzerCancel   context.CancelFunc
}

type PlannedFile struct {
	File
	RuleID string
}
type Plan struct {
	Created time.Time
	Files   []PlannedFile
	Bytes   int64
}
