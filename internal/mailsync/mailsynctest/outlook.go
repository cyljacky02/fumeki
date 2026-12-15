// Package mailsynctest provides TARGETED test doubles at the documented
// MailSource seams. FakeOutlook is an independent Go implementation of the
// read-only Classic Outlook COM JSON contract; it is never LIVE evidence.
package mailsynctest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Attachment struct {
	Name        string
	ContentType string
	Data        []byte
	Inline      bool
	Embedded    bool
}

type Item struct {
	ID               string
	Folder           string
	Subject          string
	Sender           string
	MessageID        string
	InReplyTo        string
	TransportHeaders string
	Received         time.Time
	Sent             time.Time
	Modified         time.Time
	// Created is preserved by Move and new for a copy (Add).
	Created     time.Time
	Draft       bool
	ChangeKey   string
	Body        string
	HTML        bool
	Attachments []Attachment
	// HiddenFromScan injects an item the incremental scan misses but the
	// independent reconciliation enumeration still sees.
	HiddenFromScan bool
}

type Folder struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// FakeOutlook simulates one Classic Outlook store.
type FakeOutlook struct {
	mu      sync.Mutex
	StoreID string
	Folders []Folder
	Items   []*Item
	// ConnectionMode mirrors Namespace.ExchangeConnectionMode (800 online).
	ConnectionMode int
	Offline        bool
	// Unavailable makes every call fail like a closed or busy Outlook.
	Unavailable bool
	// SentFolder is the store's default Sent Items folder ID.
	SentFolder string
	// BeforeSync runs before each sync page is computed, with the page number.
	BeforeSync func(f *FakeOutlook, page int)
	Calls      map[string]int
	syncPages  int
	clock      func() time.Time
}

func NewFakeOutlook(storeID string, now func() time.Time, folders ...Folder) *FakeOutlook {
	return &FakeOutlook{StoreID: storeID, Folders: folders, ConnectionMode: 800, Calls: map[string]int{}, clock: now}
}

func (f *FakeOutlook) Now() time.Time { return f.clock().UTC() }

// Add stores an item; Modified defaults to now and ChangeKey to "ck-1".
func (f *FakeOutlook) Add(it *Item) *Item {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addLocked(it)
	return it
}

func (f *FakeOutlook) addLocked(it *Item) {
	if it.Modified.IsZero() {
		it.Modified = f.Now()
	}
	if it.Created.IsZero() {
		it.Created = it.Modified
	}
	if it.ChangeKey == "" {
		it.ChangeKey = "ck-1"
	}
	f.Items = append(f.Items, it)
}

// Touch simulates a metadata-only change such as marking read: the
// modification time and change key move, business fields do not.
func (f *FakeOutlook) Touch(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if it := f.find(id); it != nil {
		f.touchLocked(it)
	}
}

func (f *FakeOutlook) touchLocked(it *Item) {
	it.Modified = f.Now()
	n, _ := strconv.Atoi(strings.TrimPrefix(it.ChangeKey, "ck-"))
	it.ChangeKey = "ck-" + strconv.Itoa(n+1)
}

// Move simulates an Exchange move: EntryID changes (copy plus delete).
func (f *FakeOutlook) Move(id, folder, newID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if it := f.find(id); it != nil {
		it.Folder, it.ID = folder, newID
		f.touchLocked(it)
	}
}

// MoveResettingCreation simulates a store that also resets CreationTime on
// a move (the unverified case of the ADR 0013 P06 rule).
func (f *FakeOutlook) MoveResettingCreation(id, folder, newID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if it := f.find(id); it != nil {
		it.Folder, it.ID = folder, newID
		f.touchLocked(it)
		it.Created = it.Modified
	}
}

func (f *FakeOutlook) Delete(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, it := range f.Items {
		if it.ID == id {
			f.Items = append(f.Items[:i], f.Items[i+1:]...)
			return
		}
	}
}

func (f *FakeOutlook) find(id string) *Item {
	for _, it := range f.Items {
		if it.ID == id {
			return it
		}
	}
	return nil
}

type request struct {
	Op              string `json:"op"`
	StoreID         string `json:"store_id"`
	FolderID        string `json:"folder_id"`
	ItemID          string `json:"item_id"`
	Start           string `json:"start"`
	End             string `json:"end"`
	AfterMod        string `json:"after_mod"`
	AfterID         string `json:"after_id"`
	Limit           int64  `json:"limit"`
	AttachmentIndex int    `json:"attachment_index"`
	EventField      string `json:"event_field"`
}

// event is the folder's boundary time: sent for Sent Items, else received.
func (r request) event(it *Item) time.Time {
	if r.EventField == "sent" {
		return it.Sent
	}
	return it.Received
}

type message struct {
	ID               string `json:"id"`
	ChangeKey        string `json:"change_key"`
	Subject          string `json:"subject"`
	Sender           string `json:"sender"`
	MessageID        string `json:"internet_message_id"`
	InReplyTo        string `json:"in_reply_to"`
	TransportHeaders string `json:"transport_headers"`
	SentAt           string `json:"sent_at"`
	ReceivedAt       string `json:"received_at"`
	IsDraft          bool   `json:"is_draft"`
	HasAttachments   bool   `json:"has_attachments"`
	Size             int64  `json:"size,omitempty"`
	FolderID         string `json:"folder_id,omitempty"`
	CreatedAt        string `json:"created_at,omitempty"`
}

func itemSize(it *Item) int64 {
	n := int64(len(it.Body))
	for _, a := range it.Attachments {
		n += int64(len(a.Data))
	}
	return n
}

