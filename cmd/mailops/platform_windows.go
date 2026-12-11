//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func defaultDataDir() (string, error) {
	if local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0); err == nil && local != "" {
		return filepath.Join(local, "MailOps"), nil
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		return filepath.Join(local, "MailOps"), nil
	}
	base, err := os.UserCacheDir()
	return filepath.Join(base, "MailOps"), err
}

func discoverCodexPath() string {
	if p, err := exec.LookPath("codex.exe"); err == nil {
		return p
	}
	if p, err := exec.LookPath("codex"); err == nil {
		return p
	}
	return ""
}

func probePlatformLoginKeyFile() string { return "" }
