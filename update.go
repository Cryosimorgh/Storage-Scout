package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	repoOwner = "Cryosimorgh"
	repoName  = "Storage-Scout"
	appName   = "StorageMonitor"
)

type VersionInfo struct {
	Version     string `json:"version"`
	PublishedAt string `json:"published_at"`
	DownloadURL string `json:"download_url"`
	FileSize    int64  `json:"file_size"`
}

type UpdateState struct {
	LastCheck    time.Time `json:"lastCheck"`
	LatestVersion string   `json:"latestVersion"`
	UpdateAvailable bool   `json:"updateAvailable"`
}

func getCurrentVersion() string {
	// Try to read version from embedded file or exe metadata
	// For now, use a simple version constant
	return "1.0.0"
}

func checkForUpdates() (*VersionInfo, error) {
	url := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/latest", repoOwner, repoName)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	}
	var release struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
			Size               int64  `json:"size"`
		} `json:"assets"`
		PublishedAt string `json:"published_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return nil, err
	}
	// Find the Windows executable
	for _, asset := range release.Assets {
		if strings.Contains(strings.ToLower(asset.Name), ".exe") && strings.Contains(strings.ToLower(asset.Name), "windows") {
			return &VersionInfo{
				Version:     strings.TrimPrefix(release.TagName, "v"),
				PublishedAt: release.PublishedAt,
				DownloadURL: asset.BrowserDownloadURL,
				FileSize:    asset.Size,
			}, nil
		}
	}
	return nil, fmt.Errorf("no Windows executable found in latest release")
}

func performUpdate(info *VersionInfo) error {
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	// Create temp file for download
	tempPath := filepath.Join(os.TempDir(), appName+"-update-"+info.Version+".exe")
	
	// Download the update
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(info.DownloadURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	
	out, err := os.Create(tempPath)
	if err != nil {
		return err
	}
	defer out.Close()
	
	_, err = io.Copy(out, resp.Body)
	if err != nil {
		os.Remove(tempPath)
		return err
	}
	out.Close()
	
	// Make the file executable
	if err := os.Chmod(tempPath, 0755); err != nil {
		os.Remove(tempPath)
		return err
	}
	
	// Create a batch script to replace the executable and restart
	batchPath := filepath.Join(os.TempDir(), "storage-monitor-update.bat")
	batchContent := fmt.Sprintf(`@echo off
timeout /t 2 /nobreak >nul
move /y "%s" "%s"
start "" "%s"
del "%%~f0"
`, tempPath, exePath, exePath)
	
	if err := os.WriteFile(batchPath, []byte(batchContent), 0755); err != nil {
		os.Remove(tempPath)
		return err
	}
	
	// Run the batch script and exit
	cmd := exec.Command("cmd.exe", "/c", batchPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

func (a *App) checkVersionHandler(w http.ResponseWriter, r *http.Request) {
	info, err := checkForUpdates()
	if err != nil {
		jsonReply(w, 200, map[string]any{
			"currentVersion": getCurrentVersion(),
			"updateAvailable": false,
			"error": err.Error(),
		})
		return
	}
	
	current := getCurrentVersion()
	updateAvailable := info.Version != current
	
	jsonReply(w, 200, map[string]any{
		"currentVersion": current,
		"latestVersion": info.Version,
		"publishedAt": info.PublishedAt,
		"updateAvailable": updateAvailable,
		"downloadURL": info.DownloadURL,
		"fileSize": info.FileSize,
	})
}

func (a *App) updateHandler(w http.ResponseWriter, r *http.Request) {
	info, err := checkForUpdates()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	
	if err := performUpdate(info); err != nil {
		fail(w, 500, err.Error())
		return
	}
	
	jsonReply(w, 200, map[string]any{
		"message": "Update started. The application will restart automatically.",
		"version": info.Version,
	})
	
	// Give the response time to send, then exit
	go func() {
		time.Sleep(500 * time.Millisecond)
		os.Exit(0)
	}()
}