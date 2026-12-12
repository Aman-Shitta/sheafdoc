package extract

import (
	"testing"

	"paperlane/internal/layout"
)

func TestNumbersMatchByValue(t *testing.T) {
	s, err := ParseSchema(`{"properties":{"total":{"type":"number"},"big":{"type":"number"},"wrong":{"type":"number"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	v, err := Validate(s, `{"total":16.5,"big":1234,"wrong":6.5}`)
	if err != nil {
		t.Fatal(err)
	}
	c := Cite(v, []layout.Block{{ID: "b0", HTML: "<p>Total: 16.50 USD, limit 1,234.00</p>"}})
	if len(c.Fields["total"]) != 1 || len(c.Fields["big"]) != 1 || len(c.Unverified) != 1 || c.Unverified[0] != "wrong" {
		t.Fatalf("%+v", c)
	}
}

func TestSchemaAndCitations(t *testing.T) {
	if _, err := ParseSchema(`{"properties":{"a":{"$ref":"file:///etc/passwd"}}}`); err == nil {
		t.Fatal("external ref accepted")
	}
	s, err := ParseSchema(`{"properties":{"name":{"type":"string"},"total":{"type":"integer"},"email":{"type":"string"}},"required":["name"]}`)
	if err != nil {
		t.Fatal(err)
	}
	v, err := Validate(s, `{"name":"Sam Carter","total":42,"email":"sam@examp1e.com"}`)
	if err != nil {
		t.Fatal(err)
	}
	c := Cite(v, []layout.Block{{ID: "b0", HTML: "<p>Treasurer: <u>Sam  Carter</u></p><p>Total 42 sam@example.com</p>"}})
	if len(c.Fields["name"]) != 1 || len(c.Fields["total"]) != 1 || len(c.Unverified) != 1 || c.Unverified[0] != "email" {
		t.Fatalf("%+v", c)
	}
	if _, err := Validate(s, `{"total":1}`); err == nil {
		t.Fatal("missing required field accepted")
	}
}
