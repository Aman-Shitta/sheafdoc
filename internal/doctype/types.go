// Package doctype defines the kinds of document that get a review screen:
// the fields to read, and the checks that tell a person where to look.
package doctype

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok, mismatch, info or skipped
	Detail string `json:"detail"`
}

// Issue is a note on one row (by its _id) or one field (by name).
type Issue struct {
	Level string `json:"level"` // warn or info
	Text  string `json:"text"`
}

type Report struct {
	State    string             `json:"state"`    // ok, mismatch, unverified or empty
	Headline string             `json:"headline"` // one line for lists
	Checks   []Check            `json:"checks"`
	Issues   map[string][]Issue `json:"issues"`
	base     string             // headline before "N to check" is added
}

// Settle writes the headline: the verdict, plus how many rows and values still need a look.
func (r Report) Settle() Report {
	if r.base == "" {
		r.base = r.Headline
	}
	r.Headline = r.base
	if n := r.ToReview(); n > 0 && r.State == "ok" {
		r.Headline = fmt.Sprintf("%s, %d to check", r.base, n)
	}
	return r
}

// WithUnverified flags values the page text does not contain; arithmetic that agrees
// can still be wrong if the numbers were made up.
func (r Report) WithUnverified(keys []string) Report {
	issues := map[string][]Issue{}
	for k, v := range r.Issues {
		issues[k] = append([]Issue(nil), v...)
	}
	for _, k := range keys {
		issues[k] = append(issues[k], Issue{"warn", "Not found word for word on the page, so check it"})
	}
	r.Issues = issues
	return r.Settle()
}

// ToReview counts rows and fields that carry a warning.
func (r Report) ToReview() (n int) {
	for _, list := range r.Issues {
		if slices.ContainsFunc(list, func(i Issue) bool { return i.Level == "warn" }) {
			n++
		}
	}
	return
}

type Type struct {
	Key, Name, Description string
	Main                   string   // the list shown first, and exported as CSV
	Soft                   []string // columns often derived rather than printed; not finding them is no alarm
	Schema                 string   // JSON Schema; property order is the order of the screen
	run                    func(data map[string]any) Report
}

var dateLike = regexp.MustCompile(`(?i)\d{1,4}\s*[-/. ]\s*(\d{1,2}|[a-z]{3,9})\.?,?\s*[-/. ]\s*\d{2,4}|[a-z]{3,9}\.?\s+\d{1,2},?\s+\d{4}|^\d{8}$`)

// Run checks data that has been through Clean.
func (t Type) Run(data map[string]any) Report {
	props, _ := t.properties()
	r := t.run(data)
	if r.Issues == nil {
		r.Issues = map[string][]Issue{}
	}
	for _, k := range []string{"date", "invoice_date"} {
		if _, has := props[k]; !has {
			continue
		}
		v, _ := data[k].(string)
		switch {
		case strings.TrimSpace(v) == "":
			r.Issues[k] = append(r.Issues[k], Issue{"warn", "No date was read"})
		case !dateLike.MatchString(v):
			r.Issues[k] = append(r.Issues[k], Issue{"warn", "This does not look like a full date"})
		}
	}
	if len(list(data, t.Main)) == 0 {
		r.State = "empty"
		r.Headline = "Nothing was read from this document"
	}
	return r.Settle()
}

// fld describes one field. Every field is required in the schema so the model must
// answer for it; a null means the document does not show it. Letting the model skip
// fields made it skip real ones.
type fld struct {
	name, kind, about string
	null              bool
	rows              []fld // for kind "rows": the columns of each row
}

func text(name, about string, null bool) fld   { return fld{name, "string", about, null, nil} }
func number(name, about string, null bool) fld { return fld{name, "number", about, null, nil} }
func rows(name, about string, cols ...fld) fld { return fld{name, "rows", about, false, cols} }

func schemaOf(fields []fld) string {
	var props, req []string
	for _, f := range fields {
		q, _ := json.Marshal(f.name)
		def := ""
		switch {
		case f.kind == "rows":
			def = `"type":"array","items":` + schemaOf(f.rows)
		case f.null:
			def = `"type":["` + f.kind + `","null"]`
		default:
			def = `"type":"` + f.kind + `"`
		}
		if f.about != "" {
			d, _ := json.Marshal(f.about)
			def += `,"description":` + string(d)
		}
		props = append(props, string(q)+":{"+def+"}")
		req = append(req, string(q))
	}
	return `{"type":"object","properties":{` + strings.Join(props, ",") + `},"required":[` + strings.Join(req, ",") + `]}`
}

