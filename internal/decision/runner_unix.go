//go:build darwin || linux

package decision

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

func platformResidualRisks() []string {
	return []string{
		"Codex runs as the MailOps OS user; its read-only sandbox can read files that user can read, including the MailOps data directory",
		"Codex model tools inside the read-only sandbox remain available; any tool event defers the result after the run",
		"processes that Codex detaches into another session are not killed on timeout",
	}
}

func validateCodexExecutable(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", errors.New("Codex CLI executable unavailable")
	}
	if info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		return "", errors.New("Codex CLI executable changes OS identity")
	}
	return path, nil
}

// buildRunEnv passes only what the CLI needs: no tokens, proxies, or app settings.
// Including the executable's non-world-writable directory and /usr/local/bin
// keeps container and npm installs working without leaking the full user PATH.
func buildRunEnv(codexPath, home, tmpRoot, codexHome string) ([]string, error) {
	var pathDirs []string
	addSafeDir := func(dir string) {
		if dir == "" || !filepath.IsAbs(dir) || slices.Contains(pathDirs, dir) {
			return
		}
		if info, err := os.Stat(dir); err == nil && info.IsDir() && info.Mode().Perm()&0002 == 0 {
			pathDirs = append(pathDirs, dir)
		}
	}
	addSafeDir(filepath.Dir(codexPath))
	if resolved, err := filepath.EvalSymlinks(codexPath); err == nil {
		addSafeDir(filepath.Dir(resolved))
	}
	for _, sysDir := range []string{"/usr/local/bin", "/usr/bin", "/bin"} {
		if !slices.Contains(pathDirs, sysDir) {
			pathDirs = append(pathDirs, sysDir)
		}
	}
	env := []string{
		"PATH=" + strings.Join(pathDirs, ":"),
		"LANG=C",
		"HOME=" + home,
		"TMPDIR=" + tmpRoot,
	}
	if codexHome != "" {
		env = append(env, "CODEX_HOME="+codexHome)
	}
	return env, nil
}

// runSupervisedProcess starts the CLI in its own session and process group, so
// a timeout or cancellation kills the CLI and every descendant that stays in
// that group, and the operator's terminal signals never reach it.
func runSupervisedProcess(ctx context.Context, path string, args []string, dir string, env []string, input []byte) processResult {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = 400 * time.Millisecond
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	var stdout, stderr boundedOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.Stdin = bytes.NewReader(input)
	if err := cmd.Start(); err != nil {
		return processResult{err: err}
	}
	err := cmd.Wait()
	// Also stop descendants that held output open after their parent exited.
	if errors.Is(err, exec.ErrWaitDelay) {
		_ = cmd.Cancel()
	}
	if err == nil && (stdout.truncated || stderr.truncated) {
		err = errors.New("output limit exceeded")
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return processResult{stdout: stdout.Bytes(), stderr: stderr.Bytes(), err: err, started: true,
		timedOut: errors.Is(ctx.Err(), context.DeadlineExceeded), truncated: stdout.truncated || stderr.truncated}
}

func removeAllWithRetry(path string) error {
	return os.RemoveAll(path)
}
