package mailsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/cyljacky02/fumeki/internal/store"
)

const outlookCOMTenant = "outlook-com"

type outlookExecFunc func(ctx context.Context, req outlookRequest) ([]byte, error)

// OutlookCOM reads mail strictly read-only from a pinned Windows Classic
// Outlook store via built-in PowerShell COM automation (ADR 0013).
type OutlookCOM struct {
	storeID string
	exec    outlookExecFunc
	// scratchDB owns the private subdirectory under db.Dir for attachments too
	// large for PropertyAccessor (ADR 0012 + ADR 0013 addendum).
	scratchDB     *store.DB
	scratchSubdir string
	scratchErr    error
}

type OutlookStore struct {
	StoreID     string `json:"store_id"`
	DisplayName string `json:"display_name"`
}

type OutlookStatus struct {
	Ready          bool   `json:"ready"`
	StoreName      string `json:"store_name,omitempty"`
	OutlookVersion string `json:"outlook_version,omitempty"`
}

type outlookRequest struct {
	Op              string `json:"op"`
	StoreID         string `json:"store_id,omitempty"`
	FolderID        string `json:"folder_id,omitempty"`
	ItemID          string `json:"item_id,omitempty"`
	Start           string `json:"start,omitempty"`
	End             string `json:"end,omitempty"`
	AfterMod        string `json:"after_mod,omitempty"`
	AfterID         string `json:"after_id,omitempty"`
	Limit           int64  `json:"limit,omitempty"`
	AttachmentIndex int    `json:"attachment_index,omitempty"`
	SaveDir         string `json:"save_dir,omitempty"`
	EventField      string `json:"event_field,omitempty"`
}

type outlookStoresResponse struct {
	OK        bool           `json:"ok"`
	ErrorKind string         `json:"error_kind,omitempty"`
	Detail    string         `json:"detail,omitempty"`
	Stores    []OutlookStore `json:"stores,omitempty"`
}

type outlookStatusResponse struct {
	OK         bool   `json:"ok"`
	ErrorKind  string `json:"error_kind,omitempty"`
	Detail     string `json:"detail,omitempty"`
	StoreID    string `json:"store_id,omitempty"`
	StoreName  string `json:"store_name,omitempty"`
	OutlookVer string `json:"outlook_version,omitempty"`
	// Namespace.ExchangeConnectionMode (-1 when unreadable) and Namespace.Offline.
	ConnectionMode int  `json:"connection_mode"`
	Offline        bool `json:"offline"`
}

type outlookFoldersResponse struct {
	OK        bool     `json:"ok"`
	ErrorKind string   `json:"error_kind,omitempty"`
	Detail    string   `json:"detail,omitempty"`
	Folders   []Folder `json:"folders,omitempty"`
}

type outlookRawMessage struct {
	ID                string `json:"id"`
	ChangeKey         string `json:"change_key"`
	Subject           string `json:"subject"`
	Sender            string `json:"sender"`
	InternetMessageID string `json:"internet_message_id"`
	InReplyTo         string `json:"in_reply_to"`
	References        string `json:"references"`
	TransportHeaders  string `json:"transport_headers"`
	SentAt            string `json:"sent_at"`
	ReceivedAt        string `json:"received_at"`
	IsDraft           bool   `json:"is_draft"`
	HasAttachments    bool   `json:"has_attachments"`
	Size              int64  `json:"size,omitempty"`
	FolderID          string `json:"folder_id,omitempty"`
	CreatedAt         string `json:"created_at,omitempty"`
}

type outlookMessagesResponse struct {
	OK        bool                `json:"ok"`
	ErrorKind string              `json:"error_kind,omitempty"`
	Detail    string              `json:"detail,omitempty"`
	Messages  []outlookRawMessage `json:"messages,omitempty"`
	HasMore   bool                `json:"has_more,omitempty"`
	NextMod   string              `json:"next_mod,omitempty"`
	NextID    string              `json:"next_id,omitempty"`
}

