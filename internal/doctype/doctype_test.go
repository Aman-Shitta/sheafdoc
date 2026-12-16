package doctype

import (
	"encoding/json"
	"fmt"
	"testing"
)

var n int

func id() string { n++; return fmt.Sprintf("n%d", n) }

func data(t *testing.T, typ, raw string) (Type, map[string]any) {
	t.Helper()
	ty, ok := Get(typ)
	if !ok {
		t.Fatal("no type", typ)
	}
	d, err := ty.Clean([]byte(raw), id)
	if err != nil {
		t.Fatal(err)
	}
	return ty, d
}

func TestSchemasAreValidJSON(t *testing.T) {
	for _, ty := range Types {
		var v map[string]any
		if err := json.Unmarshal([]byte(ty.Schema), &v); err != nil {
			t.Errorf("%s: %v", ty.Key, err)
		}
		if props, _ := ty.properties(); props[ty.Main].Items == nil {
			t.Errorf("%s: main list %q is not a list of objects", ty.Key, ty.Main)
		}
	}
}

func TestInvoiceTotals(t *testing.T) {
	ty, d := data(t, "invoice", `{"invoice_number":"A1","vendor":"Acme","invoice_date":"2026-03-05","items":[
	 {"_id":"a","description":"Paper","quantity":2,"unit_price":10.5,"amount":21},
	 {"_id":"b","description":"Ink","quantity":3,"unit_price":5,"amount":14}],
	 "subtotal":35,"tax":3.5,"total":38.5,"junk":1}`)
	if _, has := d["junk"]; has {
		t.Error("unknown field kept")
	}
	r := ty.Run(d)
	if r.State != "ok" || len(r.Issues["b"]) != 1 || len(r.Issues["a"]) != 0 || r.Headline != "Totals match, 1 to check" {
		t.Fatalf("totals match but one row's quantity × price is wrong: %+v", r)
	}
	d["items"].([]any)[1].(map[string]any)["amount"] = json.Number("15")
	if r := ty.Run(d); r.State != "mismatch" {
		t.Fatalf("items now add up to 36, not the 35 subtotal: %+v", r)
	}
	d["subtotal"], d["total"] = json.Number("36"), json.Number("39.5")
	if r := ty.Run(d); r.State != "ok" || len(r.Issues) != 0 {
		t.Fatalf("%+v", r)
	}
	d["total"] = json.Number("40")
	if r := ty.Run(d); r.State != "mismatch" || r.Headline != "Totals do not add up" {
		t.Fatalf("%+v", r)
	}
	delete(d, "vendor")
	if r := ty.Run(d); r.Checks[len(r.Checks)-1].Name != "Required details found" {
		t.Fatalf("missing vendor not reported: %+v", r.Checks)
	}
}

func TestPayslip(t *testing.T) {
	ty, d := data(t, "payslip", `{"employee_name":"Sam","earnings":[{"description":"Basic","amount":3000},{"description":"Bonus","amount":500}],
	 "gross_pay":3500,"deductions":[{"description":"Tax","amount":600.5},{"description":"Pension","amount":150}],"total_deductions":750.5,"net_pay":2749.5}`)
	if r := ty.Run(d); r.State != "ok" || len(r.Checks) != 3 {
		t.Fatalf("%+v", r)
	}
	d["net_pay"] = json.Number("2800")
	if r := ty.Run(d); r.State != "mismatch" {
		t.Fatalf("%+v", r)
	}
}

func TestLabFlags(t *testing.T) {
	ty, d := data(t, "lab_report", `{"patient_name":"R","tests":[
	 {"_id":"hb","name":"Hemoglobin","result":"11.2","unit":"g/dL","reference_range":"13.0 - 17.0","flag":"L"},
	 {"_id":"wbc","name":"WBC","result":"12.5","unit":"10^3/uL","reference_range":"4.0-11.0","flag":""},
	 {"_id":"glu","name":"Glucose","result":"85","reference_range":"70 - 99","flag":"H"},
	 {"_id":"chol","name":"Cholesterol","result":"210","reference_range":"< 200","flag":"H"},
	 {"_id":"ok","name":"Sodium","result":"140","reference_range":"135-145","flag":""},
	 {"_id":"hiv","name":"HIV","result":"Non-reactive","reference_range":"Non-reactive"}]}`)
	r := ty.Run(d)
	if r.State != "mismatch" {
		t.Fatalf("state %s", r.State)
	}
	level := func(id string) string {
		if len(r.Issues[id]) == 0 {
			return ""
		}
		return r.Issues[id][0].Level
	}
	for id, want := range map[string]string{"hb": "info", "wbc": "warn", "glu": "warn", "chol": "info", "ok": "", "hiv": ""} {
		if got := level(id); got != want {
			t.Errorf("%s: level %q, want %q (%v)", id, got, want, r.Issues[id])
		}
	}
	if r.Checks[1].Detail != "3 of 5" || r.ToReview() != 2 {
		t.Errorf("%+v review=%d", r.Checks, r.ToReview())
	}
}

func TestCleanRejectsWrongTypes(t *testing.T) {
	ty, _ := Get("invoice")
	for _, raw := range []string{`{"total":"lots"}`, `{"items":[{"amount":"x","description":"d"}]}`, `{"items":"no"}`, `[]`} {
		if _, err := ty.Clean([]byte(raw), id); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	_, d := data(t, "invoice", `{"items":[{"description":"a","amount":1,"_id":"x"},{"description":"b","amount":2,"_id":"x"}]}`)
	rows := d["items"].([]any)
	if rows[0].(map[string]any)["_id"] == rows[1].(map[string]any)["_id"] {
		t.Error("duplicate row ids kept")
	}
}

// Totals that agree are not enough when the numbers were not on the page.
func TestUnverifiedValuesNeedReview(t *testing.T) {
	ty, d := data(t, "invoice", `{"invoice_number":"A","vendor":"V","invoice_date":"2026-03-05","items":[{"_id":"r1","description":"x","amount":10}],"total":10}`)
	r := ty.Run(d)
	if r.State != "ok" || r.Headline != "Totals match" {
		t.Fatalf("%+v", r)
	}
	r = r.WithUnverified(UnverifiedKeys(d, []string{"items[0].amount", "total"}))
	if r.State != "ok" || r.Headline != "Totals match, 2 to check" || r.ToReview() != 2 {
		t.Fatalf("%+v", r)
	}
	if len(ty.Run(d).Issues) != 0 {
		t.Error("the original report was changed")
	}
}

func TestSoftColumnsDoNotAlarm(t *testing.T) {
	ty, _ := Get("receipt")
	got := ty.Strong([]string{"items[0].quantity", "items[0].unit_price", "items[0].amount", "total"})
	if len(got) != 2 || got[0] != "items[0].amount" || got[1] != "total" {
		t.Fatalf("%v", got)
	}
}

func TestDatesThatNeedALook(t *testing.T) {
	typ, _ := Get("receipt")
	for date, warn := range map[string]bool{"": true, "190": true, "11-17": true, "20-11-17": false, "29/01/2018": false, "2026-03-12": false, "12 Mar 2026": false, "March 12, 2026": false} {
		r := typ.Run(map[string]any{"date": date})
		if got := len(r.Issues["date"]) > 0; got != warn {
			t.Errorf("%q: warned = %v, want %v", date, got, warn)
		}
	}
}
