package mailsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const outlookCOMTenant = "outlook-com"

type outlookExecFunc func(ctx context.Context, req outlookRequest) ([]byte, error)

// OutlookCOM reads mail strictly read-only from a pinned Windows Classic
// Outlook store via built-in PowerShell COM automation (ADR 0013).
type OutlookCOM struct {
	storeID string
	exec    outlookExecFunc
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
	Op       string `json:"op"`
	StoreID  string `json:"store_id,omitempty"`
	FolderID string `json:"folder_id,omitempty"`
	ItemID   string `json:"item_id,omitempty"`
	Start    string `json:"start,omitempty"`
	End      string `json:"end,omitempty"`
	Offset   int    `json:"offset,omitempty"`
	Limit    int    `json:"limit,omitempty"`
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
}

type outlookMessagesResponse struct {
	OK        bool                `json:"ok"`
	ErrorKind string              `json:"error_kind,omitempty"`
	Detail    string              `json:"detail,omitempty"`
	Messages  []outlookRawMessage `json:"messages,omitempty"`
	HasMore   bool                `json:"has_more,omitempty"`
	NextOff   int                 `json:"next_offset,omitempty"`
}

type outlookBodyResponse struct {
	OK               bool   `json:"ok"`
	ErrorKind        string `json:"error_kind,omitempty"`
	Detail           string `json:"detail,omitempty"`
	ID               string `json:"id,omitempty"`
	FolderID         string `json:"folder_id,omitempty"`
	ChangeKey        string `json:"change_key,omitempty"`
	ContentType      string `json:"content_type,omitempty"`
	Content          string `json:"content,omitempty"`
	InReplyTo        string `json:"in_reply_to,omitempty"`
	References       string `json:"references,omitempty"`
	TransportHeaders string `json:"transport_headers,omitempty"`
}

func NewOutlookCOM(storeID string) *OutlookCOM {
	return &OutlookCOM{storeID: strings.TrimSpace(storeID), exec: runOutlookCOM}
}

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

func (o *OutlookCOM) messages(ctx context.Context, expected Mailbox, folder string, start, end time.Time, next string) ([]graphMessage, string, error) {
	if expected != outlookMailbox(o.storeID) {
		return nil, "", &Failure{Kind: FailureDenied}
	}
	if !validGraphID(folder) {
		return nil, "", &Failure{Kind: FailureInvalid}
	}
	offset := 0
	if next != "" {
		rawOff, ok := strings.CutPrefix(next, "offset:")
		if !ok {
			return nil, "", &Failure{Kind: FailureInvalid, Detail: "invalid Classic Outlook continuation cursor"}
		}
		n, err := strconv.Atoi(rawOff)
		if err != nil || n <= 0 {
			return nil, "", &Failure{Kind: FailureInvalid, Detail: "invalid Classic Outlook continuation cursor"}
		}
		offset = n
	}
	raw, err := o.call(ctx, outlookRequest{
		Op:       "messages",
		FolderID: folder,
		Start:    start.UTC().Format(time.RFC3339Nano),
		End:      end.UTC().Format(time.RFC3339Nano),
		Offset:   offset,
		Limit:    50,
	})
	if err != nil {
		return nil, "", err
	}
	var resp outlookMessagesResponse
	if json.Unmarshal(raw, &resp) != nil {
		return nil, "", &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned malformed message list"}
	}
	if !resp.OK {
		return nil, "", outlookFailure(resp.ErrorKind, resp.Detail)
	}
	out := make([]graphMessage, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		if !validGraphID(m.ID) {
			return nil, "", &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned an invalid item ID"}
		}
		msgID, headers := mergeCorrelationHeaders(m.InternetMessageID, m.InReplyTo, m.References, m.TransportHeaders)
		gm := graphMessage{
			ID:                m.ID,
			ChangeKey:         m.ChangeKey,
			Subject:           m.Subject,
			InternetMessageID: msgID,
			Sent:              m.SentAt,
			Received:          m.ReceivedAt,
			IsDraft:           m.IsDraft,
			Headers:           headers,
		}
		gm.From.Email.Address = m.Sender
		out = append(out, gm)
	}
	var cont string
	if resp.HasMore {
		if resp.NextOff <= offset {
			return nil, "", &Failure{Kind: FailureInvalid, Detail: "Classic Outlook pagination did not advance"}
		}
		cont = fmt.Sprintf("offset:%d", resp.NextOff)
	}
	return out, cont, nil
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
	contentType := strings.ToLower(strings.TrimSpace(resp.ContentType))
	if contentType != "html" && contentType != "text" {
		contentType = "text"
	}
	_, headers := mergeCorrelationHeaders("", resp.InReplyTo, resp.References, resp.TransportHeaders)
	msg := graphMessage{
		ID:             resp.ID,
		ChangeKey:      resp.ChangeKey,
		ParentFolderID: resp.FolderID,
		Headers:        headers,
	}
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
