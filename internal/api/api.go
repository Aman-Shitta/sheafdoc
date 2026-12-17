// Package api is the HTTP interface.
package api

import (
	"crypto/subtle"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"paperlane/internal/config"
	"paperlane/internal/engine"
	"paperlane/internal/jobs"
	"paperlane/internal/safefetch"
	"paperlane/internal/search"
	"paperlane/internal/store"
)

type Server struct {
	Cfg       config.Config
	SQL       *store.SQL
	Mongo     *store.Mongo
	Engine    *engine.Engine
	Fetch     *safefetch.Client
	Extractor *engine.Engine
	Jobs      *jobs.Runner
	UI        fs.FS
	Embedder  *search.Embedder // nil: knowledge base search is keywords only

	mu       sync.Mutex
	limiters map[string]*rate.Limiter
	renders  chan struct{}
}

func fail(c *gin.Context, code int, msg string) {
	c.AbortWithStatusJSON(code, gin.H{"success": false, "error": msg})
}

// oops maps storage errors to responses without leaking internals.
func oops(c *gin.Context, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		fail(c, 404, "not found")
	case errors.Is(err, store.ErrQuota):
		fail(c, 429, err.Error())
	default:
		slog.Error("request failed", "path", c.FullPath(), "err", err)
		fail(c, 500, "internal error")
	}
}

func (s *Server) limiter(account string) *rate.Limiter {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.limiters[account]
	if l == nil {
		l = rate.NewLimiter(rate.Limit(float64(s.Cfg.RatePerMinute)/60), max(10, s.Cfg.RatePerMinute/4))
		s.limiters[account] = l
	}
	return l
}

func (s *Server) auth(c *gin.Context) {
	key := c.GetHeader("X-API-Key")
	if key == "" {
		fail(c, 401, "missing X-API-Key header")
		return
	}
	account, keyID, err := s.SQL.Authenticate(c, key)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, 401, "invalid API key")
		return
	} else if err != nil {
		oops(c, err)
		return
	}
	c.Set("account", account)
	c.Set("key", keyID)
}

// limit applies to calls that create work, not to polling.
func (s *Server) limit(c *gin.Context) {
	if !s.limiter(c.GetString("account")).Allow() {
		c.Header("Retry-After", "5")
		fail(c, 429, "rate limit exceeded")
	}
}

func (s *Server) admin(c *gin.Context) {
	got := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(got), []byte(s.Cfg.AdminToken)) != 1 {
		fail(c, 401, "admin token required")
	}
}

func (s *Server) Router() http.Handler {
	s.limiters = map[string]*rate.Limiter{}
	s.renders = make(chan struct{}, 4)
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery(), func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; font-src 'self' data:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
	})
	_ = r.SetTrustedProxies(nil)

	r.GET("/health", s.health)
	v1 := r.Group("/api/v1", s.auth)
	v1.POST("/convert", s.limit, s.submit("convert"))
	v1.POST("/extract", s.limit, s.submit("extract"))
	v1.GET("/convert/:id", s.result("convert"))
	v1.GET("/extract/:id", s.result("extract"))
	v1.GET("/types", s.listTypes)
	v1.POST("/records", s.limit, s.submit("record"))
	v1.GET("/records", s.listRecords)
	v1.GET("/records/export", s.exportRecords)
	v1.GET("/records/:id", s.getRecord)
	v1.PUT("/records/:id", s.saveRecord)
	v1.POST("/records/:id/reset", s.resetRecord)
	v1.GET("/records/:id/export", s.exportRecord)
	v1.POST("/statements", s.limit, s.submit("statement"))
	v1.GET("/statements", s.listStatements)
	v1.GET("/statements/export", s.exportStatements)
	v1.GET("/statements/:id", s.getStatement)
	v1.PUT("/statements/:id", s.saveStatement)
	v1.POST("/statements/:id/reset", s.resetStatement)
	v1.GET("/statements/:id/export", s.exportStatement)
	v1.GET("/requests", s.requests)
	v1.DELETE("/requests/:id", s.deleteRequest)
	v1.GET("/requests/:id/pages/:page/image", s.pageImage)
	v1.POST("/requests/:id/pages/:page/retry", s.limit, s.retryPage)
	v1.GET("/extract_schemas", s.listSchemas)
	v1.POST("/extract_schemas", s.limit, s.createSchema)
	v1.POST("/extract_schemas/draft", s.limit, s.draftSchema)
	v1.PUT("/extract_schemas/:id", s.limit, s.updateSchema)
	v1.DELETE("/extract_schemas/:id", s.deleteSchema)
	v1.GET("/kbs", s.listKBs)
	v1.POST("/kbs", s.limit, s.createKB)
	v1.GET("/kbs/:id", s.getKB)
	v1.DELETE("/kbs/:id", s.deleteKB)
	v1.GET("/kbs/:id/chunks", s.kbChunks)
	v1.POST("/kbs/:id/search", s.limit, s.searchKB)
	v1.GET("/account", s.account)
	v1.GET("/keys", s.listKeys)
	v1.POST("/keys", s.limit, s.createKey)
	v1.DELETE("/keys/:id", s.revokeKey)

	a := r.Group("/admin/v1", s.admin)
	a.GET("/accounts", s.adminAccounts)
	a.POST("/accounts", s.adminCreateAccount)
	a.PATCH("/accounts/:id", s.adminUpdateAccount)
	a.GET("/accounts/:id/keys", s.adminKeys)
	a.POST("/accounts/:id/keys", s.adminCreateKey)
	a.DELETE("/accounts/:id/keys/:key", s.adminRevokeKey)

	files := http.FileServer(http.FS(s.UI))
	r.NoRoute(func(c *gin.Context) {
		p := c.Request.URL.Path
		if c.Request.Method != http.MethodGet || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/admin/") {
			fail(c, 404, "not found")
			return
		}
		if _, err := fs.Stat(s.UI, strings.TrimPrefix(p, "/")); err != nil {
			c.Request.URL.Path = "/"
		}
		files.ServeHTTP(c.Writer, c.Request)
	})
	return r
}

func (s *Server) health(c *gin.Context) {
	checks := gin.H{}
	ok := true
	for name, err := range map[string]error{"cockroachdb": s.SQL.Ping(c), "mongodb": s.Mongo.Ping(c), "model": s.Engine.Healthy(c), "extractor": s.Extractor.Healthy(c)} {
		checks[name] = err == nil
		ok = ok && err == nil
	}
	code := 200
	if !ok {
		code = 503
	}
	c.JSON(code, gin.H{"ok": ok, "checks": checks, "model": s.Cfg.LLMModel, "credit": s.Cfg.ModelCredit, "time": time.Now().UTC()})
}
