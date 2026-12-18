package mailsync

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

const foldersPath = "/v1.0/me/mailFolders"

const metadataFields = "id,changeKey,subject,from,sender,internetMessageId,internetMessageHeaders,webLink,sentDateTime,receivedDateTime,isDraft,hasAttachments,bodyPreview"

type graphMessage struct {
	ID                string       `json:"id"`
	ChangeKey         string       `json:"changeKey"`
	ParentFolderID    string       `json:"parentFolderId"`
	Subject           string       `json:"subject"`
	From              graphAddress `json:"from"`
	Sender            graphAddress `json:"sender"`
	InternetMessageID string       `json:"internetMessageId"`
	WebLink           string       `json:"webLink"`
	Sent              string       `json:"sentDateTime"`
	Received          string       `json:"receivedDateTime"`
	IsDraft           bool         `json:"isDraft"`
	HasAttachments    bool         `json:"hasAttachments"`
	BodyPreview       string       `json:"bodyPreview"`
	// MessageSize is Classic Outlook's MailItem.Size proxy for body/attachment
	// edits when metadata is otherwise unchanged (P04b option 2).
	MessageSize int64 `json:"-"`
	// Created is the source creation time (Classic Outlook CreationTime):
	// preserved by a move, new for a copy (move-detection evidence).
	Created string `json:"-"`
	Removed *struct {
		Reason string `json:"reason"`
	} `json:"@removed,omitempty"`
	Attachments []AttachmentMeta `json:"-"`
	Body        *struct {
		ContentType string `json:"contentType"`
		Content     string `json:"content"`
	} `json:"body"`
	Headers []Header `json:"internetMessageHeaders"`
}

type graphAddress struct {
	Email struct {
		Address string `json:"address"`
	} `json:"emailAddress"`
}

type Header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Folder struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	ParentID string `json:"parent_id"`
}

type graphFolder struct {
	ID       string `json:"id"`
	Name     string `json:"displayName"`
	ParentID string `json:"parentFolderId"`
	Children int    `json:"childFolderCount"`
}

type collection[T any] struct {
	Values *[]T   `json:"value"`
	Next   string `json:"@odata.nextLink"`
}

func (g *Graph) folders(ctx context.Context, mailbox Mailbox) ([]Folder, error) {
	paths := []string{foldersPath}
	seenIDs := make(map[string]bool)
	out := make([]Folder, 0)
	var pages int
	for len(paths) > 0 {
		path := paths[0]
		paths = paths[1:]
		target := graphURL(path, url.Values{"$select": {"id,displayName,parentFolderId,childFolderCount"}, "$top": {"100"}})
		for target != "" {
			pages++
			if pages > 300 {
				return nil, &Failure{Kind: FailureInvalid}
			}
			var page collection[graphFolder]
			if err := g.get(ctx, target, mailbox, &page); err != nil {
				return nil, err
			}
			if page.Values == nil {
				return nil, &Failure{Kind: FailureInvalid}
			}
			if err := checkContinuation(page.Next, path); err != nil {
				return nil, err
			}
			for _, folder := range *page.Values {
				if !validGraphID(folder.ID) {
					return nil, &Failure{Kind: FailureInvalid}
				}
				if seenIDs[folder.ID] {
					continue
				}
				seenIDs[folder.ID] = true
				out = append(out, Folder{ID: folder.ID, Name: folder.Name, ParentID: folder.ParentID})
				if folder.Children > 0 {
					paths = append(paths, foldersPath+"/"+escapeGraphID(folder.ID)+"/childFolders")
				}
			}
			target = page.Next
		}
	}
	return out, nil
}

func escapeGraphID(id string) string {
	// PathEscape intentionally leaves '+' and '=' as path-safe characters.
	return url.PathEscape(id)
}

// graphEventFilter filters a folder listing on the folder's event field
// only (Q70): receivedDateTime, or sentDateTime for Sent Items.
func graphEventFilter(eventField string, start, end time.Time) string {
	field := "receivedDateTime"
	if eventField == EventSent {
		field = "sentDateTime"
	}
	return field + " ge " + start.UTC().Format(time.RFC3339Nano) + " and " + field + " le " + end.UTC().Format(time.RFC3339Nano)
}

func (g *Graph) messages(ctx context.Context, mailbox Mailbox, folder, eventField string, start, end time.Time, next string) ([]graphMessage, string, error) {
	path := foldersPath + "/" + escapeGraphID(folder) + "/messages"
	if err := checkContinuation(next, path); err != nil {
		return nil, "", err
	}
	if next == "" {
		next = graphURL(path, url.Values{"$select": {metadataFields}, "$top": {strconv.Itoa(50)}, "$filter": {graphEventFilter(eventField, start, end)}})
	}
	var page collection[graphMessage]
	if err := g.get(ctx, next, mailbox, &page); err != nil {
		return nil, "", err
	}
	if page.Values == nil {
		return nil, "", &Failure{Kind: FailureInvalid}
	}
	if page.Next == next {
		return nil, "", &Failure{Kind: FailureInvalid}
	}
	if err := checkContinuation(page.Next, path); err != nil {
		return nil, "", err
	}
	return *page.Values, page.Next, nil
}

func (g *Graph) messageBody(ctx context.Context, mailbox Mailbox, folder, id string) (graphMessage, error) {
	var msg graphMessage
	path := foldersPath + "/" + escapeGraphID(folder) + "/messages/" + escapeGraphID(id)
	// The business metadata is read with the body, so the caller can verify
	// that the body belongs to the observation it was asked for.
	target := graphURL(path, url.Values{"$select": {metadataFields + ",parentFolderId,body"}})
	if err := g.get(ctx, target, mailbox, &msg); err != nil {
		return graphMessage{}, err
	}
	if msg.ParentFolderID != "" && msg.ParentFolderID != folder {
		return graphMessage{}, &Failure{Kind: FailureMissing}
	}
	if msg.ID != id || msg.Body == nil || msg.ChangeKey == "" {
		return graphMessage{}, &Failure{Kind: FailureInvalid}
	}
	if msg.HasAttachments {
		attachments, err := g.attachmentList(ctx, mailbox, path)
		if err != nil {
			return graphMessage{}, err
		}
		msg.Attachments = attachments
	}
	return msg, nil
}
