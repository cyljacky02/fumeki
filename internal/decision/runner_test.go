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
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cyljacky02/fumeki/internal/registry"
)

// These TARGETED tests drive executable stubs under the test UID. The
// production configuration guard still requires a distinct UID, verified by
// TestAnalyzePersistsBasisAndFailsClosedWithoutLauncher.
func testEnvironment(t *testing.T, script string) *runEnvironment {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("the same-UID canary tests need a non-root test process")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	cli, control, canary := filepath.Join(dir, "fakecodex"), filepath.Join(dir, "control"), filepath.Join(dir, "canary")
	for path, contents := range map[string]string{cli: "#!/bin/sh\nset -eu\n" + script, control: "positive control", canary: "planted synthetic canary"} {
		if err := os.WriteFile(path, []byte(contents), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(canary, 0000); err != nil {
		t.Fatal(err)
	}
	return &runEnvironment{config: RunnerConfig{CodexPath: cli, CodexHome: dir, LauncherPath: "/usr/bin/env", RunnerUID: os.Getuid()},
		root: dir, work: work, control: control, canary: canary}
}

func TestProbeReportsReadableCanaryAndMissingDedicatedSignIn(t *testing.T) {
	env := testEnvironment(t, `case " $* " in
  *" --version "*) printf '%s\n' 'codex-cli 0.172.0';;
  *" login status "*) exit 1;;
  *) exit 99;;
esac`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	probe := env.probe(ctx)
	if probe.Status != "BLOCKED" || !probe.Isolation || probe.SignedIn || !strings.Contains(probe.Reason, "signed out") {
		t.Fatalf("signed-out probe = %+v", probe)
	}
	if err := os.Chmod(env.canary, 0400); err != nil {
		t.Fatal(err)
	}
	probe = env.probe(ctx)
	if probe.Status != "BLOCKED" || probe.Isolation || !strings.Contains(probe.Reason, "read the protected MailOps data canary") {
		t.Fatalf("readable canary probe = %+v", probe)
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

// sudo >= 1.9.14 runs commands on a new pty session when it has a controlling
// terminal, which breaks the process-group proof. The launcher must start in
// its own session so that it never inherits the operator's terminal.
func TestLauncherStartsInItsOwnSession(t *testing.T) {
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
	if r.err != nil || !r.verified {
		t.Fatalf("invoke = %+v", r)
	}
}

func TestRunnerStagedFilesIgnoreUmask(t *testing.T) {
	old := syscall.Umask(0077)
	defer syscall.Umask(old)
	root := t.TempDir()
	work, control, err := stageRunnerFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	schema := filepath.Join(root, "response-schema.json")
	if err := writeRunnerReadable(schema, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{root: 0711, work: 0555, control: 0644, schema: 0644} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s mode = %v (want %v): %v", path, info.Mode().Perm(), want, err)
		}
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

func TestProtectedPathsIncludeAppHomeAndPrivateTemp(t *testing.T) {
	paths := protectedPaths("/data/MailOps", "/Users/app", "/var/folders/xx/yy/T/", []string{"/extra"})
	for _, want := range []string{"/data/MailOps", "/extra", "/Users/app", "/Users/app/.codex", "/Users/app/Library/Keychains", "/var/folders/xx/yy/T"} {
		if !slices.Contains(paths, want) {
			t.Fatalf("protected paths %v lack %s", paths, want)
		}
	}
	for _, shared := range []string{"/tmp", "/private/tmp", "/tmp/"} {
		if got := protectedPaths("/d", "/h", shared, nil); slices.Contains(got, filepath.Clean(shared)) {
			t.Fatalf("shared temp root %s must not be protected: the runner work root lives there", shared)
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
