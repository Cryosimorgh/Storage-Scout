package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (a *App) persistLocked() {
	b, err := json.MarshalIndent(a.config, "", "  ")
	if err != nil {
		return
	}
	// State is always beside the executable on D:, never in AppData.
	if err = os.WriteFile(a.statePath+".tmp", b, 0600); err == nil {
		err = os.Rename(a.statePath+".tmp", a.statePath)
	}
	if err != nil {
		a.progress = "Could not save monitoring state: " + err.Error()
		log.Print(a.progress)
	}
}

func (a *App) addEventLocked(e Event) {
	a.config.History = append([]Event{e}, a.config.History...)
	if len(a.config.History) > 300 {
		a.config.History = a.config.History[:300]
	}
}

func newApp(base, profile string) (*App, error) {
	base, err := filepath.Abs(base)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(filepath.VolumeName(base), "C:") {
		return nil, fmt.Errorf("keep Storage Monitor and its data directory on D: or another non-C: drive")
	}
	if err = validatePath(base); err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Join(base, "data"), 0700); err != nil {
		return nil, err
	}
	if err = validatePath(filepath.Join(base, "data")); err != nil {
		return nil, err
	}
	random := make([]byte, 32)
	if _, err = rand.Read(random); err != nil {
		return nil, err
	}
	a := &App{baseDir: base, profile: profile, statePath: filepath.Join(base, "data", "state.json"), token: hex.EncodeToString(random), groups: []Group{}, discovery: []Discovery{}, stop: make(chan struct{}), recycle: recycleFiles, open: shellOpen}
	a.config = Config{Rules: defaultRules(profile), IntervalMinutes: 30, DiscoveryHours: 24, FontOffset: 6, Ignored: map[string]bool{}, Previous: map[string]int64{}, History: []Event{}}
	if data, err := os.ReadFile(a.statePath); err == nil {
		if err = json.Unmarshal(data, &a.config); err != nil {
			return nil, fmt.Errorf("invalid saved state: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if a.config.Ignored == nil {
		a.config.Ignored = map[string]bool{}
	}
	if a.config.Previous == nil {
		a.config.Previous = map[string]int64{}
	}
	if a.config.IntervalMinutes < 0 || a.config.IntervalMinutes > 1440 {
		a.config.IntervalMinutes = 30
	}
	if a.config.DiscoveryHours < 0 || a.config.DiscoveryHours > 168 {
		a.config.DiscoveryHours = 24
	}
	if a.config.FontOffset < 0 || a.config.FontOffset > 12 {
		a.config.FontOffset = 6
	}
	// Built-in permissions cannot be broadened by editing the state file.
	canonical := map[string]Rule{}
	for _, r := range defaultRules(profile) {
		canonical[r.ID] = r
	}
	for i, r := range a.config.Rules {
		if standard, ok := canonical[r.ID]; ok {
			a.config.Rules[i] = standard
			continue
		}
		if !r.Custom {
			return nil, fmt.Errorf("unknown built-in watch rule")
		}
		if err := validateCustom(r.Path, profile, !r.ReadOnly); err != nil {
			return nil, fmt.Errorf("invalid custom watch rule %q: %w", r.Name, err)
		}
	}
	return a, nil
}

func main() {
	noBrowser := flag.Bool("no-browser", false, "do not open the browser")
	port := flag.Int("port", 8765, "loopback port")
	dataDir := flag.String("directory", "", "directory for monitoring state (must be outside C:)")
	flag.Parse()
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	base := *dataDir
	if base == "" {
		base = filepath.Dir(exe)
	}
	profile := os.Getenv("USERPROFILE")
	if profile == "" {
		log.Fatal("USERPROFILE is missing")
	}
	a, err := newApp(base, profile)
	if err != nil {
		log.Fatal(err)
	}
	a.host = fmt.Sprintf("127.0.0.1:%d", *port)
	listener, err := net.Listen("tcp4", a.host)
	if err != nil {
		client := http.Client{Timeout: time.Second}
		res, e := client.Get("http://" + a.host + "/ping")
		if e == nil {
			defer res.Body.Close()
			if res.Header.Get("X-Storage-Monitor") == "1" {
				if !*noBrowser {
					_ = shellOpen("http://" + a.host)
				}
				return
			}
		}
		log.Fatal(err)
	}
	log.Printf("Storage Monitor: http://%s · state: %s", a.host, a.statePath)
	a.startScan(false)
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-a.stop:
				return
			case <-ticker.C:
				a.mu.Lock()
				interval := a.config.IntervalMinutes
				discoveryHours := a.config.DiscoveryHours
				lastDiscovery := a.lastDiscovery
				last := a.lastScan
				busy := a.busy
				a.mu.Unlock()
				if interval > 0 && !busy && time.Since(last) >= time.Duration(interval)*time.Minute {
					a.startScan(false)
				} else if discoveryHours > 0 && !busy && time.Since(lastDiscovery) >= time.Duration(discoveryHours)*time.Hour {
					a.startScan(true)
				}
			}
		}
	}()
	if !*noBrowser {
		go func() { time.Sleep(250 * time.Millisecond); _ = shellOpen("http://" + a.host) }()
	}
	server := &http.Server{Handler: a.routes(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 16384}
	a.shutdown = func() {
		close(a.stop)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}
	if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
