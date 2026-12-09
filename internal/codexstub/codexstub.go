// Package codexstub implements a cross-platform native stub executable for
// ADR 0003 fault-injection tests. It is imported only by *_test.go files.
package codexstub

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Scenario declares how a copied test binary behaves when invoked as codex-stub[.exe].
type Scenario struct {
	Version                string   `json:"version,omitempty"`
	LoginOut               string   `json:"login_out,omitempty"`
	LoginExit              int      `json:"login_exit,omitempty"`
	LoginMarkerPath        string   `json:"login_marker_path,omitempty"`
	ExecStdout             string   `json:"exec_stdout,omitempty"`
	ExecExit               int      `json:"exec_exit,omitempty"`
	RequireEmptyWorkDir    bool     `json:"require_empty_work_dir,omitempty"`
	RequireWorkDir         string   `json:"require_work_dir,omitempty"`
	RequireCodexHome       string   `json:"require_codex_home,omitempty"`
	RequireArgs            []string `json:"require_args,omitempty"`
	RequireStdinSubstrings []string `json:"require_stdin_substrings,omitempty"`
	ForbidEnv              []string `json:"forbid_env,omitempty"`
	RequireEnv             []string `json:"require_env,omitempty"`
	RequireTmpEqParent     bool     `json:"require_tmp_eq_parent,omitempty"`
	TouchFile              string   `json:"touch_file,omitempty"`
	SleepMS                int      `json:"sleep_ms,omitempty"`
	SpawnLockChildPath     string   `json:"spawn_lock_child_path,omitempty"`
	WritePIDFile           string   `json:"write_pid_file,omitempty"`
	WaitForFile            string   `json:"wait_for_file,omitempty"`
}

func stubName() string {
	if runtime.GOOS == "windows" {
		return "codex-stub.exe"
	}
	return "codex-stub"
}

// Write creates a native stub executable and its scenario JSON inside dir.
func Write(t *testing.T, dir string, s Scenario) string {
	t.Helper()
	if s.Version == "" {
		s.Version = "codex-cli 0.172.0"
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, stubName())
	if _, err := os.Stat(dst); os.IsNotExist(err) {
		if err := copyExecutable(self, dst); err != nil {
			t.Fatal(err)
		}
	}
	Update(t, dst, s)
	return dst
}

// Update rewrites the scenario JSON next to an existing stub executable.
func Update(t *testing.T, stubPath string, s Scenario) {
	t.Helper()
	if s.Version == "" {
		s.Version = "codex-cli 0.172.0"
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(stubPath), "stub-scenario.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func copyExecutable(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Chmod(0700); err != nil && runtime.GOOS != "windows" {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// MaybeMain intercepts execution when the test binary is re-invoked as codex-stub[.exe].
func MaybeMain() {
	base := strings.ToLower(filepath.Base(os.Args[0]))
	if !strings.HasPrefix(base, "codex-stub") {
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "__descendant_lock" {
		runDescendantLock(os.Args[2])
		os.Exit(0)
	}
	os.Exit(runStub())
}

func runDescendantLock(lockPath string) {
	lock, acquired, err := TryLock(lockPath)
	if err != nil || !acquired {
		fmt.Fprintf(os.Stderr, "descendant lock failed: acquired=%v err=%v\n", acquired, err)
		os.Exit(97)
	}
	defer lock.Close()
	fmt.Println("LOCKED")
	time.Sleep(30 * time.Second)
}

func runStub() int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 98
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "stub-scenario.json"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 98
	}
	var s Scenario
	if err := json.Unmarshal(raw, &s); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 98
	}
	args := os.Args[1:]
	if s.WritePIDFile != "" {
		_ = os.WriteFile(s.WritePIDFile, []byte(fmt.Sprintf("%d", os.Getpid())), 0600)
	}
	if s.WaitForFile != "" {
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(s.WaitForFile); err == nil {
				break
			}
		}
	}
	if err := checkCommon(s); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 91
	}

	if slices.Contains(args, "--version") {
		fmt.Println(s.Version)
		return 0
	}
	if len(args) >= 2 && args[0] == "login" && args[1] == "status" {
		if s.LoginMarkerPath != "" {
			if _, err := os.Stat(s.LoginMarkerPath); err == nil {
				fmt.Println("Logged in")
				return 0
			}
			fmt.Println("Not logged in")
			return 1
		}
		if s.LoginOut != "" {
			fmt.Println(s.LoginOut)
		}
		return s.LoginExit
	}
	if slices.Contains(args, "exec") || len(args) == 0 {
		for _, want := range s.RequireArgs {
			if !containsArgSequence(args, want) {
				fmt.Fprintf(os.Stderr, "missing required arg %q in %v\n", want, args)
				return 90
			}
		}
		if s.TouchFile != "" {
			_ = os.WriteFile(s.TouchFile, []byte("started"), 0600)
		}
		if s.SpawnLockChildPath != "" {
			if err := spawnLockChild(exe, s.SpawnLockChildPath); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 96
			}
		}
		if s.SleepMS > 0 {
			time.Sleep(time.Duration(s.SleepMS) * time.Millisecond)
		}
		input, _ := io.ReadAll(os.Stdin)
		for _, sub := range s.RequireStdinSubstrings {
			if !strings.Contains(string(input), sub) {
				fmt.Fprintf(os.Stderr, "stdin missing %q\n", sub)
				return 92
			}
		}
		if s.ExecStdout != "" {
			fmt.Fprint(os.Stdout, s.ExecStdout)
		}
		return s.ExecExit
	}
	return 99
}

func checkCommon(s Scenario) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(wd); err == nil {
		wd = resolved
	}
	if s.RequireEmptyWorkDir {
		entries, err := os.ReadDir(wd)
		if err != nil || len(entries) != 0 {
			return fmt.Errorf("work dir not empty: %v %v", entries, err)
		}
	}
	if s.RequireWorkDir != "" {
		want := s.RequireWorkDir
		if resolved, err := filepath.EvalSymlinks(want); err == nil {
			want = resolved
		}
		if !samePath(wd, want) {
			return fmt.Errorf("cwd = %q, want %q", wd, want)
		}
	}
	if s.RequireCodexHome != "" && !samePath(os.Getenv("CODEX_HOME"), s.RequireCodexHome) {
		return fmt.Errorf("CODEX_HOME = %q, want %q", os.Getenv("CODEX_HOME"), s.RequireCodexHome)
	}
	for _, k := range s.ForbidEnv {
		if os.Getenv(k) != "" {
			return fmt.Errorf("forbidden env %s leaked", k)
		}
	}
	for _, k := range s.RequireEnv {
		if os.Getenv(k) == "" {
			return fmt.Errorf("required env %s missing", k)
		}
	}
	if s.RequireTmpEqParent {
		parent := filepath.Dir(wd)
		gotTmp := os.TempDir()
		if resolved, err := filepath.EvalSymlinks(gotTmp); err == nil {
			gotTmp = resolved
		}
		if !samePath(gotTmp, parent) {
			return fmt.Errorf("temp dir = %q, want parent %q", gotTmp, parent)
		}
	}
	return nil
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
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

func containsArgSequence(args []string, needle string) bool {
	parts := strings.Fields(needle)
	if len(parts) == 0 {
		return true
	}
	for i := 0; i+len(parts) <= len(args); i++ {
		if slices.Equal(args[i:i+len(parts)], parts) {
			return true
		}
	}
	return false
}