type outlookRef struct {
	ID         string `json:"id"`
	ReceivedAt string `json:"received_at"`
	SentAt     string `json:"sent_at"`
}

type outlookIDsResponse struct {
	OK        bool         `json:"ok"`
	ErrorKind string       `json:"error_kind,omitempty"`
	Detail    string       `json:"detail,omitempty"`
	Refs      []outlookRef `json:"refs,omitempty"`
}

type outlookAttachment struct {
	Index       int    `json:"index"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	IsInline    bool   `json:"is_inline"`
}

type outlookAttachmentResponse struct {
	OK        bool   `json:"ok"`
	ErrorKind string `json:"error_kind,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Content   string `json:"content,omitempty"`
}

type outlookBodyResponse struct {
	OK               bool                `json:"ok"`
	ErrorKind        string              `json:"error_kind,omitempty"`
	Detail           string              `json:"detail,omitempty"`
	ID               string              `json:"id,omitempty"`
	FolderID         string              `json:"folder_id,omitempty"`
	ChangeKey        string              `json:"change_key,omitempty"`
	ContentType      string              `json:"content_type,omitempty"`
	Content          string              `json:"content,omitempty"`
	InReplyTo        string              `json:"in_reply_to,omitempty"`
	References       string              `json:"references,omitempty"`
	TransportHeaders string              `json:"transport_headers,omitempty"`
	Attachments      []outlookAttachment `json:"attachments,omitempty"`
	// Business metadata as of the body read, for the stale-observation check.
	Subject           string `json:"subject,omitempty"`
	Sender            string `json:"sender,omitempty"`
	InternetMessageID string `json:"internet_message_id,omitempty"`
	SentAt            string `json:"sent_at,omitempty"`
	ReceivedAt        string `json:"received_at,omitempty"`
	IsDraft           bool   `json:"is_draft,omitempty"`
	Size              int64  `json:"size,omitempty"`
}

func NewOutlookCOM(storeID string) *OutlookCOM {
	return &OutlookCOM{storeID: strings.TrimSpace(storeID), exec: runOutlookCOM}
}

// OutlookExec runs one request of the read-only Classic Outlook COM JSON
// contract (the PowerShell script's stdin/stdout). It is the TARGETED seam.
type OutlookExec func(ctx context.Context, request []byte) ([]byte, error)

// NewOutlookCOMWithExec builds the adapter over an injected executor.
func NewOutlookCOMWithExec(storeID string, exec OutlookExec) *OutlookCOM {
	return &OutlookCOM{storeID: strings.TrimSpace(storeID), exec: func(ctx context.Context, req outlookRequest) ([]byte, error) {
		payload, err := json.Marshal(req)
		if err != nil {
			return nil, &Failure{Kind: FailureInvalid}
		}
		return exec(ctx, payload)
	}}
}

// OutlookMailbox is the Mailbox identity bound to a Classic Outlook store.
func OutlookMailbox(storeID string) Mailbox { return outlookMailbox(storeID) }

// ListOutlookStores discovers available Classic Outlook stores on Windows for setup.
func ListOutlookStores(ctx context.Context) ([]OutlookStore, error) {
	raw, err := runOutlookCOM(ctx, outlookRequest{Op: "stores"})
	if err != nil {
		return nil, err
	}
	var resp outlookStoresResponse
	if json.Unmarshal(raw, &resp) != nil {
		return nil, &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned malformed store list"}
	}
	if !resp.OK {
		return nil, outlookFailure(resp.ErrorKind, resp.Detail)
	}
	return resp.Stores, nil
}

func outlookMailbox(storeID string) Mailbox {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(storeID))))
	return Mailbox{TenantID: outlookCOMTenant, ID: hex.EncodeToString(sum[:])}
}

func (o *OutlookCOM) call(ctx context.Context, req outlookRequest) ([]byte, error) {
	if o == nil || o.storeID == "" {
		return nil, &Failure{Kind: FailureNotConfigured, Detail: "configure Classic Outlook with mailops setup -source outlook-com"}
	}
	fn := o.exec
	if fn == nil {
		fn = runOutlookCOM
	}
	req.StoreID = o.storeID
	return fn(ctx, req)
}

