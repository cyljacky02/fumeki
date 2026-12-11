package mailsync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/audit"
	"github.com/cyljacky02/fumeki/internal/store"
)

func TestParseTransportHeadersExtractsOnlyFoldedCorrelationHeaders(t *testing.T) {
	raw := "Received: from mail.example.internal\r\n" +
		"\tby mx.example.internal; Fri, 11 Dec 2026 07:00:00 +0000\r\n" +
		"Message-ID: <msg-2@example.internal>\r\n" +
		"In-Reply-To: <msg-1@example.internal>\r\n" +
		"References: <msg-0@example.internal>\r\n" +
		" <msg-1@example.internal>\r\n" +
		"X-Secret-Header: do-not-keep\r\n" +
		"\r\n"
	msgID, headers := parseTransportHeaders(raw)
	if msgID != "<msg-2@example.internal>" {
		t.Fatalf("msgID = %q", msgID)
	}
	if len(headers) != 2 {
		t.Fatalf("headers = %+v, want exactly 2 correlation headers", headers)
	}
	want := []Header{
		{Name: "In-Reply-To", Value: "<msg-1@example.internal>"},
		{Name: "References", Value: "<msg-0@example.internal> <msg-1@example.internal>"},
	}
	if !slices.Equal(headers, want) {
		t.Fatalf("headers = %+v, want %+v", headers, want)
	}
}

