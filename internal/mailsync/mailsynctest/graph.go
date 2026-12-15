package mailsynctest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GraphItem is one message in the simulated Graph mailbox. Immutable IDs
// survive moves, as with Prefer: IdType="ImmutableId".
type GraphItem struct {
	ID          string
	Folder      string
	Subject     string
	Sender      string
	MessageID   string
	InReplyTo   string
	Received    time.Time
	Sent        time.Time
	Draft       bool
	ChangeKey   string
	Body        string
	HTML        bool
	Attachments []Attachment
	// HiddenFromDelta injects an item the delta feed never reports.
	HiddenFromDelta bool
	// Forbidden makes direct reads of this item return 403.
	Forbidden bool
	// HiddenFromList makes the plain folder listing (reconciliation
	// enumeration) miss the item, as an eventually consistent listing can.
	HiddenFromList bool
	version        int
}

type tombstone struct {
	id, folder string
	version    int
}

// Fault is a scripted HTTP failure for requests whose path contains Match.
type Fault struct {
	Match      string
	Status     int
	RetryAfter string
	Times      int
}

// FakeGraph simulates delegated Graph mail endpoints at the
// http.RoundTripper seam: date-filtered per-folder delta with opaque
// nextLink/deltaLink cursors and @removed tombstones, the plain folder
// listing used by reconciliation, bodies and attachments.
type FakeGraph struct {
	mu         sync.Mutex
	Tenant     string
	MailboxID  string
	Items      []*GraphItem
	tombstones []tombstone
	version    int
	epoch      int
	PageSize   int
	// SentFolder is the ID the well-known "sentitems" folder resolves to.
	SentFolder string
	Faults     []*Fault
	Requests   []string
	// BeforeRequest runs (unlocked) before each request is served.
	BeforeRequest func(path string)
}

func NewFakeGraph() *FakeGraph {
	return &FakeGraph{Tenant: "targeted-tenant", MailboxID: "targeted-mailbox", PageSize: 2, epoch: 1, SentFolder: "sentitems"}
}

// Token and Mailbox implement mailsync.TokenSource and MailboxSource.
func (g *FakeGraph) Token(context.Context) (string, error) { return "targeted-token", nil }

func (g *FakeGraph) Add(it *GraphItem) *GraphItem {
	g.mu.Lock()
	defer g.mu.Unlock()
	if it.ChangeKey == "" {
		it.ChangeKey = "ck-1"
	}
	g.version++
	it.version = g.version
	g.Items = append(g.Items, it)
	return it
}

func (g *FakeGraph) find(id string) *GraphItem {
	for _, it := range g.Items {
		if it.ID == id {
			return it
		}
	}
	return nil
}

// Touch is a metadata-only change (for example marking read): the change
// key and delta version move, business fields do not.
func (g *FakeGraph) Touch(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if it := g.find(id); it != nil {
		g.version++
		it.version = g.version
		n, _ := strconv.Atoi(strings.TrimPrefix(it.ChangeKey, "ck-"))
		it.ChangeKey = "ck-" + strconv.Itoa(n+1)
	}
}

// Move keeps the Immutable ID and reports a tombstone in the old folder.
func (g *FakeGraph) Move(id, folder string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if it := g.find(id); it != nil {
		g.version++
		g.tombstones = append(g.tombstones, tombstone{id, it.Folder, g.version})
		it.Folder, it.version = folder, g.version
	}
}

func (g *FakeGraph) Delete(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, it := range g.Items {
		if it.ID == id {
			g.version++
			g.tombstones = append(g.tombstones, tombstone{id, it.Folder, g.version})
			g.Items = append(g.Items[:i], g.Items[i+1:]...)
			return
		}
	}
}

// ExpireDeltaTokens makes every previously issued deltaLink return 410.
func (g *FakeGraph) ExpireDeltaTokens() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.epoch++
}

func (g *FakeGraph) Count(substr string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, r := range g.Requests {
		if strings.Contains(r, substr) {
			n++
		}
	}
	return n
}

func reply(status int, header http.Header, body any) *http.Response {
	raw, _ := json.Marshal(body)
	if header == nil {
		header = make(http.Header)
	}
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(string(raw)))}
}

func graphTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func address(a string) map[string]any {
	return map[string]any{"emailAddress": map[string]string{"address": a}}
}

func graphPreview(body string) string {
	r := []rune(strings.TrimSpace(body))
	if len(r) > 255 {
		r = r[:255]
	}
	return string(r)
}

