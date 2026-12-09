//go:build darwin || linux

package decision

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const isolationMechanism = "separate-os-user"
const maxOutputBytes = 1 << 20

// RunnerConfig configures a trusted launcher that execs its positional command
// under RunnerUID without creating a new process group or session. Set
// CodexHome to a private, dedicated directory owned by that account.
// ProtectedPaths optionally lists additional credential files or directories
// outside DataDir that the runner must be unable to read or search.
type RunnerConfig struct {
	CodexPath      string
	CodexHome      string
	DataDir        string
	LauncherPath   string
	LauncherArgs   []string
	RunnerUID      int
	Timeout        time.Duration
	ProtectedPaths []string
}

type ProbeResult struct {
	Status       string `json:"status"`
	Reason       string `json:"reason"`
	Mechanism    string `json:"mechanism"`
	Fallback     string `json:"fallback,omitempty"`
	CLIVersion   string `json:"cli_version,omitempty"`
	CLIAvailable bool   `json:"cli_available"`
	Isolation    bool   `json:"isolation"`
	SignedIn     bool   `json:"signed_in"`
}

type runEnvironment struct {
	config    RunnerConfig
	root      string
	work      string
	canary    string
	control   string
	protected []string
}

func resolveCodex(path string) (string, error) {
	if path == "" {
		var err error
		path, err = exec.LookPath("codex")
		if err != nil {
			return "", errors.New("Codex CLI not found")
		}
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("Codex CLI requires a configured absolute executable path")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", errors.New("Codex CLI executable unavailable")
	}
	if info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		return "", errors.New("Codex CLI executable changes OS identity")
	}
	return path, nil
}

func prepareEnvironment(cfg RunnerConfig) (*runEnvironment, error) {
	var err error
	cfg.CodexPath, err = resolveCodex(cfg.CodexPath)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(cfg.LauncherPath) {
		return nil, errors.New("separate OS user launcher requires a configured absolute executable path")
	}
	launcher, err := os.Stat(cfg.LauncherPath)
	if err != nil || !launcher.Mode().IsRegular() || launcher.Mode().Perm()&0111 == 0 {
		return nil, errors.New("separate OS user launcher executable unavailable")
	}
	if cfg.RunnerUID <= 0 || cfg.RunnerUID == os.Getuid() || cfg.RunnerUID == os.Geteuid() {
		return nil, errors.New("runner OS UID must be non-root and distinct from the MailOps process")
	}
	dataDir, err := filepath.EvalSymlinks(cfg.DataDir)
	if err != nil || !filepath.IsAbs(dataDir) || !ownedDirectory(dataDir, os.Geteuid()) {
		return nil, errors.New("MailOps data directory must be owned by the application with mode 0700")
	}
	codexHome, err := filepath.EvalSymlinks(cfg.CodexHome)
	if err != nil || !filepath.IsAbs(codexHome) || !ownedDirectory(codexHome, cfg.RunnerUID) {
		return nil, errors.New("dedicated CODEX_HOME must exist with mode 0700 and be owned by the runner UID")
	}
	appAccount, err := user.LookupId(strconv.Itoa(os.Geteuid()))
	if err != nil || !filepath.IsAbs(appAccount.HomeDir) {
		return nil, errors.New("MailOps OS home directory unavailable")
	}
	appHome := appAccount.HomeDir
	if canonical, err := filepath.EvalSymlinks(appHome); err == nil {
		appHome = canonical
	}
	if within(dataDir, codexHome) || within(codexHome, dataDir) || within(appHome, codexHome) || within(codexHome, appHome) {
		return nil, errors.New("dedicated CODEX_HOME must be separate from the MailOps data directory and app OS home")
	}
	if within(appHome, cfg.CodexPath) {
		return nil, errors.New("runner Codex CLI must be installed outside the MailOps OS home, which the runner must not read")
	}
	cfg.CodexHome, cfg.DataDir = codexHome, dataDir
	protected := protectedPaths(dataDir, appHome, os.TempDir(), cfg.ProtectedPaths)
	for _, path := range protected {
		if !filepath.IsAbs(path) || within(path, codexHome) || within(codexHome, path) {
			return nil, errors.New("protected credential paths must be absolute and separate from dedicated CODEX_HOME")
		}
	}
	// Use the OS shared temporary root. A per-login TMPDIR can be inaccessible
	// to the runner. Only the schema, never mail text, is written here.
	root, err := os.MkdirTemp("/tmp", "fumeki-codex-")
	if err != nil {
		return nil, errors.New("cannot create runner temporary directory")
	}
	env := &runEnvironment{config: cfg, root: root, protected: protected}
	if env.work, env.control, err = stageRunnerFiles(root); err != nil {
		env.close()
		return nil, errors.New("cannot initialize runner work directory")
	}
	canary, err := os.CreateTemp(dataDir, ".runner-canary-")
	if err != nil {
		env.close()
		return nil, errors.New("cannot create MailOps isolation canary")
	}
	env.canary = canary.Name()
	_, writeErr := canary.WriteString("fumeki runner canary\n")
	modeErr := canary.Chmod(0644) // Test data-root access, independent of file mode.
	if err := errors.Join(writeErr, modeErr, canary.Close()); err != nil {
		env.close()
		return nil, errors.New("cannot initialize MailOps isolation canary")
	}
	return env, nil
}

