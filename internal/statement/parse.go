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
	// While parsing: the amount as printed, when it came from a single amount column.
	printed *int64
}

type Statement struct {
	Opening *int64 `bson:"opening"`
	Closing *int64 `bson:"closing"`
	Rows    []Row  `bson:"rows"`
}

// English and French month names and their abbreviations.
const month = `(?:(?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*|janv|f[ée]vr(?:ier)?|avr(?:il)?|mai|juin|juil(?:let)?|ao[ûu]t|d[ée]c(?:embre)?)\.?`

var (
	dateRe = regexp.MustCompile(`(?i)^(\d{4}-\d{1,2}-\d{1,2}|\d{1,2}[/.-]\d{1,2}([/.-]\d{2}(\d{2})?)?|\d{1,2}[ -]?` + month + `([ ,-]+\d{2}(\d{2})?)?|` + month + ` ?\d{1,2}(,? ?\d{4})?)\*?$`)
	// A date at the start of a cell or line that goes on to describe the transaction.
	leadingDate = regexp.MustCompile(`(?i)^(\d{4}-\d{1,2}-\d{1,2}|\d{1,2}[/.-]\d{1,2}[/.-]\d{2}(?:\d{2})?|\d{1,2} ` + month + `(?: \d{2}(?:\d{2})?)?)(?:\s+(.*))?$`)
	// An amount and the balance after it, ending a line.
	amountBalance = regexp.MustCompile(`^(.*?)\s*(\d{1,3}(?:,\d{3})*\.\d{2})\s+(-?\d{1,3}(?:,\d{3})*\.\d{2})$`)
	// An amount with a decimal comma: 10 750,00 or 10.750,00.
	inlineComma = regexp.MustCompile(`[+\-−]?\s?\b\d{1,3}(?:[ .\x{00a0}\x{202f}]?\d{3})*,\d{2}\b`)
	// An amount inside a sentence: it must show two decimals, so years and account numbers do not match.
	inline  = regexp.MustCompile(`[(+\-−]?\s?[$€£₹]?\s?-?\d[\d,]*\.\d{2}\)?(\s?(CR|DR|Cr|Dr)\b)?-?`)
	opening = regexp.MustCompile(`(?i)\b(beginning|opening|starting|previous)\s+balance\b|\bbalance\s+(brought\s+forward|forward)\b|\bb/f\b|\bsolde\s+d['’]ouverture\b`)
	closing = regexp.MustCompile(`(?i)\b(ending|closing)\s+balance\b|\bbalance\s+carried\s+forward\b|\bsolde\s+de\s+(fermeture|cl[ôo]ture)\b`)
	totals  = regexp.MustCompile(`(?i)\b(sub)?total\b`)
	// "Balance as of 01.05.2025:", printed once for the start and once for the end.
	asOf          = regexp.MustCompile(`(?i)\bbalance\s+as\s+of\s+\d{1,2}[./-]\d{1,2}[./-]\d{2}(?:\d{2})?:?`)
	previousLabel = regexp.MustCompile(`(?i)\bprevious\s+balance\b`)
	newLabel      = regexp.MustCompile(`(?i)^\s*new\s+balance\b`)
	cardStatement = regexp.MustCompile(`(?i)\bminimum\s+payment\s+(due|warning)\b`)
	moneyIn       = regexp.MustCompile(`(?i)\b(deposits?|credits|additions)\b`)
	moneyOu       = regexp.MustCompile(`(?i)\b(withdrawals?|debits|subtractions|checks|cheques|fees|charges|purchases|payments)\b`)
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
	{balance, regexp.MustCompile(`\b(balance|solde)\b`)},
	{reference, regexp.MustCompile(`\b(ref|reference|chq|cheque|check)\b`)},
	{debit, regexp.MustCompile(`\b(debits?|d[ée]bits?|withdrawals?|retraits?|paid out|money out|dr)\b`)},
	{credit, regexp.MustCompile(`\b(credits?|cr[ée]dits?|deposits?|d[ée]p[ôo]ts?|paid in|money in|cr)\b`)},
	{amount, regexp.MustCompile(`\b(amount|montant)\b`)},
	{description, regexp.MustCompile(`\b(description|particulars|narration|details|d[ée]tails|libell[ée]|transactions?|payee|memo|remarks)\b`)},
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

	card              bool             // the document talks about a minimum payment
	previous, current *int64           // "Previous Balance" and "New Balance"
	dated             []string         // "Balance as of <date>" labels, in order
	datedValue        map[string]int64 // and the amount printed after each
}

