// Package statement turns the tables of a bank statement into transactions and
// checks that they add up. Amounts are copied from the page text by code, so no
// model can invent or retype one.
package statement

import (
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"paperlane/internal/layout"
)

type Row struct {
	ID          string `bson:"id"`
	Page        int    `bson:"page"`
	Block       string `bson:"block"` // table the row came from
	Date        string `bson:"date"`  // as printed: day/month order is not guessed
	Description string `bson:"description"`
	Amount      *int64 `bson:"amount"` // money in is positive; nil = unreadable
	Balance     *int64 `bson:"balance"`
	Unread      string `bson:"unread,omitempty"` // the text that could not be read
	Guessed     bool   `bson:"guessed"`          // nothing said which way the money moved
	Edited      bool   `bson:"edited"`
	Lines       [2]int `bson:"lines"` // first and last line of the table it came from
}

type Statement struct {
	Opening *int64 `bson:"opening"`
	Closing *int64 `bson:"closing"`
	Rows    []Row  `bson:"rows"`
}

const month = `(?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\.?`

var (
	dateRe = regexp.MustCompile(`(?i)^(\d{4}-\d{1,2}-\d{1,2}|\d{1,2}[/.-]\d{1,2}([/.-]\d{2}(\d{2})?)?|\d{1,2}[ -]?` + month + `([ ,-]+\d{2}(\d{2})?)?|` + month + ` ?\d{1,2}(,? ?\d{4})?)\*?$`)
	// An amount inside a sentence: it must show two decimals, so years and account numbers do not match.
	inline  = regexp.MustCompile(`[(+\-−]?\s?[$€£₹]?\s?-?\d[\d,]*\.\d{2}\)?(\s?(CR|DR|Cr|Dr)\b)?-?`)
	opening = regexp.MustCompile(`(?i)\b(beginning|opening|starting|previous)\s+balance\b|\bbalance\s+(brought\s+forward|forward)\b|\bb/f\b`)
	closing = regexp.MustCompile(`(?i)\b(ending|closing)\s+balance\b|\bbalance\s+carried\s+forward\b`)
	totals  = regexp.MustCompile(`(?i)\b(sub)?total\b`)
	moneyIn = regexp.MustCompile(`(?i)\b(deposits?|credits|additions)\b`)
	moneyOu = regexp.MustCompile(`(?i)\b(withdrawals?|debits|subtractions|checks|cheques|fees|charges|purchases|payments)\b`)
)

type column int

const (
	other column = iota
	date
	description
	debit
	credit
	amount
	balance
	direction // a Dr/Cr column
	reference
)

var headings = []struct {
	role column
	re   *regexp.Regexp
}{
	{direction, regexp.MustCompile(`^(dr ?/ ?cr|cr ?/ ?dr|type)$`)},
	{date, regexp.MustCompile(`\bdate\b`)},
	{balance, regexp.MustCompile(`\bbalance\b`)},
	{reference, regexp.MustCompile(`\b(ref|reference|chq|cheque|check)\b`)},
	{debit, regexp.MustCompile(`\b(debits?|withdrawals?|paid out|money out|dr)\b`)},
	{credit, regexp.MustCompile(`\b(credits?|deposits?|paid in|money in|cr)\b`)},
	{amount, regexp.MustCompile(`\bamount\b`)},
	{description, regexp.MustCompile(`\b(description|particulars|narration|details|transactions?|payee|memo|remarks)\b`)},
}

func role(h string) column {
	h = strings.ToLower(h)
	for _, x := range headings {
		if x.re.MatchString(h) {
			return x.role
		}
	}
	return other
}