func (o *OutlookCOM) Status(ctx context.Context) (OutlookStatus, error) {
	raw, err := o.call(ctx, outlookRequest{Op: "status"})
	if err != nil {
		return OutlookStatus{}, err
	}
	var resp outlookStatusResponse
	if json.Unmarshal(raw, &resp) != nil {
		return OutlookStatus{}, &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned malformed status"}
	}
	if !resp.OK {
		return OutlookStatus{}, outlookFailure(resp.ErrorKind, resp.Detail)
	}
	if !strings.EqualFold(strings.TrimSpace(resp.StoreID), o.storeID) {
		return OutlookStatus{}, &Failure{Kind: FailureDenied, Detail: "Classic Outlook store identity mismatch"}
	}
	return OutlookStatus{Ready: true, StoreName: resp.StoreName, OutlookVersion: resp.OutlookVer}, nil
}

func (o *OutlookCOM) mailbox(ctx context.Context) (Mailbox, error) {
	if _, err := o.Status(ctx); err != nil {
		return Mailbox{}, err
	}
	return outlookMailbox(o.storeID), nil
}

func (o *OutlookCOM) folders(ctx context.Context, expected Mailbox) ([]Folder, error) {
	if expected != outlookMailbox(o.storeID) {
		return nil, &Failure{Kind: FailureDenied}
	}
	raw, err := o.call(ctx, outlookRequest{Op: "folders"})
	if err != nil {
		return nil, err
	}
	var resp outlookFoldersResponse
	if json.Unmarshal(raw, &resp) != nil {
		return nil, &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned malformed folder list"}
	}
	if !resp.OK {
		return nil, outlookFailure(resp.ErrorKind, resp.Detail)
	}
	out := make([]Folder, 0, len(resp.Folders))
	seen := make(map[string]bool)
	for _, f := range resp.Folders {
		if !validGraphID(f.ID) {
			return nil, &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned an invalid folder ID"}
		}
		if seen[f.ID] {
			continue
		}
		seen[f.ID] = true
		out = append(out, f)
	}
	return out, nil
}

// messages pages a date range with the same stable watermark scan as
// incremental sync. Backfill uses it; it never advances a checkpoint.
func (o *OutlookCOM) messages(ctx context.Context, expected Mailbox, folder, eventField string, start, end time.Time, next string) ([]graphMessage, string, error) {
	if next == "" {
		var err error
		if next, err = o.beginSync(folder, "", start, 0); err != nil {
			return nil, "", err
		}
	}
	page, err := o.scan(ctx, expected, folder, eventField, next, start, end)
	if err != nil {
		return nil, "", err
	}
	return page.Messages, page.Next, nil
}

