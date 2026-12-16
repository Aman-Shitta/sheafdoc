package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"paperlane/internal/doc"
	"paperlane/internal/doctype"
	"paperlane/internal/extract"
	"paperlane/internal/layout"
	"paperlane/internal/safefetch"
	"paperlane/internal/store"
)

var formats = []string{"markdown", "html", "json", "chunks"}

func clean(name string) string {
	name = filepath.Base(strings.ToValidUTF8(name, ""))
	if name == "." || name == "/" {
		return "document"
	}
	for len(name) > 200 {
		_, n := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-n]
	}
	return name
}

func (s *Server) submit(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		account := c.GetString("account")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, s.Cfg.MaxUploadBytes+(1<<20))
		if err := c.Request.ParseMultipartForm(8 << 20); err != nil {
			fail(c, 400, fmt.Sprintf("send multipart/form-data no larger than %d MB", s.Cfg.MaxUploadBytes>>20))
			return
		}
		defer c.Request.MultipartForm.RemoveAll()
		req := store.Request{Formats: []string{}, Webhook: c.PostForm("webhook_url")}
		for _, f := range strings.Split(c.DefaultPostForm("output_format", "markdown"), ",") {
			if f = strings.TrimSpace(f); !slices.Contains(formats, f) {
				fail(c, 400, "output_format must be a comma separated list of markdown, html, json, chunks")
				return
			}
			req.Formats = append(req.Formats, f)
		}
		if req.Webhook != "" && safefetch.Valid(req.Webhook) != nil {
			fail(c, 400, "webhook_url must be an http or https URL")
			return
		}
		if kind == "record" {
			t, ok := doctype.Get(c.PostForm("type"))
			if !ok {
				fail(c, 400, "type must be one of: "+strings.Join(typeKeys(), ", "))
				return
			}
			req.DocType = t.Key
		}
		if id := c.PostForm("kb_id"); id != "" {
			if kind != "convert" {
				fail(c, 400, "kb_id is only accepted by /convert")
				return
			}
			if _, err := s.Mongo.KB(c, account, id); err != nil {
				fail(c, 404, "kb_id not found")
				return
			}
			req.KB = id
		}
		if kind == "extract" {
			raw := c.PostForm("page_schema")
			if id := c.PostForm("schema_id"); raw == "" && id != "" {
				sc, err := s.Mongo.Schema(c, account, id)
				if err != nil {
					fail(c, 404, "schema_id not found")
					return
				}
				raw = sc.Schema
			}
			if raw == "" {
				fail(c, 400, "extract needs page_schema or schema_id")
				return
			}
			if _, err := extract.ParseSchema(raw); err != nil {
				fail(c, 400, err.Error())
				return
			}
			req.Schema = raw
		}

		job := store.Job{ID: uuid.NewString(), AccountID: account, Kind: kind}
		var data []byte
		if checkpoint := c.PostForm("checkpoint_id"); kind == "extract" && checkpoint != "" {
			prev, err := s.SQL.Job(c, account, checkpoint)
			if err != nil || prev.Status != "complete" {
				fail(c, 404, "checkpoint_id must be one of your completed requests")
				return
			}
			if _, err := s.Mongo.Doc(c, account, checkpoint); err != nil {
				fail(c, 404, "checkpoint has expired")
				return
			}
			pages, err := s.Mongo.Pages(c, checkpoint)
			if err != nil {
				oops(c, err)
				return
			}
			for _, p := range pages {
				req.PageList = append(req.PageList, p.Number)
			}
			req.Checkpoint, job.Filename = checkpoint, prev.Filename
		} else {
			if fh, err := c.FormFile("file"); err == nil {
				f, err := fh.Open()
				if err != nil {
					oops(c, err)
					return
				}
				data, err = io.ReadAll(io.LimitReader(f, s.Cfg.MaxUploadBytes+1))
				f.Close()
				if err != nil {
					oops(c, err)
					return
				}
				job.Filename = clean(fh.Filename)
			} else if u := c.PostForm("file_url"); u != "" {
				name, b, err := s.Fetch.Get(c, u, s.Cfg.MaxUploadBytes)
				if err != nil {
					fail(c, 400, "file_url: "+err.Error())
					return
				}
				data, job.Filename = b, clean(name)
			} else {
				fail(c, 400, "send a file or file_url")
				return
			}
			if len(data) == 0 || int64(len(data)) > s.Cfg.MaxUploadBytes {
				fail(c, 400, "file is empty or too large")
				return
			}
			total, err := doc.PageCount(c, data)
			if err != nil {
				fail(c, 400, err.Error())
				return
			}
			maxPages := s.Cfg.MaxPages
			if v := c.PostForm("max_pages"); v != "" {
				n, err := strconv.Atoi(v)
				if err != nil || n < 1 {
					fail(c, 400, "max_pages must be a positive number")
					return
				}
				maxPages = min(maxPages, n)
			}
			if req.PageList, err = doc.SelectPages(c.PostForm("page_range"), total, maxPages); err != nil {
				fail(c, 400, err.Error())
				return
			}
		}
		job.Pages = len(req.PageList)
		if job.Pages == 0 {
			fail(c, 400, "no pages to process")
			return
		}

		ttl := s.Cfg.ResultTTL
		if kind == "statement" || kind == "record" {
			ttl = s.Cfg.StatementTTL
		}
		if req.KB != "" {
			ttl = 100 * 365 * 24 * time.Hour // kept until deleted
		}
		d := store.Doc{ID: job.ID, AccountID: account, Request: req, ExpiresAt: time.Now().Add(ttl)}
		if data != nil {
			id, err := s.Mongo.SaveFile(c, job.Filename, data)
			if err != nil {
				oops(c, err)
				return
			}
			d.FileID = id
		}
		// The document is saved first so a worker never sees a job without it.
		if err := s.Mongo.SaveDoc(c, d); err != nil {
			oops(c, err)
			return
		}
		if err := s.SQL.Enqueue(c, job); err != nil {
			_ = s.Mongo.Delete(c, d)
			oops(c, err)
			return
		}
		s.Jobs.Wake()
		c.JSON(200, gin.H{"success": true, "request_id": job.ID, "page_count": job.Pages,
			"request_check_url": s.Cfg.CheckURL(kind, job.ID)})
	}
}

