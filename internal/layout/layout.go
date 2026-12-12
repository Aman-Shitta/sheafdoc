// Package layout turns raw model output into sanitised blocks, HTML and Markdown.
package layout

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type Block struct {
	ID       string `bson:"id" json:"id"`
	Page     int    `bson:"page" json:"page"`
	Label    string `bson:"label" json:"block_type"`
	BBox     []int  `bson:"bbox,omitempty" json:"bbox,omitempty"` // pixels: x0 y0 x1 y1
	HTML     string `bson:"html" json:"html"`
	Markdown string `bson:"markdown" json:"markdown"`
}

var policy = func() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("math", "br", "i", "b", "u", "del", "sup", "sub", "table", "tr", "td", "p", "th", "div", "pre",
		"h1", "h2", "h3", "h4", "h5", "ul", "ol", "li", "span", "hr", "tbody", "small", "caption", "strong", "thead", "big", "code", "chem", "input", "img", "a")
	p.AllowAttrs("colspan", "rowspan", "align").OnElements("td", "th")
	p.AllowAttrs("display").OnElements("math")
	p.AllowAttrs("type").Matching(bluemonday.SpaceSeparatedTokens).OnElements("input")
	p.AllowAttrs("checked", "value").OnElements("input")
	p.AllowAttrs("alt").OnElements("img") // no src: pages never load remote content
	p.AllowAttrs("href").OnElements("a")
	p.AllowURLSchemes("http", "https", "mailto")
	p.RequireNoReferrerOnLinks(true)
	p.AllowNoAttrs().OnElements("span", "a", "input", "img")
	return p
}()

var md = converter.NewConverter(converter.WithPlugins(base.NewBasePlugin(), commonmark.NewCommonmarkPlugin(), table.NewTablePlugin()))

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func render(n *html.Node) string {
	var b bytes.Buffer
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		_ = html.Render(&b, c)
	}
	return b.String()
}

// exponent reports a number raised to a numeric power.
func exponent(n *html.Node) bool {
	p := n.PrevSibling
	if p == nil || p.Type != html.TextNode || p.Data == "" {
		return false
	}
	last := p.Data[len(p.Data)-1]
	power := strings.TrimLeft(textOf(n), "+-−")
	_, err := strconv.Atoi(power)
	return last >= '0' && last <= '9' && err == nil
}

// forMarkdown rewrites elements that Markdown conversion would otherwise drop.
func forMarkdown(n *html.Node) {
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		text := ""
		switch {
		case c.Type != html.ElementNode:
		case c.Data == "sup" && exponent(c):
			// Markdown has no superscript: without the caret 10<sup>3</sup> reads as 103.
			text = "^" + textOf(c)
		case c.Data == "input":
			checked := false
			for _, a := range c.Attr {
				checked = checked || a.Key == "checked"
			}
			text = "☐ "
			if checked {
				text = "☒ "
			}
		case c.Data == "img":
			if alt := attr(c, "alt"); alt != "" {
				text = "[Image: " + alt + "]"
			}
		case c.Data == "math":
			d := "$"
			if attr(c, "display") == "block" {
				d = "$$"
			}
			text = d + textOf(c) + d
		}
		if text != "" {
			n.InsertBefore(&html.Node{Type: html.TextNode, Data: text}, c)
			n.RemoveChild(c)
		} else {
			forMarkdown(c)
		}
		c = next
	}
}

func textOf(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(textOf(c))
		b.WriteByte(' ')
	}
	return strings.TrimSpace(b.String())
}

func fragment(s string) *html.Node {
	root := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(s), root)
	if err != nil {
		root.AppendChild(&html.Node{Type: html.TextNode, Data: s})
		return root
	}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	return root
}

// Text is the visible text of a block, used to check extracted values.
func Text(b Block) string { return textOf(fragment(b.HTML)) }

func toMarkdown(clean string) string {
	root := fragment(clean)
	forMarkdown(root)
	out, err := md.ConvertString(render(root))
	if err != nil {
		return textOf(root)
	}
	return strings.TrimSpace(strings.ReplaceAll(out, `\^`, "^"))
}

func stripFence(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") && strings.HasSuffix(s, "```") && len(s) > 6 {
		if i := strings.IndexByte(s, '\n'); i > 0 {
			s = strings.TrimSpace(s[i+1 : len(s)-3])
		}
	}
	return s
}

// scale converts Chandra's 0-1000 box to pixels.
func scale(s string, w, h int) []int {
	f := strings.Fields(strings.NewReplacer(",", " ", "[", " ", "]", " ").Replace(s))
	if len(f) != 4 {
		return nil
	}
	out := make([]int, 4)
	for i, v := range f {
		n, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil
		}
		n = min(max(n, 0), 1000)
		size := w
		if i%2 == 1 {
			size = h
		}
		out[i] = int(n * float64(size) / 1000)
	}
	return out
}

// Parse reads one page of model output. kind is "chandra" or "markdown".
func Parse(kind, raw string, page, width, height int) []Block {
	raw = stripFence(raw)
	blocks := []Block{}
	add := func(label, bbox, inner, markdown string) {
		clean := strings.TrimSpace(policy.Sanitize(inner))
		if markdown == "" {
			markdown = toMarkdown(clean)
		}
		if label == "Blank-Page" || (clean == "" && markdown == "") {
			return
		}
		blocks = append(blocks, Block{ID: fmt.Sprintf("/page/%d/%s/%d", page, label, len(blocks)), Page: page,
			Label: label, BBox: scale(bbox, width, height), HTML: clean, Markdown: markdown})
	}
	if kind == "markdown" {
		var out bytes.Buffer
		if err := goldmark.New(goldmark.WithExtensions(extension.GFM)).Convert([]byte(raw), &out); err != nil {
			add("Text", "", html.EscapeString(raw), raw)
		} else {
			add("Text", "", out.String(), raw)
		}
		return blocks
	}
	root := fragment(raw)
	loose := &strings.Builder{}
	flush := func() {
		if strings.TrimSpace(loose.String()) != "" {
			add("Text", "", loose.String(), "")
		}
		loose.Reset()
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "div" && attr(c, "data-label") != "" {
			flush()
			label := strings.Map(func(r rune) rune {
				if r == '-' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' {
					return r
				}
				return -1
			}, attr(c, "data-label"))
			add(label, attr(c, "data-bbox"), render(c), "")
			continue
		}
		_ = html.Render(loose, c)
	}
	flush()
	return blocks
}

func furniture(label string) bool { return label == "Page-Header" || label == "Page-Footer" }

// Markdown and HTML join a page's blocks. Running headers and footers are
// kept only when they are all the page has.
func Markdown(blocks []Block, all bool) string {
	parts := []string{}
	for _, b := range blocks {
		if (all || !furniture(b.Label)) && b.Markdown != "" {
			parts = append(parts, b.Markdown)
		}
	}
	if len(parts) == 0 && !all {
		return Markdown(blocks, true)
	}
	return strings.Join(parts, "\n\n")
}

func HTML(blocks []Block) string {
	var b strings.Builder
	for _, x := range blocks {
		fmt.Fprintf(&b, "<div data-block-id=%q data-label=%q>%s</div>\n", x.ID, x.Label, x.HTML)
	}
	return b.String()
}
