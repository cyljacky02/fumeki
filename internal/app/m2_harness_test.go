package app_test

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/app"
	"github.com/cyljacky02/fumeki/internal/decision"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/mailsync/mailsynctest"
	"github.com/cyljacky02/fumeki/internal/store"
)

// testClock is the injectable clock seam: it starts at wall time and only
// moves when a test advances it.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *testClock { return &testClock{t: time.Now().UTC().Truncate(time.Millisecond)} }

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// fakeGraphAuth adds the mailbox identity to the fake Graph token source.
type fakeGraphAuth struct{ *mailsynctest.FakeGraph }

func (g fakeGraphAuth) Mailbox(context.Context) (mailsync.Mailbox, error) {
	return mailsync.Mailbox{TenantID: g.Tenant, ID: g.MailboxID}, nil
}

func newGraphSource(g *mailsynctest.FakeGraph) *mailsync.Graph {
	return mailsync.NewGraph(fakeGraphAuth{g}, g)
}

type harness struct {
	t      *testing.T
	dir    string
	db     *store.DB
	app    *app.App
	api    *client
	clock  *testClock
	source mailsync.MailSource
	runner decision.RunnerConfig
	stop   func()
}

func newHarness(t *testing.T, source mailsync.MailSource, clock *testClock) *harness {
	return newHarnessRunner(t, source, clock, "")
}

// newHarnessRunner configures the Codex runner (a codexstub path or empty).
func newHarnessRunner(t *testing.T, source mailsync.MailSource, clock *testClock, codexPath string) *harness {
	t.Helper()
	h := &harness{t: t, dir: filepath.Join(t.TempDir(), "data"), clock: clock, source: source}
	h.runner = decision.RunnerConfig{DataDir: h.dir, CodexPath: codexPath}
	h.open()
	t.Cleanup(h.close)
	return h
}

func (h *harness) open() {
	h.t.Helper()
	db, err := app.Open(h.t.Context(), h.dir)
	if err != nil {
		h.t.Fatal(err)
	}
	h.db = db
	h.app = app.New(db, h.source, nil, h.runner, "test")
	if com, ok := h.source.(*mailsync.OutlookCOM); ok {
		h.app.OutlookCOM = com
	}
	h.app.SchedulerInterval = 0
	h.app.SetClock(h.clock.Now)
	h.api = openSession(h.t, h.app)
}

// close stops workers and closes the database (a process restart).
func (h *harness) close() {
	if h.stop != nil {
		h.stop()
		h.stop = nil
	}
	if h.db != nil {
		_ = h.db.Close()
		h.db = nil
	}
}

func (h *harness) restart() {
	h.close()
	h.open()
}

func (h *harness) startWorkers() {
	ctx, cancel := context.WithCancel(h.t.Context())
	done := make(chan error, 1)
	go func() { done <- h.app.Workers(ctx) }()
	h.stop = func() { cancel(); <-done }
}

func (h *harness) setScope(days int, folders ...string) {
	h.t.Helper()
	body := fmt.Sprintf(`{"folder_ids":%s,"days":%d}`, jsonList(folders), days)
	h.api.call("POST", "/scope", body, 201, nil)
}

func jsonList(items []string) string {
	out := "["
	for i, s := range items {
		if i > 0 {
			out += ","
		}
		out += fmt.Sprintf("%q", s)
	}
	return out + "]"
}

func (h *harness) tick() mailsync.TickResult {
	h.t.Helper()
	res, err := h.app.SchedulerTick(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	return res
}

// waitRound waits for a round to settle in one of the given states.
func (h *harness) waitRound(id string, states ...string) mailsync.Round {
	h.t.Helper()
	var found mailsync.Round
	awaitFor(h.t, 10*time.Second, func() bool {
		var rounds []mailsync.Round
		h.api.call("GET", "/intake", "", 200, &rounds)
		for _, r := range rounds {
			if r.ID == id {
				found = r
				for _, s := range states {
					if r.State == s {
						return true
					}
				}
			}
		}
		return false
	})
	return found
}

func (h *harness) count(query string, args ...any) int {
	h.t.Helper()
	var n int
	if err := h.db.Read.QueryRowContext(h.t.Context(), query, args...).Scan(&n); err != nil {
		h.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (h *harness) itemID(sourceID string) string {
	h.t.Helper()
	var id string
	if err := h.db.Read.QueryRow(`SELECT id FROM mailbox_items WHERE immutable_id=?`, sourceID).Scan(&id); err != nil {
		h.t.Fatalf("item %s: %v", sourceID, err)
	}
	return id
}

func (h *harness) health() app.Health {
	h.t.Helper()
	var out app.Health
	h.api.call("GET", "/health/sync", "", 200, &out)
	return out
}

func awaitFor(t *testing.T, limit time.Duration, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if ready() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("expected state was not reached")
}