// amountAfter is the first amount in s, with a decimal point or a decimal comma.
func amountAfter(s string) (int64, bool) {
	found := inlineComma.FindString(s)
	if found == "" {
		found = inline.FindString(s)
	}
	m, ok := ParseMoney(found)
	return m.Cents, ok && found != ""
}

// summary notes the balances that only mean something together with others.
func (p *parser) summary(line string) {
	p.card = p.card || cardStatement.MatchString(line)
	if loc := previousLabel.FindStringIndex(line); loc != nil && p.previous == nil {
		if v, ok := amountAfter(line[loc[1]:]); ok {
			p.previous = &v
		}
	}
	if loc := newLabel.FindStringIndex(line); loc != nil && p.current == nil {
		if v, ok := amountAfter(line[loc[1]:]); ok {
			p.current = &v
		}
	}
	if loc := asOf.FindStringIndex(line); loc != nil {
		label := strings.ToLower(line[loc[0]:loc[1]])
		if _, seen := p.datedValue[label]; !seen {
			if v, ok := amountAfter(line[loc[1]:]); ok {
				if p.datedValue == nil {
					p.datedValue = map[string]int64{}
				}
				p.dated, p.datedValue[label] = append(p.dated, label), v
			}
		}
	}
}

func (p *parser) balances(line string) {
	p.summary(line)
	for _, x := range []struct {
		re  *regexp.Regexp
		dst **int64
	}{{opening, &p.st.Opening}, {closing, &p.st.Closing}} {
		loc := x.re.FindStringIndex(line)
		if loc == nil || *x.dst != nil {
			continue
		}
		rest := line[loc[1]:]
		found := inline.FindAllString(rest, -1)
		if len(found) == 0 {
			found = inlineComma.FindAllString(rest, -1)
		}
		if len(found) == 0 {
			continue
		}
		pick := found[0]
		if strings.Contains(strings.ToLower(line[loc[0]:loc[1]]), "carried") {
			pick = found[len(found)-1] // often follows the column totals
		}
		if m, ok := ParseMoney(pick); ok {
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
		// No date column: some banks print the date at the start of the description.
		if has[description] && has[balance] && (has[amount] || has[debit] || has[credit]) && i+1 < len(t) {
			for j, role := range cols {
				if role == description && j < len(t[i+1]) && leadingDate.MatchString(t[i+1][j]) {
					cols[j] = date
					return i, cols
				}
			}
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
		// A page break can leave a stray line, such as the rest of an IBAN, above the first row.
		looks := false
		for _, cells := range t[:min(len(t), 3)] {
			for i, c := range p.last {
				looks = looks || c == date && i < len(cells) && dateRe.MatchString(cells[i])
			}
		}
		if !looks {
			return
		}
		cols, start = p.last, -1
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
				} else if m := leadingDate.FindStringSubmatch(c); m != nil {
					day = m[1]
					if m[2] != "" {
						words = append(words, m[2])
					}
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
	if m, b, ok := p.shifted(cells, cols); ok {
		value, bal, sign, unread = &m, &b, 0, ""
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
	// A second line of the same transaction, such as a reference number, read with a zero amount.
	if n := len(p.st.Rows); n > 0 && value != nil && value.Cents == 0 && bal == nil {
		if last := &p.st.Rows[n-1]; last.Block == block && last.Date == day {
			last.Description = strings.TrimSpace(last.Description + " " + desc)
			last.Lines[1] = line
			return day
		}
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
	if sign == 0 && bal == nil {
		printed := value.Cents
		r.printed = &printed
	}
	r.Amount = &v
	p.st.Rows = append(p.st.Rows, r)
	return day
}

// balanceSoFar is the balance before the next row, if the statement has said.
func (p *parser) balanceSoFar() *int64 {
	if n := len(p.st.Rows); n > 0 {
		return p.st.Rows[n-1].Balance
	}
	return p.st.Opening
}

// shifted recognises a row where OCR dropped an empty cell, so that the amount sits
// in the debit column and the balance in the credit column. It only says so when
// the previous balance proves it.
func (p *parser) shifted(cells []string, cols []column) (value, bal Money, ok bool) {
	at := map[column]string{}
	for i, c := range cells {
		if i < len(cols) {
			at[cols[i]] = strings.TrimSpace(c)
		}
	}
	prev := p.balanceSoFar()
	if prev == nil || at[balance] != "" {
		return
	}
	first, ok1 := ParseMoney(at[debit])
	second, ok2 := ParseMoney(at[credit])
	if !ok1 || !ok2 || first.Cents <= 0 {
		return
	}
	switch second.Cents - *prev {
	case first.Cents, -first.Cents:
		return Money{second.Cents - *prev, true}, second, true
	}
	return
}

// textRows reads transactions from a table that came back as lines of text: a date,
// some description, then the amount and the new balance. Unrelated text can look
// like that, so nothing is kept unless the balances confirm it.
func (p *parser) textRows(lines []string, page int, block string) {
	var rows []Row
	var day string
	var words []string
	prev, proved := p.balanceSoFar(), 0
	for n, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if opening.MatchString(line) || closing.MatchString(line) {
			day, words = "", nil
			continue
		}
		if m := leadingDate.FindStringSubmatch(line); m != nil {
			day, words, line = m[1], nil, m[2]
		}
		if day == "" || line == "" {
			continue
		}
		m := amountBalance.FindStringSubmatch(line)
		if m == nil {
			words = append(words, line)
			continue
		}
		if m[1] != "" {
			words = append(words, m[1])
		}
		amt, ok1 := ParseMoney(m[2])
		after, ok2 := ParseMoney(m[3])
		if !ok1 || !ok2 {
			continue
		}
		r := Row{ID: fmt.Sprintf("r%d", len(p.st.Rows)+len(rows)+1), Page: page, Block: block, Date: day,
			Description: strings.Join(words, " "), Lines: [2]int{n, n}}
		v, b := amt.Cents, after.Cents
		if prev != nil && (b-*prev == v || b-*prev == -v) {
			v = b - *prev
			proved++
		} else {
			r.Guessed = true
		}
		r.Amount, r.Balance = &v, &b
		prev = &b
		rows = append(rows, r)
		day, words = "", nil
	}
	if proved >= 2 || proved == 1 && len(rows) == 1 {
		p.st.Rows = append(p.st.Rows, rows...)
	}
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
		if b.Label == "Table" && len(tables) == 0 {
			p.textRows(lines, b.Page, b.ID)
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
	p.finish()
	settle(&p.st)
	return p.st
}

// finish applies what can only be decided once the whole statement has been read.
func (p *parser) finish() {
	s := &p.st
	if len(p.dated) == 2 && s.Opening == nil && s.Closing == nil {
		from, to := p.datedValue[p.dated[0]], p.datedValue[p.dated[1]]
		s.Opening, s.Closing = &from, &to
	}
	if !p.card || p.previous == nil || p.current == nil || len(s.Rows) == 0 {
		return
	}
	// A card prints what is owed: purchases positive, refunds and payments negative.
	sum, all := int64(0), true
	for _, r := range s.Rows {
		if r.printed == nil {
			all = false
			break
		}
		sum += *r.printed
	}
	if all && sum == *p.current-*p.previous {
		for i := range s.Rows {
			v := -*s.Rows[i].printed
			s.Rows[i].Amount, s.Rows[i].Guessed = &v, false
		}
		from, to := -*p.previous, -*p.current
		s.Opening, s.Closing = &from, &to
		return
	}
	for i, r := range s.Rows {
		if r.printed != nil && *r.printed < 0 {
			s.Rows[i].Guessed = true
		}
	}
}

// settle uses the printed balances to fix or confirm the direction of guessed amounts.
func settle(s *Statement) {
	if s.Opening != nil && s.Closing != nil && len(s.Rows) > 0 {
		sum, all := *s.Opening, true
		for _, r := range s.Rows {
			if r.Amount == nil {
				all = false
				break
			}
			sum += *r.Amount
		}
		if all && sum == *s.Closing { // the amounts as read explain the closing balance
			for i := range s.Rows {
				s.Rows[i].Guessed = false
			}
		}
	}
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
