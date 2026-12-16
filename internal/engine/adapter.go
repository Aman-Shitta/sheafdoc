package engine

// An adapter is how one kind of OCR setup plugs into paperlane: page image in,
// blocks out. Everything after that (storage, extraction, chunking, the UI) only
// sees blocks.
//
// To support a new kind of model, add a file that implements Adapter and calls
// Register from init(), then run paperlane with ENGINE_KIND set to its name.

import (
	"context"
	"slices"

	"paperlane/internal/layout"
)

type Adapter interface {
	// Read returns the model's output for one page image (PNG).
	Read(ctx context.Context, e *Engine, png []byte, maxTokens int) (Reply, error)
	// Blocks turns what Read returned into blocks. Boxes are in pixels of a
	// width x height page; leave them out if the model gives no positions.
	Blocks(raw string, page, width, height int) []layout.Block
}

var adapters = map[string]Adapter{}

// Register makes an adapter available as ENGINE_KIND=name.
func Register(name string, a Adapter) {
	if _, taken := adapters[name]; taken {
		panic("engine: adapter " + name + " registered twice")
	}
	adapters[name] = a
}

// Kinds lists the registered adapters.
func Kinds() []string {
	out := make([]string, 0, len(adapters))
	for name := range adapters {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func (e *Engine) adapter() Adapter {
	if a, ok := adapters[e.Kind]; ok {
		return a
	}
	return adapters["chandra"]
}

// OCR reads one page image (PNG), allowing up to maxTokens of output.
func (e *Engine) OCR(ctx context.Context, png []byte, maxTokens int) (Reply, error) {
	return e.adapter().Read(ctx, e, png, maxTokens)
}

// Blocks turns a reply from OCR into the page's blocks.
func (e *Engine) Blocks(raw string, page, width, height int) []layout.Block {
	return e.adapter().Blocks(raw, page, width, height)
}
