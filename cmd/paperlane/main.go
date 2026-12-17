package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"paperlane/internal/api"
	"paperlane/internal/config"
	"paperlane/internal/engine"
	"paperlane/internal/jobs"
	"paperlane/internal/safefetch"
	"paperlane/internal/search"
	"paperlane/internal/store"
	"paperlane/internal/webui"
)

func main() {
	if err := run(); err != nil {
		slog.Error("paperlane stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	// load confid
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	// check if tools required are not installed
	for _, tool := range []string{"pdfinfo", "pdftoppm"} {
		if _, err := exec.LookPath(tool); err != nil {
			return errors.New(tool + " not found: install poppler (brew install poppler / apt install poppler-utils)")
		}
	}

	// creates a  notifying ocntext (for ctrl+c or  kill)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// create a context for bootup frame of 60 second
	boot, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	db, err := store.OpenSQL(boot, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	mongo, err := store.OpenMongo(boot, cfg.MongoURL, cfg.MongoDB)
	if err != nil {
		return err
	}
	defer mongo.Close(context.Background())

	// chnadra-ocr model engine
	eng := engine.New(
		cfg.LLMBaseURL,
		cfg.LLMAPIKey,
		cfg.LLMModel,
		cfg.EngineKind,
		cfg.OCRPrompt,
		cfg.MaxTokens,
	)
	// adapters register themselves, so a new one needs no change here
	if !slices.Contains(engine.Kinds(), cfg.EngineKind) {
		return fmt.Errorf("ENGINE_KIND must be one of: %s", strings.Join(engine.Kinds(), ", "))
	}
	if cfg.EngineKind == "regions" {
		eng.LayoutURL, eng.TextPrompt, eng.TablePrompt = cfg.LayoutURL, cfg.TextPrompt, cfg.TablePrompt
		if eng.Labels, err = engine.ParseLabels(cfg.LayoutLabels); err != nil {
			return err
		}
	}

	// extraction engine for struture data extraction
	extractor := engine.New(
		cfg.ExtractBaseURL,
		cfg.ExtractAPIKey,
		cfg.ExtractModel,
		cfg.EngineKind,
		"",
		cfg.MaxTokens,
	)

	fetch := safefetch.New(cfg.AllowPrivateURL)

	runner := jobs.New(cfg, db, mongo, eng, extractor, fetch)

	server := &api.Server{Cfg: cfg, SQL: db, Mongo: mongo, Engine: eng, Extractor: extractor, Fetch: fetch, Jobs: runner, UI: webui.FS(),
		Embedder: search.NewEmbedder(cfg.EmbedBaseURL, cfg.EmbedAPIKey, cfg.EmbedModel)}
	go server.RunIndexer(ctx)

	srv := &http.Server{Addr: cfg.ListenAddr, Handler: server.Router(), ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 5 * time.Minute, WriteTimeout: 5 * time.Minute, IdleTimeout: 2 * time.Minute}

	done := make(chan struct{})
	go func() {
		runner.Run(ctx)
		close(done)
	}()
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("paperlane listening", "addr", cfg.ListenAddr, "engine", cfg.EngineKind, "model", cfg.LLMModel)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shut, cancel2 := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel2()
	_ = srv.Shutdown(shut)
	<-done
	return nil
}