// protectedPaths lists what the runner UID must be unable to read or search:
// the MailOps data directory, the application account's whole OS home (Graph
// Keychain, Codex and other credentials) and its per-user temporary directory.
// The shared /tmp root is excluded because the runner work root lives there.
func protectedPaths(dataDir, appHome, appTemp string, extra []string) []string {
	paths := append([]string{dataDir}, extra...)
	paths = append(paths, appHome, filepath.Join(appHome, ".codex"), filepath.Join(appHome, ".azure"),
		filepath.Join(appHome, "Library", "Keychains"), filepath.Join(appHome, ".local", "share", "keyrings"))
	if appTemp = filepath.Clean(appTemp); filepath.IsAbs(appTemp) && appTemp != "/tmp" && appTemp != "/private/tmp" && appTemp != "/" {
		paths = append(paths, appTemp)
	}
	return paths
}

// stageRunnerFiles creates the empty work directory and the positive read
// control with explicit modes, so a restrictive umask cannot block the runner.
func stageRunnerFiles(root string) (work, control string, err error) {
	work, control = filepath.Join(root, "work"), filepath.Join(root, "probe-readable")
	err = errors.Join(os.Chmod(root, 0711), os.Mkdir(work, 0700), os.Chmod(work, 0555), writeRunnerReadable(control, []byte("read control\n")))
	return work, control, err
}

func writeRunnerReadable(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0600); err != nil {
		return err
	}
	return os.Chmod(path, 0644)
}

func within(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func ownedDirectory(path string, uid int) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == uid && info.IsDir() && info.Mode().Perm() == 0700
}

func (e *runEnvironment) close() {
	if e.canary != "" {
		_ = os.Remove(e.canary)
	}
	_ = os.RemoveAll(e.root)
}

// This trampoline runs for every invocation, probes actual file readability,
// and execs the CLI in the same OS identity. Input is held back until Go also
// verifies that the child still belongs to the process group it can kill.
const verifyAndExec = `
[ "$(/usr/bin/id -u)" = "$1" ] && [ "$(/usr/bin/id -ru)" = "$1" ] || exit 81
[ -r "$2" ] && /bin/dd if="$2" of=/dev/null bs=1 count=1 >/dev/null 2>&1 || exit 82
if [ -r "$3" ] || /bin/dd if="$3" of=/dev/null bs=1 count=1 >/dev/null 2>&1; then exit 83; fi
cd "$4" && [ -w . ] || exit 85
cd "$5" && [ -x "$6" ] || exit 86
fumeki_cli="$6"
fumeki_protected_count="$7"
shift 7
while [ "$fumeki_protected_count" -gt 0 ]; do
  if [ -r "$1" ] || { [ -d "$1" ] && [ -x "$1" ]; }; then exit 84; fi
  fumeki_protected_count=$((fumeki_protected_count - 1))
  shift
 done
printf 'fumeki-runner-ready %s\n' "$$"
IFS= read -r fumeki_ack && [ "$fumeki_ack" = "go" ] || exit 87
exec "$fumeki_cli" "$@"
`

func (e *runEnvironment) invoke(ctx context.Context, input []byte, args ...string) processResult {
	cfg := e.config
	argv := append(append([]string{}, cfg.LauncherArgs...), "/usr/bin/env", "-i", "PATH=/usr/bin:/bin", "LANG=C",
		"HOME="+cfg.CodexHome, "CODEX_HOME="+cfg.CodexHome, "/bin/sh", "-c", verifyAndExec, "fumeki-codex",
		strconv.Itoa(cfg.RunnerUID), e.control, e.canary, cfg.CodexHome, e.work, cfg.CodexPath, strconv.Itoa(len(e.protected)))
	argv = append(argv, e.protected...)
	argv = append(argv, args...)
	return runProcess(ctx, cfg.LauncherPath, argv, e.work, input, e.signalGroup)
}

