package api

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/xuri/excelize/v2"

	"paperlane/internal/layout"
	"paperlane/internal/statement"
	"paperlane/internal/store"
)

const maxRows = 5000

// Amounts travel as decimal strings ("-12.40", "" = none) to avoid float rounding.
type rowJSON struct {
	ID          string   `json:"id"`
	Page        int      `json:"page"`
	Block       string   `json:"block_id"`
	Date        string   `json:"date"`
	Description string   `json:"description"`
	Amount      string   `json:"amount"`
	Balance     string   `json:"balance"`
	Unread      string   `json:"unread,omitempty"`
	Guessed     bool     `json:"guessed"`
	Edited      bool     `json:"edited"`
	Issues      []string `json:"issues,omitempty"`
	// Where the row is on its page, in page pixels.
	BBox      []int `json:"bbox,omitempty"`
	BBoxExact bool  `json:"bbox_exact"`
}

type statementJSON struct {
	Opening string    `json:"opening_balance"`
	Closing string    `json:"closing_balance"`
	Rows    []rowJSON `json:"transactions"`
}

func money(v *int64) string {
	if v == nil {
		return ""
	}
	return statement.Format(*v)
}

func parseMoney(s string) (*int64, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	m, ok := statement.ParseMoney(s)
	if !ok {
		return nil, fmt.Errorf("%q is not an amount", s)
	}
	return &m.Cents, nil
}

func encode(st statement.Statement, boxes map[string]statement.Box) gin.H {
	r := statement.Check(st)
	rows := make([]rowJSON, len(st.Rows))
	for i, x := range st.Rows {
		rows[i] = rowJSON{ID: x.ID, Page: x.Page, Block: x.Block, Date: x.Date, Description: x.Description, Amount: money(x.Amount),
			Balance: money(x.Balance), Unread: x.Unread, Guessed: x.Guessed, Edited: x.Edited, Issues: r.Issues[x.ID]}
		if b, ok := boxes[x.ID]; ok {
			rows[i].BBox, rows[i].BBoxExact = b.BBox[:], b.Exact
		}
	}
	return gin.H{"opening_balance": money(st.Opening), "closing_balance": money(st.Closing), "transactions": rows,
		"check": gin.H{"state": r.State, "money_in": statement.Format(r.MoneyIn), "money_out": statement.Format(r.MoneyOut),
			"computed_closing": money(r.Computed), "difference": money(r.Difference), "rows_to_review": len(r.Issues)}}
}

// statementJob resolves a finished statement of the caller's account.
func (s *Server) statementJob(c *gin.Context) (store.Job, store.Doc, bool) {
	account := c.GetString("account")
	job, err := s.SQL.Job(c, account, c.Param("id"))
	if err == nil && job.Kind != "statement" {
		err = store.ErrNotFound
	}
	if err != nil {
		oops(c, err)
		return job, store.Doc{}, false
	}
	d, err := s.Mongo.Doc(c, account, job.ID)
	if err != nil {
		fail(c, 410, "this statement was deleted or has expired")
		return job, d, false
	}
	return job, d, true
}

func (s *Server) getStatement(c *gin.Context) {
	job, d, ok := s.statementJob(c)
	if !ok {
		return
	}
	out := gin.H{"request_id": job.ID, "status": job.Status, "filename": job.Filename, "page_count": job.Pages,
		"pages_done": job.PagesDone, "error": nil, "expires_at": d.ExpiresAt, "model_credit": s.Cfg.ModelCredit}
	if job.Status == "failed" {
		out["error"] = job.Error
	}
	if job.Status == "complete" {
		st, err := s.Mongo.Statement(c, job.AccountID, job.ID)
		if err != nil {
			oops(c, err)
			return
		}
		pages, err := s.Mongo.Pages(c, job.ID)
		if err != nil {
			oops(c, err)
			return
		}
		sizes, blocks := []gin.H{}, []gin.H{}
		for _, p := range pages {
			sizes = append(sizes, gin.H{"page": p.Number, "width": p.Width, "height": p.Height})
			for _, b := range p.Blocks {
				blocks = append(blocks, gin.H{"id": b.ID, "page": b.Page, "block_type": b.Label, "bbox": b.BBox})
			}
		}
		out["pages"], out["blocks"] = sizes, blocks
		out["failed_pages"] = failedPages(pages)
		for k, v := range encode(st.Data, st.Boxes) {
			out[k] = v
		}
	}
	c.JSON(200, out)
}

