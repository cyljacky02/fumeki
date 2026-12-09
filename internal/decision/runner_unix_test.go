//go:build darwin || linux

package decision

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cyljacky02/fumeki/internal/codexstub"
)

// The CLI runs in its own session and process group on Unix, so a timeout kills
// every descendant that stays in the group and terminal signals never reach it.
func TestRunnerStartsInItsOwnSession(t *testing.T) {
	env := testEnvironment(t, codexstub.Scenario{})
	pidFile, release := filepath.Join(env.root, "pid"), filepath.Join(env.root, "release")
	codexstub.Update(t, env.config.CodexPath, codexstub.Scenario{
		WritePIDFile: pidFile,
		WaitForFile:  release,
	})
	session := make(chan error, 1)
	go func() {
		defer os.WriteFile(release, nil, 0600)
		for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			data, err := os.ReadFile(pidFile)
			if err != nil || len(data) == 0 {
				continue
			}
			var pid int
			if _, err := fmt.Sscan(string(data), &pid); err != nil {
				session <- err
				return
			}
			sid, err := unix.Getsid(pid)
			if err == nil && sid != pid {
				err = fmt.Errorf("runner pid %d is in session %d, not its own", pid, sid)
			}
			session <- err
			return
		}
		session <- errors.New("stub never reported its pid")
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r := env.invoke(ctx, nil, "--version")
	if err := <-session; err != nil {
		t.Fatal(err)
	}
	if r.err != nil || !r.started {
		t.Fatalf("invoke = %+v", r)
	}
}
