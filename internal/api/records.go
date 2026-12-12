package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"

	"paperlane/internal/doctype"
	"paperlane/internal/extract"
	"paperlane/internal/layout"
	"paperlane/internal/store"
)

func (s *Server) listTypes(c *gin.Context) {
	out := []gin.H{}
	for _, t := range doctype.Types {
		out = append(out, gin.H{"key": t.Key, "name": t.Name, "description": t.Description, "main": t.Main, "schema": json.RawMessage(t.Schema)})
	}
	c.JSON(200, gin.H{"types": out})
}

func newRowID() string { return uuid.NewString()[:8] }

// decode reads stored data, keeping numbers exact.
func decode(raw string) map[string]any {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	out := map[string]any{}
	_ = dec.Decode(&out)
	return out
}

// recordJob resolves a reviewed document of the caller's account.
func (s *Server) recordJob(c *gin.Context) (store.Job, store.Doc, doctype.Type, bool) {
	account := c.GetString("account")
	job, err := s.SQL.Job(c, account, c.Param("id"))
	if err == nil && job.Kind != "record" {
		err = store.ErrNotFound
	}
	if err != nil {
		oops(c, err)
		return job, store.Doc{}, doctype.Type{}, false
	}
	d, err := s.Mongo.Doc(c, account, job.ID)
	if err != nil {
		fail(c, 410, "this document was deleted or has expired")
		return job, d, doctype.Type{}, false
	}
	t, ok := doctype.Get(d.Request.DocType)
	if !ok {
		fail(c, 500, "unknown document type")
	}
	return job, d, t, ok
}

// recordView is what the review screen needs: data, checks, where things are on the page.
func (s *Server) recordView(c *gin.Context, job store.Job, d store.Doc, t doctype.Type) (gin.H, bool) {
	pages, err := s.Mongo.Pages(c, job.ID)
	if err != nil {
		oops(c, err)
		return nil, false
	}
	data := decode(d.Extraction)
	sizes, blocks, all := []gin.H{}, []gin.H{}, []layout.Block{}
	for _, p := range pages {
		sizes = append(sizes, gin.H{"page": p.Number, "width": p.Width, "height": p.Height})
		for _, b := range p.Blocks {
			blocks = append(blocks, gin.H{"id": b.ID, "page": b.Page, "block_type": b.Label, "bbox": b.BBox})
			all = append(all, b)
		}
	}
	cites := extract.Cite(doctype.WithoutIDs(data), all)
	strong := t.Strong(cites.Unverified)
	keys := doctype.UnverifiedKeys(data, strong)
	report := t.Run(data).WithUnverified(keys)
	if !slices.Equal(keys, d.Unverified) {
		_ = s.Mongo.SetUnverified(c, job.ID, keys) // lists read the stored copy
	}
	return gin.H{"request_id": job.ID, "status": job.Status, "filename": job.Filename, "page_count": job.Pages, "pages_done": job.PagesDone,
		"error": nil, "expires_at": d.ExpiresAt, "model_credit": s.Cfg.ModelCredit,
		"type": t.Key, "type_name": t.Name, "data": data, "check": report, "to_review": report.ToReview(),
		"citations": cites, "unverified_paths": strong, "boxes": d.Boxes, "pages": sizes, "blocks": blocks, "failed_pages": failedPages(pages)}, true
}

func (s *Server) getRecord(c *gin.Context) {
	job, d, t, ok := s.recordJob(c)
	if !ok {
		return
	}
	if job.Status != "complete" {
		out := gin.H{"request_id": job.ID, "status": job.Status, "filename": job.Filename, "page_count": job.Pages,
			"pages_done": job.PagesDone, "error": nil, "expires_at": d.ExpiresAt, "type": t.Key, "type_name": t.Name}
		if job.Status == "failed" {
			out["error"] = job.Error
		}
		c.JSON(200, out)
		return
	}
	if view, ok := s.recordView(c, job, d, t); ok {
		c.JSON(200, view)
	}
}

