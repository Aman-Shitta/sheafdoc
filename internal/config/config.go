// Package config reads settings from environment variables.
package config

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ListenAddr  string
	PublicURL   string
	DatabaseURL string
	MongoURL    string
	MongoDB     string

	AdminToken string

	LLMBaseURL string
	LLMAPIKey  string
	LLMModel   string
	EngineKind string // which engine.Adapter reads pages: chandra, regions, markdown
	// Used by the regions adapter.
	LayoutURL    string
	LayoutLabels string
	TextPrompt   string
	TablePrompt  string
	OCRPrompt    string // overrides the default prompt of the engine
	ModelCredit  string // attribution shown in the UI and API

	// Embeddings for knowledge base search. Without a URL, search is keywords only.
	EmbedBaseURL string
	EmbedAPIKey  string
	EmbedModel   string

	// Schema extraction may use a different (text) model; defaults to the OCR one.
	ExtractBaseURL string
	ExtractAPIKey  string
	ExtractModel   string

	Workers         int
	PageConcurrency int
	CtxPerSlot      int // model context per page; bounds how far a retry can raise the limit
	MaxUploadBytes  int64
	MaxPages        int
	RenderDPI       int
	MaxImageSide    int
	MaxTokens       int
	ResultTTL       time.Duration
	StatementTTL    time.Duration // longer: a person reviews these
	RatePerMinute   int
	AllowPrivateURL bool // lets file_url and webhooks reach private networks (local use only)
}

func env(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

func num(k string, d int) int {
	if n, err := strconv.Atoi(env(k, "")); err == nil && n > 0 {
		return n
	}
	return d
}

func Load() (Config, error) {
	c := Config{
		ListenAddr:      env("LISTEN_ADDR", "127.0.0.1:8700"),
		DatabaseURL:     env("DATABASE_URL", "postgresql://root@127.0.0.1:26277/paperlane?sslmode=disable"),
		MongoURL:        env("MONGO_URL", "mongodb://127.0.0.1:27027"),
		MongoDB:         env("MONGO_DB", "paperlane"),
		AdminToken:      env("ADMIN_TOKEN", ""),
		LLMBaseURL:      strings.TrimRight(env("LLM_BASE_URL", "http://127.0.0.1:8089/v1"), "/"),
		LLMAPIKey:       env("LLM_API_KEY", ""),
		LLMModel:        env("LLM_MODEL", "chandra-ocr-2"),
		EngineKind:      env("ENGINE_KIND", "chandra"),
		LayoutURL:       strings.TrimRight(env("LAYOUT_URL", "http://127.0.0.1:8091"), "/"),
		LayoutLabels:    env("LAYOUT_LABELS", ""),
		TextPrompt:      env("OCR_TEXT_PROMPT", ""),
		TablePrompt:     env("OCR_TABLE_PROMPT", ""),
		EmbedBaseURL:    env("EMBED_BASE_URL", ""),
		EmbedAPIKey:     env("EMBED_API_KEY", ""),
		EmbedModel:      env("EMBED_MODEL", "bge-m3"),
		OCRPrompt:       env("OCR_PROMPT", ""),
		ModelCredit:     env("MODEL_CREDIT", "OCR by Chandra OCR 2 (Datalab), https://huggingface.co/datalab-to/chandra-ocr-2"),
		Workers:         num("WORKERS", 2),
		PageConcurrency: num("PAGE_CONCURRENCY", 2),
		CtxPerSlot:      num("LLAMA_CTX_PER_SLOT", 32768),
		MaxUploadBytes:  int64(num("MAX_UPLOAD_MB", 50)) << 20,
		MaxPages:        num("MAX_PAGES", 100),
		RenderDPI:       num("RENDER_DPI", 192),
		MaxImageSide:    num("MAX_IMAGE_SIDE", 2048),
		MaxTokens:       num("MAX_TOKENS", 24000),
		ResultTTL:       time.Duration(num("RESULT_TTL_HOURS", 24)) * time.Hour,
		StatementTTL:    time.Duration(num("STATEMENT_TTL_HOURS", 168)) * time.Hour,
		RatePerMinute:   num("RATE_PER_MINUTE", 120),
		AllowPrivateURL: env("ALLOW_PRIVATE_URLS", "false") == "true",
	}
	c.ExtractBaseURL = strings.TrimRight(env("EXTRACT_BASE_URL", c.LLMBaseURL), "/")
	c.ExtractAPIKey = env("EXTRACT_API_KEY", c.LLMAPIKey)
	c.ExtractModel = env("EXTRACT_MODEL", c.LLMModel)
	c.PublicURL = strings.TrimRight(env("PUBLIC_URL", "http://"+c.ListenAddr), "/")
	if len(c.AdminToken) < 24 {
		return c, errors.New("ADMIN_TOKEN must be set to at least 24 characters (scripts/start.sh generates one)")
	}
	return c, nil
}

// CheckURL is where a request's result is polled.
func (c Config) CheckURL(kind, id string) string {
	switch kind {
	case "statement":
		kind = "statements"
	case "record":
		kind = "records"
	}
	return c.PublicURL + "/api/v1/" + kind + "/" + id
}