func utc(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func toMessage(it *Item) message {
	return message{ID: it.ID, ChangeKey: it.ChangeKey, Subject: it.Subject, Sender: it.Sender, MessageID: it.MessageID, InReplyTo: it.InReplyTo,
		TransportHeaders: it.TransportHeaders, SentAt: utc(it.Sent), ReceivedAt: utc(it.Received), IsDraft: it.Draft, HasAttachments: len(it.Attachments) > 0, Size: itemSize(it), CreatedAt: utc(it.Created)}
}

func fail(kind, detail string) ([]byte, error) {
	return json.Marshal(map[string]any{"ok": false, "error_kind": kind, "detail": detail})
}

func within(t, start, end time.Time) bool {
	return !t.IsZero() && !t.Before(start) && (end.IsZero() || !t.After(end))
}

// Exec implements mailsync.OutlookExec.
func (f *FakeOutlook) Exec(_ context.Context, raw []byte) ([]byte, error) {
	var req request
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.Calls[req.Op]++
	unavailable := f.Unavailable
	f.mu.Unlock()
	if req.StoreID != f.StoreID {
		return nil, errors.New("unexpected store")
	}
	if unavailable {
		return fail("unavailable", "")
	}
	if req.Op == "sync" && f.BeforeSync != nil {
		f.syncPages++
		f.BeforeSync(f, f.syncPages)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch req.Op {
	case "status":
		return json.Marshal(map[string]any{"ok": true, "store_id": f.StoreID, "store_name": "fake", "outlook_version": "16.0", "connection_mode": f.ConnectionMode, "offline": f.Offline})
	case "sentfolder":
		if f.SentFolder == "" {
			return fail("not_found", "no Sent Items folder")
		}
		return json.Marshal(map[string]any{"ok": true, "folder_id": f.SentFolder})
	case "folders":
		return json.Marshal(map[string]any{"ok": true, "folders": f.Folders})
	case "sync":
		start, _ := time.Parse(time.RFC3339Nano, req.Start)
		var end time.Time
		if req.End != "" {
			end, _ = time.Parse(time.RFC3339Nano, req.End)
		}
		afterMod, _ := time.Parse(time.RFC3339Nano, req.AfterMod)
		var candidates []*Item
		for _, it := range f.Items {
			if it.Folder != req.FolderID || it.HiddenFromScan {
				continue
			}
			if it.Modified.After(afterMod) || (it.Modified.Equal(afterMod) && it.ID > req.AfterID) {
				candidates = append(candidates, it)
			}
		}
		sort.Slice(candidates, func(i, j int) bool {
			if !candidates[i].Modified.Equal(candidates[j].Modified) {
				return candidates[i].Modified.Before(candidates[j].Modified)
			}
			return candidates[i].ID < candidates[j].ID
		})
		limit := int(req.Limit)
		if limit <= 0 || limit > 100 {
			limit = 50
		}
		msgs := []message{}
		nextMod, nextID, hasMore := afterMod, req.AfterID, false
		for _, it := range candidates {
			if len(msgs) >= limit {
				hasMore = true
				break
			}
			nextMod, nextID = it.Modified, it.ID
			if within(req.event(it), start, end) {
				msgs = append(msgs, toMessage(it))
			}
		}
		return json.Marshal(map[string]any{"ok": true, "messages": msgs, "has_more": hasMore, "next_mod": utc(nextMod), "next_id": nextID})
	case "ids":
		start, _ := time.Parse(time.RFC3339Nano, req.Start)
		end, _ := time.Parse(time.RFC3339Nano, req.End)
		refs := []map[string]string{}
		for _, it := range f.Items {
			if it.Folder == req.FolderID && within(req.event(it), start, end) {
				refs = append(refs, map[string]string{"id": it.ID, "received_at": utc(it.Received), "sent_at": utc(it.Sent)})
			}
		}
		return json.Marshal(map[string]any{"ok": true, "refs": refs})
	case "item":
		it := f.find(req.ItemID)
		if it == nil {
			return fail("not_found", "")
		}
		m := toMessage(it)
		m.FolderID = it.Folder
		return json.Marshal(map[string]any{"ok": true, "messages": []message{m}})
	case "body":
		it := f.find(req.ItemID)
		if it == nil || it.Folder != req.FolderID {
			return fail("not_found", "item moved out of folder")
		}
		kind := "text"
		if it.HTML {
			kind = "html"
		}
		var atts []map[string]any
		for i, a := range it.Attachments {
			atts = append(atts, map[string]any{"index": i + 1, "name": a.Name, "content_type": a.ContentType, "size": len(a.Data), "is_inline": a.Inline})
		}
		return json.Marshal(map[string]any{"ok": true, "id": it.ID, "folder_id": it.Folder, "change_key": it.ChangeKey, "content_type": kind, "content": it.Body,
			"in_reply_to": it.InReplyTo, "transport_headers": it.TransportHeaders, "attachments": atts, "size": itemSize(it),
			"subject": it.Subject, "sender": it.Sender, "internet_message_id": it.MessageID, "sent_at": utc(it.Sent), "received_at": utc(it.Received), "is_draft": it.Draft})
	case "attachment":
		f.Calls["attachment_bytes"]++
		it := f.find(req.ItemID)
		if it == nil || it.Folder != req.FolderID || req.AttachmentIndex < 1 || req.AttachmentIndex > len(it.Attachments) {
			return fail("not_found", "")
		}
		a := it.Attachments[req.AttachmentIndex-1]
		if a.Embedded {
			return fail("invalid_response", "only file attachments can be read")
		}
		if int64(len(a.Data)) > req.Limit {
			return fail("too_large", "")
		}
		return json.Marshal(map[string]any{"ok": true, "content": base64.StdEncoding.EncodeToString(a.Data)})
	}
	return fail("invalid_response", "unsupported operation")
}