func (s *Server) result(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		account := c.GetString("account")
		job, err := s.SQL.Job(c, account, c.Param("id"))
		if err == nil && job.Kind != kind {
			err = store.ErrNotFound
		}
		if err != nil {
			oops(c, err)
			return
		}
		out := gin.H{"request_id": job.ID, "status": job.Status, "page_count": job.Pages, "pages_done": job.PagesDone,
			"filename": job.Filename, "success": nil, "error": nil}
		switch job.Status {
		case "failed":
			out["success"], out["error"] = false, job.Error
		case "complete":
			d, err := s.Mongo.Doc(c, account, job.ID)
			if err != nil {
				fail(c, 410, "result has expired")
				return
			}
			pages, err := s.Mongo.Pages(c, job.ID)
			if err != nil {
				oops(c, err)
				return
			}
			out["success"] = true
			s.fill(out, d, pages)
		}
		c.JSON(200, out)
	}
}

func (s *Server) fill(out gin.H, d store.Doc, pages []store.Page) {
	md, html := []string{}, []string{}
	chunks := []layout.Block{}
	tree, sizes := []gin.H{}, []gin.H{}
	joined := []string{}
	for _, p := range pages {
		md = append(md, layout.Markdown(p.Blocks, false))
		html = append(html, layout.HTML(p.Blocks))
		if p.Failed() { // never drop a page from the joined text silently
			joined = append(joined, fmt.Sprintf("[Page %d could not be read]", p.Number+1))
		} else {
			joined = append(joined, md[len(md)-1])
		}
		chunks = append(chunks, p.Blocks...)
		tree = append(tree, gin.H{"page": p.Number, "width": p.Width, "height": p.Height, "blocks": p.Blocks})
		sizes = append(sizes, gin.H{"page": p.Number, "width": p.Width, "height": p.Height})
	}
	want := func(f string) bool { return slices.Contains(d.Request.Formats, f) }
	// The joined text is for people who want one file; the arrays keep pages apart,
	// in the same order as "pages".
	if want("markdown") {
		out["markdown"], out["markdown_pages"] = strings.Join(joined, "\n\n---\n\n"), md
	}
	if want("html") {
		out["html"], out["html_pages"] = strings.Join(html, "\n<hr>\n"), html
	}
	if want("json") {
		out["json"] = gin.H{"pages": tree}
	}
	if want("chunks") {
		out["chunks"] = chunks
	}
	out["pages"] = sizes
	out["failed_pages"] = failedPages(pages)
	out["model_credit"] = s.Cfg.ModelCredit
	out["expires_at"] = d.ExpiresAt
	if d.Extraction != "" {
		out["extraction_schema_json"] = d.Extraction
		var cites json.RawMessage = []byte(d.Citations)
		out["citations"] = cites
	}
}

