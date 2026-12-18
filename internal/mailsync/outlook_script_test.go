package mailsync

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/store"
)

type mockCOMItem struct {
	ID          string          `json:"id"`
	Folder      string          `json:"folder"`
	Subject     string          `json:"subject"`
	Sender      string          `json:"sender"`
	MessageID   string          `json:"message_id"`
	ChangeKey   string          `json:"change_key"`
	Received    string          `json:"received"`
	Sent        string          `json:"sent"`
	Modified    string          `json:"modified"`
	Body        string          `json:"body"`
	Class       int             `json:"class,omitempty"`
	Attachments []mockCOMAttach `json:"attachments,omitempty"`
}

type mockCOMAttach struct {
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Data        string `json:"data"`
	Inline      bool   `json:"inline"`
}

type mockCOMState struct {
	StoreID        string           `json:"store_id"`
	ConnectionMode int              `json:"connection_mode"`
	Offline        bool             `json:"offline"`
	SentFolder     string           `json:"sent_folder"`
	Folders        []map[string]any `json:"folders"`
	Items          []*mockCOMItem   `json:"items"`
}

// powershellForTest prefers the production interpreter (Windows PowerShell
// 5.1) on Windows and pwsh elsewhere.
func powershellForTest(t *testing.T) string {
	candidates := []string{"pwsh"}
	if runtime.GOOS == "windows" {
		candidates = []string{"powershell.exe", "pwsh"}
	}
	if p := os.Getenv("MAILOPS_TEST_PWSH"); p != "" {
		candidates = []string{p}
	}
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	t.Skip("PowerShell is not installed; the real COM script check needs pwsh or powershell.exe")
	return ""
}

