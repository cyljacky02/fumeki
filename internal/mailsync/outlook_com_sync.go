package mailsync

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cyljacky02/fumeki/internal/store"
)

// FailureTooLarge reports an attachment above the on-demand size limit.
const FailureTooLarge FailureKind = "too_large"

// MaxAttachmentBytes caps an on-demand attachment read. Base64 framing keeps
// the source response under maxGraphResponse.
const MaxAttachmentBytes = 8 << 20

var ErrAttachmentTooLarge = &Failure{Kind: FailureTooLarge, Detail: "attachment exceeds the 8 MiB on-demand limit"}

func (o *OutlookCOM) syncMode() string { return SyncModeCOMWatermark }

// EntryID changes when an item moves on Exchange stores (ADR 0013 addendum),
// so Service applies the move-detection rule for this source.
func (o *OutlookCOM) stableIDs() bool { return false }

// comCursor is a (LastModificationTime, EntryID) watermark plus the round's
// floor: the committed checkpoint before the overlap was subtracted, so an
// idle round never moves the checkpoint backwards.
type comCursor struct {
	mod   time.Time
	id    string
	floor time.Time
}

func (c comCursor) String() string {
	return "wm:" + c.mod.UTC().Format(time.RFC3339Nano) + "|" + c.id + "|" + c.floor.UTC().Format(time.RFC3339Nano)
}

func parseCOMCursor(raw string) (comCursor, error) {
	invalid := &Failure{Kind: FailureInvalid, Detail: "invalid Classic Outlook continuation cursor"}
	body, ok := strings.CutPrefix(raw, "wm:")
	parts := strings.Split(body, "|")
	if !ok || len(parts) != 3 {
		return comCursor{}, invalid
	}
	mod, err1 := time.Parse(time.RFC3339Nano, parts[0])
	floor, err2 := time.Parse(time.RFC3339Nano, parts[2])
	if err1 != nil || err2 != nil || (parts[1] != "" && !validGraphID(parts[1])) {
		return comCursor{}, invalid
	}
	return comCursor{mod: mod.UTC(), id: parts[1], floor: floor.UTC()}, nil
}

// beginSync resumes strictly after the committed watermark minus the overlap
// margin. A Sync Baseline starts two days before the window, because an item
// is normally last modified no earlier than it was received.
func (o *OutlookCOM) beginSync(folder, checkpoint string, windowStart time.Time, overlap time.Duration) (string, error) {
	if !validGraphID(folder) {
		return "", &Failure{Kind: FailureInvalid}
	}
	if checkpoint == "" {
		start := windowStart.UTC().Add(-48 * time.Hour)
		return comCursor{mod: start, floor: start}.String(), nil
	}
	c, err := parseCOMCursor(checkpoint)
	if err != nil {
		return "", err
	}
	return comCursor{mod: c.mod.Add(-overlap), floor: c.mod}.String(), nil
}

func (o *OutlookCOM) syncPage(ctx context.Context, expected Mailbox, folder, eventField, cursor string, windowStart time.Time) (changePage, error) {
	return o.scan(ctx, expected, folder, eventField, cursor, windowStart, time.Time{})
}

func comEventField(eventField string) string {
	if eventField == EventSent {
		return EventSent
	}
	return EventReceived
}

func (o *OutlookCOM) scan(ctx context.Context, expected Mailbox, folder, eventField, cursor string, start, end time.Time) (changePage, error) {
	if expected != outlookMailbox(o.storeID) {
		return changePage{}, &Failure{Kind: FailureDenied}
	}
	if !validGraphID(folder) {
		return changePage{}, &Failure{Kind: FailureInvalid}
	}
	c, err := parseCOMCursor(cursor)
	if err != nil {
		return changePage{}, err
	}
	req := outlookRequest{Op: "sync", FolderID: folder, EventField: comEventField(eventField), Start: start.UTC().Format(time.RFC3339Nano), AfterMod: c.mod.Format(time.RFC3339Nano), AfterID: c.id, Limit: 100}
	if !end.IsZero() {
		req.End = end.UTC().Format(time.RFC3339Nano)
	}
	raw, err := o.call(ctx, req)
	if err != nil {
		return changePage{}, err
	}
	var resp outlookMessagesResponse
	if json.Unmarshal(raw, &resp) != nil {
		return changePage{}, &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned malformed message list"}
	}
	if !resp.OK {
		return changePage{}, outlookFailure(resp.ErrorKind, resp.Detail)
	}
	out := changePage{}
	for _, m := range resp.Messages {
		msg, err := comMessage(m)
		if err != nil {
			return changePage{}, err
		}
		out.Messages = append(out.Messages, msg)
	}
	next := c
	if resp.NextMod != "" {
		mod, err := time.Parse(time.RFC3339Nano, resp.NextMod)
		if err != nil || (resp.NextID != "" && !validGraphID(resp.NextID)) {
			return changePage{}, &Failure{Kind: FailureInvalid, Detail: "invalid Classic Outlook watermark"}
		}
		next.mod, next.id = mod.UTC(), resp.NextID
	}
	if next.mod.Before(c.mod) || (next.mod.Equal(c.mod) && next.id < c.id && resp.NextID != "") {
		return changePage{}, &Failure{Kind: FailureInvalid, Detail: "Classic Outlook watermark moved backwards"}
	}
	if resp.HasMore {
		if next == c {
			return changePage{}, &Failure{Kind: FailureInvalid, Detail: "Classic Outlook pagination did not advance"}
		}
		out.Next = next.String()
		return out, nil
	}
	if next.mod.Before(next.floor) {
		next.mod, next.id = next.floor, ""
	}
	next.floor = next.mod
	out.Final = next.String()
	return out, nil
}

