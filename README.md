# Paperlane

An open-source, self-hosted engine that turns PDFs and scans into structured data
you can check, and into knowledge bases you can search. A vision model reads each
page; code then checks the numbers and shows you where every value came from.

This repository is the **backend**: a Go REST API with a job queue. The web app is
in [paperlane-web](https://github.com/Aman-Shitta/paperlane-web).

![Reviewing a bank statement](docs/screenshots/1-bank-statement.png)

> **Status:** early, and not hardened for production. Accuracy has been measured on
> public datasets, and it is good on some documents and not yet on others. See
> [How well does it work](#how-well-does-it-work) before you rely on it.

> **Licence note:** the code is MIT, and the default models (GLM-OCR, Docling Heron,
> Granite 4, bge-m3) all allow commercial use. The optional Chandra OCR 2 model has
> a licence that forbids use in services competing with Datalab. See
> [LICENSING.md](LICENSING.md).

## What it does

- **Extract to Excel.** Upload invoices, receipts, bank statements, pay slips or lab
  reports, review them beside the page, correct them, and export one workbook for a
  whole batch, with the rows that need a look highlighted.
- **Check the numbers.** Each type has checks that catch misreads:

| Type | Checks |
|---|---|
| Bank statement | Opening balance + transactions = closing balance, and each running balance. Reads card statements, statements without table borders, and decimal commas |
| Lab report | Each result against its reference range and its printed H/L flag |
| Invoice, receipt | Quantity x price, items = subtotal, subtotal + tax - discount = total |
| Pay slip | Earnings = gross, deductions = total, gross - deductions = net |

- **Convert** any document to Markdown, HTML, JSON or chunks, page by page, with layout boxes.
- **Extract** fields with your own JSON Schema, or describe them in plain words.
- **Knowledge bases.** Keep documents, split them along their layout (headings stay with
  their text, tables stay whole), export the chunks as JSONL for your own vector store,
  or search them by keyword and by meaning. Every result points at the page and box it
  came from.
- **Bring your own models.** OCR, layout and embedding models are plug and play. See
  [CONTRIBUTING.md](CONTRIBUTING.md#using-a-different-ocr-model).
- Flags any extracted value that is not found word for word in the page text.
- Keeps going when a page fails, and resumes unfinished documents after a restart.
- API keys, per-account page quotas, webhooks and usage records.

## How well does it work

Measured on public datasets with answer keys (`bench/`, repeatable), on an Apple
Silicon Mac. A single run each, so treat the numbers as roughly plus or minus 2 points.
These use the f16 conversion of GLM-OCR (see [Better accuracy](#better-accuracy-convert-glm-ocr-yourself)).

| Documents | Result |
|---|---|
| 26 invoices (Katana) | invoice number 100%, date 100%, total 96% |
| 40 scanned receipts (SROIE) | vendor 88%, date 95%, total 82% |
| 40 more, never used for tuning | vendor 85%, date 92%, total 78% |
| 29 phone-photo receipts (CORD) | total 69%. **Not ready** |
| 40 scanned receipts, with the default Q8 download | vendor 85%, date 95%, **total 72%**. About 25% faster, 10 points worse on totals |
| 5 bank statements, 4 languages and layouts | all 99 transactions found; 4 of 5 balance to the cent |

Not measured yet: lab reports, pay slips, and search quality on a large collection.
Expect 3 to 30 seconds per document. Every extracted number should still be checked
by a person for anything that matters; that is what the review screen is for.

## Requirements

| Tool | Used for |
|---|---|
| Go 1.27+ | the API |
| [Bun](https://bun.sh) 1.3+ | building the web app |
| Docker | CockroachDB and MongoDB |
| [llama.cpp](https://github.com/ggml-org/llama.cpp) (`llama-server`, recent build) | running the models |
| Python 3 with `torch`, `transformers`, `pillow` | the layout model |
| [Ollama](https://ollama.com) | the model that fills in fields |
| Poppler (`pdftoppm`, `pdfinfo`) | rendering PDF pages |
| `curl`, `openssl` | scripts |

On macOS: `brew install go oven-sh/bun/bun llama.cpp poppler ollama` and Docker Desktop.

It has been run on an Apple Silicon Mac with 64 GB of memory. Smaller machines have
not been tried. The first start downloads about 4 GB in total (the models, including Granite).

## Quick start

```bash
git clone https://github.com/Aman-Shitta/paperlane
cd paperlane
git clone https://github.com/Aman-Shitta/paperlane-web web   # the web app; without it only the API runs

python3 -m venv .venv && .venv/bin/pip install -r services/layout/requirements.txt
ollama pull ibm/granite4                                       # fills in fields

./scripts/start.sh
```

It creates `.env` with a random admin token, starts the databases and the model
servers, builds the app, and prints a link that signs you in:

```
Ready:  http://127.0.0.1:8700/#key=pl_...
```

The first start downloads GLM-OCR (about 1.4 GB, by `llama-server`) and the layout
model (about 170 MB). This default is the quick way to get going; for the accuracy
quoted above, see [Better accuracy](#better-accuracy-convert-glm-ocr-yourself).
Use the **Try a sample** button on any page. Each type has a
simple, a moderate and a complex document.

```bash
./scripts/stop.sh   # stops what start.sh started; data is kept
```

### Optional: search by meaning

Knowledge bases are searchable by keyword out of the box. For search by meaning,
download an embedding model into `models/` and restart; `start.sh` picks it up.
[bge-m3](https://huggingface.co/ggml-org/bge-m3-Q8_0-GGUF) (MIT, 635 MB, multilingual):

```bash
pip install "huggingface_hub[cli]"
hf download ggml-org/bge-m3-Q8_0-GGUF bge-m3-q8_0.gguf --local-dir models
./scripts/stop.sh && ./scripts/start.sh
```

Any OpenAI-compatible embeddings API works instead: set `EMBED_BASE_URL`,
`EMBED_MODEL` and, if needed, `EMBED_API_KEY`.

### Other model setups

`ENGINE` picks a profile from `engines/`:

| `ENGINE` | What it is |
|---|---|
| `open` (default) | Docling Heron finds the blocks, GLM-OCR reads each one. Fast, layout boxes, commercial use allowed |
| `glm-ocr` | GLM-OCR alone. Simplest (no Python), but no layout boxes and no row highlighting |
| `chandra` | Chandra OCR 2 reads the whole page at once, 4 to 6 times slower in our test. Needs a licence from Datalab to sell as a service. You must convert it to GGUF yourself, see below |

#### Better accuracy: convert GLM-OCR yourself

The automatic download is a Q8 build. In our test it was faster but 10 points worse on
receipt totals than the f16 conversion. To use f16, convert the original once; it is
used automatically when `glm-ocr-f16.gguf` and `mmproj-glm-ocr.gguf` are in `models/`:

```bash
git clone https://github.com/ggml-org/llama.cpp
pip install -r llama.cpp/requirements.txt "huggingface_hub[cli]"
hf download zai-org/GLM-OCR --local-dir glm-ocr
python llama.cpp/convert_hf_to_gguf.py glm-ocr --outtype f16 --outfile models/glm-ocr-f16.gguf
python llama.cpp/convert_hf_to_gguf.py glm-ocr --mmproj --outtype f16 --outfile models/mmproj-glm-ocr.gguf
```

<details>
<summary>Setting up Chandra</summary>

```bash
git clone https://github.com/ggml-org/llama.cpp
pip install -r llama.cpp/requirements.txt "huggingface_hub[cli]"
hf download datalab-to/chandra-ocr-2 --local-dir chandra-ocr-2

mkdir -p models
python llama.cpp/convert_hf_to_gguf.py chandra-ocr-2 --outtype bf16 --outfile chandra-bf16.gguf
llama-quantize chandra-bf16.gguf models/chandra-ocr-2-q8_0.gguf Q8_0
python llama.cpp/convert_hf_to_gguf.py chandra-ocr-2 --mmproj --outfile models/mmproj-chandra.gguf
ENGINE=chandra ./scripts/start.sh
```

</details>

## Keys and accounts

- **API key** (`pl_...`): signs in to the app and calls the API (`X-API-Key`).
  The first run creates an account called `local`; its key is in `.run/local.key`.
- **Admin token** (`ADMIN_TOKEN` in `.env`): only for the Customers page and
  `/admin/v1`. It is not an API key.

```bash
./scripts/new-customer.sh "Acme" 5000   # name, pages per month (0 = unlimited)
```

## API

Submit, then poll `request_check_url`. All calls need `X-API-Key`. The app's
**API reference** page lists everything.

| Method | Path | Purpose |
|---|---|---|
| POST | `/api/v1/convert` | `file` or `file_url`, `output_format`, `page_range`, `max_pages`, `webhook_url`, `kb_id` |
| POST | `/api/v1/extract` | plus `page_schema` or `schema_id`, optional `checkpoint_id` |
| GET | `/api/v1/convert/{id}`, `/api/v1/extract/{id}` | status and result |
| POST | `/api/v1/statements` | upload a bank statement |
| GET | `/api/v1/types` | `lab_report`, `invoice`, `receipt`, `payslip` and their fields |
| POST | `/api/v1/records` | upload with `type` and `file` |
| GET / PUT | `/api/v1/statements/{id}`, `/api/v1/records/{id}` | values and checks; save corrections |
| POST | `.../{id}/reset` | discard corrections |
| GET | `.../{id}/export?format=csv\|xlsx` | download one document |
| GET | `/api/v1/records/export?type=`, `/api/v1/statements/export` | one workbook for many |
| POST, GET, DELETE | `/api/v1/kbs`, `/api/v1/kbs/{id}` | knowledge bases |
| GET | `/api/v1/kbs/{id}/chunks?format=json\|jsonl` | the documents, split for search or RAG |
| POST | `/api/v1/kbs/{id}/search` | `{"query": "...", "limit": 8}` |
| POST | `/api/v1/requests/{id}/pages/{page}/retry` | read a failed page again |
| GET / DELETE | `/api/v1/requests`, `/api/v1/requests/{id}` | history, delete |
| GET / POST / PUT / DELETE | `/api/v1/extract_schemas` | saved schemas |
| POST | `/api/v1/extract_schemas/draft` | schema from a plain description |
| GET | `/api/v1/account`, `/health` | usage, limits, status |

```bash
curl http://127.0.0.1:8700/api/v1/records \
  -H "X-API-Key: $KEY" -F type=invoice -F file=@samples/invoice.png
```

## Configuration

Set these in `.env` (see [.env.example](.env.example)). The ones you are most
likely to change:

| Variable | Default | Meaning |
|---|---|---|
| `ENGINE` | `open` | model profile in `engines/` |
| `LLM_BASE_URL` | llama-server on 8089 | any OpenAI-compatible server (llama.cpp, vLLM) |
| `LAYOUT_PYTHON` | `.venv/bin/python`, else `python3` | Python that has `torch` and `transformers` |
| `EMBED_BASE_URL` | off | embeddings endpoint, for search by meaning |
| `MAX_TOKENS` | 24000 | output limit per page |
| `PAGE_CONCURRENCY` | 2 | pages read at once; matches llama-server slots |
| `LLAMA_CTX_PER_SLOT` | 32768 | context per slot; raise for very dense pages |
| `RESULT_TTL_HOURS` / `STATEMENT_TTL_HOURS` | 24 / 168 | when results are deleted. Documents in a knowledge base are kept until you delete them |

## Testing

```bash
make test    # go vet and unit tests: seconds, no models needed
make e2e     # end-to-end against a running instance (needs the models and databases)
python3 bench/fetch.py && ADMIN_TOKEN=... python3 bench/run.py my-run   # accuracy on public datasets
```

## Deploying

`docker compose --profile app up -d --build` runs the API and databases (clone
the web app into `web/` first; run the model servers and the layout server
separately).

**The compose file is not production ready:** CockroachDB runs `--insecure`,
MongoDB has no password, and there is no TLS. Keep ports on localhost until you
have fixed that, do not expose `/admin/`, and back up both volumes.

## Ideas and known gaps

Good places to contribute:

- Phone-photo receipts (69% on totals) and lab reports are the weakest areas.
- Statements with several accounts in one PDF.
- Run the layout model without PyTorch (ONNX), so installs are lighter.
- Benchmarks for lab reports, pay slips and search quality.
- Skip pages that hold no data, and read the text layer of digital PDFs instead of OCR.
- One record per page, for PDFs that bundle many documents.
- Credit card and multi-currency handling, more document types, DOCX and XLSX input.
- User logins and roles, billing, signed webhooks, metrics.
- PostgreSQL as an alternative to CockroachDB.

See [CONTRIBUTING.md](CONTRIBUTING.md).
