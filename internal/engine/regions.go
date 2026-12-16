package engine

// The "regions" engine: a layout model finds the blocks on a page and a small OCR
// model reads each one. The result is written in the same HTML as Chandra's, so
// everything downstream of OCR is the same for both engines.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	nethtml "golang.org/x/net/html"

	"paperlane/internal/layout"
)

const cropPadding = 8

// Defaults are GLM-OCR's prompts. Other readers set OCR_TEXT_PROMPT and OCR_TABLE_PROMPT.
const (
	defaultTextPrompt  = "Text Recognition:"
	defaultTablePrompt = "Table Recognition:"
)

// regions: a layout model finds the blocks, and any OCR model reads each crop.
type regionsAdapter struct{}

func init() { Register("regions", regionsAdapter{}) }

func (regionsAdapter) Read(ctx context.Context, e *Engine, png []byte, maxTokens int) (Reply, error) {
	return e.readRegions(ctx, png, maxTokens)
}

func (regionsAdapter) Blocks(raw string, page, width, height int) []layout.Block {
	return layout.Parse("chandra", raw, page, width, height) // readRegions writes the same HTML
}

// ParseLabels reads LAYOUT_LABELS, such as "Paragraph=text,TableBody=table", which
// tells paperlane what another layout model's labels mean. The right-hand side is
// one of Docling Heron's labels.
func ParseLabels(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, pair := range strings.Split(s, ",") {
		if strings.TrimSpace(pair) == "" {
			continue
		}
		from, to, ok := strings.Cut(pair, "=")
		from, to = strings.TrimSpace(from), strings.TrimSpace(to)
		if _, known := blockLabels[to]; !ok || from == "" || !known && to != "text" {
			return nil, fmt.Errorf("LAYOUT_LABELS: %q should look like TheirLabel=text, with a Docling label on the right", pair)
		}
		out[from] = to
	}
	return out, nil
}

// tableHTML accepts a table as HTML or as a Markdown pipe table, since OCR models
// differ. It returns "" if the reply holds neither.
func tableHTML(reply string) string {
	if strings.Contains(reply, "<table") {
		return reply
	}
	var out bytes.Buffer
	if err := goldmark.New(goldmark.WithExtensions(extension.GFM)).Convert([]byte(reply), &out); err != nil || !strings.Contains(out.String(), "<table") {
		return ""
	}
	return out.String()
}

type region struct {
	Label string  `json:"label"`
	Score float64 `json:"score"`
	BBox  []int   `json:"bbox"`
}

// Heron's labels in the vocabulary the rest of paperlane uses.
var blockLabels = map[string]string{
	"caption": "Caption", "footnote": "Footnote", "formula": "Equation-Block", "list_item": "List-Group",
	"page_footer": "Page-Footer", "page_header": "Page-Header", "picture": "Image", "section_header": "Section-Header",
	"title": "Section-Header", "table": "Table", "document_index": "Table-Of-Contents", "code": "Code-Block",
	"form": "Form", "key_value_region": "Form",
}

func isTable(r region) bool { return r.Label == "table" || r.Label == "document_index" }

