//go:build linux

package store

import (
	"errors"

	"golang.org/x/sys/unix"
)

const (
	linuxNFSSuperMagic  = 0x6969
	linuxCIFSSuperMagic = 0xFF534D42
	linuxSMBSuperMagic  = 0x517B
	linuxSMB2SuperMagic = 0xFE534D42
	linuxNCPSuperMagic  = 0x564C
)

func verifyLocalFilesystem(path string) error {
	var fs unix.Statfs_t
	if err := unix.Statfs(path, &fs); err != nil {
		return err
	}
	switch uint64(uint32(fs.Type)) {
	case linuxNFSSuperMagic, linuxCIFSSuperMagic, linuxSMBSuperMagic, linuxSMB2SuperMagic, linuxNCPSuperMagic:
		return errors.New("MailOps data directory must be on a local filesystem (network filesystems break SQLite WAL and single-instance locking)")
	}
	return nil
}
