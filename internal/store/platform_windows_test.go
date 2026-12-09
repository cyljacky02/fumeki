//go:build windows

package store_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/cyljacky02/fumeki/internal/store"
)

func TestWindowsRejectsDirectoryAccessibleToUsersGroup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wide")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FR;;;BU)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	if db, err := store.Open(context.Background(), dir); err == nil {
		db.Close()
		t.Fatal("store.Open accepted directory readable by BUILTIN\\Users")
	}
}
