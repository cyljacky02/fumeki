package mailsync

import (
	"context"
	"encoding/base64"
	"net/url"
	"strings"
	"time"
)

// FailureResync is Graph 410 Gone / syncStateNotFound: the delta cursor
// expired and the folder needs a fresh Sync Baseline.
const FailureResync FailureKind = "sync_state_not_found"

// AttachmentMeta is attachment metadata only; bytes are never listed.
type AttachmentMeta struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
	IsInline    bool   `json:"isInline"`
}

// changePage is one page of an incremental folder sync. Next continues the
// round; Final is the committed cursor when the round reaches its end.
type changePage struct {
	Messages []graphMessage
	Removed  []string
	Next     string
	Final    string
}

// sourceRef is a minimal ID-set enumeration entry for Mail Reconciliation.
type sourceRef struct {
	ID       string
	Received time.Time
	Sent     time.Time
}

const (
	SyncModeGraphDelta   = "graph_delta"
	SyncModeCOMWatermark = "com_watermark"
)

func (g *Graph) syncMode() string { return SyncModeGraphDelta }

// Graph Immutable IDs survive moves inside the mailbox (ADR 0005).
func (g *Graph) stableIDs() bool { return true }

func deltaPath(folder string) string {
	return foldersPath + "/" + escapeGraphID(folder) + "/messages/delta"
}

// beginSync returns the first request of a poll round. A committed deltaLink
// is followed as-is. A Sync Baseline is a date-filtered delta (Graph delta
// $filter supports only receivedDateTime, Q70) paired with independent
// reconciliation, because filtered delta is capped at 5,000 items.
func (g *Graph) beginSync(folder, checkpoint string, windowStart time.Time, _ time.Duration) (string, error) {
	if !validGraphID(folder) {
		return "", &Failure{Kind: FailureInvalid}
	}
	if checkpoint != "" {
		return checkpoint, checkContinuation(checkpoint, deltaPath(folder))
	}
	return graphURL(deltaPath(folder), url.Values{"$select": {metadataFields}, "$filter": {"receivedDateTime ge " + windowStart.UTC().Format(time.RFC3339)}}), nil
}

type deltaCollection struct {
	Values *[]graphMessage `json:"value"`
	Next   string          `json:"@odata.nextLink"`
	Delta  string          `json:"@odata.deltaLink"`
}

// syncPage follows the delta cursor. Graph delta filters only on
// receivedDateTime, so a Sent Items baseline is bounded by received time and
// the boundary decision is made on sent time when the item is persisted.
func (g *Graph) syncPage(ctx context.Context, mailbox Mailbox, folder, _ string, cursor string, _ time.Time) (changePage, error) {
	path := deltaPath(folder)
	if cursor == "" {
		return changePage{}, &Failure{Kind: FailureInvalid}
	}
	if err := checkContinuation(cursor, path); err != nil {
		return changePage{}, err
	}
	var page deltaCollection
	if err := g.get(ctx, cursor, mailbox, &page); err != nil {
		return changePage{}, err
	}
	if page.Values == nil || (page.Next == "") == (page.Delta == "") || page.Next == cursor {
		return changePage{}, &Failure{Kind: FailureInvalid}
	}
	if err := checkContinuation(page.Next, path); err != nil {
		return changePage{}, err
	}
	if err := checkContinuation(page.Delta, path); err != nil {
		return changePage{}, err
	}
	out := changePage{Next: page.Next, Final: page.Delta}
	for _, msg := range *page.Values {
		if !validGraphID(msg.ID) {
			return changePage{}, &Failure{Kind: FailureInvalid}
		}
		if msg.Removed != nil {
			out.Removed = append(out.Removed, msg.ID)
			continue
		}
		out.Messages = append(out.Messages, msg)
	}
	return out, nil
}

type graphRef struct {
	ID       string `json:"id"`
	Received string `json:"receivedDateTime"`
	Sent     string `json:"sentDateTime"`
}

// enumerate lists IDs through the plain folder listing, a path independent of
// the delta cursor, so reconciliation is independent evidence.
func (g *Graph) enumerate(ctx context.Context, mailbox Mailbox, folder, eventField string, start, end time.Time, next string) ([]sourceRef, string, error) {
	path := foldersPath + "/" + escapeGraphID(folder) + "/messages"
	if err := checkContinuation(next, path); err != nil {
		return nil, "", err
	}
	if next == "" {
		next = graphURL(path, url.Values{"$select": {"id,receivedDateTime,sentDateTime"}, "$top": {"200"}, "$filter": {graphEventFilter(eventField, start, end)}})
	}
	var page collection[graphRef]
	if err := g.get(ctx, next, mailbox, &page); err != nil {
		return nil, "", err
	}
	if page.Values == nil || page.Next == next {
		return nil, "", &Failure{Kind: FailureInvalid}
	}
	if err := checkContinuation(page.Next, path); err != nil {
		return nil, "", err
	}
	out := make([]sourceRef, 0, len(*page.Values))
	for _, ref := range *page.Values {
		if !validGraphID(ref.ID) {
			return nil, "", &Failure{Kind: FailureInvalid}
		}
		out = append(out, sourceRef{ID: ref.ID, Received: parseTime(ref.Received), Sent: parseTime(ref.Sent)})
	}
	return out, page.Next, nil
}