func (s *Server) requests(c *gin.Context) {
	jobs, err := s.SQL.Jobs(c, c.GetString("account"), 100)
	if err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"requests": jobs})
}

func (s *Server) deleteRequest(c *gin.Context) {
	account := c.GetString("account")
	job, err := s.SQL.Job(c, account, c.Param("id"))
	if err != nil {
		oops(c, err)
		return
	}
	if job.Status == "queued" || job.Status == "processing" {
		fail(c, 409, "request is still running")
		return
	}
	d, err := s.Mongo.Doc(c, account, job.ID)
	if err == nil {
		err = s.Mongo.Delete(c, d)
	}
	if err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true})
}

// pageImage renders a page so the UI can draw block boxes over it.
func (s *Server) pageImage(c *gin.Context) {
	account := c.GetString("account")
	d, err := s.Mongo.Doc(c, account, c.Param("id"))
	if err != nil {
		oops(c, err)
		return
	}
	n, err := strconv.Atoi(c.Param("page"))
	if err != nil || !slices.Contains(d.Request.PageList, n) {
		fail(c, 404, "no such page")
		return
	}
	// Extraction from a checkpoint has no file of its own.
	if d.FileID == "" && d.Request.Checkpoint != "" {
		if d, err = s.Mongo.Doc(c, account, d.Request.Checkpoint); err != nil {
			oops(c, err)
			return
		}
	}
	file, err := s.Mongo.File(c, d.FileID)
	if err != nil {
		oops(c, err)
		return
	}
	s.renders <- struct{}{}
	defer func() { <-s.renders }()
	png, _, _, err := doc.Render(c, file, n, s.Cfg.MaxImageSide)
	if err != nil {
		oops(c, err)
		return
	}
	c.Header("Cache-Control", "private, max-age=3600")
	c.Data(200, "image/png", png)
}

func typeKeys() (out []string) {
	for _, t := range doctype.Types {
		out = append(out, t.Key)
	}
	return
}

// failedPages lists pages that could not be read. "page" is 0-based, as elsewhere.
func failedPages(pages []store.Page) []gin.H {
	out := []gin.H{}
	for _, p := range pages {
		if p.Failed() {
			out = append(out, gin.H{"page": p.Number, "error": p.Error, "tried_tokens": p.Tried})
		}
	}
	return out
}

// retryPage reads one failed page again with a higher output limit.
func (s *Server) retryPage(c *gin.Context) {
	account := c.GetString("account")
	job, err := s.SQL.Job(c, account, c.Param("id"))
	if err != nil {
		oops(c, err)
		return
	}
	if job.Status != "complete" {
		fail(c, 409, "request is not finished")
		return
	}
	if _, err := s.Mongo.Doc(c, account, job.ID); err != nil {
		fail(c, 410, "result has expired")
		return
	}
	pages, err := s.Mongo.Pages(c, job.ID)
	if err != nil {
		oops(c, err)
		return
	}
	n, err := strconv.Atoi(c.Param("page"))
	if err != nil || !slices.ContainsFunc(pages, func(p store.Page) bool { return p.Number == n && p.Failed() }) {
		fail(c, 404, "no failed page with that number")
		return
	}
	if err := s.Mongo.SetRetry(c, job.ID, []int{n}); err != nil {
		oops(c, err)
		return
	}
	if err := s.SQL.Requeue(c, account, job.ID); err != nil {
		oops(c, err)
		return
	}
	s.Jobs.Wake()
	c.JSON(200, gin.H{"success": true, "request_id": job.ID})
}
