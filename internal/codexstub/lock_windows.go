//go:build windows

package codexstub

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"golang.org/x/sys/windows"
)

type winLock struct{ f *os.File }

func (w *winLock) Close() error {
	var ov windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(w.f.Fd()), 0, 1, 0, &ov)
	return w.f.Close()
}

func TryLock(path string) (io.Closer, bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, false, err
	}
	var ov windows.Overlapped
	err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ov)
	if err != nil {
		_ = f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &winLock{f: f}, true, nil
}

func spawnLockChild(exe, lockPath string) error {
	cmd := exec.Command(exe, "__descendant_lock", lockPath)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		return err
	}
	fmt.Print(line)
	return cmd.Wait()
}