// The app and runner may have different UIDs, so a native kill from the
// application may only reach the launcher. Prove the same launcher can also
// signal the target UID's processes and use that path on cancellation.
func (e *runEnvironment) signalGroup(ctx context.Context, pid, group int, signal string) error {
	cfg := e.config
	const signalScript = `
[ "$(/usr/bin/id -u)" = "$1" ] && [ "$(/usr/bin/id -ru)" = "$1" ] || exit 1
if [ "$4" = 0 ]; then kill -0 "$2" && kill -0 "-$3"; else kill -KILL "-$3"; fi
`
	argv := append(append([]string{}, cfg.LauncherArgs...), "/usr/bin/env", "-i", "PATH=/usr/bin:/bin", "LANG=C",
		"/bin/sh", "-c", signalScript, "fumeki-signal", strconv.Itoa(cfg.RunnerUID), strconv.Itoa(pid), strconv.Itoa(group), signal)
	cmd := exec.CommandContext(ctx, cfg.LauncherPath, argv...)
	cmd.Dir = e.work
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	cmd.WaitDelay = 200 * time.Millisecond
	return cmd.Run()
}

const fileAuthArg = `cli_auth_credentials_store="file"`

func (e *runEnvironment) probe(ctx context.Context) ProbeResult {
	result := ProbeResult{Status: "BLOCKED", Mechanism: isolationMechanism, CLIAvailable: true}
	version := e.invoke(ctx, nil, "--version")
	if version.err != nil {
		result.Reason = version.reason()
		return result
	}
	result.Isolation = true
	result.CLIVersion = strings.TrimSpace(string(version.stdout))
	if !strings.HasPrefix(result.CLIVersion, "codex-cli ") || len(result.CLIVersion) > 100 || strings.ContainsAny(result.CLIVersion, "\r\n") {
		result.CLIVersion = ""
		result.Reason = "runner executable did not report a Codex CLI version"
		return result
	}
	login := e.invoke(ctx, nil, "-c", fileAuthArg, "login", "status")
	if login.err != nil {
		if !login.verified || login.timedOut {
			result.Reason = login.reason()
			return result
		}
		if strings.Contains(strings.ToLower(string(login.stdout)+" "+string(login.stderr)), "not logged in") {
			result.Reason = "dedicated CODEX_HOME is signed out"
		} else {
			result.Reason = "dedicated CODEX_HOME is signed out or its login status is unavailable"
		}
		return result
	}
	result.Status, result.SignedIn = "READY", true
	return result
}

func (e *runEnvironment) execute(ctx context.Context, schema, prompt []byte) processResult {
	path := filepath.Join(e.root, "response-schema.json")
	if err := writeRunnerReadable(path, schema); err != nil {
		return processResult{err: errors.New("cannot stage the rendered output schema")}
	}
	args := []string{"--no-daemon", "--ask-for-approval", "never"}
	for _, feature := range disabledFeatures {
		args = append(args, "--disable", feature)
	}
	return e.invoke(ctx, prompt, append(args, "exec", "--sandbox", "read-only",
		"--skip-git-repo-check", "--ephemeral", "--ignore-user-config", "--ignore-rules", "--color", "never",
		"-c", fileAuthArg, "-c", `web_search="disabled"`, "--output-schema", path, "--json", "-")...)
}

// disabledFeatures turns off Codex tool surfaces that act outside the empty
// read-only sandbox (ChatGPT apps/connectors, plugins, browser and computer
// use, hooks). Any tool event is still rejected after the run; this removes the
// tools before untrusted mail can ask for them. Verified with codex-cli 0.172.0.
var disabledFeatures = []string{"apps", "plugins", "remote_plugin", "browser_use", "browser_use_external",
	"in_app_browser", "computer_use", "hooks", "memories", "skill_mcp_dependency_install",
	"image_generation", "multi_agent", "multi_agent_v2", "view_image"}

func (c RunnerConfig) deadline() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 2 * time.Minute
}

type processResult struct {
	stdout, stderr []byte
	err            error
	verified       bool
	timedOut       bool
	truncated      bool
}

