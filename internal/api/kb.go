package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"paperlane/internal/chunk"
	"paperlane/internal/layout"
	"paperlane/internal/store"
)

func (s *Server) createKB(c *gin.Context) {
	var in struct {
		Name string `json:"name"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
	if err := c.ShouldBindJSON(&in); err != nil || strings.TrimSpace(in.Name) == "" || len(in.Name) > 200 {
		fail(c, 400, "send {\"name\": \"...\"} with a name of up to 200 characters")
		return
	}
	kb := store.KB{ID: uuid.NewString(), AccountID: c.GetString("account"), Name: strings.TrimSpace(in.Name), CreatedAt: time.Now().UTC()}
	if err := s.Mongo.SaveKB(c, kb); err != nil {
		oops(c, err)
		return
	}
	c.JSON(201, kb)
}

func (s *Server) listKBs(c *gin.Context) {
	kbs, err := s.Mongo.KBs(c, c.GetString("account"))
	if err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"knowledge_bases": kbs})
}

func (s *Server) getKB(c *gin.Context) {
	account := c.GetString("account")
	kb, err := s.Mongo.KB(c, account, c.Param("id"))
	if err != nil {
		oops(c, err)
		return
	}
	docs, err := s.Mongo.KBDocs(c, account, kb.ID)
	if err != nil {
		oops(c, err)
		return
	}
	jobs := []store.Job{}
	for _, d := range docs {
		j, err := s.SQL.Job(c, account, d.ID)
		if err != nil {
			oops(c, err)
			return
		}
		jobs = append(jobs, j)
	}
	sort.Slice(jobs, func(a, b int) bool { return jobs[a].CreatedAt.After(jobs[b].CreatedAt) })
	c.JSON(200, gin.H{"kb_id": kb.ID, "name": kb.Name, "created_at": kb.CreatedAt, "documents": jobs})
}

// deleteKB removes the knowledge base and everything kept in it.
func (s *Server) deleteKB(c *gin.Context) {
	account := c.GetString("account")
	kb, err := s.Mongo.KB(c, account, c.Param("id"))
	if err != nil {
		oops(c, err)
		return
	}
	docs, err := s.Mongo.KBDocs(c, account, kb.ID)
	if err != nil {
		oops(c, err)
		return
	}
	for _, d := range docs {
		j, err := s.SQL.Job(c, account, d.ID)
		if err != nil {
			oops(c, err)
			return
		}
		if j.Status == "queued" || j.Status == "processing" {
			fail(c, 409, "a document in this knowledge base is still being read")
			return
		}
	}
	for _, d := range docs {
		if err := s.Mongo.Delete(c, d); err != nil {
			oops(c, err)
			return
		}
	}
	if err := s.Mongo.DeleteKB(c, account, kb.ID); err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true})
}

type kbChunk struct {
	DocumentID string `json:"document_id"`
	Document   string `json:"document"`
	chunk.Chunk
}

// kbChunks splits the finished documents of a knowledge base into chunks. They are
// built from the stored pages on each call, so there is nothing to keep in sync.
func (s *Server) kbChunks(c *gin.Context) {
	account := c.GetString("account")
	kb, err := s.Mongo.KB(c, account, c.Param("id"))
	if err != nil {
		oops(c, err)
		return
	}
	maxChars := 1500
	if v := c.Query("max_chars"); v != "" {
		if maxChars, err = strconv.Atoi(v); err != nil || maxChars < 200 || maxChars > 20000 {
			fail(c, 400, "max_chars must be a number from 200 to 20000")
			return
		}
	}
	format := c.DefaultQuery("format", "json")
	if format != "json" && format != "jsonl" {
		fail(c, 400, "format must be json or jsonl")
		return
	}
	docs, err := s.Mongo.KBDocs(c, account, kb.ID)
	if err != nil {
		oops(c, err)
		return
	}
	only := c.Query("document_id")
	if only != "" {
		docs = slices.DeleteFunc(docs, func(d store.Doc) bool { return d.ID != only })
		if len(docs) == 0 {
			fail(c, 404, "document_id is not in this knowledge base")
			return
		}
	}
	jobs := map[string]store.Job{}
	for _, d := range docs {
		if jobs[d.ID], err = s.SQL.Job(c, account, d.ID); err != nil {
			oops(c, err)
			return
		}
	}
	sort.Slice(docs, func(a, b int) bool { return jobs[docs[a].ID].CreatedAt.Before(jobs[docs[b].ID].CreatedAt) })
	out, sizes := []kbChunk{}, []gin.H{}
	for _, d := range docs {
		if jobs[d.ID].Status != "complete" {
			continue
		}
		pages, err := s.Mongo.Pages(c, d.ID)
		if err != nil {
			oops(c, err)
			return
		}
		blocks := []layout.Block{}
		for _, p := range pages {
			blocks = append(blocks, p.Blocks...)
			if only != "" {
				sizes = append(sizes, gin.H{"page": p.Number, "width": p.Width, "height": p.Height})
			}
		}
		for _, ch := range chunk.Build(blocks, maxChars) {
			out = append(out, kbChunk{d.ID, jobs[d.ID].Filename, ch})
		}
	}
	if format == "json" {
		res := gin.H{"kb_id": kb.ID, "chunks": out}
		if only != "" {
			res["filename"], res["pages"] = jobs[only].Filename, sizes
		}
		c.JSON(200, res)
		return
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for _, ch := range out {
		if err := enc.Encode(ch); err != nil {
			oops(c, err)
			return
		}
	}
	c.Header("Content-Disposition", `attachment; filename="chunks.jsonl"`)
	c.Data(200, "application/x-ndjson", buf.Bytes())
}
