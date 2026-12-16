package engine

import (
	"fmt"
	"strings"
	"testing"
)

func TestBuiltInAdaptersAreRegistered(t *testing.T) {
	if got := fmt.Sprint(Kinds()); got != "[chandra markdown regions]" {
		t.Fatalf("kinds = %s", got)
	}
}

func TestParseLabels(t *testing.T) {
	got, err := ParseLabels(" Paragraph=text, TableBody = table ")
	if err != nil || got["Paragraph"] != "text" || got["TableBody"] != "table" {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"Paragraph", "Paragraph=nonsense", "=text"} {
		if _, err := ParseLabels(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestMarkdownTableFromACustomReader(t *testing.T) {
	got := tableHTML("| Type | Days |\n|---|---|\n| Sick | 12 |")
	if !strings.Contains(got, "<table") || !strings.Contains(got, "<td>12</td>") {
		t.Fatalf("got %q", got)
	}
	if got := tableHTML("just a sentence"); got != "" {
		t.Fatalf("prose became a table: %q", got)
	}
}
