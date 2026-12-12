package doctype

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"paperlane/internal/statement"
)

func list(d map[string]any, key string) []map[string]any {
	rows, _ := d[key].([]any)
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		if m, ok := r.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func num(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case float64:
		return x, true
	case int:
		return float64(x), true
	case string:
		if m, ok := statement.ParseMoney(x); ok {
			return float64(m.Cents) / 100, true
		}
	}
	return 0, false
}

func cents(f float64) int64 { return int64(math.Round(f * 100)) }
func money(c int64) string  { return statement.Format(c) }

type builder struct{ r Report }

func newBuilder() *builder { return &builder{Report{Issues: map[string][]Issue{}}} }

func (b *builder) check(name, status, detail string) {
	b.r.Checks = append(b.r.Checks, Check{name, status, detail})
}

func (b *builder) issue(key, level, text string) {
	b.r.Issues[key] = append(b.r.Issues[key], Issue{level, text})
}

// compare records whether two amounts agree.
func (b *builder) compare(name, left string, l int64, right string, r int64) {
	status := "ok"
	if l != r {
		status = "mismatch"
	}
	b.check(name, status, fmt.Sprintf("%s %s, %s %s", left, money(l), right, money(r)))
}

func (b *builder) finish(required map[string]bool) Report {
	var missing []string
	for name, ok := range required {
		if !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		b.check("Required details found", "mismatch", "Missing: "+strings.Join(sorted(missing), ", "))
	}
	state := "unverified"
	for _, c := range b.r.Checks {
		if c.Status == "mismatch" {
			state = "mismatch"
			break
		}
		if c.Status == "ok" {
			state = "ok"
		}
	}
	b.r.State = state
	return b.r
}

func sorted(s []string) []string {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
	return s
}

func has(d map[string]any, key string) bool {
	v, ok := d[key]
	if s, isStr := v.(string); isStr {
		return strings.TrimSpace(s) != ""
	}
	return ok && v != nil
}

func sum(rows []map[string]any, key string) (total int64, all bool) {
	all = true
	for _, r := range rows {
		if f, ok := num(r[key]); ok {
			total += cents(f)
		} else {
			all = false
		}
	}
	return
}

func amount(d map[string]any, key string) (int64, bool) {
	f, ok := num(d[key])
	return cents(f), ok
}

// commercial serves invoices and receipts: line items, then subtotal, extras and total.
func commercial(required ...string) func(map[string]any) Report {
	return func(d map[string]any) Report {
		b := newBuilder()
		items := list(d, "items")
		for _, it := range items {
			q, okQ := num(it["quantity"])
			u, okU := num(it["unit_price"])
			a, okA := num(it["amount"])
			id, _ := it["_id"].(string)
			if !okA {
				b.issue(id, "warn", "Amount is missing or could not be read")
			} else if okQ && okU && cents(q*u) != cents(a) {
				b.issue(id, "warn", fmt.Sprintf("Quantity × price is %s but the amount is %s", money(cents(q*u)), money(cents(a))))
			}
		}
		lines, _ := sum(items, "amount")
		base := lines
		if st, ok := amount(d, "subtotal"); ok {
			base = st
			b.compare("Line items add up to the subtotal", "Items", lines, "subtotal", st)
		}
		if total, ok := amount(d, "total"); ok && len(items) > 0 {
			expect := base
			for _, k := range []string{"tax", "tip", "shipping"} {
				if v, ok := amount(d, k); ok {
					expect += v
				}
			}
			if v, ok := amount(d, "discount"); ok {
				expect -= max(v, -v)
			}
			b.compare("Subtotal, tax and extras add up to the total", "Calculated", expect, "total", total)
		}
		need := map[string]bool{}
		for _, k := range required {
			need[k] = has(d, k)
		}
		r := b.finish(need)
		r.Headline = headline(r, "Totals match", "Totals do not add up")
		return r
	}
}

func payslip(d map[string]any) Report {
	b := newBuilder()
	earn, deduct := list(d, "earnings"), list(d, "deductions")
	for _, rows := range [][]map[string]any{earn, deduct} {
		for _, r := range rows {
			if _, ok := num(r["amount"]); !ok {
				id, _ := r["_id"].(string)
				b.issue(id, "warn", "Amount is missing or could not be read")
			}
		}
	}
	e, _ := sum(earn, "amount")
	x, _ := sum(deduct, "amount")
	gross, td := e, x
	if g, ok := amount(d, "gross_pay"); ok {
		gross = g
		b.compare("Earnings add up to gross pay", "Earnings", e, "gross", g)
	}
	if t, ok := amount(d, "total_deductions"); ok {
		td = t
		b.compare("Deductions add up to the total", "Deductions", x, "total", t)
	}
	if n, ok := amount(d, "net_pay"); ok && len(earn) > 0 {
		b.compare("Gross pay less deductions equals net pay", "Calculated", gross-td, "net pay", n)
	}
	r := b.finish(map[string]bool{"employee_name": has(d, "employee_name"), "net_pay": has(d, "net_pay")})
	r.Headline = headline(r, "Pay adds up", "Pay does not add up")
	return r
}