// sentFolderID resolves the well-known Sent Items folder to its ID.
func (g *Graph) sentFolderID(ctx context.Context, mailbox Mailbox) (string, error) {
	var folder struct {
		ID string `json:"id"`
	}
	if err := g.get(ctx, graphURL(foldersPath+"/sentitems", url.Values{"$select": {"id"}}), mailbox, &folder); err != nil {
		return "", err
	}
	if !validGraphID(folder.ID) {
		return "", &Failure{Kind: FailureInvalid}
	}
	return folder.ID, nil
}

// item reads one message's metadata by ID for targeted reconciliation fetches.
func (g *Graph) item(ctx context.Context, mailbox Mailbox, id string) (graphMessage, error) {
	if !validGraphID(id) {
		return graphMessage{}, &Failure{Kind: FailureInvalid}
	}
	var msg graphMessage
	target := graphURL("/v1.0/me/messages/"+escapeGraphID(id), url.Values{"$select": {metadataFields + ",parentFolderId"}})
	if err := g.get(ctx, target, mailbox, &msg); err != nil {
		return graphMessage{}, err
	}
	if msg.ID != id {
		return graphMessage{}, &Failure{Kind: FailureInvalid}
	}
	return msg, nil
}

// attachmentFields never includes contentBytes: Graph's list-attachments
// response carries bytes by default (needs tenant verification once Graph
// Admin Consent is granted).
const attachmentFields = "id,name,contentType,size,isInline"

func (g *Graph) attachmentList(ctx context.Context, mailbox Mailbox, messagePath string) ([]AttachmentMeta, error) {
	path := messagePath + "/attachments"
	target := graphURL(path, url.Values{"$select": {attachmentFields}, "$top": {"100"}})
	var out []AttachmentMeta
	for pages := 0; target != ""; pages++ {
		if pages >= 5 {
			return nil, &Failure{Kind: FailureInvalid}
		}
		var page collection[AttachmentMeta]
		if err := g.get(ctx, target, mailbox, &page); err != nil {
			return nil, err
		}
		if page.Values == nil || page.Next == target {
			return nil, &Failure{Kind: FailureInvalid}
		}
		if err := checkContinuation(page.Next, path); err != nil {
			return nil, err
		}
		for _, a := range *page.Values {
			if !validGraphID(a.ID) {
				return nil, &Failure{Kind: FailureInvalid}
			}
			out = append(out, a)
		}
		target = page.Next
	}
	return out, nil
}

type graphAttachment struct {
	Type         string `json:"@odata.type"`
	ID           string `json:"id"`
	Size         int64  `json:"size"`
	ContentBytes string `json:"contentBytes"`
}

func (g *Graph) attachment(ctx context.Context, mailbox Mailbox, folder, itemID, attachmentID string, limit int64) ([]byte, error) {
	if !validGraphID(folder) || !validGraphID(itemID) || !validGraphID(attachmentID) {
		return nil, &Failure{Kind: FailureInvalid}
	}
	path := foldersPath + "/" + escapeGraphID(folder) + "/messages/" + escapeGraphID(itemID) + "/attachments/" + escapeGraphID(attachmentID)
	var a graphAttachment
	if err := g.get(ctx, graphURL(path, nil), mailbox, &a); err != nil {
		return nil, err
	}
	if a.ID != attachmentID || !strings.EqualFold(a.Type, "#microsoft.graph.fileAttachment") {
		return nil, &Failure{Kind: FailureInvalid, Detail: "only file attachments can be read"}
	}
	if a.Size > limit || int64(base64.StdEncoding.DecodedLen(len(a.ContentBytes))) > limit+3 {
		return nil, ErrAttachmentTooLarge
	}
	data, err := base64.StdEncoding.DecodeString(a.ContentBytes)
	if err != nil {
		return nil, &Failure{Kind: FailureInvalid}
	}
	if int64(len(data)) > limit {
		return nil, ErrAttachmentTooLarge
	}
	return data, nil
}