func TestOutlookCOMAdapterEndToEndIntakeAndReplyHeaders(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"), audit.Schema, Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const storeID = "0000000038A1BB1005E5101AA1BB08002B2A56C20000454D534D44422E444C4C"
	now := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)

	src := NewOutlookCOM(storeID)
	src.exec = func(_ context.Context, req outlookRequest) ([]byte, error) {
		if req.StoreID != storeID {
			return nil, errors.New("unexpected store_id")
		}
		switch req.Op {
		case "status":
			return json.Marshal(outlookStatusResponse{
				OK:         true,
				StoreID:    storeID,
				StoreName:  "alice@example.invalid",
				OutlookVer: "16.0.0.17928",
			})
		case "folders":
			return json.Marshal(outlookFoldersResponse{
				OK: true,
				Folders: []Folder{
					{ID: "00000000INBOX01", Name: "Inbox"},
					{ID: "00000000SENT01", Name: "Sent Items"},
				},
			})
		case "messages":
			switch req.FolderID {
			case "00000000INBOX01":
				if req.Offset == 0 {
					return json.Marshal(outlookMessagesResponse{
						OK:      true,
						HasMore: true,
						NextOff: 1,
						Messages: []outlookRawMessage{{
							ID:                "00000000MSG001",
							ChangeKey:         "ck-1",
							Subject:           "Invoice mismatch",
							Sender:            "customer@example.invalid",
							InternetMessageID: "<orig@example.invalid>",
							ReceivedAt:        now.Format(time.RFC3339),
							SentAt:            now.Format(time.RFC3339),
						}},
					})
				}
				return json.Marshal(outlookMessagesResponse{
					OK:      true,
					HasMore: false,
					Messages: []outlookRawMessage{{
						ID:        "00000000DRAFT1",
						ChangeKey: "ck-d1",
						Subject:   "Unsent draft",
						Sender:    "alice@example.invalid",
						IsDraft:   true,
						SentAt:    now.Format(time.RFC3339),
					}},
				})
			case "00000000SENT01":
				// Mirrors live spike: Sent Items has PR_TRANSPORT_MESSAGE_HEADERS
				// carrying In-Reply-To even when direct MAPI In-Reply-To is empty.
				return json.Marshal(outlookMessagesResponse{
					OK:      true,
					HasMore: false,
					Messages: []outlookRawMessage{{
						ID:               "00000000REPLY1",
						ChangeKey:        "ck-r1",
						Subject:          "Re: Invoice mismatch",
						Sender:           "alice@example.invalid",
						SentAt:           now.Add(10 * time.Minute).Format(time.RFC3339),
						TransportHeaders: "Message-ID: <reply@example.invalid>\r\nIn-Reply-To: <orig@example.invalid>\r\n",
					}},
				})
			}
		case "body":
			if req.ItemID == "00000000MSG001" && req.FolderID == "00000000INBOX01" {
				return json.Marshal(outlookBodyResponse{
					OK:          true,
					ID:          "00000000MSG001",
					FolderID:    "00000000INBOX01",
					ChangeKey:   "ck-1",
					ContentType: "html",
					Content:     "<p>Please check invoice 99</p>",
				})
			}
			return json.Marshal(outlookBodyResponse{OK: false, ErrorKind: "not_found"})
		}
		return nil, errors.New("unexpected op")
	}

	var capturedHeaders [][]Header
	svc := New(db, src, func(_ context.Context, _ *sql.Tx, _, _, _ string, headers []Header) error {
		if len(headers) > 0 {
			capturedHeaders = append(capturedHeaders, headers)
		}
		return nil
	})
	op := access.Operator()

	folders, err := svc.Folders(ctx, op)
	if err != nil || len(folders) != 2 {
		t.Fatalf("Folders = %+v, %v", folders, err)
	}
	if _, err := svc.SetScope(ctx, op, ScopeInput{FolderIDs: []string{"00000000INBOX01", "00000000SENT01"}, Days: 7}); err != nil {
		t.Fatal(err)
	}
	round, err := svc.Intake(ctx, op)
	if err != nil || round.State != "complete" || round.Pages != 3 || round.Items != 3 {
		t.Fatalf("Intake = %+v, %v", round, err)
	}
	if len(capturedHeaders) != 1 || capturedHeaders[0][0].Name != "In-Reply-To" || capturedHeaders[0][0].Value != "<orig@example.invalid>" {
		t.Fatalf("reply headers from Sent Items transport headers = %+v", capturedHeaders)
	}
	items, err := svc.List(ctx, op, 10)
	if err != nil || len(items) != 3 {
		t.Fatalf("List = %+v, %v", items, err)
	}
	var orig Item
	for _, it := range items {
		if it.Subject == "Invoice mismatch" {
			orig = it
		}
		if it.Subject == "Unsent draft" && (it.Candidate || it.Reason != "draft") {
			t.Fatalf("draft item not excluded: %+v", it)
		}
	}
	body, err := svc.FetchBody(ctx, op, orig.ID, orig.Fingerprint, "read")
	if err != nil || body.ContentType != "html" || body.Content != "<p>Please check invoice 99</p>" {
		t.Fatalf("FetchBody = %+v, %v", body, err)
	}

	// Switching to a different Outlook store must fail closed with ErrMailboxChanged.
	other := NewOutlookCOM("00000000OTHERSTORE99")
	other.exec = func(_ context.Context, req outlookRequest) ([]byte, error) {
		return json.Marshal(outlookStatusResponse{OK: true, StoreID: req.StoreID})
	}
	otherSvc := New(db, other, nil)
	if err := otherSvc.CheckMailbox(ctx, op); !errors.Is(err, ErrMailboxChanged) {
		t.Fatalf("different store CheckMailbox = %v, want ErrMailboxChanged", err)
	}

	// Invalid pagination token fails closed.
	if _, _, err := src.messages(ctx, outlookMailbox(storeID), "00000000INBOX01", now.Add(-time.Hour), now, "bad-token"); err == nil {
		t.Fatal("invalid continuation token accepted")
	}
}

func TestOutlookCOMFailsClosedOnNonWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("non-Windows fail-closed test")
	}
	src := NewOutlookCOM("00000000STORE")
	_, err := src.Status(context.Background())
	var f *Failure
	if !errors.As(err, &f) || f.Kind != FailureUnavailable {
		t.Fatalf("non-Windows Status = %v, want FailureUnavailable", err)
	}
}
