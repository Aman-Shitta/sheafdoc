package api

// Batch export: every document of one kind in a single workbook, with what a
// person should look at highlighted.

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/xuri/excelize/v2"

	"paperlane/internal/doctype"
	"paperlane/internal/statement"
	"paperlane/internal/store"
)

// How many recent requests of an account a batch export looks through.
const batchLimit = 1000

const (
	statusOK      = "Looks right"
	statusReview  = "Needs review"
	statusFailed  = "Could not read"
	statusRunning = "Still reading"
)

// batchJobs lists the caller's jobs of one kind, oldest first. ?ids=a,b narrows it.
func (s *Server) batchJobs(c *gin.Context, kind string) ([]store.Job, bool) {
	jobs, err := s.SQL.Jobs(c, c.GetString("account"), batchLimit)
	if err != nil {
		oops(c, err)
		return nil, false
	}
	only := map[string]bool{}
	for _, id := range strings.Split(c.Query("ids"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			only[id] = true
		}
	}
	out := []store.Job{}
	for _, j := range jobs {
		if j.Kind == kind && (len(only) == 0 || only[j.ID]) {
			out = append(out, j)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].CreatedAt.Before(out[b].CreatedAt) })
	return out, true
}

func sendWorkbook(c *gin.Context, name string, buf *bytes.Buffer) {
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.xlsx"`, name, time.Now().Format("20060102")))
	c.Data(200, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", buf.Bytes())
}

func (s *Server) exportRecords(c *gin.Context) {
	t, ok := doctype.Get(c.Query("type"))
	if !ok {
		fail(c, 400, "type must be one of: "+strings.Join(typeKeys(), ", "))
		return
	}
	jobs, ok := s.batchJobs(c, "record")
	if !ok {
		return
	}
	ids := make([]string, len(jobs))
	for i, j := range jobs {
		ids[i] = j.ID
	}
	docs, err := s.Mongo.Records(c, c.GetString("account"), ids)
	if err != nil {
		oops(c, err)
		return
	}
	items := []batchRecord{}
	for _, j := range jobs {
		if d, found := docs[j.ID]; found && d.Request.DocType == t.Key {
			items = append(items, batchRecord{j, d})
		}
	}
	if len(items) == 0 {
		fail(c, 404, "there are no documents to export")
		return
	}
	var buf bytes.Buffer
	if err := recordsWorkbook(&buf, t, items); err != nil {
		oops(c, err)
		return
	}
	sendWorkbook(c, t.Key+"s", &buf)
}

type batchRecord struct {
	job store.Job
	doc store.Doc
}

// sheet appends rows to one worksheet and highlights the ones that need a look.
type sheet struct {
	f         *excelize.File
	name      string
	row, cols int
	flag      int
}

func newSheet(f *excelize.File, name string, flag int, head []any) (*sheet, error) {
	if _, err := f.NewSheet(name); err != nil {
		return nil, err
	}
	s := &sheet{f: f, name: name, cols: len(head), flag: flag}
	if err := s.add(head, false); err != nil {
		return nil, err
	}
	bold, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if err != nil {
		return nil, err
	}
	last, err := excelize.ColumnNumberToName(len(head))
	if err != nil {
		return nil, err
	}
	if err := f.SetCellStyle(name, "A1", last+"1", bold); err != nil {
		return nil, err
	}
	if err := f.SetColWidth(name, "A", last, 22); err != nil {
		return nil, err
	}
	return s, f.SetPanes(name, &excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"})
}

// add writes one row. Strings are stored as text, so no cell can become a formula.
func (s *sheet) add(values []any, flagged bool) error {
	s.row++
	if err := s.f.SetSheetRow(s.name, fmt.Sprintf("A%d", s.row), &values); err != nil {
		return err
	}
	if !flagged {
		return nil
	}
	last, err := excelize.ColumnNumberToName(s.cols)
	if err != nil {
		return err
	}
	return s.f.SetCellStyle(s.name, fmt.Sprintf("A%d", s.row), fmt.Sprintf("%s%d", last, s.row), s.flag)
}

func newBook() (*excelize.File, int, error) {
	f := excelize.NewFile()
	flag, err := f.NewStyle(&excelize.Style{Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"FFF0C2"}}})
	return f, flag, err
}

func notes(issues []doctype.Issue) (text string, warn bool) {
	var parts []string
	for _, i := range issues {
		parts = append(parts, i.Text)
		warn = warn || i.Level == "warn"
	}
	return strings.Join(parts, "; "), warn
}

