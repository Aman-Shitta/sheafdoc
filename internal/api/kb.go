package api

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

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
