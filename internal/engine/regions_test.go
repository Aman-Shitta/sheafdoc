package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"paperlane/internal/layout"
)

func TestArrangeReadingOrder(t *testing.T) {
	got := arrange([]region{
		{"text", .9, []int{702, 187, 775, 203}},
		{"text", .9, []int{203, 188, 279, 203}},
		{"text", .9, []int{569, 187, 696, 204}},
		{"text", .9, []int{63, 187, 197, 204}},
		{"section_header", .9, []int{60, 100, 200, 120}},
	}, image.Rect(0, 0, 1100, 1000))
	var boxes [][]int
	for _, r := range got {
		boxes = append(boxes, r.BBox)
	}
	// The heading, then each label joined to its value, left to right; the two pairs stay apart.
	if fmt.Sprint(boxes) != "[[60 100 200 120] [63 187 279 204] [569 187 775 204]]" {
		t.Fatalf("got %v", boxes)
	}
}

func TestArrangeKeepsTableOverItsFragments(t *testing.T) {
	got := arrange([]region{
		{"text", .99, []int{110, 110, 200, 130}},
		{"table", .6, []int{100, 100, 900, 500}},
		{"text", .9, []int{-50, -50, -10, -10}},
		{"text", .9, []int{1, 2}},
	}, image.Rect(0, 0, 1000, 1000))
	if len(got) != 1 || got[0].Label != "table" {
		t.Fatalf("got %v", got)
	}
}

func TestMissedFindsUncoveredPrint(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 400, 600))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	ink := func(r image.Rectangle) {
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x += 4 {
				img.Pix[y*400+x] = 0
			}
		}
	}
	ink(image.Rect(100, 50, 300, 66))   // a line with no box
	ink(image.Rect(100, 300, 300, 316)) // a line inside a box
	got := missed(img, []region{{"text", .9, []int{90, 290, 310, 325}}})
	if len(got) != 1 || got[0].BBox[1] != 50 || got[0].BBox[3] != 66 {
		t.Fatalf("got %v", got)
	}
}

func TestAroundTableKeepsLinesThatAreNotRows(t *testing.T) {
	table := "<table><tr><th>ITEM</th><th>AMOUNT</th></tr><tr><td>Carbon paper</td><td>1.00</td></tr></table>"
	above, below := aroundTable(table, "Receipt No.: CS1801 Date: 27/01/2018\nITEM AMOUNT\nCarbon paper 1.00\nServed by Mei")
	if above != "Receipt No.: CS1801 Date: 27/01/2018" || below != "Served by Mei" {
		t.Fatalf("above %q below %q", above, below)
	}
	if above, below := aroundTable(table, "ITEM AMOUNT\nCarbon paper 1.00"); above != "" || below != "" {
		t.Fatalf("a plain table gained text: %q %q", above, below)
	}
}

func TestTwoColumnProseIsReadColumnByColumn(t *testing.T) {
	got := arrange([]region{
		{"section_header", .9, []int{100, 40, 900, 80}},
		{"text", .9, []int{540, 110, 940, 330}},
		{"text", .9, []int{60, 120, 460, 340}},
		{"text", .9, []int{60, 370, 460, 620}},
		{"text", .9, []int{540, 360, 940, 610}},
		{"text", .9, []int{60, 700, 940, 800}},
	}, image.Rect(0, 0, 1000, 1000))
	var at []string
	for _, r := range got {
		at = append(at, fmt.Sprintf("%d,%d", r.BBox[0], r.BBox[1]))
	}
	if strings.Join(at, " ") != "100,40 60,120 60,370 540,110 540,360 60,700" {
		t.Fatalf("order = %v", at)
	}
}

func TestSplitColumns(t *testing.T) {
	page := func(rightFrom int) image.Image {
		img := image.NewGray(image.Rect(0, 0, 1000, 1000))
		for i := range img.Pix {
			img.Pix[i] = 255
		}
		for y := 200; y < 500; y += 20 {
			for x := 100; x < 450; x++ {
				img.Pix[y*1000+x] = 0
			}
			for x := rightFrom; x < 900; x++ {
				img.Pix[y*1000+x] = 0
			}
		}
		return img
	}
	box := []region{{"text", .9, []int{90, 190, 910, 500}}}
	if got := splitColumns(page(550), box); len(got) != 2 || got[0].BBox[2] < 450 || got[0].BBox[2] > 550 {
		t.Fatalf("two columns: %v", got)
	}
	if got := splitColumns(page(820), box); len(got) != 1 {
		t.Fatalf("labels with a narrow column of amounts were split: %v", got)
	}
}