func recordsWorkbook(buf *bytes.Buffer, t doctype.Type, items []batchRecord) error {
	f, flag, err := newBook()
	if err != nil {
		return err
	}
	defer f.Close()
	lay := t.Layout()
	head := []any{"File", "Status", "What to check"}
	for _, k := range lay.Details {
		head = append(head, title(k))
	}
	docs, err := newSheet(f, "Documents", flag, head)
	if err != nil {
		return err
	}
	lists := make([]*sheet, len(lay.Lists))
	for i, l := range lay.Lists {
		h := []any{"File"}
		for _, k := range l.Columns {
			h = append(h, title(k))
		}
		if lists[i], err = newSheet(f, title(l.Key), flag, append(h, "What to check")); err != nil {
			return err
		}
	}
	value := func(numeric bool, v any) any {
		if v == nil {
			return nil
		}
		if n, ok := v.(interface{ Float64() (float64, error) }); ok && numeric {
			if x, err := n.Float64(); err == nil {
				return x
			}
		}
		return fmt.Sprint(v)
	}
	for _, it := range items {
		switch it.job.Status {
		case "complete":
		case "failed":
			if err := docs.add([]any{it.job.Filename, statusFailed, it.job.Error}, true); err != nil {
				return err
			}
			continue
		default:
			if err := docs.add([]any{it.job.Filename, statusRunning}, true); err != nil {
				return err
			}
			continue
		}
		data := decode(it.doc.Extraction)
		report := t.Run(data).WithUnverified(it.doc.Unverified)
		status := statusOK
		if report.State != "ok" || report.ToReview() > 0 {
			status = statusReview
		}
		check := []string{report.Headline}
		for _, x := range report.Checks {
			if x.Status == "mismatch" {
				check = append(check, x.Name+": "+x.Detail)
			}
		}
		row := []any{it.job.Filename, status, ""}
		for _, k := range lay.Details {
			row = append(row, value(t.IsNumber(k), data[k]))
			if text, warn := notes(report.Issues[k]); warn {
				check = append(check, title(k)+": "+text)
			}
		}
		row[2] = strings.Join(check, "; ")
		if err := docs.add(row, status != statusOK); err != nil {
			return err
		}
		for i, l := range lay.Lists {
			rows, _ := data[l.Key].([]any)
			for _, r := range rows {
				obj, _ := r.(map[string]any)
				id, _ := obj["_id"].(string)
				text, warn := notes(report.Issues[id])
				vals := []any{it.job.Filename}
				for _, k := range l.Columns {
					vals = append(vals, value(l.Numeric[k], obj[k]))
				}
				if err := lists[i].add(append(vals, text), warn); err != nil {
					return err
				}
			}
		}
	}
	if err := f.DeleteSheet("Sheet1"); err != nil {
		return err
	}
	_, err = f.WriteTo(buf)
	return err
}

func (s *Server) exportStatements(c *gin.Context) {
	jobs, ok := s.batchJobs(c, "statement")
	if !ok {
		return
	}
	account := c.GetString("account")
	ids := make([]string, len(jobs))
	for i, j := range jobs {
		ids[i] = j.ID
	}
	found, err := s.Mongo.Statements(c, account, ids)
	if err != nil {
		oops(c, err)
		return
	}
	items := []batchStatement{}
	for _, j := range jobs {
		st, has := found[j.ID]
		if j.Status == "complete" && !has {
			continue // deleted or expired
		}
		if j.Status != "complete" {
			if _, err := s.Mongo.Doc(c, account, j.ID); err != nil {
				continue
			}
		}
		items = append(items, batchStatement{j, st})
	}
	if len(items) == 0 {
		fail(c, 404, "there are no statements to export")
		return
	}
	var buf bytes.Buffer
	if err := statementsWorkbook(&buf, items); err != nil {
		oops(c, err)
		return
	}
	sendWorkbook(c, "statements", &buf)
}

type batchStatement struct {
	job  store.Job
	data statement.Statement
}

func statementsWorkbook(buf *bytes.Buffer, items []batchStatement) error {
	f, flag, err := newBook()
	if err != nil {
		return err
	}
	defer f.Close()
	files, err := newSheet(f, "Statements", flag, []any{"File", "Status", "What to check", "Opening balance", "Closing balance", "Money in", "Money out", "Transactions"})
	if err != nil {
		return err
	}
	rows, err := newSheet(f, "Transactions", flag, []any{"File", "Date", "Description", "Amount", "Balance", "Page", "What to check"})
	if err != nil {
		return err
	}
	number := func(v *int64) any {
		if v == nil {
			return nil
		}
		return float64(*v) / 100
	}
	for _, it := range items {
		switch it.job.Status {
		case "complete":
		case "failed":
			if err := files.add([]any{it.job.Filename, statusFailed, it.job.Error}, true); err != nil {
				return err
			}
			continue
		default:
			if err := files.add([]any{it.job.Filename, statusRunning}, true); err != nil {
				return err
			}
			continue
		}
		r := statement.Check(it.data)
		status, check := statusOK, "Balances match"
		switch {
		case r.State == "mismatch":
			status, check = statusReview, "Transactions do not add up to the closing balance"
			if r.Difference != nil {
				check += ", off by " + statement.Format(*r.Difference)
			}
		case r.State != "balanced":
			status, check = statusReview, "Could not be checked against printed balances"
		case len(r.Issues) > 0:
			status, check = statusReview, fmt.Sprintf("Balances match, %d rows to check", len(r.Issues))
		}
		in, out := r.MoneyIn, r.MoneyOut
		if err := files.add([]any{it.job.Filename, status, check, number(it.data.Opening), number(it.data.Closing), number(&in), number(&out), len(it.data.Rows)}, status != statusOK); err != nil {
			return err
		}
		for _, x := range it.data.Rows {
			var page any
			if x.Block != "" {
				page = x.Page + 1
			}
			note := strings.Join(r.Issues[x.ID], "; ")
			if err := rows.add([]any{it.job.Filename, x.Date, x.Description, number(x.Amount), number(x.Balance), page, note}, note != ""); err != nil {
				return err
			}
		}
	}
	if err := f.DeleteSheet("Sheet1"); err != nil {
		return err
	}
	_, err = f.WriteTo(buf)
	return err
}