// TARGETED: the real read-only COM script, run by PowerShell against a mock
// Outlook object model (testdata/mockcom.ps1), honours the JSON contract:
// stable watermark paging under mid-round modification, window and message
// class filtering, the independent ID enumeration, item probes, attachment
// metadata and size-limited bytes, and connection state. Never LIVE.
func TestTARGETEDRealCOMScriptAgainstMockObjectModel(t *testing.T) {
	shell := powershellForTest(t)
	dir := t.TempDir()
	mock, err := os.ReadFile(filepath.Join("testdata", "mockcom.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "run.ps1")
	// UTF-8 BOM so Windows PowerShell 5.1 reads the file as UTF-8.
	if err := os.WriteFile(script, append([]byte("\ufeff"), append(append(mock, '\n'), []byte(outlookCOMScript)...)...), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	ts := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	state := &mockCOMState{StoreID: "00STORE", ConnectionMode: 300, SentFolder: "00F2", Folders: []map[string]any{{"id": "00F1", "name": "Inbox"}, {"id": "00F2", "name": "Sent Items"}}}
	for i := range 110 {
		state.Items = append(state.Items, &mockCOMItem{ID: fmt.Sprintf("00I%03d", i), Folder: "00F1", Subject: fmt.Sprintf("Item %d", i), Sender: "s@example.invalid",
			MessageID: fmt.Sprintf("<i%d@example.invalid>", i), ChangeKey: "k1", Received: ts(-time.Hour), Sent: ts(-time.Hour), Modified: ts(time.Duration(i-200) * time.Minute), Body: "body"})
	}
	large := bytes.Repeat([]byte("0123456789"), 2000) // 20 KB: beyond PropertyAccessor
	state.Items[0].Attachments = []mockCOMAttach{
		{Name: "a.txt", ContentType: "text/plain", Data: base64.StdEncoding.EncodeToString([]byte("hello attachment"))},
		{Name: "large.bin", ContentType: "application/octet-stream", Data: base64.StdEncoding.EncodeToString(large)},
	}
	state.Items = append(state.Items,
		&mockCOMItem{ID: "00OLD", Folder: "00F1", Subject: "old", Sender: "s@example.invalid", ChangeKey: "k1", Received: ts(-40 * 24 * time.Hour), Sent: ts(-40 * 24 * time.Hour), Modified: ts(-time.Minute), Body: "old"},
		&mockCOMItem{ID: "00APPT", Folder: "00F1", Subject: "meeting", Class: 26, ChangeKey: "k1", Received: ts(-time.Hour), Modified: ts(-time.Minute)})
	statePath := filepath.Join(dir, "state.json")
	var calls int
	runScript := func(ctx context.Context, request []byte) ([]byte, error) {
		calls++
		raw, err := json.Marshal(state)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(statePath, raw, 0o600); err != nil {
			return nil, err
		}
		cmd := exec.CommandContext(ctx, shell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script)
		cmd.Env = append(os.Environ(), "MAILOPS_MOCK_COM="+statePath)
		cmd.Stdin = bytes.NewReader(request)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("%v: %s", err, stderr.String())
		}
		return bytes.TrimSpace(out), nil
	}
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	o := NewOutlookCOMWithExec("00STORE", runScript)
	if err := o.InitScratch(db); err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(db.Dir, attachmentScratchSubdir)
	m := outlookMailbox("00STORE")

	if synced, mode, err := o.cacheState(ctx); err != nil || synced || mode != "disconnected" {
		t.Fatalf("cache state = %v %q %v", synced, mode, err)
	}
	state.ConnectionMode = 800
	if synced, _, err := o.cacheState(ctx); err != nil || !synced {
		t.Fatalf("cache state online = %v %v", synced, err)
	}

	// Baseline round: two pages; between them an already returned item is
	// modified and a new one arrives.
	windowStart := now.Add(-7 * 24 * time.Hour)
	cursor, err := o.beginSync("00F1", "", windowStart, 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	pages := 0
	for {
		page, err := o.syncPage(ctx, m, "00F1", EventReceived, cursor, windowStart)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, msg := range page.Messages {
			seen[msg.ID]++
		}
		if pages == 1 {
			state.Items[2].Modified, state.Items[2].ChangeKey = ts(time.Minute), "k2"
			state.Items = append(state.Items, &mockCOMItem{ID: "00NEW", Folder: "00F1", Subject: "new", Sender: "s@example.invalid", MessageID: "<new@example.invalid>",
				ChangeKey: "k1", Received: ts(0), Sent: ts(0), Modified: ts(2 * time.Minute), Body: "new"})
		}
		if page.Final != "" {
			cursor = page.Final
			break
		}
		cursor = page.Next
	}
	if pages != 2 || len(seen) != 111 || seen["00NEW"] != 1 || seen["00I002"] != 2 || seen["00OLD"] != 0 || seen["00APPT"] != 0 {
		t.Fatalf("pages=%d seen=%d new=%d modified=%d old=%d appt=%d", pages, len(seen), seen["00NEW"], seen["00I002"], seen["00OLD"], seen["00APPT"])
	}
	// The next round resumes after the committed watermark minus overlap.
	next, _ := o.beginSync("00F1", cursor, windowStart, time.Minute)
	page, err := o.syncPage(ctx, m, "00F1", EventReceived, next, windowStart)
	if err != nil || len(page.Messages) != 2 || page.Final == "" {
		t.Fatalf("incremental round = %d messages, final %q, %v", len(page.Messages), page.Final, err)
	}

	if sent, err := o.sentFolderID(ctx, m); err != nil || sent != "00F2" {
		t.Fatalf("sent folder = %q, %v", sent, err)
	}
	// Sent Items: sent before the window but saved (received) inside it.
	state.Items = append(state.Items, &mockCOMItem{ID: "00SENTOLD", Folder: "00F2", Subject: "old send", Sender: "s@example.invalid", ChangeKey: "k1",
		Received: ts(-time.Hour), Sent: ts(-30 * 24 * time.Hour), Modified: ts(-time.Hour), Body: "x"})
	sentRefs, _, err := o.enumerate(ctx, m, "00F2", EventSent, windowStart, now.Add(time.Hour), "")
	if err != nil || len(sentRefs) != 0 {
		t.Fatalf("Sent Items enumeration by sent time = %d refs, %v", len(sentRefs), err)
	}
	if received, _, err := o.enumerate(ctx, m, "00F2", EventReceived, windowStart, now.Add(time.Hour), ""); err != nil || len(received) != 1 {
		t.Fatalf("control enumeration by received time = %d refs, %v", len(received), err)
	}
	refs, _, err := o.enumerate(ctx, m, "00F1", EventReceived, windowStart, now.Add(time.Hour), "")
	if err != nil || len(refs) != 111 {
		t.Fatalf("enumeration = %d refs, %v", len(refs), err)
	}
	if msg, err := o.item(ctx, m, "00NEW"); err != nil || msg.ParentFolderID != "00F1" || msg.InternetMessageID != "<new@example.invalid>" {
		t.Fatalf("item = %+v, %v", msg, err)
	}
	var failure *Failure
	if _, err := o.item(ctx, m, "00GONE"); !errors.As(err, &failure) || failure.Kind != FailureMissing {
		t.Fatalf("missing item = %v", err)
	}
	body, err := o.messageBody(ctx, m, "00F1", "00I000")
	if err != nil || len(body.Attachments) != 2 || body.Attachments[0].Name != "a.txt" || body.Attachments[0].Size != 16 || !body.HasAttachments {
		t.Fatalf("body attachments = %+v, %v", body.Attachments, err)
	}
	data, err := o.attachment(ctx, m, "00F1", "00I000", body.Attachments[0].ID, MaxAttachmentBytes)
	if err != nil || string(data) != "hello attachment" {
		t.Fatalf("attachment = %q, %v", data, err)
	}
	if _, err := o.attachment(ctx, m, "00F1", "00I000", body.Attachments[0].ID, 4); !errors.As(err, &failure) || failure.Kind != FailureTooLarge {
		t.Fatalf("oversized attachment = %v", err)
	}
	// Beyond the PropertyAccessor limit the script saves to the private
	// per-request directory, reads and deletes; nothing is left behind.
	data, err = o.attachment(ctx, m, "00F1", "00I000", body.Attachments[1].ID, MaxAttachmentBytes)
	if err != nil || !bytes.Equal(data, large) {
		t.Fatalf("large attachment = %d bytes, %v", len(data), err)
	}
	if _, err := o.attachment(ctx, m, "00F1", "00I000", body.Attachments[1].ID, 10000); !errors.As(err, &failure) || failure.Kind != FailureTooLarge {
		t.Fatalf("large attachment over the limit = %v", err)
	}
	if left, _ := os.ReadDir(scratch); len(left) != 0 {
		t.Fatalf("scratch directory not cleaned: %v", left)
	}
	t.Logf("%d PowerShell invocations via %s", calls, shell)
}