func TestLabelsAndAmountsAreNotColumns(t *testing.T) {
	got := arrange([]region{
		{"text", .9, []int{60, 100, 250, 125}},
		{"text", .9, []int{800, 100, 940, 125}},
		{"text", .9, []int{60, 200, 250, 225}},
		{"text", .9, []int{800, 200, 940, 225}},
	}, image.Rect(0, 0, 1000, 1000))
	var x []int
	for _, r := range got {
		x = append(x, r.BBox[0])
	}
	if fmt.Sprint(x) != "[60 800 60 800]" {
		t.Fatalf("a total was split from its amount: %v", x)
	}
}

func TestRespace(t *testing.T) {
	for _, c := range []struct{ name, table, plain, want string }{
		{"spaces", "<td>Supplier:BluebirdPaperCo</td>", "14/04 Supplier: Bluebird Paper Co 1,320.50", "<td>Supplier: Bluebird Paper Co</td>"},
		{"thousands", "<td>1134.00</td>", "chair 6 189.00 1,134.00", "<td>1,134.00</td>"},
		{"no counterpart", "<td>Widget</td>", "something else", "<td>Widget</td>"},
		{"across lines", "<td>ab</td>", "a\nb", "<td>ab</td>"},
		{"entities", "<td>&lt;200</td>", "< 200", "<td>&lt; 200</td>"},
		{"no markup injection", "<td>&lt;b&gt;x</td>", "<b>x", "<td>&lt;b&gt;x</td>"},
	} {
		if got := respace(c.table, c.plain); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func regionEngine(t *testing.T, regions []region, answer func(prompt string) (string, string)) *Engine {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/detect" {
			_ = json.NewEncoder(w).Encode(map[string]any{"regions": regions})
			return
		}
		var in struct {
			Messages []struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		text, reason := answer(in.Messages[0].Content[1].Text)
		chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": text}, "finish_reason": reason}}})
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
	}))
	t.Cleanup(s.Close)
	e := New(s.URL, "", "m", "regions", "", 1000)
	e.LayoutURL = s.URL
	return e
}

func blankPage(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 1000, 500))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestRegionsProduceLayoutBlocks(t *testing.T) {
	e := regionEngine(t, []region{
		{"table", .9, []int{100, 200, 900, 450}},
		{"section_header", .9, []int{100, 50, 400, 100}},
	}, func(prompt string) (string, string) {
		if prompt == tablePrompt {
			return "<table><tr><td>Item</td></tr><tr><td>BluePen</td></tr></table>", "stop"
		}
		return "Item Blue Pen", "stop"
	})
	r, err := e.OCR(context.Background(), blankPage(t), 1000)
	if err != nil {
		t.Fatal(err)
	}
	b := layout.Parse(e.Kind, r.Text, 0, 1000, 500)
	if len(b) != 2 || b[0].Label != "Section-Header" || b[1].Label != "Table" {
		t.Fatalf("blocks = %+v", b)
	}
	if fmt.Sprint(b[1].BBox) != "[100 200 900 450]" || !strings.Contains(b[1].Markdown, "| Blue Pen |") {
		t.Fatalf("table = %+v", b[1])
	}
}

func TestRegionsReportTruncation(t *testing.T) {
	e := regionEngine(t, []region{{"text", .9, []int{100, 50, 400, 100}}}, func(string) (string, string) { return "cut", "length" })
	r, err := e.OCR(context.Background(), blankPage(t), 1000)
	if err != nil || !r.Truncated {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestRegionsReadWholePageWhenNothingDetected(t *testing.T) {
	e := regionEngine(t, nil, func(string) (string, string) { return "faint note", "stop" })
	r, err := e.OCR(context.Background(), blankPage(t), 1000)
	if err != nil || !strings.Contains(r.Text, "faint note") {
		t.Fatalf("%+v %v", r, err)
	}
}
