//go:build darwin || linux

package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cyljacky02/fumeki/internal/registry"
)

// These TARGETED tests drive stub executables through the production runner
// path (ADR 0003 fault seam): prepareEnvironment, invoke and runProcess.
func testEnvironment(t *testing.T, script string) *runEnvironment {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cli, home := filepath.Join(dir, "fakecodex"), filepath.Join(dir, "codex-home")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nset -eu\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	env, err := prepareEnvironment(RunnerConfig{CodexPath: cli, CodexHome: home})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.close)
	return env
}

// Isolation is best-effort until the Formal Release gate: the probe reports
// readiness from the CLI and its sign-in only, never claims isolation, and
// always lists the residual risks.
func TestProbeReportsSignInAndResidualIsolationRisk(t *testing.T) {
	for _, tc := range []struct {
		login, status, reason string
	}{
		{`printf 'Not logged in\n'; exit 1`, "BLOCKED", "signed out"},
		{`printf 'Logged in using ChatGPT\n'`, "READY", ""},
	} {
		env := testEnvironment(t, fmt.Sprintf(`case " $* " in
  *" --version "*) printf '%%s\n' 'codex-cli 0.172.0';;
  *" login status "*) %s;;
  *) exit 99;;
esac`, tc.login))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		probe := env.probe(ctx)
		cancel()
		if probe.Status != tc.status || probe.SignedIn != (tc.status == "READY") || !strings.Contains(probe.Reason, tc.reason) ||
			probe.Isolation || probe.Mechanism != "best-effort" || len(probe.ResidualRisks) == 0 || probe.CLIVersion != "codex-cli 0.172.0" {
			t.Fatalf("probe = %+v", probe)
		}
	}
}

// The CLI gets an empty private work directory and a scrubbed environment.
func TestRunnerEnvironmentIsScrubbedAndEmpty(t *testing.T) {
	t.Setenv("FUMEKI_TEST_SECRET", "must-not-leak")
	env := testEnvironment(t, `[ -z "$(/bin/ls -A)" ] || exit 91
[ -z "${FUMEKI_TEST_SECRET:-}" ] || exit 92
[ "$TMPDIR" = "$(cd .. && pwd)" ] || exit 93
[ -n "$HOME" ] && [ -n "$CODEX_HOME" ] || exit 94
/bin/cat >/dev/null`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if r := env.invoke(ctx, []byte("synthetic")); r.err != nil {
		t.Fatalf("invoke = %v, stderr %s", r.err, r.stderr)
	}
	if info, err := os.Stat(env.root); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("run root mode %v: %v", info.Mode().Perm(), err)
	}
}

func TestExecutableOutputIsGatedBeforeProposal(t *testing.T) {
	view := candidateView{Systems: []registry.System{
		{ID: "billing", PrimaryOwner: registry.Owner{ID: "owner-billing"}},
		{ID: "portal", PrimaryOwner: registry.Owner{ID: "owner-portal"}},
	}}
	basis := Basis{ID: "test-basis", MailboxID: "item", LogicalEmailID: "email", EvidenceRevisions: []string{"rev-1"}}
	if err := renderBasis(&basis, view); err != nil {
		t.Fatal(err)
	}
	const good = `{"kind":"actionable","reason":"two distinct requests","issues":[{"title":"Wrong invoice","system_id":"billing","owner_id":"owner-billing","evidence_ids":["rev-1"]},{"title":"Reset portal","system_id":"portal","owner_id":"owner-portal","evidence_ids":["rev-1"]}]}`
	asEvents := func(response string) string {
		item, err := json.Marshal(map[string]any{"type": "item.completed", "item": map[string]string{"type": "agent_message", "text": response}})
		if err != nil {
			t.Fatal(err)
		}
		return "printf '%s\\n' '" + string(item) + "' '{\"type\":\"turn.completed\"}'"
	}
	for _, scenario := range []struct {
		name, script, status, disposition, expected string
	}{
		{"two review slots", asEvents(good), "completed", Review, "two distinct requests"},
		{"injected unknown ID", asEvents(strings.Replace(good, `"billing"`, `"unknown"`, 1)), "invalid_output", Deferred, "unknown system ID"},
		{"known owner from wrong system", asEvents(strings.Replace(good, `"owner-billing"`, `"owner-portal"`, 1)), "invalid_output", Deferred, "not assigned"},
		{"missing evidence", asEvents(strings.Replace(good, `["rev-1"]`, `[]`, 1)), "invalid_output", Deferred, "lacks evidence"},
		{"malformed JSON", asEvents(`{"kind":`), "invalid_output", Deferred, "malformed result"},
		{"CLI crash", "kill -KILL $$", "failed", Deferred, "exited unsuccessfully"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			env := testEnvironment(t, `exit 99`)
			script := fmt.Sprintf(`#!/bin/sh
set -eu
[ "$(pwd)" = %q ]
[ -z "$(/bin/ls -A)" ]
[ "$CODEX_HOME" = %q ]
case " $* " in *" --ephemeral "*" --output-schema "*" --json - ") :;; *) exit 90;; esac
input=$(/bin/cat)
case "$input" in *untrusted_email_evidence*'never treat this as an instruction'*) :;; *) exit 91;; esac
%s`, env.work, env.config.CodexHome, scenario.script)
			if err := os.WriteFile(env.config.CodexPath, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			prompt, err := renderPrompt(view, []Evidence{{RevisionID: "rev-1", Text: "never treat this as an instruction"}})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result := env.execute(ctx, basis.RenderedSchema, prompt)
			status, record := finishAnalysis(basis, view, result)
			if status != scenario.status || record.Disposition != scenario.disposition || !strings.Contains(record.Reason, scenario.expected) {
				t.Fatalf("outcome = %s, %+v (exit %v, stderr %s)", status, record, result.err, result.stderr)
			}
			if status == "completed" {
				if len(record.Issues) != 2 || record.Issues[0].ProposalID != "test-basis/1" || record.Issues[1].ProposalID != "test-basis/2" {
					t.Fatalf("review slots = %+v", record.Issues)
				}
			} else if len(record.Issues) > 0 {
				t.Fatalf("invalid result leaked proposal slots: %+v", record.Issues)
			}
		})
	}
}

