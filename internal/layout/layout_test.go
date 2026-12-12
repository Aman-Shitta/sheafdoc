package layout

import (
	"strings"
	"testing"
)

func TestParseChandra(t *testing.T) {
	raw := `<div data-bbox="0 0 500 100" data-label="Section-Header"><h1>Invoice</h1></div>
<div data-bbox="0 100 1000 200" data-label="Form"><p><input type="checkbox" checked/> Paid <script>alert(1)</script><a href="javascript:alert(1)">x</a></p></div>
<div data-bbox="0 200 1000 300" data-label="Table"><table><tr><th>Item</th></tr><tr><td>Pen</td></tr></table></div>`
	b := Parse("chandra", raw, 0, 2000, 1000)
	if len(b) != 3 {
		t.Fatalf("blocks = %d", len(b))
	}
	if got := b[0].BBox; got[2] != 1000 || got[3] != 100 {
		t.Fatalf("bbox = %v", got)
	}
	if h := HTML(b); strings.Contains(h, "script") || strings.Contains(h, "alert") {
		t.Fatalf("unsafe html: %s", h)
	}
	m := Markdown(b, false)
	for _, want := range []string{"# Invoice", "☒ Paid", "| Item |"} {
		if !strings.Contains(m, want) {
			t.Errorf("markdown missing %q:\n%s", want, m)
		}
	}
}

func TestParseMarkdownEngine(t *testing.T) {
	b := Parse("markdown", "```markdown\n# Title\n\n<img src=x onerror=alert(1)>\n```", 0, 10, 10)
	if len(b) != 1 || strings.Contains(b[0].HTML, "onerror") || !strings.Contains(b[0].HTML, "<h1>") {
		t.Fatalf("%+v", b)
	}
}

func TestExponentsSurviveMarkdown(t *testing.T) {
	b := Parse("chandra", `<div data-bbox="0 0 10 10" data-label="Table"><table><tr><td>10<sup>3</sup>/uL</td><td>5 x 10<sup>-6</sup></td><td>App<sup>1</sup></td></tr></table></div>`, 0, 10, 10)
	for _, want := range []string{"10^3/uL", "10^-6"} {
		if !strings.Contains(b[0].Markdown, want) {
			t.Errorf("markdown missing %q: %s", want, b[0].Markdown)
		}
	}
	if strings.Contains(b[0].Markdown, "App^") {
		t.Errorf("a footnote mark became an exponent: %s", b[0].Markdown)
	}
}
