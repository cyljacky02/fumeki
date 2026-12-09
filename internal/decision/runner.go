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
	"time"
)

// Codex isolation is best-effort until the Formal Release gate (owner
// decision 2026-12-09, ADR 0009). The runner uses cross-platform
// least-privilege controls; Doctor reports the residual risks instead of
// claiming isolation.
const isolationMechanism = "best-effort"
const maxOutputBytes = 1 << 20

// RunnerConfig configures the Codex CLI. CodexHome optionally selects a
// dedicated Codex home; otherwise the CLI uses the OS user's default home.
type RunnerConfig struct {
	CodexPath string
	CodexHome string
	DataDir   string
	Timeout   time.Duration
}

type ProbeResult struct {
	Status        string   `json:"status"`
	Reason        string   `json:"reason"`
	Mechanism     string   `json:"mechanism"`
	Isolation     bool     `json:"isolation"`
	ResidualRisks []string `json:"residual_risks"`
	CLIVersion    string   `json:"cli_version,omitempty"`
	CLIAvailable  bool     `json:"cli_available"`
	SignedIn      bool     `json:"signed_in"`
}

type runEnvironment struct {
	config RunnerConfig
	home   string
	root   string
	work   string
	env    []string
}

func resolveCodex(path string) (string, error) {
	if path == "" {
		return "", errors.New("Codex CLI not found; install it or pass -codex-path to setup")
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("Codex CLI requires a configured absolute executable path")
	}
	return validateCodexExecutable(path)
}

// prepareEnvironment creates a private per-run directory with an empty working
// directory. Only the output schema is written there; mail goes over stdin.
func prepareEnvironment(cfg RunnerConfig) (*runEnvironment, error) {
	var err error
	if cfg.CodexPath, err = resolveCodex(cfg.CodexPath); err != nil {
		return nil, err
	}
	if cfg.CodexHome != "" {
		info, err := os.Stat(cfg.CodexHome)
		if err != nil || !filepath.IsAbs(cfg.CodexHome) || !info.IsDir() {
			return nil, errors.New("configured CODEX_HOME must be an existing absolute directory")
		}
	}
	root, err := os.MkdirTemp("", "fumeki-codex-")
	if err != nil {
		return nil, errors.New("cannot create runner temporary directory")
	}
	if canonical, err := filepath.EvalSymlinks(root); err == nil {
		root = canonical
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		if cfg.CodexHome == "" {
			_ = removeAllWithRetry(root)
			return nil, errors.New("OS home directory unavailable for the Codex CLI")
		}
		// Container runs with arbitrary UID and unset HOME can run with explicit CODEX_HOME.
		home = root
	}
	envVars, err := buildRunEnv(cfg.CodexPath, home, root, cfg.CodexHome)
	if err != nil {
		_ = removeAllWithRetry(root)
		return nil, err
	}
	env := &runEnvironment{config: cfg, home: home, root: root, work: filepath.Join(root, "work"), env: envVars}
	if err := os.Mkdir(env.work, 0700); err != nil {
		env.close()
		return nil, errors.New("cannot create the empty runner work directory")
	}
	return env, nil
}

func (e *runEnvironment) close() { _ = removeAllWithRetry(e.root) }

// sweepRunDirectories removes per-run directories that a crash left behind.
// Only directories older than maxAge are removed, so a concurrent run is safe.
func sweepRunDirectories(maxAge time.Duration) {
	matches, _ := filepath.Glob(filepath.Join(os.TempDir(), "fumeki-codex-*"))
	for _, path := range matches {
		if info, err := os.Lstat(path); err == nil && info.IsDir() && time.Since(info.ModTime()) > maxAge {
			_ = removeAllWithRetry(path)
		}
	}
}

func (e *runEnvironment) invoke(ctx context.Context, input []byte, args ...string) processResult {
	return runSupervisedProcess(ctx, e.config.CodexPath, args, e.work, e.env, input)
}

func (e *runEnvironment) probe(ctx context.Context) ProbeResult {
	result := ProbeResult{Status: "BLOCKED", Mechanism: isolationMechanism, ResidualRisks: platformResidualRisks(), CLIAvailable: true}
	version := e.invoke(ctx, nil, "--version")
	if version.err != nil {
		result.Reason = version.reason()
		return result
	}
	result.CLIVersion = strings.TrimSpace(string(version.stdout))
	if !strings.HasPrefix(result.CLIVersion, "codex-cli ") || len(result.CLIVersion) > 100 || strings.ContainsAny(result.CLIVersion, "\r\n") {
		result.CLIVersion = ""
		result.Reason = "executable did not report a Codex CLI version"
		return result
	}
	login := e.invoke(ctx, nil, "login", "status")
	if login.err != nil {
		if login.timedOut || !login.started {
			result.Reason = login.reason()
		} else if strings.Contains(strings.ToLower(string(login.stdout)+" "+string(login.stderr)), "not logged in") {
			result.Reason = "Codex CLI is signed out; run codex login"
		} else {
			result.Reason = "Codex CLI login status is unavailable"
		}
		return result
	}
	result.Status, result.SignedIn = "READY", true
	return result
}

func (e *runEnvironment) execute(ctx context.Context, schema, prompt []byte) processResult {
	path := filepath.Join(e.root, "response-schema.json")
	if err := os.WriteFile(path, schema, 0600); err != nil {
		return processResult{err: errors.New("cannot stage the rendered output schema")}
	}
	args := []string{"--no-daemon", "--ask-for-approval", "never"}
	for _, feature := range disabledFeatures {
		args = append(args, "--disable", feature)
	}
	return e.invoke(ctx, prompt, append(args, "exec", "--sandbox", "read-only",
		"--skip-git-repo-check", "--ephemeral", "--ignore-user-config", "--ignore-rules", "--color", "never",
		"-c", `web_search="disabled"`, "--output-schema", path, "--json", "-")...)
}

// disabledFeatures turns off Codex tool surfaces that act outside the empty
// read-only sandbox (ChatGPT apps/connectors, plugins, browser and computer
// use, hooks, image generation, agent spawning). Any tool event is still
// rejected after the run. Code Mode stays enabled: disabling its host makes
// codex-cli 0.172.0 emit an error item on every run.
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
	started        bool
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
	if !r.started {
		return "Codex CLI could not be started"
	}
	if r.truncated {
		return "Codex output exceeded the retention limit"
	}
	var exit *exec.ExitError
	if errors.As(r.err, &exit) {
		return fmt.Sprintf("Codex CLI exited unsuccessfully (%s)", exit.ProcessState.String())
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
