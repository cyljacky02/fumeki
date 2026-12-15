package evidence_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/audit"
	"github.com/cyljacky02/fumeki/internal/evidence"
	"github.com/cyljacky02/fumeki/internal/jobs"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/store"
)

type graphFixture struct {
	t         *testing.T
	mailbox   string
	mailDate  time.Time
	bodyCalls int
	pageCalls int
}

func (g *graphFixture) Mailbox(context.Context) (mailsync.Mailbox, error) {
	return mailsync.Mailbox{TenantID: "tenant", ID: g.mailbox}, nil
}
func (g *graphFixture) Token(context.Context) (string, error) { return "synthetic", nil }

func (g *graphFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/v1.0/me/mailFolders/sentitems" {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"sentitems"}`))}, nil
	}
	selected := r.URL.Query().Get("$select")
	parts := strings.Split(r.URL.Path, "/")
	if len(parts) < 6 || parts[5] != "messages" {
		g.t.Fatalf("unexpected Graph URL %s", r.URL.Path)
	}
	var value any
	if len(parts) == 7 && parts[6] == "delta" {
		g.pageCalls++
		if slices.Contains(strings.Split(selected, ","), "body") || !strings.Contains(r.URL.Query().Get("$filter"), "receivedDateTime") {
			g.t.Fatal("intake is not a bounded metadata read")
		}
		items := []any{g.metadata("CaseA", "<origin@targeted.invalid>")}
		if parts[4] == "Inbox" {
			items = append(items, g.metadata("caseA", "<origin@targeted.invalid>"), g.metadata("Reply", "<reply@targeted.invalid>"), g.metadata("Collision", "<origin@targeted.invalid>"))
			draft := g.metadata("Draft", "<draft@targeted.invalid>")
			draft["isDraft"] = true
			items = append(items, draft)
		}
		value = map[string]any{"value": items, "@odata.deltaLink": "https://graph.microsoft.com/v1.0/me/mailFolders/" + parts[4] + "/messages/delta?$deltatoken=t1"}
	} else {
		g.bodyCalls++
		if parts[4] != "Inbox" || !strings.Contains(selected, "internetMessageHeaders") {
			g.t.Fatal("body request missed selected folder or headers")
		}
		body := "<p>work evidence</p><img src='https://tracker.invalid/pixel'><script>run()</script><a href='javascript:run()'>text</a>"
		if parts[6] == "Collision" {
			body = "<p>different message</p>"
		}
		// Graph returns the same selected metadata with the body.
		msg := g.metadata(parts[6], map[string]string{"Reply": "<reply@targeted.invalid>"}[parts[6]])
		if parts[6] != "Reply" {
			msg = g.metadata(parts[6], "<origin@targeted.invalid>")
		}
		msg["parentFolderId"] = "Inbox"
		msg["body"] = map[string]string{"contentType": "html", "content": body}
		value = msg
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		g.t.Fatal(err)
	}
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(encoded)))}, nil
}

func (g *graphFixture) metadata(id, messageID string) map[string]any {
	m := map[string]any{"id": id, "changeKey": "v1", "internetMessageId": messageID, "subject": "targeted test", "from": map[string]any{"emailAddress": map[string]string{"address": "tester@targeted.invalid"}}, "sentDateTime": g.mailDate.Format(time.RFC3339Nano), "receivedDateTime": g.mailDate.Format(time.RFC3339Nano)}
	if id == "Reply" {
		m["internetMessageHeaders"] = []mailsync.Header{{Name: "In-Reply-To", Value: "<origin@TARGETED.invalid>"}}
	}
	return m
}

