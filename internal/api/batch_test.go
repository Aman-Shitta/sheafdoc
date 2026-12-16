package api

import (
	"bytes"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"paperlane/internal/doctype"
	"paperlane/internal/statement"
	"paperlane/internal/store"
)

func rowsOf(t *testing.T, buf *bytes.Buffer, sheet string) [][]string {
	t.Helper()
	f, err := excelize.OpenReader(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := f.GetRows(sheet)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestRecordsWorkbookCombinesDocuments(t *testing.T) {
	typ, _ := doctype.Get("invoice")
	doc := func(name, data string) batchRecord {
		return batchRecord{store.Job{Filename: name, Status: "complete"}, store.Doc{Extraction: data}}
	}
	items := []batchRecord{
		doc("good.pdf", `{"invoice_number":"A1","vendor":"Acme","total":100,"items":[{"_id":"a","description":"Pens","amount":100}]}`),
		doc("bad.pdf", `{"invoice_number":"B2","vendor":"=cmd()","subtotal":100,"total":999,"items":[{"_id":"b","description":"Ink","amount":100}]}`),
		{store.Job{Filename: "torn.pdf", Status: "failed", Error: "page 1: unreadable"}, store.Doc{}},
	}
	var buf bytes.Buffer
	if err := recordsWorkbook(&buf, typ, items); err != nil {
		t.Fatal(err)
	}
	docs := rowsOf(t, &buf, "Documents")
	if len(docs) != 4 || docs[2][0] != "bad.pdf" || docs[2][1] != statusReview || docs[3][1] != statusFailed {
		t.Fatalf("documents = %q", docs)
	}
	lines := rowsOf(t, &buf, "Items")
	if len(lines) != 3 || lines[1][0] != "good.pdf" || lines[2][0] != "bad.pdf" {
		t.Fatalf("items = %q", lines)
	}
	f, _ := excelize.OpenReader(bytes.NewReader(buf.Bytes()))
	defer f.Close()
	for _, col := range "ABCDEFGHIJKLMN" {
		if formula, _ := f.GetCellFormula("Documents", string(col)+"3"); formula != "" {
			t.Fatalf("cell %c3 is a formula: %s", col, formula)
		}
	}
}

func TestStatementsWorkbookFlagsMismatch(t *testing.T) {
	c := func(v int64) *int64 { return &v }
	st := func(name string, closing int64) batchStatement {
		return batchStatement{store.Job{Filename: name, Status: "complete"}, statement.Statement{Opening: c(10000), Closing: c(closing),
			Rows: []statement.Row{{ID: "1", Date: "2026-04-01", Description: "Rent", Amount: c(-2500), Balance: c(7500)}}}}
	}
	var buf bytes.Buffer
	if err := statementsWorkbook(&buf, []batchStatement{st("april.pdf", 7500), st("may.pdf", 9900)}); err != nil {
		t.Fatal(err)
	}
	files := rowsOf(t, &buf, "Statements")
	if len(files) != 3 || files[1][1] != statusOK || files[2][1] != statusReview || !strings.Contains(files[2][2], "do not add up") {
		t.Fatalf("statements = %q", files)
	}
	if rows := rowsOf(t, &buf, "Transactions"); len(rows) != 3 || rows[2][0] != "may.pdf" {
		t.Fatalf("transactions = %q", rows)
	}
}
