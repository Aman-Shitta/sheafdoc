package statement

import (
	"image"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"paperlane/internal/layout"
)

// Box is where a transaction sits on its page, in page pixels. Exact is false when
// the rows could not be told apart in the image and the table was split evenly.
type Box struct {
	BBox  [4]int `bson:"bbox" json:"bbox"`
	Exact bool   `bson:"exact" json:"exact"`
	Page  int    `bson:"page" json:"page"`
}

const (
	dark  = 170 // gray level below which a pixel counts as text ink
	light = 228 // below this a pixel can belong to a faint rule line
)

type run struct{ from, to int } // rows of pixels, to exclusive

func runs(on []bool) (out []run) {
	for y := 0; y < len(on); y++ {
		if !on[y] {
			continue
		}
		s := y
		for y < len(on) && on[y] {
			y++
		}
		out = append(out, run{s, y})
	}
	return
}

// edges returns n+1 vertical positions that cut the table box into n lines.
func edges(img *image.Gray, box [4]int, n int) ([]int, bool) {
	b := img.Bounds().Intersect(image.Rect(box[0], box[1], box[2], box[3]))
	even := func() []int {
		out := make([]int, n+1)
		for i := range out {
			out[i] = b.Min.Y + (b.Dy()*i)/n
		}
		return out
	}
	if b.Empty() || n < 1 {
		return even(), false
	}
	h, w := b.Dy(), b.Dx()
	ruled, text := make([]bool, h), make([]bool, h)
	for y := 0; y < h; y++ {
		faint, strong := 0, 0
		for x := 0; x < w; x++ {
			g := img.GrayAt(b.Min.X+x, b.Min.Y+y).Y
			if g < light {
				faint++
			}
			if g < dark {
				strong++
			}
		}
		// A rule crosses nearly the whole table, even when scaling has made it pale.
		ruled[y] = faint >= w*8/10
		text[y] = !ruled[y] && strong >= 2
	}

	// Ruled tables: the lines are the cuts, with the table's own top and bottom.
	cuts := []int{0}
	for _, r := range runs(ruled) {
		if c := (r.from + r.to) / 2; c-cuts[len(cuts)-1] > 3 {
			cuts = append(cuts, c)
		}
	}
	if h-cuts[len(cuts)-1] > 3 {
		cuts = append(cuts, h)
	} else {
		cuts[len(cuts)-1] = h
	}
	if len(cuts)-1 == n {
		return shift(cuts, b.Min.Y), true
	}

	// Otherwise the bands of text. Wrapped lines sit closer together than rows do,
	// so the smallest gaps are merged until one band is left per line.
	bands := runs(text)
	if len(bands) < n {
		return even(), false
	}
	for len(bands) > n {
		best := 0
		for i := 1; i < len(bands)-1; i++ {
			if bands[i+1].from-bands[i].to < bands[best+1].from-bands[best].to {
				best = i
			}
		}
		bands[best].to = bands[best+1].to
		bands = append(bands[:best+1], bands[best+2:]...)
	}
	cuts = []int{0}
	for i := 0; i+1 < len(bands); i++ {
		cuts = append(cuts, (bands[i].to+bands[i+1].from)/2)
	}
	return shift(append(cuts, h), b.Min.Y), len(runs(text)) == n
}

func shift(v []int, by int) []int {
	out := append([]int(nil), v...)
	for i := range out {
		out[i] += by
	}
	return out
}

// Locate finds each row's box. pages holds the rendered image of every page that has a table.
func Locate(st Statement, blocks []layout.Block, pages map[int]*image.Gray) map[string]Box {
	out := map[string]Box{}
	for _, b := range blocks {
		if len(b.BBox) != 4 || pages[b.Page] == nil {
			continue
		}
		var rows []Row
		for _, r := range st.Rows {
			if r.Block == b.ID {
				rows = append(rows, r)
			}
		}
		tables, _ := grid(b.HTML)
		if len(rows) == 0 || len(tables) == 0 {
			continue
		}
		lines := len(tables[0])
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Lines[0] < rows[j].Lines[0] })
		cut, exact := edges(pages[b.Page], [4]int{b.BBox[0], b.BBox[1], b.BBox[2], b.BBox[3]}, lines)
		for _, r := range rows {
			if r.Lines[1] >= lines {
				continue
			}
			out[r.ID] = Box{[4]int{b.BBox[0], cut[r.Lines[0]], b.BBox[2], cut[r.Lines[1]+1]}, exact, b.Page}
		}
	}
	return out
}

// RowValues is one row of extracted data, to be found among the tables of a page.
type RowValues struct {
	Key    string
	Values []string
}

var number = regexp.MustCompile(`-?\d[\d,]*(?:\.\d+)?`)

type line struct {
	block  int
	index  int
	text   string
	floats []float64
}

func fold(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

func (l line) holds(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" {
		return false
	}
	if f, err := strconv.ParseFloat(strings.ReplaceAll(v, ",", ""), 64); err == nil {
		for _, x := range l.floats {
			if math.Abs(x-f) < 0.005 {
				return true
			}
		}
		return false
	}
	return len(v) > 1 && strings.Contains(l.text, fold(v))
}

// LocateValues finds the table line that holds each row's values and measures where it sits.
func LocateValues(blocks []layout.Block, pages map[int]*image.Gray, rows []RowValues) map[string]Box {
	var lines []line
	counts := map[int]int{}
	for bi, b := range blocks {
		tables, _ := grid(b.HTML)
		if len(b.BBox) != 4 || len(tables) == 0 || pages[b.Page] == nil {
			continue
		}
		counts[bi] = len(tables[0])
		for i, cells := range tables[0] {
			joined := strings.Join(cells, " ")
			l := line{block: bi, index: i, text: fold(joined)}
			for _, m := range number.FindAllString(joined, -1) {
				if f, err := strconv.ParseFloat(strings.ReplaceAll(m, ",", ""), 64); err == nil {
					l.floats = append(l.floats, f)
				}
			}
			lines = append(lines, l)
		}
	}
	taken := map[[2]int]bool{}
	chosen := map[string]line{}
	for _, r := range rows {
		best, score := -1, 0
		for i, l := range lines {
			s := 0
			for _, v := range r.Values {
				if l.holds(v) {
					s++
				}
			}
			if taken[[2]int{l.block, l.index}] {
				s-- // prefer a line no other row has claimed
			}
			if s > score {
				best, score = i, s
			}
		}
		if best >= 0 && score >= min(2, len(r.Values)) {
			chosen[r.Key] = lines[best]
			taken[[2]int{lines[best].block, lines[best].index}] = true
		}
	}
	cuts := map[int][]int{}
	exact := map[int]bool{}
	out := map[string]Box{}
	for key, l := range chosen {
		b := blocks[l.block]
		if cuts[l.block] == nil {
			cuts[l.block], exact[l.block] = edges(pages[b.Page], [4]int{b.BBox[0], b.BBox[1], b.BBox[2], b.BBox[3]}, counts[l.block])
		}
		c := cuts[l.block]
		out[key] = Box{BBox: [4]int{b.BBox[0], c[l.index], b.BBox[2], c[l.index+1]}, Exact: exact[l.block], Page: b.Page}
	}
	return out
}
