//go:build windows

package decision

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsRejectsBatchShims(t *testing.T) {
	dir := t.TempDir()
	cmdShim := filepath.Join(dir, "codex.cmd")
	if err := os.WriteFile(cmdShim, []byte("@echo off\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveCodex(cmdShim); err == nil || !strings.Contains(err.Error(), "codex.exe") {
		t.Fatalf("resolveCodex(codex.cmd) = %v, want rejection mentioning codex.exe", err)
	}
}
