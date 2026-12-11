//go:build windows

package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type windowsLockHandle struct {
	file *os.File
}

func (l *windowsLockHandle) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	var ov windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(l.file.Fd()), 0, 1, 0, &ov)
	return l.file.Close()
}

type windowsIdentity struct {
	user     *windows.SID
	system   *windows.SID
	admins   *windows.SID
	elevated bool
}

func currentWindowsIdentity() (windowsIdentity, error) {
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return windowsIdentity{}, fmt.Errorf("query current Windows user SID: %w", err)
	}
	sy, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return windowsIdentity{}, err
	}
	ba, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return windowsIdentity{}, err
	}
	return windowsIdentity{user: user.User.Sid, system: sy, admins: ba, elevated: tok.IsElevated()}, nil
}

func acquireInstanceLock(path string) (io.Closer, error) {
	f, err := openPrivateFile(path)
	if err != nil {
		return nil, err
	}
	var ov windows.Overlapped
	err = windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &ov,
	)
	if err != nil {
		_ = f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("lock data directory: %w", err)
	}
	return &windowsLockHandle{file: f}, nil
}

func privateSecurityDescriptor(userSID *windows.SID, inherit bool) (*windows.SECURITY_DESCRIPTOR, error) {
	flags := ""
	if inherit {
		flags = "OICI"
	}
	sddl := fmt.Sprintf("O:%sD:P(A;%s;FA;;;%s)(A;%s;FA;;;SY)(A;%s;FA;;;BA)", userSID.String(), flags, userSID.String(), flags, flags)
	return windows.SecurityDescriptorFromString(sddl)
}

func privateSecurityAttributes(userSID *windows.SID, inherit bool) (*windows.SecurityAttributes, error) {
	sd, err := privateSecurityDescriptor(userSID, inherit)
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}, nil
}

// applyOwnerAndPrivateDACL enforces Owner=CurrentUser (preventing UAC elevated
// setup from leaving BUILTIN\Administrators-owned files unreadable by a later
// non-elevated serve) and a protected DACL restricted to {User, SYSTEM, Admins}.
func applyOwnerAndPrivateDACL(path string, userSID *windows.SID, inherit bool) error {
	sd, err := privateSecurityDescriptor(userSID, inherit)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	secInfo := windows.SECURITY_INFORMATION(windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, secInfo, userSID, nil, dacl, nil); err != nil {
		// Fall back to DACL-only if non-elevated owner rewrite is disallowed when already owned by user.
		if daclErr := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); daclErr != nil {
			return err
		}
	}
	return nil
}