func headline(r Report, ok, bad string) string {
	switch r.State {
	case "ok":
		return ok
	case "mismatch":
		return bad
	}
	return "Nothing to check against"
}

var (
	rangeRe  = regexp.MustCompile(`^\s*(-?\d+(?:\.\d+)?)\s*(?:-|–|—|to)\s*(-?\d+(?:\.\d+)?)`)
	upperRe  = regexp.MustCompile(`^\s*(?:<|≤|<=|up to|upto|less than|below)\s*=?\s*(\d+(?:\.\d+)?)`)
	lowerRe  = regexp.MustCompile(`^\s*(?:>|≥|>=|more than|above)\s*=?\s*(\d+(?:\.\d+)?)`)
	resultRe = regexp.MustCompile(`^\s*(-?\d+(?:[.,]\d+)?)\s*[A-Za-z%/*]*\s*$`)
)

// bounds reads a printed reference range. hi is exclusive for "< x" ranges.
func bounds(text string) (lo, hi float64, loOK, hiOK, hiOpen bool) {
	text = strings.ReplaceAll(text, ",", "")
	if m := rangeRe.FindStringSubmatch(text); m != nil {
		lo, _ = strconv.ParseFloat(m[1], 64)
		hi, _ = strconv.ParseFloat(m[2], 64)
		return lo, hi, true, true, false
	}
	if m := upperRe.FindStringSubmatch(text); m != nil {
		hi, _ = strconv.ParseFloat(m[1], 64)
		return 0, hi, false, true, !strings.ContainsAny(text, "≤=") && !strings.Contains(strings.ToLower(text), "up to")
	}
	if m := lowerRe.FindStringSubmatch(text); m != nil {
		lo, _ = strconv.ParseFloat(m[1], 64)
		return lo, 0, true, false, false
	}
	return
}

func printedFlag(s string) string {
	s = strings.ToLower(strings.Trim(strings.TrimSpace(s), "*()[] "))
	switch {
	case s == "":
		return ""
	case strings.HasPrefix(s, "h"), s == "↑", strings.HasPrefix(s, "crit") && strings.Contains(s, "h"):
		return "high"
	case strings.HasPrefix(s, "l"), s == "↓":
		return "low"
	}
	return "normal"
}

func labReport(d map[string]any) Report {
	b := newBuilder()
	tests := list(d, "tests")
	read, outside, wrong := 0, 0, 0
	for _, t := range tests {
		id, _ := t["_id"].(string)
		res, _ := t["result"].(string)
		rng, _ := t["reference_range"].(string)
		flag, _ := t["flag"].(string)
		m := resultRe.FindStringSubmatch(res)
		lo, hi, loOK, hiOK, hiOpen := bounds(rng)
		if m == nil || (!loOK && !hiOK) {
			continue // text results such as "Negative", or no usable range
		}
		v, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", "."), 64)
		if err != nil {
			continue
		}
		read++
		status := "normal"
		switch {
		case loOK && v < lo:
			status = "low"
		case hiOK && (v > hi || hiOpen && v >= hi):
			status = "high"
		}
		printed := printedFlag(flag)
		switch {
		case status != "normal" && printed == status:
			outside++
			b.issue(id, "info", strings.ToUpper(status[:1])+status[1:]+": outside "+strings.TrimSpace(rng))
		case status != "normal" && printed != status:
			outside++
			wrong++
			said := "is not flagged"
			if strings.TrimSpace(flag) != "" {
				said = fmt.Sprintf("is marked %q", flag)
			}
			b.issue(id, "warn", fmt.Sprintf("Outside the range %s (%s) but %s", strings.TrimSpace(rng), status, said))
		case status == "normal" && (printed == "high" || printed == "low"):
			wrong++
			b.issue(id, "warn", fmt.Sprintf("Flagged %s but within the range %s", printed, strings.TrimSpace(rng)))
		}
	}
	if read > 0 {
		st := "ok"
		if wrong > 0 {
			st = "mismatch"
		}
		b.check("Flags agree with the reference ranges", st, fmt.Sprintf("%d of %d results with a readable range", read-wrong, read))
		b.check("Results outside their reference range", "info", fmt.Sprintf("%d of %d", outside, read))
	}
	r := b.finish(map[string]bool{"patient_name": has(d, "patient_name")})
	switch {
	case r.State == "mismatch":
		r.Headline = "Flags do not match the ranges"
	case outside > 0:
		r.Headline = fmt.Sprintf("%d of %d outside range", outside, read)
	case read > 0:
		r.Headline = "All results within range"
	default:
		r.Headline = "No numeric ranges to check"
	}
	return r
}
