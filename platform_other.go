//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

func isReparse(info os.FileInfo) bool {
	return info.Mode()&os.ModeSymlink != 0
}

func isReparseInfo(info os.FileInfo) bool {
	return info.Mode()&os.ModeSymlink != 0
}

func lastAccess(info os.FileInfo) interface{} {
	return info.ModTime()
}

func diskSpace() (uint64, uint64, error) {
	return diskSpaceFor("/")
}

func diskSpaceFor(path string) (uint64, uint64, error) {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return 0, 0, fmt.Errorf("cannot read disk space")
	}
	return st.Bavail * uint64(st.Bsize), st.Blocks * uint64(st.Bsize), nil
}

func shellOpen(target string) error {
	return exec.Command("xdg-open", target).Start()
}

func revealInExplorer(path string) error {
	return exec.Command("xdg-open", filepath.Dir(path)).Start()
}

func checkNotInUse(path string) error {
	return nil
}

func recycleFiles(paths []string) error {
	return fmt.Errorf("recycling not supported on this platform")
}