func ensurePrivateDir(full string) error {
	id, err := currentWindowsIdentity()
	if err != nil {
		return err
	}
	if _, err := os.Lstat(full); errors.Is(err, os.ErrNotExist) {
		if err := createPrivateDirAll(full, id.user); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	h, err := openWindowsHandle(full, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)

	if err := verifyHandleVolumeAndType(h, full, true); err != nil {
		return err
	}
	if err := verifyHandleSecurity(h, full, id, false); err != nil {
		return err
	}
	markNotContentIndexed(full)
	return nil
}

func createPrivateDirAll(full string, userSID *windows.SID) error {
	parent := filepath.Dir(full)
	if parent != full {
		if _, err := os.Stat(parent); errors.Is(err, os.ErrNotExist) {
			if err := os.MkdirAll(parent, 0700); err != nil {
				return err
			}
		}
	}
	sa, err := privateSecurityAttributes(userSID, true)
	if err != nil {
		return err
	}
	p16, err := windows.UTF16PtrFromString(full)
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(p16, sa); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	if err := applyOwnerAndPrivateDACL(full, userSID, true); err != nil {
		return err
	}
	markNotContentIndexed(full)
	return nil
}

func openPrivateFile(path string) (*os.File, error) {
	id, err := currentWindowsIdentity()
	if err != nil {
		return nil, err
	}
	sa, err := privateSecurityAttributes(id.user, false)
	if err != nil {
		return nil, err
	}
	created := false
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		created = true
	}
	h, err := openWindowsHandle(
		path,
		windows.GENERIC_READ|windows.GENERIC_WRITE|windows.READ_CONTROL,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		sa,
	)
	if err != nil {
		return nil, err
	}
	if created && id.elevated {
		_ = applyOwnerAndPrivateDACL(path, id.user, false)
	}
	if err := verifyHandleVolumeAndType(h, path, false); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	if err := verifyHandleSecurity(h, path, id, false); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func readPrivateFile(path string, maxBytes int64) ([]byte, error) {
	return readValidatedWindowsFile(path, maxBytes, false)
}

func readExternalSecretFile(path string, maxBytes int64) ([]byte, error) {
	return readValidatedWindowsFile(path, maxBytes, true)
}

func readValidatedWindowsFile(path string, maxBytes int64, allowAdminOrSystemOwner bool) ([]byte, error) {
	id, err := currentWindowsIdentity()
	if err != nil {
		return nil, err
	}
	h, err := openWindowsHandle(
		path,
		windows.GENERIC_READ|windows.READ_CONTROL,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT,
		nil,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	if err := verifyHandleVolumeAndType(h, path, false); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	if err := verifyHandleSecurity(h, path, id, allowAdminOrSystemOwner); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	return readBounded(f, maxBytes)
}

func writePrivateFileAtomic(dir, base string, data []byte) error {
	id, err := currentWindowsIdentity()
	if err != nil {
		return err
	}
	sa, err := privateSecurityAttributes(id.user, false)
	if err != nil {
		return err
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	tmpPath := filepath.Join(dir, "."+base+".tmp-"+hex.EncodeToString(suffix[:]))
	h, err := openWindowsHandle(
		tmpPath,
		windows.GENERIC_WRITE,
		windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		sa,
	)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), tmpPath)
	cleanup := true
	defer func() {
		if cleanup {
			_ = retrySharingViolation(func() error {
				err := os.Remove(tmpPath)
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			})
		}
	}()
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
	if id.elevated {
		_ = applyOwnerAndPrivateDACL(tmpPath, id.user, false)
	}
	target := filepath.Join(dir, base)
	if err := retrySharingViolation(func() error { return os.Rename(tmpPath, target) }); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func writeNewPrivateFile(path string, data []byte) error {
	id, err := currentWindowsIdentity()
	if err != nil {
		return err
	}
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	sa, err := privateSecurityAttributes(id.user, false)
	if err != nil {
		return err
	}
	h, err := openWindowsHandle(
		path,
		windows.GENERIC_WRITE,
		windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		sa,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_EXISTS) {
			return os.ErrExist
		}
		return err
	}
	f := os.NewFile(uintptr(h), path)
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
	if err := f.Close(); err != nil {
		return err
	}
	if id.elevated {
		_ = applyOwnerAndPrivateDACL(path, id.user, false)
	}
	return nil
}

func openWindowsHandle(path string, access, disposition, flags uint32, sa *windows.SecurityAttributes) (windows.Handle, error) {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	// Allow shared read/write/delete so Defender scans do not masquerade as instance locks.
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	return windows.CreateFile(p16, access, share, sa, disposition, flags, 0)
}

func verifyLocalFilesystem(path string) error {
	vol := filepath.VolumeName(path)
	if vol == "" || strings.HasPrefix(vol, `\\`) {
		return errors.New("MailOps data directory must be on a local filesystem")
	}
	root, err := windows.UTF16PtrFromString(vol + `\`)
	if err != nil {
		return err
	}
	if windows.GetDriveType(root) == windows.DRIVE_REMOTE {
		return errors.New("MailOps data directory must be on a local filesystem (network drives are unsupported)")
	}
	return nil
}

func verifyHandleVolumeAndType(h windows.Handle, path string, wantDir bool) error {
	var fsFlags uint32
	if err := windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, &fsFlags, nil, 0); err != nil {
		return fmt.Errorf("inspect volume for %s: %w", filepath.Base(path), err)
	}
	if fsFlags&windows.FILE_PERSISTENT_ACLS == 0 {
		return errors.New("MailOps data directory requires an NTFS volume with persistent ACLs (FAT32/exFAT is unsupported)")
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return fmt.Errorf("inspect %s: %w", filepath.Base(path), err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("%s must not be a symlink, junction, or cloud placeholder reparse point", filepath.Base(path))
	}
	isDir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	if wantDir && !isDir {
		return fmt.Errorf("%s must be a directory", filepath.Base(path))
	}
	if !wantDir && (isDir || info.NumberOfLinks != 1) {
		return fmt.Errorf("%s must be a private, singly-linked regular file", filepath.Base(path))
	}
	return nil
}

func verifyHandleSecurity(h windows.Handle, path string, id windowsIdentity, allowAdminOrSystemOwner bool) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("inspect Windows security descriptor for %s: %w", filepath.Base(path), err)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return fmt.Errorf("cannot verify Windows owner for %s", filepath.Base(path))
	}
	ownerOK := owner.Equals(id.user) ||
		(id.elevated && owner.Equals(id.admins)) ||
		(allowAdminOrSystemOwner && (owner.Equals(id.admins) || owner.Equals(id.system)))
	if !ownerOK {
		return fmt.Errorf("%s is owned by %s instead of the current Windows user %s", filepath.Base(path), owner.String(), id.user.String())
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PRESENT == 0 {
		return fmt.Errorf("%s lacks a Windows DACL", filepath.Base(path))
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount == 0 {
		return fmt.Errorf("%s has an empty or unrestricted Windows DACL", filepath.Base(path))
	}
	userAllowed := false
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return fmt.Errorf("inspect DACL ACE %d for %s: %w", i, filepath.Base(path), err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return fmt.Errorf("%s contains unsupported Windows ACE type %d", filepath.Base(path), ace.Header.AceType)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.IsValid() {
			return fmt.Errorf("%s contains invalid Windows SID in DACL", filepath.Base(path))
		}
		switch {
		case sid.Equals(id.user):
			if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0 && ace.Mask != 0 {
				userAllowed = true
			}
		case sid.Equals(id.system), sid.Equals(id.admins):
		default:
			return fmt.Errorf("%s grants Windows ACL access to non-owner principal %s; restrict ACLs to the current user, SYSTEM, and Administrators", filepath.Base(path), sid.String())
		}
	}
	if !userAllowed && !id.elevated {
		return fmt.Errorf("%s does not grant access to the current Windows user", filepath.Base(path))
	}
	return nil
}

func markNotContentIndexed(path string) {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	attrs, err := windows.GetFileAttributes(p16)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED != 0 {
		return
	}
	_ = windows.SetFileAttributes(p16, attrs|windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED)
}

func retrySharingViolation(fn func() error) error {
	var err error
	for range 5 {
		err = fn()
		if err == nil || (!errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED)) {
			return err
		}
		time.Sleep(40 * time.Millisecond)
	}
	return err
}
