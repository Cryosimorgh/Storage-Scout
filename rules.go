package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func defaultRules(profile string) []Rule {
	local, roaming := filepath.Join(profile, "AppData", "Local"), filepath.Join(profile, "AppData", "Roaming")
	var rules []Rule
	add := func(name, path, pattern, kind, note string, age int, readOnly bool) {
		rules = append(rules, Rule{ID: identifier(path), Name: name, Path: path, Pattern: pattern, Kind: kind, Note: note, MinAgeDays: age, ReadOnly: readOnly})
	}
	add("Intel installer crash dumps", `C:\ProgramData\Intel\GFXInstaller\Installer`, "*.dmp", "diagnostics", "Installer memory dumps. Keep only if troubleshooting a graphics installation.", 1, false)
	add("Application crash dumps", filepath.Join(local, "CrashDumps"), "*.dmp", "diagnostics", "Crash reports, including games and desktop applications. New reports wait 24 hours.", 1, false)
	add("VS Code crash reports", filepath.Join(roaming, "Code", "Crashpad", "reports"), "*.dmp", "diagnostics", "Diagnostic reports, separate from your code, settings, and extensions.", 1, false)
	add("Unity package cache", filepath.Join(local, "Unity", "cache"), "*", "cache", "Downloaded and extracted Unity packages. Close Unity first; packages may download again.", 0, false)
	add("VS Code extension downloads", filepath.Join(roaming, "Code", "CachedExtensionVSIXs"), "*", "cache", "Cached installers, separate from installed extensions. Files must be over 24 hours old.", 1, false)
	add("Poetry download cache", filepath.Join(local, "pypoetry", "Cache", "cache"), "*", "cache", "Downloaded package metadata and archives. Project virtual environments are excluded.", 0, false)
	add("Poetry package artifacts", filepath.Join(local, "pypoetry", "Cache", "artifacts"), "*", "cache", "Package archives. Poetry may download them again on a future installation.", 0, false)
	add("Go build cache", filepath.Join(local, "go-build"), "*", "cache", "Compiled build cache. Close running builds; subsequent builds may take longer.", 0, false)
	add("pip download cache", filepath.Join(local, "pip", "Cache"), "*", "cache", "Downloaded Python packages and wheels, separate from installed environments.", 0, false)
	add("GitHub Desktop update packages", filepath.Join(local, "GitHubDesktop", "packages"), "*.nupkg", "installer", "Only downloaded update archives older than 30 days. Application versions are excluded.", 30, false)
	add("Discord update packages", filepath.Join(local, "Discord", "packages"), "*.nupkg", "installer", "Downloaded update archives older than 30 days. Close Discord before recycling.", 30, false)
	for _, v := range []struct{ name, folder string }{{"Obsidian", "obsidian-updater"}, {"Arduino IDE", "arduino-ide-updater"}, {"EZPing", "ezping-updater"}} {
		add(v.name+" downloaded installer", filepath.Join(local, v.folder, "installer.exe"), "*", "installer", "Only this installer file, older than 30 days. Pending update folders are excluded.", 30, false)
	}
	add("Enshrouded shader cache", filepath.Join(local, "enshrouded", "caches"), "*", "cache", "Rebuildable graphics cache. Close the game first; shaders may compile again.", 1, false)
	add("Intel intermediate telemetry", filepath.Join(local, "Intel", "SUR", "QUEENCREEK", "intermediate_data"), "*", "review", "Old Intel support/telemetry data. Inspect in Explorer before deciding.", 0, true)
	add("Windows update downloads", `C:\Windows\SoftwareDistribution\Download`, "*", "system", "Windows-managed update files. Use Windows Storage cleanup; recycling here is disabled.", 0, true)
	add("Windows setup staging", `C:\$WINDOWS.~BT`, "*", "system", "Windows-managed setup files. Use Windows Storage cleanup; recycling here is disabled.", 0, true)
	add("Baldur's Gate 3 data", filepath.Join(local, "Larian Studios"), "*", "review", "Contains player profiles and game saves. Do not clear this folder as a cache.", 0, true)
	add("Poetry project environments", filepath.Join(local, "pypoetry", "Cache", "virtualenvs"), "*", "review", "Installed project environments. Review which projects still use them.", 0, true)
	add("Codeium data", filepath.Join(roaming, ".codeium"), "*", "review", "Contains indexing data and language server files. Inspect before removing.", 0, true)
	add("MetaTrader data", filepath.Join(roaming, "MetaQuotes"), "*", "review", "May contain trading profiles, history, settings, and custom scripts.", 0, true)
	add("Temporary files", filepath.Join(local, "Temp"), "*", "review", "May include active sessions and recovery files. Review in Explorer or Windows Storage.", 0, true)
	add("Go module downloads", filepath.Join(profile, "go", "pkg", "mod"), "*", "review", "Downloaded modules and version-control cache. Review or use Go's own cache management.", 0, true)
	return rules
}

// Reject links at every existing ancestor, including junctions and mount points.
func validatePath(path string) error {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) || strings.Contains(path, "\x00") {
		return fmt.Errorf("a local absolute path is required")
	}
	if strings.Contains(strings.TrimPrefix(path, filepath.VolumeName(path)), ":") {
		return fmt.Errorf("alternate data streams are not allowed")
	}
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err == nil && isReparse(info) {
			return fmt.Errorf("links and junctions are excluded: %s", p)
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	return nil
}

func validateCustom(path, profile string, allowRecycle bool) error {
	if err := validatePath(path); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("choose a folder")
	}
	if !allowRecycle {
		return nil
	}
	// Custom deletion is limited to a specific folder in this user's profile.
	if !within(path, profile) {
		return fmt.Errorf("custom recycling is limited to folders inside your user profile")
	}
	for _, p := range []string{profile, filepath.Join(profile, "AppData"), filepath.Join(profile, "AppData", "Local"), filepath.Join(profile, "AppData", "Roaming"), filepath.Join(profile, "AppData", "LocalLow")} {
		if strings.EqualFold(filepath.Clean(path), filepath.Clean(p)) {
			return fmt.Errorf("choose a specific subfolder, not an entire profile or AppData root")
		}
	}
	for _, p := range []string{filepath.Join(profile, ".ssh"), filepath.Join(profile, ".codex"), filepath.Join(profile, ".vscode"), filepath.Join(profile, "AppData", "Roaming", "Microsoft", "Protect"), filepath.Join(profile, "AppData", "Local", "Microsoft", "Credentials")} {
		if within(path, p) || within(p, path) {
			return fmt.Errorf("this folder contains credentials or application state and can only be watched read-only")
		}
	}
	return nil
}
