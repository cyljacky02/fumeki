package evidence

import (
	"bytes"
	"errors"
	"html"
	"strings"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
)

const SanitizerVersion = "inert-html-v1"

var errBodyFormat = errors.New("unsupported or malformed message body")

// sanitize flattens message HTML to text and emits a fresh markup fragment.
// No attributes, active content, remote resources or links survive.
func sanitize(kind, content string) (markup string, text string, err error) {
	if len(content) > 2<<20 || !utf8.ValidString(content) {
		return "", "", errBodyFormat
	}
	switch strings.ToLower(kind) {
	case "text":
		text = content
	case "html":
		root, err := xhtml.Parse(strings.NewReader(content))
		if err != nil {
			return "", "", errBodyFormat
		}
		var out bytes.Buffer
		var visit func(*xhtml.Node)
		visit = func(node *xhtml.Node) {
			if node.Type == xhtml.TextNode {
				out.WriteString(node.Data)
				return
			}
			var block bool
			if node.Type == xhtml.ElementNode {
				if node.Namespace != "" {
					return
				}
				switch node.Data {
				case "script", "style", "head", "template", "noscript", "iframe", "object", "embed", "img", "input", "select", "textarea", "button", "audio", "video", "canvas":
					return
				case "br", "hr", "div", "p", "li", "ul", "ol", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "pre", "section", "article", "table", "tr":
					block = true
				case "td", "th":
					out.WriteByte('\t')
				}
			}
			if block {
				out.WriteByte('\n')
			}
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				visit(child)
			}
			if block {
				out.WriteByte('\n')
			}
		}
		visit(root)
		text = strings.TrimSpace(out.String())
	default:
		return "", "", errBodyFormat
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return "<pre>" + html.EscapeString(text) + "</pre>", text, nil
}
