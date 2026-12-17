package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Embedder turns text into vectors using any OpenAI-compatible /embeddings endpoint
// (llama.cpp, Ollama, vLLM, OpenAI).
type Embedder struct {
	BaseURL, APIKey, Model string
	HTTP                   *http.Client
}

// NewEmbedder returns nil when no endpoint is configured; search is then keywords only.
func NewEmbedder(base, key, model string) *Embedder {
	if base == "" {
		return nil
	}
	return &Embedder{strings.TrimRight(base, "/"), key, model, &http.Client{Timeout: 2 * time.Minute}}
}

// Embed returns one vector per text, in the same order.
func (e *Embedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	const batch = 16
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += batch {
		part := texts[start:min(start+batch, len(texts))]
		raw, err := json.Marshal(map[string]any{"model": e.Model, "input": part})
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.BaseURL+"/embeddings", bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if e.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+e.APIKey)
		}
		res, err := e.HTTP.Do(req)
		if err != nil {
			return nil, fmt.Errorf("embedding server unreachable: %w", err)
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
		res.Body.Close()
		if err != nil {
			return nil, err
		}
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("embedding server returned %d: %.300s", res.StatusCode, data)
		}
		var reply struct {
			Data []struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}
		if err := json.Unmarshal(data, &reply); err != nil {
			return nil, err
		}
		got := make([][]float32, len(part))
		for _, d := range reply.Data {
			if d.Index < 0 || d.Index >= len(part) || len(d.Embedding) == 0 {
				return nil, fmt.Errorf("embedding server returned an unexpected item %d", d.Index)
			}
			got[d.Index] = d.Embedding
		}
		for _, v := range got {
			if v == nil {
				return nil, fmt.Errorf("embedding server returned %d vectors for %d texts", len(reply.Data), len(part))
			}
		}
		out = append(out, got...)
	}
	return out, nil
}
