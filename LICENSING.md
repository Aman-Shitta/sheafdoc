# Third-party licences

Paperlane's own code is MIT licensed (see [LICENSE](LICENSE)). The models and
services it runs with are not covered by that licence. This is an engineering
summary, not legal advice.

## Models (not included in this repository)

### Chandra OCR 2 (`ENGINE=chandra`, the default)

The weights use a modified OpenRAIL-M licence, shipped with the model. It
forbids use, including hosted API access and use of the output:

- if you, your employer or an affiliated entity earned more than US$2M gross
  revenue in the prior year, or raised more than US$2M in funding (both except
  for personal use or research), and
- **for any purpose if you provide a product or service that competes with
  Datalab's.**

Using Paperlane with Chandra to sell an OCR or extraction service needs a
commercial licence from [Datalab](https://www.datalab.to/). The licence also has
attribution and pass-through conditions; read it.

### GLM-OCR (`ENGINE=glm-ocr`)

MIT, per its [model card](https://huggingface.co/zai-org/GLM-OCR). The GGUF
conversion used here did not state a licence, so convert from the original if
you need a clean chain. The default extraction model, IBM Granite 4, is
Apache-2.0.

## Code taken from elsewhere

The layout OCR prompt and its tag list in `internal/engine/engine.go` follow
`chandra/prompts.py` from [datalab-to/chandra](https://github.com/datalab-to/chandra),
whose code is licensed under Apache-2.0.

## Services and tools you run alongside

- CockroachDB and MongoDB are source-available, not open source. Check their
  licences for your use.
- llama.cpp is MIT. Poppler (GPL) is run as a separate program; if you ship it
  inside an image, follow the GPL for that package.
- Astryx (the UI library) is MIT. Go and JavaScript dependencies keep their own
  licences.
- "Datalab" and "Chandra" belong to their owners. Do not brand a product with them.
