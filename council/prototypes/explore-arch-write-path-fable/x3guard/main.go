// X3: where can "Shadow: no external effects" be enforced when MVP has no effect adapters?
// A read-only-by-construction Graph transport (stdlib only, no network).
package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

var ErrEffectBlocked = errors.New("external effect blocked: Graph egress is read-only")

type readOnly struct {
	inner http.RoundTripper
	sent  *int
}

func (t readOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "graph.microsoft.com" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return nil, fmt.Errorf("%w: %s %s", ErrEffectBlocked, r.Method, r.URL.Path)
	}
	*t.sent++
	return t.inner.RoundTrip(r)
}

type fake struct{}

func (fake) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
}

func main() {
	sent := 0
	c := &http.Client{Transport: readOnly{fake{}, &sent}}
	for _, tc := range [][2]string{
		{"GET", "https://graph.microsoft.com/v1.0/me/mailFolders/inbox/messages/delta"},
		{"POST", "https://graph.microsoft.com/v1.0/me/sendMail"},
		{"PATCH", "https://graph.microsoft.com/v1.0/me/messages/AAA"},
		{"POST", "https://graph.microsoft.com/v1.0/$batch"},
		{"DELETE", "https://graph.microsoft.com/v1.0/me/messages/AAA"},
		{"GET", "https://attacker.example/exfil"},
	} {
		req, _ := http.NewRequest(tc[0], tc[1], nil)
		resp, err := c.Do(req)
		if err != nil {
			fmt.Printf("%-6s %-62s -> BLOCKED (%v)\n", tc[0], tc[1], errors.Is(err, ErrEffectBlocked))
			continue
		}
		fmt.Printf("%-6s %-62s -> %d\n", tc[0], tc[1], resp.StatusCode)
	}
	fmt.Println("requests that left the guard:", sent)
}