func (s *Server) listStatements(c *gin.Context) {
	account := c.GetString("account")
	jobs, err := s.SQL.Jobs(c, account, 200)
	if err != nil {
		oops(c, err)
		return
	}
	ids := []string{}
	for _, j := range jobs {
		if j.Kind == "statement" {
			ids = append(ids, j.ID)
		}
	}
	found, err := s.Mongo.Statements(c, account, ids)
	if err != nil {
		oops(c, err)
		return
	}
	out := []gin.H{}
	for _, j := range jobs {
		if j.Kind != "statement" {
			continue
		}
		item := gin.H{"request_id": j.ID, "filename": j.Filename, "status": j.Status, "page_count": j.Pages,
			"pages_done": j.PagesDone, "error": j.Error, "created_at": j.CreatedAt}
		if j.Status == "complete" {
			st, ok := found[j.ID]
			if !ok {
				continue // deleted or expired
			}
			r := statement.Check(st)
			item["check"], item["transactions"], item["rows_to_review"] = r.State, len(st.Rows), len(r.Issues)
		}
		out = append(out, item)
	}
	c.JSON(200, gin.H{"statements": out})
}

// saveStatement stores the user's corrections and returns the new check.
func (s *Server) saveStatement(c *gin.Context) {
	job, _, ok := s.statementJob(c)
	if !ok {
		return
	}
	if job.Status != "complete" {
		fail(c, 409, "statement is still being read")
		return
	}
	var in statementJSON
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<20)
	if err := c.ShouldBindJSON(&in); err != nil || in.Rows == nil || len(in.Rows) > maxRows {
		fail(c, 400, fmt.Sprintf("send opening_balance, closing_balance and up to %d transactions", maxRows))
		return
	}
	old, err := s.Mongo.Statement(c, job.AccountID, job.ID)
	if err != nil {
		oops(c, err)
		return
	}
	before := map[string]statement.Row{}
	for _, r := range old.Data.Rows {
		before[r.ID] = r
	}
	st := statement.Statement{Rows: []statement.Row{}}
	var errA, errB error
	st.Opening, errA = parseMoney(in.Opening)
	st.Closing, errB = parseMoney(in.Closing)
	if errA != nil || errB != nil {
		fail(c, 400, "opening and closing balance must be amounts")
		return
	}
	seen := map[string]bool{}
	for i, x := range in.Rows {
		if x.ID == "" || len(x.ID) > 64 || seen[x.ID] || len(x.Date) > 40 || len(x.Description) > 2000 || len(x.Unread) > 200 {
			fail(c, 400, fmt.Sprintf("transaction %d needs a unique id and reasonably short text", i+1))
			return
		}
		seen[x.ID] = true
		amount, errA := parseMoney(x.Amount)
		bal, errB := parseMoney(x.Balance)
		if errA != nil || errB != nil {
			fail(c, 400, fmt.Sprintf("transaction %d has an invalid amount", i+1))
			return
		}
		prev, existed := before[x.ID]
		// Where a row came from is not the client's to change.
		r := statement.Row{ID: x.ID, Page: prev.Page, Block: prev.Block, Date: x.Date, Description: x.Description, Amount: amount, Balance: bal,
			Guessed: prev.Guessed, Edited: prev.Edited}
		if amount == nil {
			r.Unread = prev.Unread
		}
		moved := money(prev.Amount) != money(amount)
		if !existed || moved || prev.Date != x.Date || prev.Description != x.Description || money(prev.Balance) != money(bal) {
			r.Edited = true
		}
		// A person changing or confirming the amount settles its direction.
		if moved || !x.Guessed {
			r.Guessed = false
		}
		st.Rows = append(st.Rows, r)
	}
	if err := s.Mongo.SaveStatement(c, job.AccountID, job.ID, st); err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, encode(st, old.Boxes))
}

