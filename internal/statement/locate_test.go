package statement

import (
	"image"
	"image/color"
	"testing"

	"paperlane/internal/layout"
)

func page() *image.Gray {
	img := image.NewGray(image.Rect(0, 0, 400, 400))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	return img
}

func ink(img *image.Gray, x0, y0, x1, y1 int) {
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			img.SetGray(x, y, color.Gray{0})
		}
	}
}

func table(trs int) layout.Block {
	html := "<table><tr><th>Date</th><th>Description</th><th>Amount</th></tr>"
	for i := 1; i < trs; i++ {
		html += "<tr><td>01/01/26</td><td>Item</td><td>1.00</td></tr>"
	}
	return layout.Block{ID: "t", Page: 0, BBox: []int{20, 100, 380, 300}, HTML: html + "</table>"}
}

func near(t *testing.T, got, want int) {
	t.Helper()
	if got < want-3 || got > want+3 {
		t.Errorf("got %d, want about %d", got, want)
	}
}

// Ruled table: five lines of 50px, row lines at 100, 150, 200, 250, 300.
func TestLocateRuled(t *testing.T) {
	img := page()
	for y := 100; y <= 300; y += 50 {
		ink(img, 20, y, 380, y+2)
	}
	testRuled(t, img)
}

// Scaling leaves rules one pixel thin and pale, with text on top.
func TestLocatePaleRules(t *testing.T) {
	img := page()
	for y := 100; y <= 300; y += 50 {
		for x := 20; x < 380; x++ {
			img.SetGray(x, y, color.Gray{205})
		}
	}
	for _, y := range []int{120, 170, 220, 270} {
		ink(img, 40, y, 300, y+10)
	}
	testRuled(t, img)
}

func testRuled(t *testing.T, img *image.Gray) {
	b := table(4)
	st := Parse([]layout.Block{b})
	boxes := Locate(st, []layout.Block{b}, map[int]*image.Gray{0: img})
	if len(st.Rows) != 3 || len(boxes) != 3 {
		t.Fatalf("rows %d boxes %d", len(st.Rows), len(boxes))
	}
	for i, r := range st.Rows {
		x := boxes[r.ID]
		if !x.Exact {
			t.Errorf("row %d not exact", i)
		}
		near(t, x.BBox[1], 150+i*50)
		near(t, x.BBox[3], 200+i*50)
	}
}

// Unruled table with a wrapped description: the extra line stays with its row.
func TestLocateWrappedText(t *testing.T) {
	img := page()
	for _, y := range []int{110, 150, 190, 205, 250} { // header, row 1, row 2 (two lines), row 3
		ink(img, 40, y, 300, y+12)
	}
	row := func(d, text, amount string) string {
		return "<tr><td>" + d + "</td><td>" + text + "</td><td>" + amount + "</td></tr>"
	}
	b := table(1)
	b.HTML = "<table><tr><th>Date</th><th>Description</th><th>Amount</th></tr>" + row("01/01/26", "A", "1.00") + row("01/02/26", "B", "2.00") +
		row("", "wrapped", "") + row("01/03/26", "C", "4.00") + "</table>"
	st := Parse([]layout.Block{b})
	if len(st.Rows) != 3 {
		t.Fatalf("rows %d", len(st.Rows))
	}
	boxes := Locate(st, []layout.Block{b}, map[int]*image.Gray{0: img})
	second := boxes[st.Rows[1].ID]
	if second.BBox[1] > 195 || second.BBox[3] < 215 {
		t.Errorf("wrapped row should cover both lines: %v", second)
	}
	if third := boxes[st.Rows[2].ID]; third.BBox[1] < second.BBox[3]-1 {
		t.Errorf("rows overlap: %v %v", second, third)
	}
}

// Nothing to measure: split the table evenly and say so.
func TestLocateFallsBack(t *testing.T) {
	b := table(4)
	st := Parse([]layout.Block{b})
	boxes := Locate(st, []layout.Block{b}, map[int]*image.Gray{0: page()})
	if x := boxes[st.Rows[0].ID]; x.Exact || x.BBox[1] != 150 || x.BBox[3] != 200 {
		t.Errorf("%+v", x)
	}
}