func (o *OutlookCOM) messageBody(ctx context.Context, expected Mailbox, folder, id string) (graphMessage, error) {
	if expected != outlookMailbox(o.storeID) {
		return graphMessage{}, &Failure{Kind: FailureDenied}
	}
	if !validGraphID(folder) || !validGraphID(id) {
		return graphMessage{}, &Failure{Kind: FailureInvalid}
	}
	raw, err := o.call(ctx, outlookRequest{Op: "body", FolderID: folder, ItemID: id})
	if err != nil {
		return graphMessage{}, err
	}
	var resp outlookBodyResponse
	if json.Unmarshal(raw, &resp) != nil {
		return graphMessage{}, &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned malformed body response"}
	}
	if !resp.OK {
		return graphMessage{}, outlookFailure(resp.ErrorKind, resp.Detail)
	}
	if resp.FolderID != "" && resp.FolderID != folder {
		return graphMessage{}, &Failure{Kind: FailureMissing}
	}
	if resp.ID != id || resp.ChangeKey == "" {
		return graphMessage{}, &Failure{Kind: FailureInvalid}
	}
	attachments := make([]AttachmentMeta, 0, len(resp.Attachments))
	for _, a := range resp.Attachments {
		if a.Index < 1 {
			return graphMessage{}, &Failure{Kind: FailureInvalid}
		}
		attachments = append(attachments, AttachmentMeta{ID: "idx-" + strconv.Itoa(a.Index), Name: a.Name, ContentType: a.ContentType, Size: a.Size, IsInline: a.IsInline})
	}
	contentType := strings.ToLower(strings.TrimSpace(resp.ContentType))
	if contentType != "html" && contentType != "text" {
		contentType = "text"
	}
	msgID, headers := mergeCorrelationHeaders(resp.InternetMessageID, resp.InReplyTo, resp.References, resp.TransportHeaders)
	msg := graphMessage{
		ID:                resp.ID,
		ChangeKey:         resp.ChangeKey,
		ParentFolderID:    resp.FolderID,
		Subject:           resp.Subject,
		InternetMessageID: msgID,
		Sent:              resp.SentAt,
		Received:          resp.ReceivedAt,
		IsDraft:           resp.IsDraft,
		Headers:           headers,
		HasAttachments:    len(attachments) > 0,
		MessageSize:       resp.Size,
		Attachments:       attachments,
	}
	msg.From.Email.Address = resp.Sender
	msg.Body = &struct {
		ContentType string `json:"contentType"`
		Content     string `json:"content"`
	}{ContentType: contentType, Content: resp.Content}
	return msg, nil
}

func outlookFailure(kind, detail string) *Failure {
	f := &Failure{Kind: FailureUnavailable, Detail: detail}
	switch kind {
	case "not_found":
		f.Kind = FailureMissing
	case "permission_denied":
		f.Kind = FailureDenied
	case "invalid_response":
		f.Kind = FailureInvalid
	case "too_large":
		f.Kind = FailureTooLarge
	}
	if f.Detail == "" && f.Kind == FailureUnavailable {
		f.Detail = "Classic Outlook desktop is unavailable; ensure Classic Outlook is open and signed in"
	}
	return f
}

func mergeCorrelationHeaders(directMsgID, directInReplyTo, directRefs, transportHeaders string) (string, []Header) {
	parsedMsgID, parsedHeaders := parseTransportHeaders(transportHeaders)
	msgID := strings.TrimSpace(directMsgID)
	if msgID == "" {
		msgID = parsedMsgID
	}
	var inReplyTo, refs string
	for _, h := range parsedHeaders {
		switch strings.ToLower(h.Name) {
		case "in-reply-to":
			if inReplyTo == "" {
				inReplyTo = h.Value
			}
		case "references":
			if refs == "" {
				refs = h.Value
			}
		}
	}
	if v := strings.TrimSpace(directInReplyTo); v != "" {
		inReplyTo = v
	}
	if v := strings.TrimSpace(directRefs); v != "" {
		refs = v
	}
	var out []Header
	if inReplyTo != "" {
		out = append(out, Header{Name: "In-Reply-To", Value: inReplyTo})
	}
	if refs != "" {
		out = append(out, Header{Name: "References", Value: refs})
	}
	return msgID, out
}

// parseTransportHeaders unfolds RFC 5322 headers and retains only Message-ID,
// In-Reply-To, and References. All other transport headers are discarded.
func parseTransportHeaders(raw string) (string, []Header) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	var unfolded []string
	for line := range strings.SplitSeq(normalized, "\n") {
		if line == "" {
			break
		}
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(unfolded) > 0 {
			unfolded[len(unfolded)-1] += " " + strings.TrimSpace(line)
			continue
		}
		unfolded = append(unfolded, line)
	}
	var msgID string
	var headers []Header
	for _, line := range unfolded {
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "message-id":
			if msgID == "" {
				msgID = value
			}
		case "in-reply-to":
			headers = append(headers, Header{Name: "In-Reply-To", Value: value})
		case "references":
			headers = append(headers, Header{Name: "References", Value: value})
		}
	}
	return msgID, headers
}
