// Package jobs runs queued conversions and extractions.
package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	png2 "image/png"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"paperlane/internal/config"
	"paperlane/internal/doc"
	"paperlane/internal/doctype"
	"paperlane/internal/engine"
	"paperlane/internal/extract"
	"paperlane/internal/layout"
	"paperlane/internal/safefetch"
	"paperlane/internal/statement"
	"paperlane/internal/store"
)

const (
	// Renewed every 30s while a job runs, so this is only how long a crash is waited out.
	lease       = 2 * time.Minute
	maxAttempts = 3
	// Roughly what fits beside the reply in a 32k token context.
	maxExtractChars = 60_000
)

type Runner struct {
	Cfg       config.Config
	SQL       *store.SQL
	Mongo     *store.Mongo
	Engine    *engine.Engine // reads pages
	Extractor *engine.Engine // fills schemas
	Fetch     *safefetch.Client
	wake      chan struct{}
	slots     chan struct{} // limits pages in flight across all jobs
}

func New(cfg config.Config, s *store.SQL, m *store.Mongo, e, x *engine.Engine, f *safefetch.Client) *Runner {
	return &Runner{Cfg: cfg, SQL: s, Mongo: m, Engine: e, Extractor: x, Fetch: f,
		wake: make(chan struct{}, 1), slots: make(chan struct{}, cfg.PageConcurrency)}
}

// Wake tells an idle worker there is new work.
func (r *Runner) Wake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Run blocks until ctx ends and every worker has stopped.
func (r *Runner) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for i := 0; i < r.Cfg.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				job, err := r.SQL.Claim(ctx, lease)
				if err != nil {
					if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
						slog.Error("claim job", "err", err)
					}
					select {
					case <-ctx.Done():
					case <-r.wake:
					case <-time.After(2 * time.Second):
					}
					continue
				}
				r.handle(ctx, job)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		r.janitor(ctx)
	}()
	wg.Wait()
}

