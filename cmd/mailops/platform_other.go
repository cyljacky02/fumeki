//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func defaultDataDir() (string, error) {
	if runtime.GOOS == "darwin" {
		home, err := os.UserHomeDir()
		return filepath.Join(home, "Library", "Application Support", "MailOps"), err
	}
	base, err := os.UserConfigDir()
	return filepath.Join(base, "MailOps"), err
}

func discoverCodexPath() string {
	p, _ := exec.LookPath("codex")
	return p
}

func probePlatformLoginKeyFile() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	if credDir := os.Getenv("CREDENTIALS_DIRECTORY"); credDir != "" {
		candidate := filepath.Join(credDir, "mailops_login_key")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if _, err := os.Stat("/run/secrets/mailops_login_key"); err == nil {
		return "/run/secrets/mailops_login_key"
	}
	return ""
}