func comMessage(m outlookRawMessage) (graphMessage, error) {
	if !validGraphID(m.ID) {
		return graphMessage{}, &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned an invalid item ID"}
	}
	msgID, headers := mergeCorrelationHeaders(m.InternetMessageID, m.InReplyTo, m.References, m.TransportHeaders)
	gm := graphMessage{
		ID:                m.ID,
		ChangeKey:         m.ChangeKey,
		ParentFolderID:    m.FolderID,
		Subject:           m.Subject,
		InternetMessageID: msgID,
		Sent:              m.SentAt,
		Received:          m.ReceivedAt,
		IsDraft:           m.IsDraft,
		HasAttachments:    m.HasAttachments,
		MessageSize:       m.Size,
		Headers:           headers,
		Created:           m.CreatedAt,
	}
	gm.From.Email.Address = m.Sender
	return gm, nil
}

// enumerate lists the folder's IDs in a window through the Table object keyed
// on ReceivedTime/SentOn: independent of the modification-time scan.
func (o *OutlookCOM) enumerate(ctx context.Context, expected Mailbox, folder, eventField string, start, end time.Time, next string) ([]sourceRef, string, error) {
	if expected != outlookMailbox(o.storeID) {
		return nil, "", &Failure{Kind: FailureDenied}
	}
	if !validGraphID(folder) || next != "" {
		return nil, "", &Failure{Kind: FailureInvalid}
	}
	raw, err := o.call(ctx, outlookRequest{Op: "ids", FolderID: folder, EventField: comEventField(eventField), Start: start.UTC().Format(time.RFC3339Nano), End: end.UTC().Format(time.RFC3339Nano)})
	if err != nil {
		return nil, "", err
	}
	var resp outlookIDsResponse
	if json.Unmarshal(raw, &resp) != nil {
		return nil, "", &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned a malformed ID list"}
	}
	if !resp.OK {
		return nil, "", outlookFailure(resp.ErrorKind, resp.Detail)
	}
	out := make([]sourceRef, 0, len(resp.Refs))
	for _, r := range resp.Refs {
		if !validGraphID(r.ID) {
			return nil, "", &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned an invalid item ID"}
		}
		out = append(out, sourceRef{ID: r.ID, Received: parseTime(r.ReceivedAt), Sent: parseTime(r.SentAt)})
	}
	return out, "", nil
}

