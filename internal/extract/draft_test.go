package extract

import (
	"strings"
	"testing"
)

// The mistakes seen from the model: spaced names, money as text, rows called a "list".
func TestFromDraft(t *testing.T) {
	got, err := FromDraft(`{"fields":[
	 {"name":"Vendor Name","type":"string","description":"","columns":[]},
	 {"name":"line_items","type":"list","description":"rows","columns":[{"name":"item","type":"string"},{"name":"unit_price","type":"string"}]},
	 {"name":"total_amount","type":"list","description":"","columns":[{"name":"total_amount","type":"string"}]},
	 {"name":"skills","type":"list","description":"","columns":[]},
	 {"name":"vendor_name","type":"string","description":"duplicate","columns":[]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	flat := strings.Join(strings.Fields(got), "")
	for _, want := range []string{
		`"vendor_name":{"type":"string"}`,
		`"line_items":{"type":"array","items":{"properties":{"item":{"type":"string"},"unit_price":{"type":"number"}},"required":["item","unit_price"],"type":"object"}`,
		`"total_amount":{"type":"number"}`,
		`"skills":{"type":"array","items":{"type":"string"}}`,
		`"required":["vendor_name","line_items","total_amount","skills"]`,
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("missing %s in %s", want, flat)
		}
	}
	if strings.Index(flat, "vendor_name") > strings.Index(flat, "line_items") {
		t.Error("field order lost")
	}
	if _, err := FromDraft(`{"fields":[]}`); err == nil {
		t.Error("empty draft accepted")
	}
}