// resetStatement discards corrections and reads the stored pages again.
func (s *Server) resetStatement(c *gin.Context) {
	job, _, ok := s.statementJob(c)
	if !ok {
		return
	}
	pages, err := s.Mongo.Pages(c, job.ID)
	if err != nil {
		oops(c, err)
		return
	}
	if job.Status != "complete" || len(pages) == 0 {
		fail(c, 409, "statement is not ready")
		return
	}
	blocks := []layout.Block{}
	for _, p := range pages {
		blocks = append(blocks, p.Blocks...)
	}
	st := statement.Parse(blocks)
	if err := s.Mongo.SaveStatement(c, job.AccountID, job.ID, st); err != nil {
		oops(c, err)
		return
	}
	// The same pages give the same row ids, so the stored boxes still fit.
	prev, err := s.Mongo.Statement(c, job.AccountID, job.ID)
	if err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, encode(st, prev.Boxes))
}

// cell stops spreadsheet programs from running text as a formula.
func cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

var exportHeader = []string{"Date", "Description", "Amount", "Balance", "Page", "Review note"}

func (s *Server) exportStatement(c *gin.Context) {
	job, _, ok := s.statementJob(c)
	if !ok {
		return
	}
	st, err := s.Mongo.Statement(c, job.AccountID, job.ID)
	if err != nil {
		oops(c, err)
		return
	}
	issues := statement.Check(st.Data).Issues
	note := func(r statement.Row) (page string, text string) {
		if r.Block != "" {
			page = fmt.Sprint(r.Page + 1)
		}
		return page, strings.Join(issues[r.ID], "; ")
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
	switch c.DefaultQuery("format", "csv") {
	case "csv":
		kind, ext = "text/csv; charset=utf-8", "csv"
		buf.WriteString("\ufeff") // so Excel reads UTF-8
		w := csv.NewWriter(&buf)
		_ = w.Write(exportHeader)
		for _, r := range st.Data.Rows {
			page, text := note(r)
			_ = w.Write([]string{cell(r.Date), cell(r.Description), money(r.Amount), money(r.Balance), page, text})
		}
		w.Flush()
		err = w.Error()
	case "xlsx":
		kind, ext = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "xlsx"
		err = workbook(&buf, st.Data, note)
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

// workbook writes real numbers so totals work in the spreadsheet.
func workbook(buf *bytes.Buffer, st statement.Statement, note func(statement.Row) (string, string)) error {
	f := excelize.NewFile()
	defer f.Close()
	const sheet = "Transactions"
	if err := f.SetSheetName("Sheet1", sheet); err != nil {
		return err
	}
	number := func(v *int64) any {
		if v == nil {
			return nil
		}
		return float64(*v) / 100
	}
	set := func(row int, values []any) error {
		return f.SetSheetRow(sheet, fmt.Sprintf("A%d", row), &values)
	}
	head := make([]any, len(exportHeader))
	for i, h := range exportHeader {
		head[i] = h
	}
	if err := set(1, head); err != nil {
		return err
	}
	// SetSheetRow stores strings as text, so no cell can become a formula.
	for i, r := range st.Rows {
		page, text := note(r)
		if err := set(i+2, []any{r.Date, r.Description, number(r.Amount), number(r.Balance), page, text}); err != nil {
			return err
		}
	}
	style, err := f.NewStyle(&excelize.Style{NumFmt: 4}) // #,##0.00
	if err != nil {
		return err
	}
	bold, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if err != nil {
		return err
	}
	if err := f.SetColStyle(sheet, "C:D", style); err != nil {
		return err
	}
	if err := f.SetCellStyle(sheet, "A1", "F1", bold); err != nil {
		return err
	}
	for col, width := range map[string]float64{"A": 14, "B": 70, "C": 16, "D": 16, "E": 6, "F": 40} {
		if err := f.SetColWidth(sheet, col, col, width); err != nil {
			return err
		}
	}
	_, err = f.WriteTo(buf)
	return err
}