// sentFolderID asks the pinned store for its default Sent Items folder.
func (o *OutlookCOM) sentFolderID(ctx context.Context, expected Mailbox) (string, error) {
	if expected != outlookMailbox(o.storeID) {
		return "", &Failure{Kind: FailureDenied}
	}
	raw, err := o.call(ctx, outlookRequest{Op: "sentfolder"})
	if err != nil {
		return "", err
	}
	var resp struct {
		OK        bool   `json:"ok"`
		ErrorKind string `json:"error_kind"`
		Detail    string `json:"detail"`
		FolderID  string `json:"folder_id"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		return "", &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned a malformed folder"}
	}
	if !resp.OK {
		return "", outlookFailure(resp.ErrorKind, resp.Detail)
	}
	if !validGraphID(resp.FolderID) {
		return "", &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned an invalid folder ID"}
	}
	return resp.FolderID, nil
}

func (o *OutlookCOM) item(ctx context.Context, expected Mailbox, id string) (graphMessage, error) {
	if expected != outlookMailbox(o.storeID) {
		return graphMessage{}, &Failure{Kind: FailureDenied}
	}
	if !validGraphID(id) {
		return graphMessage{}, &Failure{Kind: FailureInvalid}
	}
	raw, err := o.call(ctx, outlookRequest{Op: "item", ItemID: id})
	if err != nil {
		return graphMessage{}, err
	}
	var resp outlookMessagesResponse
	if json.Unmarshal(raw, &resp) != nil {
		return graphMessage{}, &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned a malformed item"}
	}
	if !resp.OK {
		return graphMessage{}, outlookFailure(resp.ErrorKind, resp.Detail)
	}
	if len(resp.Messages) != 1 || resp.Messages[0].ID != id {
		return graphMessage{}, &Failure{Kind: FailureInvalid}
	}
	return comMessage(resp.Messages[0])
}

func (o *OutlookCOM) attachment(ctx context.Context, expected Mailbox, folder, itemID, attachmentID string, limit int64) ([]byte, error) {
	if expected != outlookMailbox(o.storeID) {
		return nil, &Failure{Kind: FailureDenied}
	}
	rawIndex, ok := strings.CutPrefix(attachmentID, "idx-")
	index, err := strconv.Atoi(rawIndex)
	if !ok || err != nil || index < 1 || !validGraphID(folder) || !validGraphID(itemID) {
		return nil, &Failure{Kind: FailureInvalid}
	}
	req := outlookRequest{Op: "attachment", FolderID: folder, ItemID: itemID, AttachmentIndex: index, Limit: limit}
	if o.scratchErr != nil {
		return nil, &Failure{Kind: FailureUnavailable, Detail: "attachment scratch directory unavailable"}
	}
	if o.scratchDB != nil && o.scratchSubdir != "" {
		// One store-hardened private directory per request, removed after the read (ADR 0012).
		dir, err := o.scratchDB.NewPrivateTempDir(o.scratchSubdir, "read-")
		if err != nil {
			return nil, &Failure{Kind: FailureUnavailable, Detail: "attachment scratch directory unavailable"}
		}
		defer os.RemoveAll(dir)
		req.SaveDir = dir
	}
	raw, err := o.call(ctx, req)
	if err != nil {
		return nil, err
	}
	var resp outlookAttachmentResponse
	if json.Unmarshal(raw, &resp) != nil {
		return nil, &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned a malformed attachment"}
	}
	if !resp.OK {
		return nil, outlookFailure(resp.ErrorKind, resp.Detail)
	}
	data, err := base64.StdEncoding.DecodeString(resp.Content)
	if err != nil {
		return nil, &Failure{Kind: FailureInvalid}
	}
	if int64(len(data)) > limit {
		return nil, ErrAttachmentTooLarge
	}
	return data, nil
}

const attachmentScratchSubdir = "attachment-scratch"

// InitScratch sweeps and hardens the private attachment scratch subdirectory
// inside db.Dir via store (ADR 0012). Any error is retained so large reads
// fail closed and Doctor can surface it.
func (o *OutlookCOM) InitScratch(db *store.DB) error {
	o.scratchDB = db
	o.scratchSubdir = attachmentScratchSubdir
	if _, err := db.ResetPrivateSubdir(attachmentScratchSubdir); err != nil {
		o.scratchErr = err
		return err
	}
	o.scratchErr = nil
	return nil
}

// ScratchError reports any failure while preparing the attachment scratch directory.
func (o *OutlookCOM) ScratchError() error {
	if o == nil {
		return nil
	}
	return o.scratchErr
}

// Outlook Namespace.ExchangeConnectionMode values that mean the local cache
// cannot vouch for completeness: offline, disconnected, or headers-only.
var unsyncedConnectionModes = map[int]string{
	100: "offline", 200: "cached_offline", 300: "disconnected", 400: "cached_disconnected", 500: "cached_headers_only",
}

// cacheState reports whether Classic Outlook's local cache is connected and
// synchronised (P2). A stale OST looks complete but is not.
func (o *OutlookCOM) cacheState(ctx context.Context) (bool, string, error) {
	raw, err := o.call(ctx, outlookRequest{Op: "status"})
	if err != nil {
		return false, "", err
	}
	var resp outlookStatusResponse
	if json.Unmarshal(raw, &resp) != nil {
		return false, "", &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned malformed status"}
	}
	if !resp.OK {
		return false, "", outlookFailure(resp.ErrorKind, resp.Detail)
	}
	if resp.Offline {
		return false, "offline", nil
	}
	if mode, bad := unsyncedConnectionModes[resp.ConnectionMode]; bad {
		return false, mode, nil
	}
	if resp.ConnectionMode < 0 {
		return false, "connection_state_unreadable", nil // fail closed
	}
	return true, "connected", nil
}
