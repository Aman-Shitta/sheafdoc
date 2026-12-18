# Third-party licences

Paperlane's own code is MIT licensed (see [LICENSE](LICENSE)). The models, datasets
and services it runs with are not covered by that licence. This is an engineering
summary, not legal advice.

## Models (not included in this repository)

### The default stack (`ENGINE=open`)

| Model | Used for | Licence |
|---|---|---|
| [GLM-OCR](https://huggingface.co/zai-org/GLM-OCR) (Z.ai) | reading each block of a page | MIT |
| [Docling Heron](https://huggingface.co/docling-project/docling-layout-heron) | finding the blocks on a page | Apache-2.0 |
| [IBM Granite 4](https://huggingface.co/ibm-granite) | filling fields from the text | Apache-2.0 |
| [bge-m3](https://huggingface.co/BAAI/bge-m3) (optional) | search by meaning | MIT |

All four allow commercial use. Keep their copyright and licence notices when you
redistribute them.

By default `llama-server` downloads the GLM-OCR GGUF published by
[ggml-org](https://huggingface.co/ggml-org/GLM-OCR-GGUF), and bge-m3 from
[ggml-org](https://huggingface.co/ggml-org/bge-m3-Q8_0-GGUF). The GLM-OCR conversion
does not state a licence of its own. If you need a clean chain, convert it from the
original yourself (the README shows how) and put it in `models/`.

### Chandra OCR 2 (`ENGINE=chandra`, optional)

The weights use a modified OpenRAIL-M licence, shipped with the model. It
forbids use, including hosted API access and use of the output:

- if you, your employer or an affiliated entity earned more than US$2M gross
  revenue in the prior year, or raised more than US$2M in funding (both except
  for personal use or research), and
- **for any purpose if you provide a product or service that competes with
  Datalab's.**

Using Paperlane with Chandra to sell an OCR or extraction service needs a
commercial licence from [Datalab](https://www.datalab.to/). The licence also has
attribution and pass-through conditions; read it. This is why it is not the default.

### MedGemma and other models

Google's MedGemma models use the Health AI Developer Foundations terms, which
restrict medical use. They are not used by default. Check the terms of any model
you plug in.

## Sample documents and benchmark data

The "Try a sample" documents in the web app are credited file by file in
[`public/samples/ATTRIBUTION.md`](https://github.com/Aman-Shitta/paperlane-web/blob/main/public/samples/ATTRIBUTION.md)
in the web repository. In short:

- the `simple` ones were drawn for this project (`samples/make.py`)
- the others come from public datasets under **MIT or CC BY 4.0**: the
  Bankstatemently, Invoice Extraction, Synthetic Payslips and lab-report-corpus
  benchmarks, plus ICDAR 2019 SROIE and NAVER Clova's CORD v2 receipts

CC BY 4.0 requires attribution, which that file provides. If you redistribute the
samples, keep it with them.

`bench/fetch.py` downloads further public datasets (SROIE, CORD, Katana invoices)
for benchmarking. They are not stored in this repository. Check each dataset's
licence before using it for anything else.

## Code taken from elsewhere

The layout OCR prompt and its tag list in `internal/engine/engine.go` follow `chandra/prompts.py` from
[datalab-to/chandra](https://github.com/datalab-to/chandra), whose code is licensed
under Apache-2.0.

## Services and tools you run alongside

- CockroachDB and MongoDB are source-available, not open source. Check their
  licences for your use.
- llama.cpp is MIT. Poppler (GPL) is run as a separate program; if you ship it
  inside an image, follow the GPL for that package.
- PyTorch and `transformers` (Apache-2.0 / BSD) run the layout model.
- Astryx (the UI library) is MIT. Go and JavaScript dependencies keep their own
  licences.
- "Datalab" and "Chandra" belong to their owners. Do not brand a product with them.