func (e *Engine) detect(ctx context.Context, page []byte) ([]region, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.LayoutURL+"/detect", bytes.NewReader(page))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "image/png")
	res, err := e.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("layout server unreachable: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("layout server returned %d: %.300s", res.StatusCode, data)
	}
	var out struct {
		Regions []region `json:"regions"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	for i, r := range out.Regions {
		if to, ok := e.Labels[r.Label]; ok {
			out.Regions[i].Label = to
		}
	}
	return out.Regions, nil
}

func rect(r region) image.Rectangle { return image.Rect(r.BBox[0], r.BBox[1], r.BBox[2], r.BBox[3]) }

func area(r image.Rectangle) int { return r.Dx() * r.Dy() }

// arrange drops duplicate detections and puts the rest in reading order.
func arrange(found []region, bounds image.Rectangle) []region {
	return readingOrder(dedupe(found, bounds), bounds)
}

// twoColumn splits the boxes of a page set in two columns. One box with a gap down
// it proves nothing (receipts have those), so several must split at the same place.
func twoColumn(img image.Image, kept []region) ([]region, bool) {
	var gutters []int
	out := []region{}
	for _, r := range kept {
		parts := splitColumns(img, []region{r})
		if len(parts) == 2 {
			gutters = append(gutters, parts[0].BBox[2])
		}
		out = append(out, parts...)
	}
	slack := img.Bounds().Dx() / 25
	if len(gutters) < 2 || slices.Max(gutters)-slices.Min(gutters) > slack {
		return kept, false
	}
	return out, true
}

// readingOrder reads prose set in two columns down one column and then the other,
// and everything else line by line.
func readingOrder(kept []region, bounds image.Rectangle) []region {
	w, h := bounds.Dx(), bounds.Dy()
	slices.SortStableFunc(kept, func(a, b region) int { return a.BBox[1] - b.BBox[1] })
	out, band := []region{}, []region{}
	flush := func() {
		var left, right []region
		var leftProse, rightProse int
		for _, r := range band {
			// A paragraph is several lines tall and a good part of a column wide. Labels and
			// amounts are neither, which keeps "Total ...... 127.20" on one line.
			prose := 0
			if (r.Label == "text" || r.Label == "list_item") && r.BBox[3]-r.BBox[1] > h/25 && r.BBox[2]-r.BBox[0] > w/7 {
				prose = r.BBox[3] - r.BBox[1]
			}
			if (r.BBox[0]+r.BBox[2])/2 < w/2 {
				left, leftProse = append(left, r), leftProse+prose
			} else {
				right, rightProse = append(right, r), rightProse+prose
			}
		}
		if leftProse > h/8 && rightProse > h/8 {
			out = append(out, orderLines(left, true)...)
			out = append(out, orderLines(right, true)...)
		} else {
			out = append(out, order(band)...)
		}
		band = []region{}
	}
	for _, r := range kept {
		// Anything that crosses the middle of the page ends the columns above it.
		if r.BBox[0] < w*2/5 && r.BBox[2] > w*3/5 {
			flush()
			out = append(out, r)
			continue
		}
		band = append(band, r)
	}
	flush()
	return out
}

func dedupe(found []region, bounds image.Rectangle) []region {
	valid := []region{}
	for _, r := range found {
		if len(r.BBox) != 4 {
			continue
		}
		b := rect(r).Intersect(bounds)
		if b.Empty() {
			continue
		}
		r.BBox = []int{b.Min.X, b.Min.Y, b.Max.X, b.Max.Y}
		valid = append(valid, r)
	}
	// Tables win over fragments detected inside them; otherwise the surer box wins.
	slices.SortStableFunc(valid, func(a, b region) int {
		if isTable(a) != isTable(b) {
			if isTable(a) {
				return -1
			}
			return 1
		}
		if a.Score > b.Score {
			return -1
		}
		if a.Score < b.Score {
			return 1
		}
		return 0
	})
	kept := []region{}
	for _, r := range valid {
		if !slices.ContainsFunc(kept, func(k region) bool {
			return area(rect(r).Intersect(rect(k)))*10 > min(area(rect(r)), area(rect(k)))*7
		}) {
			kept = append(kept, r)
		}
	}
	return kept
}

func order(kept []region) []region { return orderLines(kept, false) }

func orderLines(kept []region, columns bool) []region {
	// Boxes on one printed line rarely share an exact top edge, so group into lines first.
	slices.SortStableFunc(kept, func(a, b region) int { return a.BBox[1] - b.BBox[1] })
	for start := 0; start < len(kept); {
		end, first := start+1, rect(kept[start])
		for end < len(kept) {
			next := rect(kept[end])
			overlap := min(first.Max.Y, next.Max.Y) - next.Min.Y
			if overlap*2 <= min(first.Dy(), next.Dy()) {
				break
			}
			end++
		}
		slices.SortStableFunc(kept[start:end], func(a, b region) int { return a.BBox[0] - b.BBox[0] })
		start = end
	}
	return joinText(kept, columns)
}

// splitColumns cuts a paragraph box in two where a clear gutter runs down it. The
// layout model often draws one box across both columns of a page.
func splitColumns(img image.Image, in []region) []region {
	size := img.Bounds()
	w, h := size.Dx(), size.Dy()
	out := []region{}
	for _, r := range in {
		x0, y0, x1, y1 := r.BBox[0], r.BBox[1], r.BBox[2], r.BBox[3]
		if (r.Label != "text" && r.Label != "list_item") || y1-y0 < h/12 || x1-x0 < w/3 {
			out = append(out, r)
			continue
		}
		best, width, run := 0, 0, 0
		inkLeft, inkRight := x1, x0
		for x := x0; x < x1; x++ {
			blank := true
			for y := y0; y < y1 && blank; y++ {
				cr, cg, cb, _ := img.At(size.Min.X+x, size.Min.Y+y).RGBA()
				blank = (299*cr+587*cg+114*cb)/1000 >= 0x7000
			}
			if !blank {
				inkLeft, inkRight = min(inkLeft, x), max(inkRight, x)
				run = 0
				continue
			}
			run++
			start := x - run + 1
			if run > width && start > x0 && x < x1-1 {
				best, width = start+run/2, run
			}
		}
		// Both sides must be wide enough to be running text; a column of amounts is not.
		if width < w/60 || best-width/2-inkLeft < w/7 || inkRight-(best+width/2) < w/7 {
			out = append(out, r)
			continue
		}
		out = append(out, region{r.Label, r.Score, []int{x0, y0, best, y1}}, region{r.Label, r.Score, []int{best, y0, x1, y1}})
	}
	return out
}

const maxMissed = 12

// missed finds bands of print that no detected box covers. The layout model skips
// lines now and then, a date at the top of a receipt for instance, and text that is
// never read cannot be flagged later.
func missed(img image.Image, kept []region) []region {
	size := img.Bounds()
	w, h := size.Dx(), size.Dy()
	covered := make([]bool, w*h)
	for _, r := range kept {
		b := image.Rect(r.BBox[0]-cropPadding, r.BBox[1]-cropPadding, r.BBox[2]+cropPadding, r.BBox[3]+cropPadding).Intersect(image.Rect(0, 0, w, h))
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				covered[y*w+x] = true
			}
		}
	}
	out := []region{}
	top, last, left, right, ink := -1, -1, w, 0, 0
	closeBand := func() {
		if top >= 0 {
			tall, wide := last-top+1, right-left+1
			density := float64(ink) / float64(tall*wide)
			// Too small is a speck, too tall or too dark is a picture or the table under a photo.
			if tall >= 8 && tall <= h/6 && wide >= 24 && density > 0.02 && density < 0.4 {
				out = append(out, region{Label: "text", BBox: []int{left, top, right + 1, last + 1}})
			}
		}
		top, left, right, ink = -1, w, 0, 0
	}
	join := max(3, h/250)
	for y := 0; y < h; y++ {
		n, lo, hi := 0, w, 0
		for x := 0; x < w; x++ {
			if covered[y*w+x] {
				continue
			}
			r, g, b, _ := img.At(size.Min.X+x, size.Min.Y+y).RGBA()
			if (299*r+587*g+114*b)/1000 < 0x7000 {
				n, lo, hi = n+1, min(lo, x), max(hi, x)
			}
		}
		if n < 3 {
			if top >= 0 && y-last > join {
				closeBand()
			}
			continue
		}
		if top < 0 {
			top = y
		}
		last, left, right, ink = y, min(left, lo), max(right, hi), ink+n
	}
	closeBand()
	if len(out) > maxMissed {
		return nil // print everywhere outside the boxes is a background, not missed lines
	}
	return out
}

// joinText merges text boxes that nearly touch on one line. A label and its value
// ("Opening Balance:" "24,500.00") are often detected apart and mean nothing alone.
func joinText(in []region, columns bool) []region {
	out := []region{}
	for _, r := range in {
		if n := len(out); n > 0 && r.Label == "text" && out[n-1].Label == "text" {
			a, b := out[n-1].BBox, r.BBox
			short := min(a[3]-a[1], b[3]-b[1])
			overlap, gap := min(a[3], b[3])-max(a[1], b[1]), b[0]-a[2]
			tall := max(a[3]-a[1], b[3]-b[1])
			// On a two-column page, paragraphs that sit side by side stay apart.
			paragraphs := columns && (tall >= short*2 || short >= 80)
			if overlap*2 > short && !paragraphs && b[0] > a[0] && gap <= short {
				out[n-1].BBox = []int{a[0], min(a[1], b[1]), max(a[2], b[2]), max(a[3], b[3])}
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

// Padding is small enough to stay inside the gutter between two split columns.
func crop(src image.Image, b []int) ([]byte, error) {
	r := image.Rect(b[0]-cropPadding, b[1]-cropPadding, b[2]+cropPadding, b[3]+cropPadding).Intersect(src.Bounds())
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(dst, dst.Bounds(), src, r.Min, draw.Src)
	var out bytes.Buffer
	err := png.Encode(&out, dst)
	return out.Bytes(), err
}

func (e *Engine) readRegions(ctx context.Context, page []byte, maxTokens int) (Reply, error) {
	if maxTokens <= 0 {
		maxTokens = e.MaxTokens
	}
	img, err := png.Decode(bytes.NewReader(page))
	if err != nil {
		return Reply{}, err
	}
	found, err := e.detect(ctx, page)
	if err != nil {
		return Reply{}, err
	}
	textPrompt, tablePrompt := e.TextPrompt, e.TablePrompt
	if textPrompt == "" {
		textPrompt = defaultTextPrompt
	}
	if tablePrompt == "" {
		tablePrompt = defaultTablePrompt
	}
	size := img.Bounds()
	kept, columns := twoColumn(img, dedupe(found, size))
	if len(kept) > 0 {
		kept = append(kept, missed(img, kept)...)
	}
	regions := order(kept)
	if columns {
		regions = readingOrder(kept, size)
	}
	if len(regions) == 0 {
		// Nothing detected is not the same as nothing printed.
		regions = []region{{Label: "text", BBox: []int{0, 0, size.Dx(), size.Dy()}}}
	}

	var out strings.Builder
	total := Reply{}
	read := func(png []byte, prompt string) (string, error) {
		left := maxTokens - total.Tokens
		if left <= 0 {
			total.Truncated = true
			return "", nil
		}
		r, err := e.readImage(ctx, png, prompt, left, nil)
		if err == nil && r.Looped {
			// Greedy decoding sometimes sticks on one crop; a penalty usually frees it.
			r, err = e.readImage(ctx, png, prompt, left, map[string]any{"repeat_penalty": 1.2, "temperature": 0.2})
		}
		total.Tokens += r.Tokens
		total.Truncated = total.Truncated || r.Truncated
		total.Looped = total.Looped || r.Looped
		return r.Text, err
	}
	for _, r := range regions {
		part, err := crop(img, r.BBox)
		if err != nil {
			return Reply{}, err
		}
		var inner string
		if isTable(r) {
			table, err := read(part, tablePrompt)
			if err != nil {
				return Reply{}, err
			}
			if total.Truncated {
				break
			}
			// Table mode gets the structure but often drops spaces; text mode keeps them.
			plain, err := read(part, textPrompt)
			if err != nil {
				return Reply{}, err
			}
			if table = tableHTML(table); table != "" {
				above, below := aroundTable(table, plain)
				inner = paragraph(above) + respace(table, plain) + paragraph(below)
			} else {
				inner = paragraph(plain)
			}
		} else {
			text, err := read(part, textPrompt)
			if err != nil {
				return Reply{}, err
			}
			inner = paragraph(text)
			if r.Label == "title" || r.Label == "section_header" {
				inner = "<h2>" + html.EscapeString(strings.Join(strings.Fields(text), " ")) + "</h2>"
			}
		}
		if total.Truncated {
			break
		}
		label := blockLabels[r.Label]
		if label == "" {
			label = "Text"
		}
		fmt.Fprintf(&out, "<div data-bbox=\"%d %d %d %d\" data-label=%q>%s</div>\n",
			r.BBox[0]*1000/size.Dx(), r.BBox[1]*1000/size.Dy(), r.BBox[2]*1000/size.Dx(), r.BBox[3]*1000/size.Dy(), label, inner)
	}
	total.Text = out.String()
	return total, nil
}

// aroundTable returns the lines of plain that come before the table's first row and
// after its last. A table box often takes in a line that is not a row, such as
// "Date: 27/01/2018", and table mode leaves those out altogether.
func aroundTable(table, plain string) (above, below string) {
	words := func(s string) []string {
		return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	}
	var key strings.Builder
	z := nethtml.NewTokenizer(strings.NewReader(table))
	for t := z.Next(); t != nethtml.ErrorToken; t = z.Next() {
		if t == nethtml.TextToken {
			key.WriteString(strings.Join(words(string(z.Text())), ""))
		}
	}
	in := key.String()
	lines := strings.Split(plain, "\n")
	first, last := -1, -1
	for i, line := range lines {
		w, found := words(line), 0
		for _, x := range w {
			if strings.Contains(in, x) {
				found++
			}
		}
		if len(w) > 0 && found*3 >= len(w)*2 {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return "", plain // nothing lines up, so keep the whole reading
	}
	return strings.TrimSpace(strings.Join(lines[:first], "\n")), strings.TrimSpace(strings.Join(lines[last+1:], "\n"))
}

func paragraph(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	return "<p>" + strings.ReplaceAll(html.EscapeString(text), "\n", "<br>") + "</p>"
}

// respace gives each table cell the spacing and separators the same characters
// have in plain, a second reading of the same crop. Cells with no exact
// counterpart there are left as they were.
func respace(table, plain string) string {
	ignored := func(r rune) bool { return unicode.IsSpace(r) || r == ',' }
	src := []rune(plain)
	var key []rune
	var at []int // index in src of each rune in key
	for i, r := range src {
		if !ignored(r) {
			key, at = append(key, r), append(at, i)
		}
	}
	var out bytes.Buffer
	z := nethtml.NewTokenizer(strings.NewReader(table))
	from := 0
	for {
		switch z.Next() {
		case nethtml.ErrorToken:
			if errors.Is(z.Err(), io.EOF) {
				return out.String()
			}
			return table
		case nethtml.TextToken:
			raw := string(z.Raw())
			var want []rune
			for _, r := range html.UnescapeString(raw) {
				if !ignored(r) {
					want = append(want, r)
				}
			}
			i := -1
			if len(want) > 0 {
				// Cells come in reading order, so look ahead first; this keeps repeated values paired up.
				if i = indexRunes(key[from:], want); i >= 0 {
					i += from
				} else {
					i = indexRunes(key, want)
				}
			}
			if i < 0 {
				out.WriteString(raw)
				continue
			}
			from = i + len(want)
			found := string(src[at[i] : at[from-1]+1])
			if strings.ContainsAny(found, "\n\t|") { // spans cells or lines: not a counterpart
				out.WriteString(raw)
				continue
			}
			out.WriteString(html.EscapeString(found))
		default:
			out.Write(z.Raw())
		}
	}
}

func indexRunes(hay, needle []rune) int {
	for i := 0; i+len(needle) <= len(hay); i++ {
		if slices.Equal(hay[i:i+len(needle)], needle) {
			return i
		}
	}
	return -1
}
