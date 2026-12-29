# Storage Monitor

A private Windows utility for reviewing the C: cleanup candidates from this audit and tracking what grows afterward. Double-click **StorageMonitor.exe** to open its local dashboard at **http://127.0.0.1:8765**. No installer, account, external service, or runtime dependency is needed.

## What it does

- Watches the audited crash dumps, caches, installers, and review-only locations. Missing locations remain watched in case files appear later.
- Scans the watchlist every 30 minutes and discovers large folders/files across C: daily while the monitor is running. Both schedules can be changed or disabled. The first discovery starts shortly after launch.
- Shows size, file count, change since the previous scan, modified/accessed timestamps, and files with no recorded activity for over a year.
- Provides file search, sorting, pagination, Explorer links, per-file keep exclusions, custom watch folders, local history, and JSON reports.
- **NEW: Deep disk analysis** with drive enumeration (C: through Z:), category classification (Archives, Videos, Images, Applications, Documents, Audio, Data & backups, Code, Other), folder size breakdown, file type summary, old file detection, and duplicate file detection with SHA-256 verification.
- **NEW: CSV export** for analysis results alongside existing JSON reports.
- **NEW: Scan cancellation** support for long-running disk scans.
- **NEW: Auto-update checker** that queries GitHub releases for the latest version.
- Matches the active VS Code Dark 2026 palette. The header's Text size slider and A− / A+ buttons adjust all text from the original size to +12 px, defaulting to +6 px. Reset returns to +6 px. This preference is saved on D: and restored before the first page render.
- Previews the exact selection, requires typing **RECYCLE**, revalidates file identity/size/modification time, skips locked files and junctions, then requests Windows Recycle Bin handling. There is no permanent-delete fallback.
- Keeps Windows update storage, temporary sessions, game saves, and project environments read-only. Custom folders default to read-only. Custom recycling is allowed only for specific folders in the current user's profile; sensitive state/credential folders are excluded.

## Storage and behavior

The executable, configuration, scan history, and reports live on D: beside this source. `data/state.json` stores watch rules, exclusions, previous sizes, and up to 300 history events. Reports are saved to `data/reports`, rather than the browser's Downloads folder. Scan details and discovery results are held in memory and regenerated after restart. The application refuses a state directory on C:.

Scans only inspect metadata. Recycling happens only after an explicit selection and confirmation. Files in the Recycle Bin still occupy space until you empty it in Windows; restore them there if needed. Regenerating caches may require network downloads or slower builds. Close the relevant app before recycling its caches. The monitor does not close applications or elevate permissions. Inaccessible locations are counted and reported.

Dates use Asia/Tehran. File access timestamps include background software activity and do not establish last human use. Sizes are logical sizes; nested discovery folders and hard links overlap and must not be added together. Keep exclusions are tied to paths, so a replacement file at a kept path remains excluded.

Automatic scans run only while the monitor process is running. Closing its browser tab leaves the monitor running; use **Quit monitor** in the sidebar to stop it. Launching the executable again reopens an existing instance. No startup task or service is installed.

The dashboard binds only to `127.0.0.1`. API calls require a per-session token; untrusted Host/Origin requests are rejected. No file data is uploaded.

## Build and test

Requires Windows 10/11 x64 and Go 1.24.4 or newer. From PowerShell:

```powershell
.\build.cmd
```

Build/test caches and temporary files are redirected to `.build` on D:. The project uses only Go's standard library and is independent of the parent Ghost module.

Run `StorageMonitor.exe -no-browser -port 8765` for headless use. `-directory D:\AnotherFolder` chooses another state directory. To test the native recycler, set `STORAGE_MONITOR_NATIVE_TEST=1` before running the build script; that test recycles only its own disposable D: test fixture.

Recycle behavior uses Windows [IFileOperation](https://learn.microsoft.com/en-us/windows/win32/api/shobjidl_core/nn-shobjidl_core-ifileoperation) with [FOFX_RECYCLEONDELETE](https://learn.microsoft.com/en-us/windows/win32/api/shobjidl_core/nf-shobjidl_core-ifileoperation-setoperationflags), error handling, and no elevation or permanent deletion path.

## Auto-update

The application checks GitHub releases for the latest version. The update checker queries `https://api.github.com/repos/Cryosimorgh/Storage-Scout/releases/latest` and displays available updates in the dashboard. To enable automatic updates, click the update notification when available. The application will download the new executable, replace itself, and restart automatically.

Releases are built automatically via GitHub Actions when a version tag (e.g., `v1.0.0`) is pushed or when manually triggered from the `main` branch with a version input.