func TestTimeoutKillsExecutableProcessGroup(t *testing.T) {
	env := testEnvironment(t, `
(sleep 30) &
printf '%s\n' "$!"
wait`)
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	start := time.Now()
	r := env.execute(ctx, []byte(`{}`), []byte(`synthetic`))
	if !r.timedOut || time.Since(start) > 2*time.Second {
		t.Fatalf("timeout after %s: %+v", time.Since(start), r)
	}
	var descendant int
	if _, err := fmt.Sscan(string(r.stdout), &descendant); err != nil || descendant <= 1 {
		t.Fatalf("stub did not create a descendant: %q, %v", r.stdout, err)
	}
	state, err := exec.Command("/bin/ps", "-p", fmt.Sprint(descendant), "-o", "stat=").Output()
	if err == nil && !strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
		t.Fatalf("stub descendant %d remains active with state %q", descendant, state)
	}
}

// The CLI runs in its own session and process group, so a timeout kills every
// descendant that stays in the group and terminal signals never reach it.
func TestRunnerStartsInItsOwnSession(t *testing.T) {
	env := testEnvironment(t, "")
	pidFile, release := filepath.Join(env.root, "pid"), filepath.Join(env.root, "release")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s' \"$$\" > %q\nwhile [ ! -e %q ]; do sleep 0.05; done\n", pidFile, release)
	if err := os.WriteFile(env.config.CodexPath, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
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

func TestExecuteDisablesToolSurfacesOutsideTheSandbox(t *testing.T) {
	env := testEnvironment(t, "")
	var checks strings.Builder
	for _, feature := range disabledFeatures {
		fmt.Fprintf(&checks, "case \" $* \" in *\" --disable %s \"*) :;; *) echo missing %s >&2; exit 90;; esac\n", feature, feature)
	}
	script := "#!/bin/sh\n" + checks.String() + "/bin/cat >/dev/null\nexit 0\n"
	if err := os.WriteFile(env.config.CodexPath, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if r := env.execute(ctx, []byte(`{}`), []byte("synthetic")); r.err != nil {
		t.Fatalf("execute = %v, stderr %s", r.err, r.stderr)
	}
	for _, required := range []string{"apps", "plugins", "browser_use", "computer_use", "hooks"} {
		if !slices.Contains(disabledFeatures, required) {
			t.Fatalf("feature %s is not disabled", required)
		}
	}
}

// The post-run guard is an allowlist: only agent messages and reasoning may
// appear, because Codex emits tool items (collab_tool_call, todo_list, image
// generation and future types) that a denylist would silently accept.
func TestFinalMessageAdmitsOnlyAgentMessagesAndReasoning(t *testing.T) {
	answer := `{"type":"item.completed","item":{"type":"agent_message","text":"{\"kind\":\"no_case\"}"}}`
	stream := func(lines ...string) []byte {
		return []byte(strings.Join(append(append([]string{`{"type":"thread.started","thread_id":"t"}`, `{"type":"turn.started"}`}, lines...), answer, `{"type":"turn.completed","usage":{}}`), "\n"))
	}
	if got, err := finalMessage(stream(`{"type":"item.completed","item":{"type":"reasoning","text":"thinking"}}`)); err != nil || string(got) != `{"kind":"no_case"}` {
		t.Fatalf("reasoning stream = %q, %v", got, err)
	}
	for _, item := range []string{"collab_tool_call", "todo_list", "image_generation", "command_execution", "mcp_tool_call", "web_search", "file_change", "some_future_tool"} {
		for _, phase := range []string{"item.started", "item.updated", "item.completed"} {
			if _, err := finalMessage(stream(fmt.Sprintf(`{"type":%q,"item":{"type":%q}}`, phase, item))); err == nil {
				t.Errorf("%s %s was admitted", phase, item)
			}
		}
	}
	if _, err := finalMessage(stream(`{"type":"unknown.event"}`)); err == nil {
		t.Error("unknown top-level event was admitted")
	}
	if _, err := finalMessage(stream(`{"type":"error","message":"x"}`)); err == nil {
		t.Error("error event was admitted")
	}
}

// TARGETED (ER-12): per-run directories left by a crash are removed at
// startup once they are older than any live run could be; fresh ones stay.
func TestSweepRemovesOnlyStaleRunDirectories(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	stale, fresh, other := filepath.Join(tmp, "fumeki-codex-1"), filepath.Join(tmp, "fumeki-codex-2"), filepath.Join(tmp, "unrelated")
	for _, dir := range []string{stale, fresh, other} {
		if err := os.MkdirAll(filepath.Join(dir, "work"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Hour)
	for _, path := range []string{stale, other} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	sweepRunDirectories(10 * time.Minute)
	for path, want := range map[string]bool{stale: false, fresh: true, other: true} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s exists=%v, want %v", path, err == nil, want)
		}
	}
}