func (it *GraphItem) metadata() map[string]any {
	m := map[string]any{"id": it.ID, "changeKey": it.ChangeKey, "subject": it.Subject, "from": address(it.Sender), "internetMessageId": it.MessageID,
		"receivedDateTime": graphTime(it.Received), "sentDateTime": graphTime(it.Sent), "isDraft": it.Draft, "hasAttachments": len(it.Attachments) > 0, "bodyPreview": graphPreview(it.Body), "parentFolderId": it.Folder}
	if it.InReplyTo != "" {
		m["internetMessageHeaders"] = []map[string]string{{"name": "In-Reply-To", "value": it.InReplyTo}}
	}
	return m
}

const origin = "https://graph.microsoft.com"

// RoundTrip implements http.RoundTripper behind the real egress guard.
func (g *FakeGraph) RoundTrip(req *http.Request) (*http.Response, error) {
	if g.BeforeRequest != nil {
		g.BeforeRequest(req.URL.Path)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Requests = append(g.Requests, req.URL.Path+"?"+req.URL.RawQuery)
	for _, f := range g.Faults {
		if f.Times > 0 && strings.Contains(req.URL.Path+"?"+req.URL.RawQuery, f.Match) {
			f.Times--
			h := make(http.Header)
			if f.RetryAfter != "" {
				h.Set("Retry-After", f.RetryAfter)
			}
			return reply(f.Status, h, map[string]any{"error": map[string]string{"code": "private-fault-body"}}), nil
		}
	}
	parts := strings.Split(req.URL.Path, "/")
	q := req.URL.Query()
	switch {
	case len(parts) == 5 && parts[3] == "mailFolders" && parts[4] == "sentitems":
		if g.SentFolder == "" {
			return reply(404, nil, map[string]any{}), nil
		}
		return reply(200, nil, map[string]any{"id": g.SentFolder}), nil
	case len(parts) == 7 && parts[3] == "mailFolders" && parts[5] == "messages" && parts[6] == "delta":
		return g.delta(parts[4], q), nil
	case len(parts) == 6 && parts[3] == "mailFolders" && parts[5] == "messages":
		return g.list(parts[4], q), nil
	case len(parts) == 7 && parts[3] == "mailFolders" && parts[5] == "messages":
		it := g.find(parts[6])
		if it == nil || it.Folder != parts[4] {
			return reply(404, nil, map[string]any{}), nil
		}
		if it.Forbidden {
			return reply(403, nil, map[string]any{}), nil
		}
		kind := "text"
		if it.HTML {
			kind = "html"
		}
		m := it.metadata()
		m["body"] = map[string]string{"contentType": kind, "content": it.Body}
		return reply(200, nil, m), nil
	case len(parts) == 8 && parts[7] == "attachments":
		it := g.find(parts[6])
		if it == nil || it.Folder != parts[4] {
			return reply(404, nil, map[string]any{}), nil
		}
		values := []map[string]any{}
		for i, a := range it.Attachments {
			v := map[string]any{"id": "att-" + strconv.Itoa(i+1), "name": a.Name, "contentType": a.ContentType, "size": len(a.Data), "isInline": a.Inline}
			if !strings.Contains(q.Get("$select"), "id") || strings.Contains(q.Get("$select"), "contentBytes") || q.Get("$select") == "" {
				v["contentBytes"] = base64.StdEncoding.EncodeToString(a.Data)
			}
			values = append(values, v)
		}
		return reply(200, nil, map[string]any{"value": values}), nil
	case len(parts) == 9 && parts[7] == "attachments":
		it := g.find(parts[6])
		index, _ := strconv.Atoi(strings.TrimPrefix(parts[8], "att-"))
		if it == nil || it.Folder != parts[4] || index < 1 || index > len(it.Attachments) {
			return reply(404, nil, map[string]any{}), nil
		}
		a := it.Attachments[index-1]
		typ := "#microsoft.graph.fileAttachment"
		if a.Embedded {
			typ = "#microsoft.graph.itemAttachment"
		}
		return reply(200, nil, map[string]any{"@odata.type": typ, "id": parts[8], "name": a.Name, "size": len(a.Data), "contentBytes": base64.StdEncoding.EncodeToString(a.Data)}), nil
	case len(parts) == 5 && parts[3] == "messages":
		it := g.find(parts[4])
		if it == nil {
			return reply(404, nil, map[string]any{}), nil
		}
		if it.Forbidden {
			return reply(403, nil, map[string]any{}), nil
		}
		return reply(200, nil, it.metadata()), nil
	}
	return reply(400, nil, map[string]any{"error": "unsupported fake endpoint " + req.URL.Path}), nil
}

// delta serves a per-folder delta round. The cursor encodes the baseline
// filter, the snapshot version and a page offset, all opaque to MailOps.
func (g *FakeGraph) delta(folder string, q url.Values) *http.Response {
	since, epoch, offset := 0, g.epoch, 0
	filter := q.Get("$filter")
	if tok := q.Get("$deltatoken"); tok != "" {
		fmt.Sscanf(tok, "%d.%d", &epoch, &since)
		if epoch != g.epoch {
			return reply(410, nil, map[string]any{"error": map[string]string{"code": "syncStateNotFound"}})
		}
	}
	if tok := q.Get("$skiptoken"); tok != "" {
		fmt.Sscanf(tok, "%d.%d.%d", &epoch, &since, &offset)
	}
	var floor time.Time
	if raw, ok := strings.CutPrefix(filter, "receivedDateTime ge "); ok {
		floor, _ = time.Parse(time.RFC3339, raw)
	}
	var changes []map[string]any
	var versions []int
	for _, it := range g.Items {
		if it.Folder == folder && it.version > since && !it.HiddenFromDelta && !it.Received.Before(floor) {
			changes = append(changes, it.metadata())
			versions = append(versions, it.version)
		}
	}
	if since > 0 {
		for _, t := range g.tombstones {
			if t.folder == folder && t.version > since {
				changes = append(changes, map[string]any{"id": t.id, "@removed": map[string]string{"reason": "deleted"}})
				versions = append(versions, t.version)
			}
		}
	}
	idx := make([]int, len(changes))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return versions[idx[a]] < versions[idx[b]] })
	page := []map[string]any{}
	end := min(offset+g.PageSize, len(idx))
	for _, i := range idx[offset:end] {
		page = append(page, changes[i])
	}
	base := origin + "/v1.0/me/mailFolders/" + folder + "/messages/delta?"
	keep := url.Values{}
	if filter != "" {
		keep.Set("$filter", filter)
	}
	body := map[string]any{"value": page}
	if end < len(idx) {
		keep.Set("$skiptoken", fmt.Sprintf("%d.%d.%d", epoch, since, end))
		body["@odata.nextLink"] = base + keep.Encode()
	} else {
		keep.Set("$deltatoken", fmt.Sprintf("%d.%d", g.epoch, g.version))
		body["@odata.deltaLink"] = base + keep.Encode()
	}
	return reply(200, nil, body)
}