var Types = []Type{
	{Key: "lab_report", Name: "Lab report", Main: "tests", run: labReport,
		Description: "Pathology and blood test results, checked against their printed reference ranges.",
		Schema: schemaOf([]fld{
			text("patient_name", "", false), text("patient_id", "Patient, MRN or sample ID", true), text("age_and_sex", "Age and sex as printed", true),
			text("collected_on", "Sample collection date", true), text("reported_on", "Report date", true), text("lab_name", "", true),
			text("referred_by", "Referring doctor", true),
			rows("tests", "Every test result, one per row",
				text("section", "Group heading such as Complete Blood Count", true), text("name", "Test name", false),
				text("result", "Result exactly as printed", false), text("unit", "", true),
				text("reference_range", "Reference or normal range exactly as printed", true),
				text("flag", "H, L, High, Low or similar mark, if printed", true)),
		})},
	{Key: "invoice", Name: "Invoice", Main: "items", Soft: []string{"quantity", "unit_price"}, run: commercial("invoice_number", "vendor", "total"),
		Description: "Supplier invoices: line items, tax and total, added up to see if they agree.",
		Schema: schemaOf([]fld{
			text("invoice_number", "", false), text("vendor", "Who issued the invoice", false), text("bill_to", "Who it is addressed to", true),
			text("invoice_date", "", true), text("due_date", "", true), text("currency", "", true),
			rows("items", "Every line item",
				text("description", "", false), number("quantity", "", true), number("unit_price", "", true), number("amount", "Line total", false)),
			number("subtotal", "", true), number("discount", "", true), number("tax", "Total tax", true), number("shipping", "", true),
			number("total", "Amount due", false),
		})},
	{Key: "receipt", Name: "Receipt", Main: "items", Soft: []string{"quantity", "unit_price"}, run: commercial("merchant", "total"),
		Description: "Shop and expense receipts: items, tax and total, added up.",
		Schema: schemaOf([]fld{
			text("merchant", "", false), text("date", "", true), text("payment_method", "", true),
			rows("items", "Every purchased item",
				text("description", "", false), number("quantity", "", true), number("unit_price", "", true), number("amount", "Line total", false)),
			number("subtotal", "", true), number("discount", "", true), number("tax", "", true), number("tip", "", true),
			number("total", "The final total exactly as printed. Tax is already included in it, so never add or calculate anything. Not the cash handed over or the change", false),
		})},
	{Key: "payslip", Name: "Pay slip", Main: "earnings", run: payslip,
		Description: "Salary slips: earnings less deductions, checked against gross and net pay.",
		Schema: schemaOf([]fld{
			text("employee_name", "", false), text("employee_id", "", true), text("employer", "", true), text("pay_period", "", true), text("pay_date", "", true),
			rows("earnings", "Each earning such as basic pay or bonus", text("description", "", false), number("amount", "", false)),
			number("gross_pay", "Total earnings before deductions", true),
			rows("deductions", "Each deduction such as tax or pension", text("description", "", false), number("amount", "", false)),
			number("total_deductions", "", true), number("net_pay", "Take-home pay", false),
		})},
}

func Get(key string) (Type, bool) {
	for _, t := range Types {
		if t.Key == key {
			return t, true
		}
	}
	return Type{}, false
}

// kind is a property's type; a nullable type is written ["number","null"].
type kind string

func (k *kind) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*k = kind(one)
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	for _, m := range many {
		if m != "null" {
			*k = kind(m)
		}
	}
	return nil
}

type property struct {
	Type  kind `json:"type"`
	Items *struct {
		Properties map[string]property `json:"properties"`
	} `json:"items"`
}

func (t Type) properties() (props map[string]property, required []string) {
	var s struct {
		Properties map[string]property `json:"properties"`
		Required   []string            `json:"required"`
	}
	_ = json.Unmarshal([]byte(t.Schema), &s) // the schemas above are constants
	return s.Properties, s.Required
}

