//go:build darwin || linux

package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"golang.org/x/sys/unix"
)

func acquireInstanceLock(path string) (io.Closer, error) {
	lock, err := openPrivateFile(path)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = lock.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("lock data directory: %w", err)
	}
	return lock, nil
}

func ensurePrivateDir(full string) error {
	created := false
	if _, err := os.Lstat(full); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(full, 0700); err != nil {
			return err
		}
		// Enforce 0700 on a newly created leaf even if process umask was unusual.
		if err := os.Chmod(full, 0700); err != nil {
			return err
		}
		created = true
	} else if err != nil {
		return err
	}
	info, err := os.Lstat(full)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("data directory must be a private directory, not a symlink or file")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("cannot inspect data directory ownership")
	}
	euid := os.Geteuid()
	if int(stat.Uid) != euid {
		return fmt.Errorf("data directory %s is owned by UID %d (current EUID %d); provision volume ownership for UID %d or use an uncreated subdirectory such as %s",
			full, stat.Uid, euid, euid, filepath.Join(full, "data"))
	}
	if info.Mode().Perm() != 0700 {
		if created {
			return fmt.Errorf("newly created data directory %s has mode %04o instead of 0700", full, info.Mode().Perm())
		}
		return fmt.Errorf("data directory %s has mode %04o; MailOps requires mode 0700 (run chmod 0700 %s or point -data-dir to a new subdirectory such as %s)",
			full, info.Mode().Perm(), full, filepath.Join(full, "data"))
	}
	return nil
}

func openPrivateFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	if err := verifyPrivateUnixHandle(f, path); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func verifyPrivateUnixHandle(f *os.File, path string) error {
	var stat unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0777 != 0600 || stat.Nlink != 1 || int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("%s must be a private (0600), singly-linked regular file owned by the current OS user", filepath.Base(path))
	}
	return nil
}

func readPrivateFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := verifyPrivateUnixHandle(f, path); err != nil {
		return nil, err
	}
	return readBounded(f, maxBytes)
}

func writePrivateFileAtomic(dir, base string, data []byte) error {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	tmpPath := filepath.Join(dir, "."+base+".tmp-"+hex.EncodeToString(suffix[:]))
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, filepath.Join(dir, base)); err != nil {
		return err
	}
	cleanup = false
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func readExternalSecretFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &stat); err != nil {
		return nil, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, fmt.Errorf("secret file %s must be a regular file", filepath.Base(path))
	}
	perm := stat.Mode & 0777
	if perm&0007 != 0 {
		return nil, fmt.Errorf("secret file %s has world permissions (%04o); set mode 0400, 0440, or 0600", filepath.Base(path), perm)
	}
	if perm&0020 != 0 {
		return nil, fmt.Errorf("secret file %s is group-writable (%04o); set mode 0400, 0440, or 0600", filepath.Base(path), perm)
	}
	euid := os.Geteuid()
	if int(stat.Uid) != euid {
		if int(stat.Uid) != 0 {
			return nil, fmt.Errorf("secret file %s is owned by UID %d, expected UID %d or root", filepath.Base(path), stat.Uid, euid)
		}
		if perm&0040 == 0 {
			return nil, fmt.Errorf("secret file %s is owned by root without group read access", filepath.Base(path))
		}
		gid := int(stat.Gid)
		groups, _ := os.Getgroups()
		inGroup := gid == os.Getegid() || slices.Contains(groups, gid)
		if !inGroup || (gid == 0 && os.Getegid() != 0) {
			return nil, fmt.Errorf("secret file %s group (%d) does not match the current process group", filepath.Base(path), gid)
		}
	}
	return readBounded(f, maxBytes)
}

func writeNewPrivateFile(path string, data []byte) error {
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	return f.Close()
}
