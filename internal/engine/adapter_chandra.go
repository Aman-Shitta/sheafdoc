package engine

import (
	"context"

	"paperlane/internal/layout"
)

// chandra: one model returns layout and text together, as HTML divs with
// data-label and data-bbox (0-1000) attributes.
type chandra struct{}

func init() { Register("chandra", chandra{}) }

func (chandra) Read(ctx context.Context, e *Engine, png []byte, maxTokens int) (Reply, error) {
	return e.readImage(ctx, png, e.Prompt, maxTokens, nil)
}

func (chandra) Blocks(raw string, page, width, height int) []layout.Block {
	return layout.Parse("chandra", raw, page, width, height)
}
