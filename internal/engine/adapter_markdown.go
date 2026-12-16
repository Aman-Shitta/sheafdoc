package engine

import (
	"context"

	"paperlane/internal/layout"
)

// markdown: any vision model that returns a page as Markdown. No positions, so
// sources cannot be highlighted on the page.
type markdown struct{}

func init() { Register("markdown", markdown{}) }

func (markdown) Read(ctx context.Context, e *Engine, png []byte, maxTokens int) (Reply, error) {
	return e.readImage(ctx, png, e.Prompt, maxTokens, nil)
}

func (markdown) Blocks(raw string, page, width, height int) []layout.Block {
	return layout.Parse("markdown", raw, page, width, height)
}
