package statement

import (
	"testing"

	"paperlane/internal/layout"
)

func block(label, html string) layout.Block { return layout.Block{ID: label, Label: label, HTML: html} }

func amounts(s Statement) (out []string) {
	for _, r := range s.Rows {
		if r.Amount == nil {
			out = append(out, "?")
		} else {
			out = append(out, Format(*r.Amount))
		}
	}
	return
}

func same(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestMoney(t *testing.T) {
	for in, want := range map[string]string{
		"18.00": "18.00", "$5,000.00": "5000.00", "-1,234.5": "-1234.50", "(12.00)": "-12.00", "12.00-": "-12.00",
		"1,23,456.78 Dr": "-123456.78", "250.00 CR": "250.00", "1.234,56": "1234.56", "- $0.97": "-0.97", "1,234": "1234.00",
	} {
		m, ok := ParseMoney(in)
		if !ok || Format(m.Cents) != want {
			t.Errorf("%q = %v %v, want %s", in, Format(m.Cents), ok, want)
		}
	}
	for _, in := range []string{"", "1,2S4.00", "12.345", "abc", "06/02/25", "1.2.3"} {
		if _, ok := ParseMoney(in); ok {
			t.Errorf("%q should be rejected", in)
		}
	}
}

// Sections give the direction; summaries, daily balances and totals are not transactions.
func TestSections(t *testing.T) {
	s := Parse([]layout.Block{
		block("Table", `<table><tr><td>Beginning balance on June 1, 2025</td><td>$2,000.00</td></tr><tr><td>Deposits and other credits</td><td>1,290.00</td></tr><tr><td>Ending balance on June 30, 2025</td><td>$3,219.50</td></tr></table>`),
		block("Section-Header", `<h3>Deposits and other credits</h3>`),
		block("Table", `<table><thead><tr><th>Date</th><th>Description</th><th>Amount</th></tr></thead><tbody><tr><td>06/02/25</td><td>WIRE IN</td><td>40.00</td></tr><tr><td>06/06/25</td><td>MOBILE DEPOSIT</td><td>1,250.00</td></tr><tr><td colspan="2">Total deposits and other credits</td><td>$1,290.00</td></tr></tbody></table>`),
		block("Section-Header", `<h3>Withdrawals and other debits</h3>`),
		block("Table", `<table><tr><th>Date</th><th>Description</th><th>Amount</th></tr><tr><td>06/09/25</td><td>RENT</td><td>-60.00</td></tr><tr><td></td><td>unit 4</td><td></td></tr></table>`),
		block("Section-Header", `<h3>Checks</h3>`),
		block("Table", `<table><tr><th>Date</th><th>Check #</th><th>Amount</th><th>Date</th><th>Check #</th><th>Amount</th></tr><tr><td>06/12</td><td>101</td><td>-4.00</td><td>06/13</td><td>102</td><td>6.50</td></tr></table>`),
		block("Table", `<table><tr><th>Date</th><th>Balance ($)</th></tr><tr><td>06/02</td><td>2,040.00</td></tr></table>`),
	})
	same(t, amounts(s), "40.00", "1250.00", "-60.00", "-4.00", "-6.50")
	if s.Rows[2].Description != "RENT unit 4" {
		t.Errorf("description %q", s.Rows[2].Description)
	}
	if r := Check(s); r.State != "balanced" {
		t.Fatalf("%s difference %v", r.State, r.Difference)
	}
}

func TestColumnsAndRunningBalance(t *testing.T) {
	page := block("Table", `<table><tr><th>Txn Date</th><th>Value Date</th><th>Narration</th><th>Chq/Ref No</th><th>Withdrawal</th><th>Deposit</th><th>Closing Balance</th></tr>
<tr><td></td><td></td><td>Opening Balance</td><td></td><td></td><td></td><td>10,000.00</td></tr>
<tr><td>01-Apr-24</td><td>01-Apr-24</td><td>ATM</td><td>77</td><td>500.00</td><td></td><td>9,500.00</td></tr>
<tr><td>02-Apr-24</td><td>02-Apr-24</td><td>SALARY</td><td></td><td></td><td>2,000.00</td><td>11,500.00</td></tr></table>`)
	more := block("Table", `<table><tr><td>03-Apr-24</td><td>03-Apr-24</td><td>UPI</td><td></td><td>100.00</td><td></td><td>11,400.00</td></tr></table>`)
	s := Parse([]layout.Block{page, more})
	same(t, amounts(s), "-500.00", "2000.00", "-100.00")
	if s.Opening == nil || *s.Opening != 1000000 {
		t.Fatalf("opening %v", s.Opening)
	}
	end := int64(1140000)
	s.Closing = &end
	if r := Check(s); r.State != "balanced" || len(r.Issues) != 0 {
		t.Fatalf("%+v", r)
	}
	// A misread amount is caught on its own row.
	wrong := int64(-50)
	s.Rows[2].Amount = &wrong
	r := Check(s)
	if r.State != "mismatch" || len(r.Issues["r3"]) != 1 || len(r.Issues) != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestGuessedAndUnreadable(t *testing.T) {
	s := Parse([]layout.Block{
		block("Text", `<p>Opening balance: 100.00<br/>Closing balance: 70.00</p>`),
		block("Table", `<table><tr><th>Date</th><th>Details</th><th>Amount</th><th>Balance</th></tr><tr><td>2 May</td><td>Shop</td><td>20.00</td><td>80.00</td></tr><tr><td>3 May</td><td>Cafe</td><td>1O.00</td><td>70.00</td></tr></table>`),
	})
	same(t, amounts(s), "-20.00", "?") // direction came from the balance; the bad amount is kept
	r := Check(s)
	if r.State != "mismatch" || s.Rows[1].Unread != "1O.00" || len(r.Issues["r2"]) == 0 {
		t.Fatalf("%+v", r)
	}
}

func TestNewestFirst(t *testing.T) {
	a, b, c, d, o := int64(500), int64(-200), int64(1300), int64(800), int64(1000)
	s := Statement{Opening: &o, Closing: &c, Rows: []Row{{ID: "1", Amount: &a, Balance: &c}, {ID: "2", Amount: &b, Balance: &d}}}
	if r := Check(s); r.State != "balanced" {
		t.Fatalf("%+v", r)
	}
}
