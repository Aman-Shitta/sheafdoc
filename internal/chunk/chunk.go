// Package chunk splits parsed documents into pieces for search and RAG. It works
// only from layout blocks, so it does not know or care which OCR model ran.
package chunk

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"paperlane/internal/layout"
)

// Source is where part of a chunk is printed, for highlighting it on the page.
type Source struct {
	Block string `json:"block_id"`
	Page  int    `json:"page"`
	BBox  []int  `json:"bbox,omitempty"` // pixels: x0 y0 x1 y1
}

type Chunk struct {
	Index   int      `json:"index"`
	Type    string   `json:"type"`    // text or table
	Section []string `json:"section"` // headings above this chunk, outermost first
	Text    string   `json:"text"`    // Markdown
	Pages   []int    `json:"pages"`
	Sources []Source `json:"sources"`
}

// piece is a heading, a paragraph or a table, with the block it came from.
type piece struct {
	text           string
	heading, table bool
	src            Source
}

var (
	blank    = regexp.MustCompile(`\n[ \t]*\n`)
	numbered = regexp.MustCompile(`^(\d+(?:\.\d+)*)[.)]?\s`)
)

func pieces(blocks []layout.Block) []piece {
	out := []piece{}
	for _, b := range blocks {
		if b.Label == "Page-Header" || b.Label == "Page-Footer" {
			continue // running headers and page numbers only pollute search
		}
		src := Source{Block: b.ID, Page: b.Page, BBox: b.BBox}
		text := strings.TrimSpace(b.Markdown)
		switch {
		case text == "":
		case b.Label == "Table":
			out = append(out, piece{text: withHeader(text), table: true, src: src})
		case b.Label == "Section-Header":
			out = append(out, piece{text: text, heading: true, src: src})
		default:
			// A model without layout returns a whole page as one block, so look inside.
			for _, p := range blank.Split(text, -1) {
				if p = strings.TrimSpace(p); p != "" {
					out = append(out, piece{text: p, src: src,
						heading: strings.HasPrefix(p, "#") && !strings.Contains(p, "\n"),
						table:   strings.HasPrefix(p, "|") && strings.Contains(p, "\n")})
				}
			}
		}
	}
	return out
}

type heading struct {
	level int
	text  string
}

// Build splits a document's blocks, given in reading order, into chunks of about
// maxChars. A chunk never crosses a heading, a table is kept whole when it fits,
// and a table that does not fit is split between rows with its header repeated.
func Build(blocks []layout.Block, maxChars int) []Chunk {
	out := []Chunk{}
	var path []heading
	var pending []piece // headings waiting for the text that follows them
	var body []piece
	section := func() []string {
		s := []string{}
		for _, h := range path {
			s = append(s, h.text)
		}
		return s
	}
	emit := func(kind, text string, from []piece) {
		c := Chunk{Index: len(out), Type: kind, Section: section(), Pages: []int{}, Sources: []Source{}}
		parts := []string{}
		for _, h := range pending {
			parts = append(parts, h.text)
		}
		for _, p := range slices.Concat(pending, from) {
			if !slices.ContainsFunc(c.Sources, func(s Source) bool { return s.Block == p.src.Block }) {
				c.Sources = append(c.Sources, p.src)
			}
			if !slices.Contains(c.Pages, p.src.Page) {
				c.Pages = append(c.Pages, p.src.Page)
			}
		}
		if text != "" {
			parts = append(parts, text)
		}
		c.Text = strings.Join(parts, "\n\n")
		out = append(out, c)
		pending = nil
	}
	flush := func() {
		if len(body) == 0 {
			return
		}
		texts := make([]string, len(body))
		for i, p := range body {
			texts[i] = p.text
		}
		emit("text", strings.Join(texts, "\n\n"), body)
		body = nil
	}
	size := func() (n int) {
		for _, p := range body {
			n += utf8.RuneCountInString(p.text) + 2
		}
		return n
	}
	for _, p := range pieces(blocks) {
		switch {
		case p.heading:
			flush()
			name := strings.Join(strings.Fields(strings.TrimLeft(p.text, "# ")), " ")
			level := 1
			if m := numbered.FindStringSubmatch(name); m != nil {
				level = strings.Count(m[1], ".") + 1
			} else if len(path) == 0 {
				level = 0 // an unnumbered first heading is the document's title
			}
			for len(path) > 0 && path[len(path)-1].level >= level {
				path = path[:len(path)-1]
			}
			path = append(path, heading{level, name})
			pending = append(pending, p)
		case p.table:
			flush()
			for _, part := range splitTable(p.text, maxChars) {
				emit("table", part, []piece{p})
			}
		default:
			for _, part := range splitText(p.text, maxChars) {
				if len(body) > 0 && size()+utf8.RuneCountInString(part) > maxChars {
					flush()
				}
				body = append(body, piece{text: part, src: p.src})
			}
		}
	}
	flush()
	if len(pending) > 0 { // headings with nothing under them are still text on the page
		emit("text", "", nil)
	}
	return out
}

// withHeader makes the first row the header when the header row is empty, which is
// what a table converts to if the OCR model did not mark its header cells.
func withHeader(table string) string {
	lines := strings.Split(table, "\n")
	if len(lines) < 3 || strings.Trim(lines[0], "| \t") != "" || !strings.Contains(lines[1], "---") {
		return table
	}
	return strings.Join(slices.Concat([]string{lines[2], lines[1]}, lines[3:]), "\n")
}

func splitTable(table string, maxChars int) []string {
	lines := strings.Split(table, "\n")
	if utf8.RuneCountInString(table) <= maxChars || len(lines) < 4 || !strings.Contains(lines[1], "---") {
		return []string{table}
	}
	head := lines[0] + "\n" + lines[1]
	out, cur := []string{}, head
	for _, row := range lines[2:] {
		if cur != head && utf8.RuneCountInString(cur)+utf8.RuneCountInString(row)+1 > maxChars {
			out, cur = append(out, cur), head
		}
		cur += "\n" + row
	}
	return append(out, cur)
}

// splitText cuts a long paragraph after a sentence if it can, else between words.
func splitText(s string, maxChars int) []string {
	out := []string{}
	for r := []rune(s); len(r) > 0; {
		if len(r) <= maxChars {
			return append(out, string(r))
		}
		cut := 0
		for i := maxChars - 1; i > maxChars/2; i-- {
			if strings.ContainsRune(".!?।", r[i-1]) && (r[i] == ' ' || r[i] == '\n') {
				cut = i
				break
			}
		}
		for i := maxChars; cut == 0 && i > maxChars/2; i-- {
			if r[i] == ' ' || r[i] == '\n' {
				cut = i
			}
		}
		if cut == 0 {
			cut = maxChars
		}
		out = append(out, strings.TrimSpace(string(r[:cut])))
		r = []rune(strings.TrimSpace(string(r[cut:])))
	}
	return out
}