func (s *Server) saveRecord(c *gin.Context) {
	job, d, t, ok := s.recordJob(c)
	if !ok {
		return
	}
	if job.Status != "complete" {
		fail(c, 409, "document is still being read")
		return
	}
	var in struct {
		Data json.RawMessage `json:"data"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<20)
	if err := c.ShouldBindJSON(&in); err != nil || len(in.Data) == 0 {
		fail(c, 400, "send {\"data\": {...}}")
		return
	}
	data, err := t.Clean(in.Data, newRowID)
	if err != nil {
		fail(c, 400, err.Error())
		return
	}
	raw, err := json.Marshal(data)
	if err != nil {
		oops(c, err)
		return
	}
	if err := s.Mongo.EditRecord(c, job.AccountID, job.ID, string(raw)); err != nil {
		oops(c, err)
		return
	}
	d.Extraction = string(raw)
	if view, ok := s.recordView(c, job, d, t); ok {
		c.JSON(200, view)
	}
}

func (s *Server) resetRecord(c *gin.Context) {
	job, d, t, ok := s.recordJob(c)
	if !ok {
		return
	}
	if job.Status != "complete" || d.Original == "" {
		fail(c, 409, "document is not ready")
		return
	}
	if err := s.Mongo.EditRecord(c, job.AccountID, job.ID, d.Original); err != nil {
		oops(c, err)
		return
	}
	d.Extraction = d.Original
	if view, ok := s.recordView(c, job, d, t); ok {
		c.JSON(200, view)
	}
}

func (s *Server) listRecords(c *gin.Context) {
	account := c.GetString("account")
	jobs, err := s.SQL.Jobs(c, account, 200)
	if err != nil {
		oops(c, err)
		return
	}
	ids := []string{}
	for _, j := range jobs {
		if j.Kind == "record" {
			ids = append(ids, j.ID)
		}
	}
	docs, err := s.Mongo.Records(c, account, ids)
	if err != nil {
		oops(c, err)
		return
	}
	out := []gin.H{}
	for _, j := range jobs {
		d, ok := docs[j.ID]
		if j.Kind != "record" || !ok || (c.Query("type") != "" && d.Request.DocType != c.Query("type")) {
			continue
		}
		item := gin.H{"request_id": j.ID, "filename": j.Filename, "status": j.Status, "page_count": j.Pages, "pages_done": j.PagesDone,
			"error": j.Error, "created_at": j.CreatedAt, "type": d.Request.DocType}
		if t, found := doctype.Get(d.Request.DocType); found && j.Status == "complete" {
			data := decode(d.Extraction)
			r := t.Run(data).WithUnverified(d.Unverified)
			rows, _ := data[t.Main].([]any)
			item["state"], item["headline"], item["to_review"], item["rows"] = r.State, r.Headline, r.ToReview(), len(rows)
		}
		out = append(out, item)
	}
	c.JSON(200, gin.H{"documents": out})
}

func (s *Server) exportRecord(c *gin.Context) {
	job, d, t, ok := s.recordJob(c)
	if !ok {
		return
	}
	data := decode(d.Extraction)
	layout := t.Layout()
	text := func(v any) string {
		if v == nil {
			return ""
		}
		return fmt.Sprint(v)
	}
	main := layout.Lists[0]
	for _, l := range layout.Lists {
		if l.Key == t.Main {
			main = l
		}
	}
	name := strings.TrimSuffix(job.Filename, filepath.Ext(job.Filename))
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == '"' || r == '\\' || r > 126 {
			return '_'
		}
		return r
	}, name) + "-" + time.Now().Format("20060102")

	var buf bytes.Buffer
	var kind, ext string
	var err error
	switch c.DefaultQuery("format", "csv") {
	case "csv":
		kind, ext = "text/csv; charset=utf-8", "csv"
		buf.WriteString("\ufeff")
		w := csv.NewWriter(&buf)
		head := append(append([]string{}, layout.Details...), main.Columns...)
		_ = w.Write(head)
		rows, _ := data[main.Key].([]any)
		for _, r := range rows {
			row, _ := r.(map[string]any)
			var cells []string
			for _, k := range layout.Details {
				cells = append(cells, cell(text(data[k])))
			}
			for _, k := range main.Columns {
				cells = append(cells, cell(text(row[k])))
			}
			_ = w.Write(cells)
		}
		w.Flush()
		err = w.Error()
	case "xlsx":
		kind, ext = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "xlsx"
		err = recordWorkbook(&buf, t, layout, data)
	default:
		fail(c, 400, "format must be csv or xlsx")
		return
	}
	if err != nil {
		oops(c, err)
		return
	}
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.%s"`, name, ext))
	c.Data(200, kind, buf.Bytes())
}

func title(s string) string {
	s = strings.ReplaceAll(s, "_", " ")
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// recordWorkbook writes the details on one sheet and each list on its own, with real numbers.
func recordWorkbook(buf *bytes.Buffer, t doctype.Type, layout doctype.Layout, data map[string]any) error {
	f := excelize.NewFile()
	defer f.Close()
	value := func(numeric bool, v any) any {
		if v == nil {
			return nil
		}
		if n, ok := v.(json.Number); ok && numeric {
			if x, err := n.Float64(); err == nil {
				return x
			}
		}
		return fmt.Sprint(v)
	}
	set := func(sheet string, row int, vals []any) error {
		return f.SetSheetRow(sheet, fmt.Sprintf("A%d", row), &vals)
	}
	bold, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if err != nil {
		return err
	}
	if err := f.SetSheetName("Sheet1", "Details"); err != nil {
		return err
	}
	if err := set("Details", 1, []any{"Field", "Value"}); err != nil {
		return err
	}
	for i, k := range layout.Details {
		if err := set("Details", i+2, []any{title(k), value(t.IsNumber(k), data[k])}); err != nil {
			return err
		}
	}
	_ = f.SetCellStyle("Details", "A1", "B1", bold)
	_ = f.SetColWidth("Details", "A", "A", 24)
	_ = f.SetColWidth("Details", "B", "B", 50)
	for _, l := range layout.Lists {
		if _, err := f.NewSheet(title(l.Key)); err != nil {
			return err
		}
		head := make([]any, len(l.Columns))
		for i, k := range l.Columns {
			head[i] = title(k)
		}
		if err := set(title(l.Key), 1, head); err != nil {
			return err
		}
		_ = f.SetCellStyle(title(l.Key), "A1", string(rune('A'+len(l.Columns)-1))+"1", bold)
		rows, _ := data[l.Key].([]any)
		for i, r := range rows {
			row, _ := r.(map[string]any)
			vals := make([]any, len(l.Columns))
			for j, k := range l.Columns {
				vals[j] = value(l.Numeric[k], row[k])
			}
			if err := set(title(l.Key), i+2, vals); err != nil {
				return err
			}
		}
		for j := range l.Columns {
			col := string(rune('A' + j))
			_ = f.SetColWidth(title(l.Key), col, col, 22)
		}
	}
	_, err = f.WriteTo(buf)
	return err
}