// list serves the plain folder listing (Backfill and reconciliation),
// independent of delta and of HiddenFromDelta.
func (g *FakeGraph) list(folder string, q url.Values) *http.Response {
	filter := q.Get("$filter")
	start, end := parseWindow(filter)
	sentField := strings.HasPrefix(filter, "sentDateTime")
	offset, _ := strconv.Atoi(q.Get("$skip"))
	top, _ := strconv.Atoi(q.Get("$top"))
	if top <= 0 {
		top = 10
	}
	var matched []*GraphItem
	for _, it := range g.Items {
		event := it.Received
		if sentField {
			event = it.Sent
		}
		if it.Folder == folder && !it.HiddenFromList && !event.IsZero() && !event.Before(start) && !event.After(end) {
			matched = append(matched, it)
		}
	}
	page := []map[string]any{}
	stop := min(offset+top, len(matched))
	for _, it := range matched[offset:stop] {
		page = append(page, it.metadata())
	}
	body := map[string]any{"value": page}
	if stop < len(matched) {
		next := url.Values{}
		for k, v := range q {
			next[k] = v
		}
		next.Set("$skip", strconv.Itoa(stop))
		body["@odata.nextLink"] = origin + "/v1.0/me/mailFolders/" + folder + "/messages?" + next.Encode()
	}
	return reply(200, nil, body)
}

func parseWindow(filter string) (time.Time, time.Time) {
	// (receivedDateTime ge A and receivedDateTime le B) or (...)
	var start, end time.Time
	if i := strings.Index(filter, " ge "); i >= 0 {
		start, _ = time.Parse(time.RFC3339Nano, strings.Fields(filter[i+4:])[0])
	}
	if i := strings.Index(filter, " le "); i >= 0 {
		end, _ = time.Parse(time.RFC3339Nano, strings.TrimSuffix(strings.Fields(filter[i+4:])[0], ")"))
	}
	return start, end
}
