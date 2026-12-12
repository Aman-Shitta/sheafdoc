package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"paperlane/internal/extract"
	"paperlane/internal/store"
)

type named struct {
	Name       string `json:"name"`
	PageSchema string `json:"page_schema"`
	Limit      *int   `json:"monthly_page_limit"`
	Disabled   *bool  `json:"disabled"`
}

func body(c *gin.Context, needName bool) (in named, ok bool) {
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, 400, "invalid JSON body")
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if needName && (in.Name == "" || len(in.Name) > 100) {
		fail(c, 400, "name is required (up to 100 characters)")
		return
	}
	if in.Limit != nil && *in.Limit < 0 {
		fail(c, 400, "monthly_page_limit cannot be negative")
		return
	}
	return in, true
}

func uuidParam(c *gin.Context, name string) (string, bool) {
	v := c.Param(name)
	if _, err := uuid.Parse(v); err != nil {
		fail(c, 404, "not found")
		return "", false
	}
	return v, true
}

func (s *Server) account(c *gin.Context) {
	id := c.GetString("account")
	a, err := s.SQL.Account(c, id)
	if err != nil {
		oops(c, err)
		return
	}
	usage, err := s.SQL.Usage(c, id)
	if err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"account": a, "usage": usage, "limits": gin.H{
		"max_upload_mb": s.Cfg.MaxUploadBytes >> 20, "max_pages": s.Cfg.MaxPages,
		"rate_per_minute": s.Cfg.RatePerMinute, "result_ttl_hours": int(s.Cfg.ResultTTL.Hours())}})
}

func (s *Server) keys(c *gin.Context, account string) {
	k, err := s.SQL.Keys(c, account)
	if err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"keys": k})
}

func (s *Server) newKey(c *gin.Context, account string) {
	in, ok := body(c, true)
	if !ok {
		return
	}
	secret, k, err := s.SQL.CreateKey(c, account, in.Name)
	if err != nil {
		oops(c, err)
		return
	}
	c.JSON(201, gin.H{"api_key": secret, "key": k, "note": "Copy the key now. It is not shown again."})
}

func (s *Server) listKeys(c *gin.Context)  { s.keys(c, c.GetString("account")) }
func (s *Server) createKey(c *gin.Context) { s.newKey(c, c.GetString("account")) }

func (s *Server) revokeKey(c *gin.Context) {
	id, ok := uuidParam(c, "id")
	if !ok {
		return
	}
	if id == c.GetString("key") {
		fail(c, 409, "you cannot revoke the key you are using")
		return
	}
	if err := s.SQL.RevokeKey(c, c.GetString("account"), id); err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true})
}

func (s *Server) listSchemas(c *gin.Context) {
	out, err := s.Mongo.Schemas(c, c.GetString("account"))
	if err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"schemas": out})
}

func (s *Server) createSchema(c *gin.Context) {
	in, ok := body(c, true)
	if !ok {
		return
	}
	if _, err := extract.ParseSchema(in.PageSchema); err != nil {
		fail(c, 400, err.Error())
		return
	}
	sc := store.Schema{ID: "sch_" + strings.ReplaceAll(uuid.NewString(), "-", ""), AccountID: c.GetString("account"),
		Name: in.Name, Schema: in.PageSchema, CreatedAt: time.Now().UTC()}
	if err := s.Mongo.SaveSchema(c, sc); err != nil {
		oops(c, err)
		return
	}
	c.JSON(201, sc)
}

// draftSchema turns a plain description into a schema the user can then edit.
func (s *Server) draftSchema(c *gin.Context) {
	var in struct {
		Prompt string `json:"prompt"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	err := c.ShouldBindJSON(&in)
	in.Prompt = strings.TrimSpace(in.Prompt)
	if err != nil || in.Prompt == "" || len(in.Prompt) > 2000 {
		fail(c, 400, "send a prompt of up to 2000 characters")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
	defer cancel()
	reply, err := s.Extractor.Structured(ctx, extract.DraftPrompt(in.Prompt), extract.DraftShape)
	if err != nil {
		slog.Error("draft schema", "err", err)
		fail(c, 502, "the model is busy or unavailable; try again")
		return
	}
	schema, err := extract.FromDraft(reply.Text)
	if err != nil || reply.Truncated {
		fail(c, 422, "could not build fields from that; list the fields you want more plainly")
		return
	}
	c.JSON(200, gin.H{"page_schema": schema})
}

func (s *Server) updateSchema(c *gin.Context) {
	in, ok := body(c, true)
	if !ok {
		return
	}
	if _, err := extract.ParseSchema(in.PageSchema); err != nil {
		fail(c, 400, err.Error())
		return
	}
	if err := s.Mongo.UpdateSchema(c, c.GetString("account"), c.Param("id"), in.Name, in.PageSchema); err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true})
}

func (s *Server) deleteSchema(c *gin.Context) {
	if err := s.Mongo.DeleteSchema(c, c.GetString("account"), c.Param("id")); err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true})
}

func (s *Server) adminAccounts(c *gin.Context) {
	a, err := s.SQL.Accounts(c)
	if err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"accounts": a})
}

func (s *Server) adminCreateAccount(c *gin.Context) {
	in, ok := body(c, true)
	if !ok {
		return
	}
	limit := 0
	if in.Limit != nil {
		limit = *in.Limit
	}
	a, err := s.SQL.CreateAccount(c, in.Name, limit)
	if err != nil {
		oops(c, err)
		return
	}
	c.JSON(201, a)
}

func (s *Server) adminUpdateAccount(c *gin.Context) {
	id, ok := uuidParam(c, "id")
	if !ok {
		return
	}
	in, ok := body(c, false)
	if !ok {
		return
	}
	if err := s.SQL.UpdateAccount(c, id, in.Limit, in.Disabled); err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true})
}

// adminTarget checks the account in the path exists.
func (s *Server) adminTarget(c *gin.Context) (string, bool) {
	id, ok := uuidParam(c, "id")
	if !ok {
		return "", false
	}
	if _, err := s.SQL.Account(c, id); err != nil {
		oops(c, err)
		return "", false
	}
	return id, true
}

func (s *Server) adminKeys(c *gin.Context) {
	if id, ok := s.adminTarget(c); ok {
		s.keys(c, id)
	}
}

func (s *Server) adminCreateKey(c *gin.Context) {
	if id, ok := s.adminTarget(c); ok {
		s.newKey(c, id)
	}
}

func (s *Server) adminRevokeKey(c *gin.Context) {
	id, ok := s.adminTarget(c)
	if !ok {
		return
	}
	key, ok := uuidParam(c, "key")
	if !ok {
		return
	}
	if err := s.SQL.RevokeKey(c, id, key); err != nil {
		oops(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true})
}
