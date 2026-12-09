//go:build windows

package decision

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func platformResidualRisks() []string {
	return []string{
		"Codex runs as the MailOps OS user; its read-only sandbox can read files and DPAPI-protected data that user can read, including the MailOps data directory",
		"Codex model tools inside the read-only sandbox remain available; any tool event defers the result after the run",
		"processes inside the Codex Windows Job Object are terminated on timeout or MailOps exit, though indirect OS-brokered launches outside the job would not be tracked",
	}
}

func validateCodexExecutable(path string) (string, error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".cmd", ".bat", ".ps1", ".vbs", ".js":
		return "", fmt.Errorf("Codex CLI path %s is a script/batch shim; configure -codex-path with the native codex.exe binary", filepath.Base(path))
	case ".exe":
	default:
		return "", errors.New("Codex CLI on Windows requires an absolute path to a native .exe binary")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("Codex CLI executable unavailable")
	}
	return path, nil
}

func buildRunEnv(codexPath, home, tmpRoot, codexHome string) ([]string, error) {
	systemRoot := os.Getenv("SystemRoot")
	if systemRoot == "" {
		systemRoot = os.Getenv("WINDIR")
	}
	if systemRoot == "" || !filepath.IsAbs(systemRoot) {
		return nil, errors.New("Windows SystemRoot environment variable is unavailable")
	}
	pathVal := strings.Join([]string{
		filepath.Dir(codexPath),
		filepath.Join(systemRoot, "System32"),
		systemRoot,
	}, ";")
	env := []string{
		"SystemRoot=" + systemRoot,
		"WINDIR=" + systemRoot,
		"PATH=" + pathVal,
		"USERPROFILE=" + home,
		"HOME=" + home,
		"TEMP=" + tmpRoot,
		"TMP=" + tmpRoot,
	}
	if drive := os.Getenv("SystemDrive"); drive != "" {
		env = append(env, "SystemDrive="+drive)
	}
	if appData := os.Getenv("APPDATA"); appData != "" {
		env = append(env, "APPDATA="+appData)
	}
	if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
		env = append(env, "LOCALAPPDATA="+localAppData)
	}
	if codexHome != "" {
		env = append(env, "CODEX_HOME="+codexHome)
	}
	return env, nil
}

// runSupervisedProcess creates a Windows Job Object with
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE (and no breakaway), starts the CLI
// suspended, opens its process handle via windows.OpenProcess (PID cannot
// recycle while suspended and cmd.Process holds its primary handle), attaches
// it to the Job Object, and resumes its primary thread. On timeout,
// cancellation, or exit, the entire process tree is terminated.
func runSupervisedProcess(ctx context.Context, path string, args []string, dir string, env []string, input []byte) processResult {
	job, err := createKillOnCloseJob()
	if err != nil {
		return processResult{err: err}
	}
	var mu sync.Mutex
	jobClosed := false
	closeJob := func() {
		mu.Lock()
		defer mu.Unlock()
		if !jobClosed {
			jobClosed = true
			_ = windows.CloseHandle(job)
		}
	}
	defer closeJob()

	ready := make(chan struct{})
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED,
		HideWindow:    true,
	}
	cmd.WaitDelay = 400 * time.Millisecond
	cmd.Cancel = func() error {
		<-ready
		mu.Lock()
		defer mu.Unlock()
		if jobClosed {
			return os.ErrProcessDone
		}
		if err := windows.TerminateJobObject(job, 1); err != nil {
			if cmd.Process != nil {
				return cmd.Process.Kill()
			}
			return err
		}
		return nil
	}
	var stdout, stderr boundedOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.Stdin = bytes.NewReader(input)
	if err := cmd.Start(); err != nil {
		close(ready)
		return processResult{err: err}
	}

	// The process is suspended and cmd.Process still holds its primary handle,
	// so its PID cannot exit or be recycled before AssignProcessToJobObject runs.
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = cmd.Process.Kill()
		close(ready)
		_ = cmd.Wait()
		return processResult{err: fmt.Errorf("open Codex process handle for Job Object: %w", err)}
	}
	assignErr := windows.AssignProcessToJobObject(job, proc)
	_ = windows.CloseHandle(proc)
	if assignErr != nil {
		_ = cmd.Process.Kill()
		close(ready)
		_ = cmd.Wait()
		return processResult{err: fmt.Errorf("assign Codex process to Windows Job Object: %w", assignErr)}
	}
	if err := resumeProcessThreads(uint32(cmd.Process.Pid)); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		close(ready)
		_ = cmd.Wait()
		return processResult{err: fmt.Errorf("resume Codex process thread: %w", err)}
	}
	close(ready)

	err = cmd.Wait()
	if errors.Is(err, exec.ErrWaitDelay) {
		_ = cmd.Cancel()
	}
	closeJob()
	if err == nil && (stdout.truncated || stderr.truncated) {
		err = errors.New("output limit exceeded")
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return processResult{stdout: stdout.Bytes(), stderr: stderr.Bytes(), err: err, started: true,
		timedOut: errors.Is(ctx.Err(), context.DeadlineExceeded), truncated: stdout.truncated || stderr.truncated}
}

func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("create Windows Job Object: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("configure Windows Job Object: %w", err)
	}
	return job, nil
}

func resumeProcessThreads(pid uint32) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)
	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Thread32First(snap, &entry); err != nil {
		return err
	}
	resumed := 0
	for {
		if entry.OwnerProcessID == pid {
			th, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
			if err != nil {
				return err
			}
			_, rErr := windows.ResumeThread(th)
			_ = windows.CloseHandle(th)
			if rErr != nil {
				return rErr
			}
			resumed++
		}
		if err := windows.Thread32Next(snap, &entry); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return err
		}
	}
	if resumed == 0 {
		return errors.New("no primary thread found to resume")
	}
	return nil
}

func removeAllWithRetry(path string) error {
	var err error
	for range 5 {
		err = os.RemoveAll(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return err
		}
		time.Sleep(40 * time.Millisecond)
	}
	return err
}