func TestTARGETEDPageAtomicityEvidenceAndScope(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "mailops"), audit.Schema, jobs.Schema, mailsync.Schema, evidence.Schema, evidence.SubjectSchema, evidence.HeaderSchema, mailsync.SyncSchema, evidence.M2Schema, mailsync.BoundarySchema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	graph := &graphFixture{t: t, mailbox: "operator", mailDate: time.Now().UTC().Add(-time.Hour).Truncate(time.Second).Add(123456789 * time.Nanosecond)}
	mail := mailsync.New(db, mailsync.NewGraph(graph, graph), func(ctx context.Context, tx *sql.Tx, id, fingerprint, exclusion string, _ []mailsync.Header) error {
		kind := "evidence"
		if exclusion != "" {
			kind = "exclude"
		}
		return jobs.Enqueue(ctx, tx, kind, id+":"+fingerprint, evidence.Input{ItemID: id, Fingerprint: fingerprint}, 10)
	})
	ev := evidence.New(db, mail)
	operator, worker := access.Operator(), access.System()
	if _, err := mail.SetScope(ctx, operator, mailsync.ScopeInput{Days: 2, FolderIDs: []string{"Inbox", "Sent"}}); err != nil {
		t.Fatal(err)
	}
	start, err := mail.StartIntake(ctx, operator, func(ctx context.Context, tx *sql.Tx, id string) error {
		return jobs.Enqueue(ctx, tx, "intake", id, id, 100)
	})
	if err != nil {
		t.Fatal(err)
	}
	if again, err := mail.StartIntake(ctx, operator, nil); err != nil || again.ID != start.ID {
		t.Fatalf("active round differs: %v, %v", again, err)
	}
	exec := func(query string) {
		t.Helper()
		if err := db.Write(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, query); return err }); err != nil {
			t.Fatal(err)
		}
	}
	count := func(query string, want int) {
		t.Helper()
		var actual int
		if err := db.Read.QueryRowContext(ctx, query).Scan(&actual); err != nil || actual != want {
			t.Fatalf("count %q = %d, %v; want %d", query, actual, err, want)
		}
	}
	exec(`CREATE TEMP TRIGGER stop_page BEFORE UPDATE ON mail_folder_progress BEGIN SELECT RAISE(ABORT,'targeted abort'); END`)
	if _, err := mail.RunIntake(ctx, worker, start.ID); err == nil {
		t.Fatal("expected atomic page abort")
	}
	count(`SELECT count(*) FROM mailbox_items`, 0)
	count(`SELECT count(*) FROM mail_folder_memberships`, 0)
	count(`SELECT count(*) FROM jobs WHERE kind IN ('evidence','exclude')`, 0)
	count(`SELECT sum(pages) FROM mail_folder_progress`, 0)
	exec(`DROP TRIGGER stop_page`)
	round, err := mail.RunIntake(ctx, worker, start.ID)
	if err != nil || round.State != "complete" || round.Pages != 2 {
		t.Fatalf("round %#v, %v", round, err)
	}
	count(`SELECT count(*) FROM mailbox_items`, 5)
	count(`SELECT count(*) FROM mail_folder_memberships`, 6)
	count(`SELECT count(*) FROM jobs WHERE kind='evidence'`, 4)
	count(`SELECT count(*) FROM jobs WHERE kind='exclude'`, 1)
	if graph.bodyCalls != 0 {
		t.Fatalf("intake performed %d body reads", graph.bodyCalls)
	}
	var ids = make(map[string]string)
	rows, err := db.Read.QueryContext(ctx, `SELECT immutable_id,id FROM mailbox_items`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var externalID, id string
		if err := rows.Scan(&externalID, &id); err != nil {
			t.Fatal(err)
		}
		ids[externalID] = id
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	fetch := func(id string) evidence.Detail {
		t.Helper()
		d, err := ev.Fetch(ctx, operator, ids[id])
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	origin := fetch("CaseA")
	copy := fetch("caseA")
	if origin.LogicalEmailID != copy.LogicalEmailID || len(origin.Item.FolderIDs) != 2 || !origin.Item.SentAt.Equal(graph.mailDate) {
		t.Fatalf("identity, memberships or date were lost: %#v", origin.Item)
	}
	if strings.Contains(origin.Revision.BodyHTML, "tracker") || strings.Contains(origin.Revision.BodyHTML, "run()") || !strings.Contains(origin.Revision.BodyText, "work evidence") {
		t.Fatalf("unsafe or missing evidence %q", origin.Revision.BodyHTML)
	}
	reply := fetch("Reply")
	origin, err = ev.Detail(ctx, operator, origin.Item.ID)
	if err != nil || len(origin.Replies) != 1 || origin.Replies[0].ID != reply.Item.ID {
		t.Fatalf("reply query: %#v, %v", origin.Replies, err)
	}
	collision := fetch("Collision")
	if collision.LogicalEmailID == origin.LogicalEmailID || collision.IdentityState != "collision_review" {
		t.Fatalf("collision merged: %#v", collision)
	}
	before := graph.bodyCalls
	queued, err := mail.StartIntake(ctx, operator, nil)
	if err != nil {
		t.Fatal(err)
	}
	graph.mailbox = "different"
	if _, err := mail.SetScope(ctx, operator, mailsync.ScopeInput{Days: 1, FolderIDs: []string{"Other"}}); !errors.Is(err, mailsync.ErrMailboxChanged) {
		t.Fatalf("mailbox switch error = %v", err)
	}
	graph.mailbox = "operator"
	if _, err := mail.SetScope(ctx, operator, mailsync.ScopeInput{Days: 1, FolderIDs: []string{"Other"}}); err != nil {
		t.Fatal(err)
	}
	beforePages := graph.pageCalls
	if r, err := mail.RunIntake(ctx, worker, queued.ID); err != nil || r.State != "superseded" || graph.pageCalls != beforePages {
		t.Fatalf("old-scope job performed Graph I/O: %#v, %v", r, err)
	}
	if _, err := ev.Fetch(ctx, operator, ids["CaseA"]); !errors.Is(err, mailsync.ErrOutOfScope) || graph.bodyCalls != before {
		t.Fatalf("out-of-scope body fetch: %v, calls %d", err, graph.bodyCalls)
	}
	if err := mail.WithCandidate(ctx, worker, origin.Item.ID, origin.Item.Fingerprint, func(mailsync.Item) error { t.Fatal("out-of-scope item reached analysis"); return nil }); !errors.Is(err, mailsync.ErrOutOfScope) {
		t.Fatal(err)
	}
}
