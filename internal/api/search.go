package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"paperlane/internal/chunk"
	"paperlane/internal/layout"
	"paperlane/internal/search"
	"paperlane/internal/store"
)

// Chunk size used for search. It matches the default of the chunks endpoint, so a
// result's index is the same chunk there.
const searchChunkChars = 1500

func indexSignature(e *search.Embedder) string { return "v1|" + e.Model }

func (s *Server) buildChunks(ctx context.Context, docID string) ([]chunk.Chunk, error) {
	pages, err := s.Mongo.Pages(ctx, docID)
	if err != nil {
		return nil, err
	}
	blocks := []layout.Block{}
	for _, p := range pages {
		blocks = append(blocks, p.Blocks...)
	}
	return chunk.Build(blocks, searchChunkChars), nil
}

// embedText is what a chunk is embedded as: its headings give a short passage its context.
func embedText(c chunk.Chunk) string {
	if len(c.Section) == 0 {
		return c.Text
	}
	return strings.Join(c.Section, " > ") + "\n" + c.Text
}

// RunIndexer embeds knowledge base documents as they finish parsing, until ctx ends.
// It does nothing without an embedding server.
func (s *Server) RunIndexer(ctx context.Context) {
	if s.Embedder == nil {
		return
	}
	wait := time.Duration(0)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = 3 * time.Second
		if err := s.indexPending(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("search indexing paused; keyword search still works", "err", err)
			wait = 30 * time.Second
		}
	}
}

func (s *Server) indexPending(ctx context.Context) error {
	sig := indexSignature(s.Embedder)
	docs, err := s.Mongo.Unindexed(ctx, sig)
	if err != nil {
		return err
	}
	// One document that cannot be indexed must not hold up the others.
	var failed []error
	for _, d := range docs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		job, err := s.SQL.Job(ctx, d.AccountID, d.ID)
		if err != nil || job.Status != "complete" {
			continue
		}
		if err := s.indexDoc(ctx, sig, d.ID); err != nil {
			failed = append(failed, fmt.Errorf("document %s: %w", d.ID, err))
		}
	}
	return errors.Join(failed...)
}

func (s *Server) indexDoc(ctx context.Context, sig, id string) error {
	chunks, err := s.buildChunks(ctx, id)
	if err != nil {
		return err
	}
	texts := make([]string, len(chunks))
	for i, c := range chunks {
		texts[i] = embedText(c)
	}
	vectors, err := s.Embedder.Embed(ctx, texts)
	if err != nil {
		return err
	}
	items := make([]store.IndexedChunk, len(chunks))
	for i, c := range chunks {
		items[i] = store.IndexedChunk{DocID: id, Chunk: c, Vector: vectors[i]}
	}
	if err := s.Mongo.SaveIndex(ctx, id, sig, items); err != nil {
		return err
	}
	slog.Info("document indexed for search", "job", id, "chunks", len(chunks))
	return nil
}

type searchResult struct {
	DocumentID string `json:"document_id"`
	Document   string `json:"document"`
	chunk.Chunk
}

func (s *Server) searchKB(c *gin.Context) {
	var in struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	if err := c.ShouldBindJSON(&in); err != nil || strings.TrimSpace(in.Query) == "" || len(in.Query) > 2000 {
		fail(c, 400, "send {\"query\": \"...\"} with up to 2000 characters")
		return
	}
	if in.Limit == 0 {
		in.Limit = 8
	}
	if in.Limit < 1 || in.Limit > 50 {
		fail(c, 400, "limit must be from 1 to 50")
		return
	}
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
	names := map[string]string{}
	indexed, plain := []string{}, []string{}
	for _, d := range docs {
		job, err := s.SQL.Job(c, account, d.ID)
		if err != nil {
			oops(c, err)
			return
		}
		if job.Status != "complete" {
			continue
		}
		names[d.ID] = job.Filename
		if s.Embedder != nil && d.Indexed == indexSignature(s.Embedder) {
			indexed = append(indexed, d.ID)
		} else {
			plain = append(plain, d.ID)
		}
	}
	found := []store.IndexedChunk{}
	if len(indexed) > 0 {
		if found, err = s.Mongo.Index(c, indexed); err != nil {
			oops(c, err)
			return
		}
	}
	// Documents that are not embedded yet are still searchable by keyword.
	for _, id := range plain {
		chunks, err := s.buildChunks(c, id)
		if err != nil {
			oops(c, err)
			return
		}
		for _, ch := range chunks {
			found = append(found, store.IndexedChunk{DocID: id, Chunk: ch})
		}
	}
	mode := "keyword"
	var vector []float32
	if len(indexed) > 0 {
		ctx, cancel := context.WithTimeout(c, 15*time.Second)
		vs, err := s.Embedder.Embed(ctx, []string{in.Query})
		cancel()
		if err != nil {
			slog.Warn("query could not be embedded; searching by keyword", "err", err)
		} else {
			vector, mode = vs[0], "hybrid"
		}
	}
	items := make([]search.Item, len(found))
	for i, f := range found {
		items[i] = search.Item{Text: embedText(f.Chunk), Vector: f.Vector}
	}
	results := []searchResult{}
	for _, h := range search.Rank(items, in.Query, vector, in.Limit) {
		f := found[h.Item]
		results = append(results, searchResult{f.DocID, names[f.DocID], f.Chunk})
	}
	out := gin.H{"mode": mode, "results": results, "indexing": 0}
	if s.Embedder != nil {
		out["indexing"] = len(plain)
	}
	c.JSON(200, out)
}