func (r processResult) reason() string {
	if r.timedOut {
		return "Codex runner timed out"
	}
	if errors.Is(r.err, context.Canceled) {
		return "Codex runner canceled"
	}
	var exit *exec.ExitError
	if errors.As(r.err, &exit) {
		if !r.verified {
			switch exit.ExitCode() {
			case 81:
				return "launcher did not switch to the configured runner UID"
			case 82:
				return "runner could not read the isolation probe control file"
			case 83:
				return "runner could read the protected MailOps data canary"
			case 84:
				return "runner could access a protected data or credential path"
			case 85:
				return "runner could not use dedicated CODEX_HOME"
			case 86:
				return "runner could not reach the empty work directory or execute Codex"
			}
		} else {
			return fmt.Sprintf("Codex CLI exited unsuccessfully (%s)", exit.ProcessState.String())
		}
	}
	if !r.verified {
		return "launcher could not prove runner identity, data isolation and process group"
	}
	if r.truncated {
		return "Codex output exceeded the retention limit"
	}
	return "Codex runner failed"
}

type boundedOutput struct {
	buffer    bytes.Buffer
	truncated bool
}

func (b *boundedOutput) Bytes() []byte { return b.buffer.Bytes() }

func (b *boundedOutput) Write(p []byte) (int, error) {
	n := len(p)
	if room := maxOutputBytes - b.buffer.Len(); len(p) > room {
		p = p[:room]
		b.truncated = true
	}
	_, _ = b.buffer.Write(p)
	return n, nil
}

type runnerOutput struct {
	process  *exec.Cmd
	line     []byte
	ready    chan int
	checked  bool
	verified bool
	boundedOutput
}

func (o *runnerOutput) Write(p []byte) (int, error) {
	n := len(p)
	if !o.checked {
		newline := bytes.IndexByte(p, '\n')
		if newline < 0 && len(o.line)+n <= 64 {
			o.line = append(o.line, p...)
			return n, nil
		}
		o.checked = true
		if newline >= 0 && len(o.line)+newline <= 64 {
			line := string(append(o.line, p[:newline]...))
			if suffix, ok := strings.CutPrefix(line, "fumeki-runner-ready "); ok {
				pid, err := strconv.Atoi(suffix)
				if err == nil && pid > 0 {
					group, err := syscall.Getpgid(pid)
					if err == nil && group == o.process.Process.Pid {
						o.verified = true
						o.ready <- pid
						_, _ = o.boundedOutput.Write(p[newline+1:])
						return n, nil
					}
				}
			}
		}
		_, _ = o.boundedOutput.Write(o.line)
	}
	_, _ = o.boundedOutput.Write(p)
	return n, nil
}

func runProcess(ctx context.Context, path string, args []string, dir string, input []byte, signalGroup func(context.Context, int, int, string) error) processResult {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	// A new session (and process group) detaches the launcher from the
	// operator's terminal. sudo >= 1.9.14 otherwise applies use_pty and runs
	// the command in another session, which defeats the process-group proof.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = 400 * time.Millisecond
	var starter atomic.Int64
	cmd.Cancel = func() error {
		if pid := int(starter.Load()); pid != 0 {
			killCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			_ = signalGroup(killCtx, pid, cmd.Process.Pid, "KILL")
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	out := &runnerOutput{process: cmd, ready: make(chan int, 1)}
	var stderr boundedOutput
	cmd.Stdout, cmd.Stderr = out, &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return processResult{err: err}
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return processResult{err: err}
	}
	finished := make(chan struct{})
	inputDone := make(chan struct{})
	var signalProof bool
	go func() {
		defer close(inputDone)
		defer stdin.Close()
		select {
		case pid := <-out.ready:
			starter.Store(int64(pid))
			if ctx.Err() == nil && signalGroup(ctx, pid, cmd.Process.Pid, "0") == nil {
				signalProof = true
				if _, err := stdin.Write([]byte("go\n")); err == nil && len(input) != 0 {
					_, _ = stdin.Write(input)
				}
			}
		case <-ctx.Done():
		case <-finished:
		}
	}()
	err = cmd.Wait()
	close(finished)
	<-inputDone
	// Also stop descendants that held output open after their parent exited.
	if errors.Is(err, exec.ErrWaitDelay) {
		_ = cmd.Cancel()
	}
	verified := out.verified && signalProof
	if err == nil && (!verified || out.truncated || stderr.truncated) {
		err = errors.New("runner verification or output limit failed")
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return processResult{stdout: out.Bytes(), stderr: stderr.Bytes(), err: err, verified: verified,
		timedOut: errors.Is(ctx.Err(), context.DeadlineExceeded), truncated: out.truncated || stderr.truncated}
}
