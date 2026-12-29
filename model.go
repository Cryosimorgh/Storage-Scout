package main

import (
	"crypto/sha256"
	"encoding/hex"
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
