package chunk

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"paperlane/internal/layout"
)

func b(label string, page int, md string) layout.Block {
	return layout.Block{ID: fmt.Sprintf("%s/%d/%.12s", label, page, md), Label: label, Page: page, Markdown: md, BBox: []int{1, 2, 3, 4}}
}

func TestSectionsFollowNumbering(t *testing.T) {
	got := Build([]layout.Block{
		b("Section-Header", 0, "## Employee Handbook"),
		b("Section-Header", 0, "## 4. Leave"),
		b("Text", 0, "All staff get paid leave."),
		b("Section-Header", 1, "## 4.2 Sick leave"),
		b("Text", 1, "Twelve days a year."),
		b("Section-Header", 2, "## 5. Travel"),
		b("Text", 2, "Book in advance."),
	}, 1500)
	want := []string{"[Employee Handbook 4. Leave]", "[Employee Handbook 4. Leave 4.2 Sick leave]", "[Employee Handbook 5. Travel]"}
	if len(got) != 3 {
		t.Fatalf("chunks = %+v", got)
	}
	for i, c := range got {
		if fmt.Sprint(c.Section) != want[i] {
			t.Errorf("chunk %d section %v, want %s", i, c.Section, want[i])
		}
	}
	if !strings.HasPrefix(got[1].Text, "## 4.2 Sick leave\n\nTwelve") || !slices.Equal(got[1].Pages, []int{1}) {
		t.Fatalf("%+v", got[1])
	}
}

func TestFurnitureIsLeftOut(t *testing.T) {
	got := Build([]layout.Block{b("Page-Header", 0, "ACME confidential"), b("Text", 0, "Body."), b("Page-Footer", 0, "Page 3 of 40")}, 1500)
	if len(got) != 1 || got[0].Text != "Body." {
		t.Fatalf("%+v", got)
	}
}

func TestTableIsItsOwnChunk(t *testing.T) {
	table := "| Type | Days |\n|---|---|\n| Sick | 12 |"
	got := Build([]layout.Block{b("Text", 0, "Before."), b("Table", 0, table), b("Text", 0, "After.")}, 1500)
	if len(got) != 3 || got[1].Type != "table" || got[1].Text != table {
		t.Fatalf("%+v", got)
	}
}

func TestLongTableRepeatsItsHeader(t *testing.T) {
	rows := []string{"| Procedure | Limit |", "|---|---|"}
	for i := 0; i < 60; i++ {
		rows = append(rows, fmt.Sprintf("| Procedure number %02d | %d |", i, i*1000))
	}
	got := Build([]layout.Block{b("Table", 0, strings.Join(rows, "\n"))}, 500)
	if len(got) < 3 {
		t.Fatalf("expected several chunks, got %d", len(got))
	}
	all := ""
	for _, c := range got {
		if !strings.HasPrefix(c.Text, rows[0]+"\n"+rows[1]) || len(c.Text) > 560 {
			t.Fatalf("bad part:\n%s", c.Text)
		}
		all += c.Text
	}
	for _, r := range rows[2:] {
		if strings.Count(all, r) != 1 {
			t.Fatalf("row %q appears %d times", r, strings.Count(all, r))
		}
	}
}

func TestNoWordIsLost(t *testing.T) {
	long := strings.Repeat("The insurer will pay the reasonable cost of treatment. ", 120)
	blocks := []layout.Block{
		b("Section-Header", 0, "## Policy"), b("Text", 0, long), b("List-Group", 1, "- one\n- two"),
		b("Caption", 1, "Table 1: limits"), b("Section-Header", 2, "## Signed"), b("Section-Header", 2, "## By both parties"),
	}
	var in, out []string
	for _, x := range blocks {
		in = append(in, strings.Fields(x.Markdown)...)
	}
	for _, c := range Build(blocks, 400) {
		out = append(out, strings.Fields(c.Text)...)
	}
	if !slices.Equal(in, out) {
		t.Fatalf("%d words in, %d words out", len(in), len(out))
	}
}

func TestWholePageMarkdownIsSplit(t *testing.T) {
	page := "# Handbook\n\nWelcome aboard.\n\n## 2. Hours\n\nNine to five.\n\n| Day | Open |\n|---|---|\n| Mon | yes |"
	got := Build([]layout.Block{b("Text", 0, page)}, 1500)
	if len(got) != 3 || got[2].Type != "table" || fmt.Sprint(got[1].Section) != "[Handbook 2. Hours]" {
		t.Fatalf("%+v", got)
	}
}

func TestEmptyTableHeaderTakesTheFirstRow(t *testing.T) {
	got := Build([]layout.Block{b("Table", 0, "|      |      |\n|------|------|\n| Type | Days |\n| Sick | 12   |")}, 1500)
	if len(got) != 1 || got[0].Text != "| Type | Days |\n|------|------|\n| Sick | 12   |" {
		t.Fatalf("%q", got[0].Text)
	}
}