func (r *Runner) janitor(ctx context.Context) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		docs, err := r.Mongo.Expired(ctx)
		for _, d := range docs {
			if err := r.Mongo.Delete(ctx, d); err != nil {
				slog.Error("delete expired", "job", d.ID, "err", err)
			}
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("list expired", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (r *Runner) handle(ctx context.Context, job store.Job) {
	start := time.Now()
	var tokens, billed int
	var err error
	if job.Attempts > maxAttempts {
		err = errors.New("gave up after repeated failures")
	} else {
		tokens, billed, err = r.process(ctx, job)
	}
	if ctx.Err() != nil {
		// Shutting down: hand the job straight back so the next start resumes it.
		bg, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := r.SQL.Release(bg, job.ID); e != nil {
			slog.Error("release job", "job", job.ID, "err", e)
		}
		return
	}
	d, derr := r.Mongo.Doc(ctx, job.AccountID, job.ID)
	status := "complete"
	if err != nil {
		status = "failed"
		slog.Error("job failed", "job", job.ID, "err", err)
		if e := r.SQL.Fail(ctx, job.ID, err.Error()); e != nil {
			slog.Error("mark failed", "job", job.ID, "err", e)
		}
	} else if e := r.SQL.Complete(ctx, job, billed, tokens); e != nil {
		slog.Error("mark complete", "job", job.ID, "err", e)
		return
	} else {
		slog.Info("job complete", "job", job.ID, "kind", job.Kind, "pages", job.Pages, "tokens", tokens, "seconds", int(time.Since(start).Seconds()))
	}
	if derr == nil && d.Request.Webhook != "" {
		body, _ := json.Marshal(map[string]string{"request_id": job.ID, "status": status,
			"request_check_url": r.Cfg.CheckURL(job.Kind, job.ID)})
		go func() {
			wctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := r.Fetch.PostJSON(wctx, d.Request.Webhook, body); err != nil {
				slog.Warn("webhook failed", "job", job.ID, "err", err)
			}
		}()
	}
}

// process returns the tokens used and the number of pages to bill.
func (r *Runner) process(ctx context.Context, job store.Job) (int, int, error) {
	d, err := r.Mongo.Doc(ctx, job.AccountID, job.ID)
	if err != nil {
		return 0, 0, errors.New("job data is missing")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var done, tokens, read atomic.Int64
	go func() { // heartbeat keeps the lease while pages are slow
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
				_ = r.SQL.Progress(ctx, job.ID, int(done.Load()), lease)
			}
		}
	}()

	retry := len(d.Request.Retry) > 0
	var pages []store.Page
	if d.Request.Checkpoint != "" && !retry {
		if pages, err = r.Mongo.Pages(ctx, d.Request.Checkpoint); err != nil || len(pages) == 0 {
			return 0, 0, errors.New("checkpoint is no longer available")
		}
		for _, p := range pages {
			p.JobID = job.ID
			if err := r.Mongo.SavePage(ctx, p); err != nil {
				return 0, 0, err
			}
		}
		read.Store(int64(len(okPages(pages))))
	} else {
		fileID := d.FileID
		if fileID == "" { // an extraction from a checkpoint reads the original upload
			src, err := r.Mongo.Doc(ctx, job.AccountID, d.Request.Checkpoint)
			if err != nil {
				return 0, 0, errors.New("uploaded file is missing")
			}
			fileID = src.FileID
		}
		file, err := r.Mongo.File(ctx, fileID)
		if err != nil {
			return 0, 0, errors.New("uploaded file is missing")
		}
		list := d.Request.PageList
		if retry {
			list = d.Request.Retry
		}
		// Pages saved by an interrupted run are not read again.
		saved := map[int]store.Page{}
		stored, err := r.Mongo.Pages(ctx, job.ID)
		if err != nil {
			return 0, 0, err
		}
		for _, p := range stored {
			saved[p.Number] = p
		}
		kept := 0
		for _, n := range list {
			if p, ok := saved[n]; ok && settled(p, retry) {
				kept++
			}
		}
		if kept > 0 {
			slog.Info("job resumed", "job", job.ID, "pages_kept", kept, "pages", len(list))
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		var first error // only storage trouble stops the job; a bad page does not
		for _, n := range list {
			if p, ok := saved[n]; ok && settled(p, retry) {
				if !p.Failed() {
					read.Add(1)
				}
				_ = r.SQL.Progress(ctx, job.ID, int(done.Add(1)), lease)
				continue
			}
			select {
			case r.slots <- struct{}{}:
			case <-ctx.Done():
			}
			if ctx.Err() != nil {
				break
			}
			limits := []int{r.Cfg.MaxTokens}
			if retry {
				limits = retryLimits(max(saved[n].Tried, r.Cfg.MaxTokens), r.Cfg.CtxPerSlot-imageTokens)
			}
			wg.Add(1)
			go func(n int, limits []int) {
				defer wg.Done()
				defer func() { <-r.slots }()
				used, ok, err := r.page(ctx, job.ID, file, n, limits)
				if err != nil {
					mu.Lock()
					if first == nil {
						first = fmt.Errorf("page %d: %w", n+1, err)
					}
					mu.Unlock()
					cancel()
					return
				}
				if ok {
					read.Add(1)
				}
				tokens.Add(int64(used))
				_ = r.SQL.Progress(ctx, job.ID, int(done.Add(1)), lease)
			}(n, limits)
		}
		wg.Wait()
		if first != nil {
			return 0, 0, first
		}
		if ctx.Err() != nil {
			return 0, 0, ctx.Err()
		}
		if pages, err = r.Mongo.Pages(ctx, job.ID); err != nil {
			return 0, 0, err
		}
	}

	good := okPages(pages)
	if len(good) == 0 && len(pages) > 0 {
		return 0, 0, fmt.Errorf("page %d: %s", pages[0].Number+1, pages[0].Error)
	}
	// After a retry the other pages are still good, so a failure here keeps the old result.
	used, err := r.finish(ctx, job, d, good)
	if err != nil && !retry {
		return 0, 0, err
	}
	if err != nil {
		slog.Warn("could not rebuild the result after a retry", "job", job.ID, "err", err)
	}
	if retry {
		if err := r.Mongo.SetRetry(ctx, job.ID, nil); err != nil {
			return 0, 0, err
		}
	}
	return int(tokens.Load()) + used, int(read.Load()), nil
}

// settled reports that a saved page needs no more reading. A page that failed
// only because the server did (no output limit recorded) is worth another try.
func settled(p store.Page, retry bool) bool {
	return !p.Failed() || !retry && p.Tried > 0
}

func okPages(pages []store.Page) []store.Page {
	out := []store.Page{}
	for _, p := range pages {
		if !p.Failed() {
			out = append(out, p)
		}
	}
	return out
}

// finish turns the pages that were read into what the job asked for.
func (r *Runner) finish(ctx context.Context, job store.Job, d store.Doc, pages []store.Page) (int, error) {
	switch job.Kind {
	case "statement":
		blocks := []layout.Block{}
		for _, p := range pages {
			blocks = append(blocks, p.Blocks...)
		}
		st := statement.Parse(blocks)
		if err := r.Mongo.SaveStatement(ctx, job.AccountID, job.ID, st); err != nil {
			return 0, err
		}
		// Row positions are a convenience for the review screen; the statement stands without them.
		if err := r.locate(ctx, job.ID, d.FileID, st, blocks); err != nil {
			slog.Warn("could not place rows on the page", "job", job.ID, "err", err)
		}
	case "record":
		t, ok := doctype.Get(d.Request.DocType)
		if !ok {
			return 0, errors.New("unknown document type")
		}
		used, err := r.extract(ctx, job.ID, t.Schema, pages)
		if err != nil {
			return 0, err
		}
		return used, r.finishRecord(ctx, t, job, d.FileID, pages)
	case "extract":
		return r.extract(ctx, job.ID, d.Request.Schema, pages)
	}
	return 0, nil
}

// Room left in the context for the page image and prompt.
const imageTokens = 5000

// retryLimits doubles the output limit from the last attempt up to what fits.
func retryLimits(tried, most int) []int {
	var out []int
	for tried < most {
		tried = min(tried*2, most)
		out = append(out, tried)
	}
	if len(out) == 0 {
		out = []int{most}
	}
	return out
}

// page reads one page, trying each limit in turn while the output does not fit.
// A page that cannot be read is saved as failed; only storage errors are returned.
func (r *Runner) page(ctx context.Context, jobID string, file []byte, n int, limits []int) (tokens int, ok bool, err error) {
	failed := store.Page{JobID: jobID, Number: n, Status: "failed", Blocks: []layout.Block{}}
	png, w, h, err := doc.Render(ctx, file, n, r.Cfg.MaxImageSide)
	if err != nil {
		if ctx.Err() != nil {
			return 0, false, ctx.Err()
		}
		slog.Warn("page could not be rendered", "job", jobID, "page", n+1, "err", err)
		failed.Error = "the page could not be rendered"
		return 0, false, r.Mongo.SavePage(ctx, failed)
	}
	failed.Width, failed.Height = w, h
	for _, limit := range limits {
		reply, err := r.Engine.OCR(ctx, png, limit)
		if err != nil && ctx.Err() == nil {
			time.Sleep(2 * time.Second)
			reply, err = r.Engine.OCR(ctx, png, limit)
		}
		if ctx.Err() != nil {
			return tokens, false, ctx.Err()
		}
		if err != nil {
			slog.Warn("page could not be read", "job", jobID, "page", n+1, "err", err)
			failed.Error = "the model server failed on this page"
			break
		}
		tokens += reply.Tokens
		failed.Tried = limit
		if reply.Looped {
			// More room would only repeat more.
			failed.Error = "the model kept repeating itself"
			break
		}
		if !reply.Truncated {
			return tokens, true, r.Mongo.SavePage(ctx, store.Page{JobID: jobID, Number: n, Width: w, Height: h, Raw: reply.Text,
				Blocks: layout.Parse(r.Engine.Kind, reply.Text, n, w, h)})
		}
		failed.Error = fmt.Sprintf("output is longer than %d tokens", limit)
	}
	slog.Warn("page failed", "job", jobID, "page", n+1, "reason", failed.Error)
	return tokens, false, r.Mongo.SavePage(ctx, failed)
}

// locate measures where each transaction sits on its page.
func (r *Runner) locate(ctx context.Context, jobID, fileID string, st statement.Statement, blocks []layout.Block) error {
	file, err := r.Mongo.File(ctx, fileID)
	if err != nil {
		return err
	}
	pages := map[int]*image.Gray{}
	for _, row := range st.Rows {
		for _, b := range blocks {
			if b.ID != row.Block || pages[b.Page] != nil {
				continue
			}
			png, _, _, err := doc.Render(ctx, file, b.Page, r.Cfg.MaxImageSide)
			if err != nil {
				return err
			}
			img, err := png2.Decode(bytes.NewReader(png))
			if err != nil {
				return err
			}
			gray := image.NewGray(img.Bounds())
			draw.Draw(gray, gray.Bounds(), img, img.Bounds().Min, draw.Src)
			pages[b.Page] = gray
		}
	}
	return r.Mongo.SetBoxes(ctx, jobID, statement.Locate(st, blocks, pages))
}

// finishRecord gives every row an id and measures where each sits on its page.
func (r *Runner) finishRecord(ctx context.Context, t doctype.Type, job store.Job, fileID string, pages []store.Page) error {
	d, err := r.Mongo.Doc(ctx, job.AccountID, job.ID)
	if err != nil {
		return err
	}
	data, err := t.Clean([]byte(d.Extraction), func() string { return uuid.NewString()[:8] })
	if err != nil {
		return fmt.Errorf("the model's reply did not fit the %s fields: %w", t.Name, err)
	}
	out, err := json.Marshal(data)
	if err != nil {
		return err
	}
	blocks := []layout.Block{}
	for _, p := range pages {
		blocks = append(blocks, p.Blocks...)
	}
	// Row positions are a convenience; the record stands without them.
	boxes, err := r.placeRows(ctx, fileID, data, blocks)
	if err != nil {
		slog.Warn("could not place rows on the page", "job", job.ID, "err", err)
	}
	cites := extract.Cite(doctype.WithoutIDs(data), blocks)
	return r.Mongo.SetRecord(ctx, job.ID, string(out), boxes, doctype.UnverifiedKeys(data, t.Strong(cites.Unverified)))
}

func (r *Runner) placeRows(ctx context.Context, fileID string, data map[string]any, blocks []layout.Block) (map[string]statement.Box, error) {
	file, err := r.Mongo.File(ctx, fileID)
	if err != nil {
		return nil, err
	}
	pages := map[int]*image.Gray{}
	for _, b := range blocks {
		if pages[b.Page] != nil || !strings.Contains(b.HTML, "<table") || len(pages) >= 20 {
			continue
		}
		png, _, _, err := doc.Render(ctx, file, b.Page, r.Cfg.MaxImageSide)
		if err != nil {
			return nil, err
		}
		img, err := png2.Decode(bytes.NewReader(png))
		if err != nil {
			return nil, err
		}
		gray := image.NewGray(img.Bounds())
		draw.Draw(gray, gray.Bounds(), img, img.Bounds().Min, draw.Src)
		pages[b.Page] = gray
	}
	keys, values := doctype.Rows(data)
	rows := make([]statement.RowValues, len(keys))
	for i := range keys {
		rows[i] = statement.RowValues{Key: keys[i], Values: values[i]}
	}
	return statement.LocateValues(blocks, pages, rows), nil
}

func (r *Runner) extract(ctx context.Context, jobID, rawSchema string, pages []store.Page) (int, error) {
	schema, err := extract.ParseSchema(rawSchema)
	if err != nil {
		return 0, err
	}
	var text strings.Builder
	blocks := []layout.Block{}
	for _, p := range pages {
		fmt.Fprintf(&text, "\n\n--- page %d ---\n\n%s", p.Number, layout.Markdown(p.Blocks, true))
		blocks = append(blocks, p.Blocks...)
	}
	if text.Len() > maxExtractChars {
		return 0, fmt.Errorf("document text is too long to extract in one pass (%d characters, limit %d): use page_range", text.Len(), maxExtractChars)
	}
	// The user's own text keeps their field order; a schema that needed a type added is sent as parsed.
	raw := json.RawMessage(rawSchema)
	if m := map[string]any{}; json.Unmarshal(raw, &m) != nil || m["type"] == nil {
		raw, _ = json.Marshal(schema)
	}
	reply, err := r.Extractor.Extract(ctx, text.String(), raw)
	if err != nil {
		return 0, err
	}
	if reply.Truncated {
		return 0, errors.New("extraction output exceeded MAX_TOKENS")
	}
	value, err := extract.Validate(schema, reply.Text)
	if err != nil {
		return 0, err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return 0, err
	}
	cites, err := json.Marshal(extract.Cite(value, blocks))
	if err != nil {
		return 0, err
	}
	return reply.Tokens, r.Mongo.SetExtraction(ctx, jobID, string(data), string(cites))
}