// Clean rebuilds data from what the type allows, so edits cannot add or mistype
// fields. Every list row keeps or gets an _id.
func (t Type) Clean(raw []byte, newID func() string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var in map[string]any
	if err := dec.Decode(&in); err != nil {
		return nil, fmt.Errorf("data must be a JSON object")
	}
	props, _ := t.properties()
	scalar := func(where string, p property, v any) (any, error) {
		switch string(p.Type) {
		case "number", "integer":
			n, ok := v.(json.Number)
			if !ok {
				return nil, fmt.Errorf("%s must be a number", where)
			}
			return n, nil
		case "boolean":
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("%s must be true or false", where)
			}
			return b, nil
		}
		s, ok := v.(string)
		if !ok || len(s) > 4000 {
			return nil, fmt.Errorf("%s must be short text", where)
		}
		return s, nil
	}
	out := map[string]any{}
	for name, p := range props {
		v, present := in[name]
		if !present || v == nil {
			continue
		}
		if p.Type != "array" {
			c, err := scalar(name, p, v)
			if err != nil {
				return nil, err
			}
			out[name] = c
			continue
		}
		rows, ok := v.([]any)
		if !ok || len(rows) > 2000 || p.Items == nil {
			return nil, fmt.Errorf("%s must be a list of up to 2000 rows", name)
		}
		clean, seen := []any{}, map[string]bool{}
		for i, r := range rows {
			obj, ok := r.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%s row %d must be an object", name, i+1)
			}
			row := map[string]any{}
			for col, cp := range p.Items.Properties {
				if cv, present := obj[col]; present && cv != nil {
					c, err := scalar(fmt.Sprintf("%s row %d %s", name, i+1, col), cp, cv)
					if err != nil {
						return nil, err
					}
					row[col] = c
				}
			}
			id, _ := obj["_id"].(string)
			if id == "" || len(id) > 64 || seen[id] {
				id = newID()
			}
			seen[id] = true
			row["_id"] = id
			clean = append(clean, row)
		}
		out[name] = clean
	}
	return out, nil
}

// Rows lists every scalar value of each list row, to find the row on the page.
func Rows(data map[string]any) (keys []string, values [][]string) {
	for _, v := range data {
		rows, ok := v.([]any)
		if !ok {
			continue
		}
		for _, r := range rows {
			obj, _ := r.(map[string]any)
			id, _ := obj["_id"].(string)
			var vals []string
			for k, x := range obj {
				if k == "_id" {
					continue
				}
				vals = append(vals, fmt.Sprint(x))
			}
			keys, values = append(keys, id), append(values, vals)
		}
	}
	return
}

// WithoutIDs copies data minus the row ids, for citation and export.
func WithoutIDs(data map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range data {
		rows, ok := v.([]any)
		if !ok {
			out[k] = v
			continue
		}
		list := []any{}
		for _, r := range rows {
			obj, _ := r.(map[string]any)
			row := map[string]any{}
			for c, x := range obj {
				if c != "_id" {
					row[c] = x
				}
			}
			list = append(list, row)
		}
		out[k] = list
	}
	return out
}

// Layout lists the details and the lists of a type in screen order.
type Layout struct {
	Details []string
	Lists   []List
}
type List struct {
	Key     string
	Columns []string
	Numeric map[string]bool
}

func keys(raw json.RawMessage) []string {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	var out []string
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return out
		}
		out = append(out, k.(string))
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return out
		}
	}
	return out
}

func (t Type) Layout() Layout {
	var s struct {
		Properties json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal([]byte(t.Schema), &s)
	props, _ := t.properties()
	var out Layout
	for _, k := range keys(s.Properties) {
		p := props[k]
		if p.Type != "array" || p.Items == nil {
			out.Details = append(out.Details, k)
			continue
		}
		var item map[string]struct {
			Properties json.RawMessage `json:"properties"`
		}
		_ = json.Unmarshal(s.Properties, &item)
		l := List{Key: k, Numeric: map[string]bool{}}
		var inner struct {
			Items struct {
				Properties json.RawMessage `json:"properties"`
			} `json:"items"`
		}
		var raw map[string]json.RawMessage
		_ = json.Unmarshal(s.Properties, &raw)
		_ = json.Unmarshal(raw[k], &inner)
		l.Columns = keys(inner.Items.Properties)
		for c, cp := range p.Items.Properties {
			l.Numeric[c] = cp.Type == "number" || cp.Type == "integer"
		}
		out.Lists = append(out.Lists, l)
	}
	return out
}

// IsNumber reports whether a top-level detail is a number.
func (t Type) IsNumber(field string) bool {
	props, _ := t.properties()
	return props[field].Type == "number" || props[field].Type == "integer"
}

// UnverifiedKeys turns citation paths such as "items[1].amount" into the keys issues
// use: the row's _id, or the field's name.
func UnverifiedKeys(data map[string]any, paths []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range paths {
		key := p
		if i := strings.Index(p, "["); i > 0 {
			var n int
			rest := p[i+1:]
			if _, err := fmt.Sscanf(rest, "%d]", &n); err == nil {
				rows, _ := data[p[:i]].([]any)
				if n >= 0 && n < len(rows) {
					if row, ok := rows[n].(map[string]any); ok {
						key, _ = row["_id"].(string)
					}
				}
			}
		}
		if key != "" && !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	return out
}

// Strong drops citation paths for columns the type treats as soft.
func (t Type) Strong(paths []string) []string {
	var out []string
	for _, p := range paths {
		col := p[strings.LastIndex(p, ".")+1:]
		if strings.Contains(p, "[") && slices.Contains(t.Soft, col) {
			continue
		}
		out = append(out, p)
	}
	return out
}