// text is a node's visible text on one line.
func text(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		if n.DataAtom == atom.Br {
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.DataAtom == atom.P || n.DataAtom == atom.Div || n.DataAtom == atom.Li {
			b.WriteByte(' ')
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

// grid reads the tables of a block as rows of cells, repeating nothing for spans.
func grid(src string) (tables [][][]string, lines []string) {
	root, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch n.DataAtom {
		case atom.Table:
			t := [][]string{}
			var rows func(*html.Node)
			rows = func(n *html.Node) {
				if n.DataAtom == atom.Tr {
					r := []string{}
					for c := n.FirstChild; c != nil; c = c.NextSibling {
						if c.DataAtom != atom.Td && c.DataAtom != atom.Th {
							continue
						}
						r = append(r, text(c))
						for _, a := range c.Attr {
							var span int
							if a.Key == "colspan" {
								fmt.Sscan(a.Val, &span)
								for i := 1; i < min(span, 12); i++ {
									r = append(r, "")
								}
							}
						}
					}
					t = append(t, r)
					return
				}
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					rows(c)
				}
			}
			rows(n)
			tables = append(tables, t)
			return
		case atom.P, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.Li:
			// <br> separates label lines in summaries.
			var cur strings.Builder
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.DataAtom == atom.Br {
					lines = append(lines, cur.String())
					cur.Reset()
					continue
				}
				if c.Type == html.TextNode {
					cur.WriteString(c.Data)
				} else {
					cur.WriteString(text(c))
				}
			}
			lines = append(lines, cur.String())
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return
}

type parser struct {
	st      Statement
	section int // +1 under a deposits heading, -1 under withdrawals
	last    []column
}

func (p *parser) balances(line string) {
	for _, x := range []struct {
		re  *regexp.Regexp
		dst **int64
	}{{opening, &p.st.Opening}, {closing, &p.st.Closing}} {
		loc := x.re.FindStringIndex(line)
		if loc == nil || *x.dst != nil {
			continue
		}
		found := inline.FindAllString(line[loc[1]:], -1)
		if len(found) == 0 {
			continue
		}
		if m, ok := ParseMoney(found[0]); ok {
			*x.dst = &m.Cents
		}
	}
}

func (p *parser) heading(line string) {
	if len(line) > 90 {
		return
	}
	in, out := moneyIn.MatchString(line), moneyOu.MatchString(line)
	switch {
	case in && !out:
		p.section = 1
	case out && !in:
		p.section = -1
	case in && out:
		p.section = 0
	}
}

// header finds the heading row of a transaction table.
func header(t [][]string) (int, []column) {
	for i := 0; i < len(t) && i < 4; i++ {
		cols := make([]column, len(t[i]))
		has := map[column]bool{}
		for j, c := range t[i] {
			cols[j] = role(c)
			has[cols[j]] = true
		}
		if has[date] && (has[amount] || has[debit] || has[credit]) {
			return i, cols
		}
	}
	return -1, nil
}

// groups splits a table printed as several side-by-side lists (checks often are).
func groups(cols []column) [][2]int {
	starts := []int{}
	for i, c := range cols {
		if c == date {
			starts = append(starts, i)
		}
	}
	money := func(a, b int) bool {
		for _, c := range cols[a:b] {
			if c == amount || c == debit || c == credit {
				return true
			}
		}
		return false
	}
	if len(starts) > 1 {
		out := [][2]int{}
		for i, s := range starts {
			end := len(cols)
			if i+1 < len(starts) {
				end = starts[i+1]
			}
			if i == 0 {
				s = 0
			}
			if !money(s, end) {
				return [][2]int{{0, len(cols)}} // "Date | Value date": one list
			}
			out = append(out, [2]int{s, end})
		}
		return out
	}
	return [][2]int{{0, len(cols)}}
}

func (p *parser) table(t [][]string, page int, block string) {
	start, cols := header(t)
	if start < 0 {
		// A continuation without headings: same shape and it begins with a date.
		if p.last == nil || len(t) == 0 || len(t[0]) != len(p.last) {
			return
		}
		looks := false
		for i, c := range p.last {
			looks = looks || c == date && dateRe.MatchString(t[0][i])
		}
		if !looks {
			return
		}
		cols = p.last
	}
	p.last = cols
	for _, g := range groups(cols) {
		previous := ""
		for i, cells := range t[start+1:] {
			if g[0] >= len(cells) {
				continue
			}
			previous = p.row(cells[g[0]:min(g[1], len(cells))], cols[g[0]:min(g[1], len(cols))], previous, page, block, start+1+i)
		}
	}
}

// row reads one line of a table and returns the date to carry forward.
func (p *parser) row(cells []string, cols []column, previous string, page int, block string, line int) string {
	var day, dir, unread string
	var words []string
	var value, bal *Money
	sign := 0 // set by a debit or credit column
	all := strings.TrimSpace(strings.Join(cells, " "))
	for i, c := range cells {
		if i >= len(cols) || strings.Trim(c, " -–—") == "" {
			continue
		}
		switch cols[i] {
		case date:
			if day == "" {
				if dateRe.MatchString(c) {
					day = strings.TrimSuffix(c, "*")
				} else {
					words = append(words, c)
				}
			}
		case description, reference, other:
			words = append(words, c)
		case direction:
			dir = strings.ToLower(c)
		case balance:
			if m, ok := ParseMoney(c); ok {
				bal = &m
			}
		case amount, debit, credit:
			m, ok := ParseMoney(c)
			if !ok {
				unread = c
				continue
			}
			if value != nil && m.Cents == 0 {
				continue
			}
			value = &m
			sign = map[column]int{debit: -1, credit: 1}[cols[i]]
		}
	}
	desc := strings.Join(words, " ")
	if day == "" && (opening.MatchString(all) || closing.MatchString(all)) {
		p.balances(all)
		return previous
	}
	if opening.MatchString(desc) && value == nil && bal != nil {
		if p.st.Opening == nil {
			p.st.Opening = &bal.Cents
		}
		return previous
	}
	if value == nil && unread == "" {
		// Wrapped description lines belong to the row above.
		if day == "" && desc != "" && len(p.st.Rows) > 0 && !totals.MatchString(desc) && p.st.Rows[len(p.st.Rows)-1].Block == block {
			p.st.Rows[len(p.st.Rows)-1].Description += " " + desc
			p.st.Rows[len(p.st.Rows)-1].Lines[1] = line
			return previous
		}
		if day == "" {
			return previous
		}
	}
	if day == "" {
		if totals.MatchString(all) || previous == "" {
			return previous
		}
		day = previous
	}
	r := Row{ID: fmt.Sprintf("r%d", len(p.st.Rows)+1), Page: page, Block: block, Date: day, Description: desc, Lines: [2]int{line, line}}
	if bal != nil {
		r.Balance = &bal.Cents
	}
	if value == nil {
		if unread == "" && bal == nil {
			return day
		}
		r.Unread = unread
		p.st.Rows = append(p.st.Rows, r)
		return day
	}
	v := value.Cents
	abs := max(v, -v)
	switch {
	case sign != 0:
		v = int64(sign) * abs
	case value.Signed:
	case strings.HasPrefix(dir, "d"):
		v = -abs
	case strings.HasPrefix(dir, "c"):
		v = abs
	case p.section != 0:
		v = int64(p.section) * abs
	default:
		r.Guessed = true
	}
	r.Amount = &v
	p.st.Rows = append(p.st.Rows, r)
	return day
}

// Parse reads the blocks of every page, in reading order.
func Parse(blocks []layout.Block) Statement {
	p := &parser{st: Statement{Rows: []Row{}}}
	for _, b := range blocks {
		tables, lines := grid(b.HTML)
		for _, l := range lines {
			l = strings.Join(strings.Fields(l), " ")
			p.balances(l)
			if b.Label == "Section-Header" || b.Label == "Caption" || b.Label == "Text" && !inline.MatchString(l) && len(l) < 50 {
				p.heading(l)
			}
		}
		for _, t := range tables {
			for _, r := range t {
				p.balances(strings.Join(r, " "))
			}
			// A heading can be the table's own first row.
			if len(t) > 0 {
				if first := strings.TrimSpace(strings.Join(t[0], " ")); !inline.MatchString(first) {
					if i, _ := header(t); i > 0 {
						p.heading(first)
					}
				}
			}
			p.table(t, b.Page, b.ID)
		}
	}
	settle(&p.st)
	return p.st
}

// settle uses a running balance to fix the direction of guessed amounts.
func settle(s *Statement) {
	prev := s.Opening
	for i := range s.Rows {
		r := &s.Rows[i]
		if r.Guessed && prev != nil && r.Balance != nil && r.Amount != nil {
			if d := *r.Balance - *prev; d == *r.Amount || d == -*r.Amount {
				r.Amount, r.Guessed = &d, false
			}
		}
		prev = r.Balance
	}
}
