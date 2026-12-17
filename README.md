# Paperlane

An open-source, self-hosted engine that turns PDFs and scans into structured data
you can check. A vision language model reads each page; code then checks the
numbers and shows you where every value came from.

This repository is the **backend**: a Go REST API with a job queue. The web app
is in [paperlane-web](https://github.com/<your-account>/paperlane-web).

![Reviewing a bank statement](docs/screenshots/1-bank-statement.png)

> **Status:** an early project. It has been tested mainly on generated documents,
> its accuracy on real-world scans has not been measured, and it is not hardened
> for production. Contributions, bug reports and ideas are welcome.

> **Licence note:** the code is MIT. The default model, Chandra OCR 2, has its own
> licence that forbids use in services competing with Datalab. Read
> [LICENSING.md](LICENSING.md) before using it commercially.

## What it does

- **Convert** documents to Markdown, HTML, JSON or chunks, page by page, with layout boxes.
- **Extract** fields with your own JSON Schema, or describe them in plain words.
- **Review** typed documents beside the page, correct them, and export Excel or CSV:

| Type | Checks |
|---|---|
| Bank statement | Opening balance + transactions = closing balance, and each running balance |
| Lab report | Each result against its reference range and its printed H/L flag |
| Invoice, receipt | Quantity x price, items = subtotal, subtotal + tax - discount = total |
| Pay slip | Earnings = gross, deductions = total, gross - deductions = net |

- Flags any extracted value that is not found word for word in the page text.
- Keeps going when a page fails: retry that page alone with a higher output limit.
- Resumes unfinished documents after a restart, without re-reading finished pages.
- API keys, per-account page quotas, webhooks and usage records.

## Requirements

| Tool | Used for |
|---|---|
| Go 1.27+ | the API |
| [Bun](https://bun.sh) 1.3+ | building the web app |
| Docker | CockroachDB and MongoDB |
| [llama.cpp](https://github.com/ggml-org/llama.cpp) (`llama-server`, recent build) | running the model |
| Poppler (`pdftoppm`, `pdfinfo`) | rendering PDF pages |
| `curl`, `openssl`, `python3` | scripts and end-to-end tests |

On macOS: `brew install go oven-sh/bun/bun llama.cpp poppler` and Docker Desktop.

It has been run on an Apple Silicon Mac with 64 GB of memory. Smaller machines
have not been tried. Expect tens of seconds per page with the default model.

## Quick start

### 1. Clone both repositories

```bash
git clone https://github.com/<your-account>/paperlane
cd paperlane
git clone https://github.com/<your-account>/paperlane-web web
```

The web app must be in `web/` for the start script to build it in. Without it,
the API still runs.

### 2. Get a model

Model weights are not included. Pick one.

**Chandra OCR 2** (default: best results seen, layout boxes and row highlighting).
Download it and convert it to GGUF, from the folder above `paperlane`:

```bash
git clone https://github.com/ggml-org/llama.cpp
pip install -r llama.cpp/requirements.txt "huggingface_hub[cli]"
hf download datalab-to/chandra-ocr-2 --local-dir chandra-ocr-2

mkdir -p paperlane/models
python llama.cpp/convert_hf_to_gguf.py chandra-ocr-2 --outtype bf16 --outfile chandra-bf16.gguf
llama-quantize chandra-bf16.gguf paperlane/models/chandra-ocr-2-q8_0.gguf Q8_0
python llama.cpp/convert_hf_to_gguf.py chandra-ocr-2 --mmproj --outfile paperlane/models/mmproj-chandra.gguf
```

**Heron + GLM-OCR** (Apache-2.0 + MIT, with layout boxes and row highlighting).
Docling Heron finds the blocks on each page and GLM-OCR reads them. Convert GLM-OCR
to GGUF, from the folder above `paperlane`, and install the layout model's packages:

```bash
hf download zai-org/GLM-OCR --local-dir glm-ocr
python llama.cpp/convert_hf_to_gguf.py glm-ocr --outtype f16 --outfile paperlane/models/glm-ocr-f16.gguf
python llama.cpp/convert_hf_to_gguf.py glm-ocr --mmproj --outtype f16 --outfile paperlane/models/mmproj-glm-ocr.gguf
pip install -r paperlane/services/layout/requirements.txt   # or set LAYOUT_PYTHON to an env that has them

ollama pull ibm/granite4   # field extraction
cd paperlane && ENGINE=open ./scripts/start.sh
```

Heron itself (~170 MB) downloads on first start.

**Search (optional).** Knowledge bases can be searched by keyword out of the box. To
also search by meaning, put an embedding model in `models/` and restart; `start.sh`
picks it up. [bge-m3](https://huggingface.co/ggml-org/bge-m3-Q8_0-GGUF) (MIT, 635 MB,
multilingual) is the default:

```bash
hf download ggml-org/bge-m3-Q8_0-GGUF bge-m3-q8_0.gguf --local-dir paperlane/models
```

Any OpenAI-compatible embeddings API works instead: set `EMBED_BASE_URL`,
`EMBED_MODEL` and, if needed, `EMBED_API_KEY`.

**GLM-OCR** (MIT, faster, downloads on first start; no layout boxes, and weaker in
our one comparison). Extraction uses a second model through Ollama:

```bash
ollama pull ibm/granite4
ENGINE=glm-ocr ./scripts/start.sh
```

### 3. Run

```bash
./scripts/start.sh
```

It creates `.env` with a random admin token, starts the databases and the model
server, builds the app, and prints a link that signs you in:

```
Ready:  http://127.0.0.1:8700/#key=pl_...
```

Try the **Try a sample** button on any document type, or upload the dummy files
in `samples/`.

```bash
./scripts/stop.sh   # stops what start.sh started; data is kept
```

## Keys and accounts

- **API key** (`pl_...`): signs in to the app and calls the API (`X-API-Key`).
  The first run creates an account called `local`; its key is in `.run/local.key`.
- **Admin token** (`ADMIN_TOKEN` in `.env`): only for the Customers page and
  `/admin/v1`. It is not an API key.

```bash
./scripts/new-customer.sh "Acme" 5000   # name, pages per month (0 = unlimited)
```

## API

Submit, then poll `request_check_url`. All calls need `X-API-Key`.

| Method | Path | Purpose |
|---|---|---|
| POST | `/api/v1/convert` | `file` or `file_url`, `output_format`, `page_range`, `max_pages`, `webhook_url` |
| POST | `/api/v1/extract` | plus `page_schema` or `schema_id`, optional `checkpoint_id` |
| GET | `/api/v1/convert/{id}`, `/api/v1/extract/{id}` | status and result |
| POST | `/api/v1/statements` | upload a bank statement |
| GET | `/api/v1/types` | `lab_report`, `invoice`, `receipt`, `payslip` and their fields |
| POST | `/api/v1/records` | upload with `type` and `file` |
| GET / PUT | `/api/v1/statements/{id}`, `/api/v1/records/{id}` | values and checks; save corrections |
| POST | `.../{id}/reset` | discard corrections |
| GET | `.../{id}/export?format=csv\|xlsx` | download |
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
| `ENGINE` | `chandra` | model profile in `engines/` |
| `LLM_BASE_URL` | llama-server on 8089 | any OpenAI-compatible server (llama.cpp, vLLM) |
| `MAX_TOKENS` | 24000 | output limit per page |
| `PAGE_CONCURRENCY` | 2 | pages read at once; matches llama-server slots |
| `LLAMA_CTX_PER_SLOT` | 32768 | context per slot; raise for very dense pages |
| `RESULT_TTL_HOURS` / `STATEMENT_TTL_HOURS` | 24 / 168 | when results are deleted |
| `ALLOW_PRIVATE_URLS` | false | keep false unless the machine is yours alone |

## How it works

```
upload -> CockroachDB job queue -> worker -> Poppler renders each page
       -> vision model reads one page per request -> blocks stored in MongoDB
       -> statements: transactions parsed from tables by code
          other types: one schema-constrained extraction over all pages
       -> checks -> review screen
```

| Path | Contents |
|---|---|
| `cmd/paperlane` | entry point |
| `internal/api` | HTTP handlers |
| `internal/jobs` | workers, retries, resume |
| `internal/engine` | model client, loop detection |
| `internal/layout` | model output to safe HTML, Markdown and blocks |
| `internal/statement` | transaction parsing, balance checks, row positions |
| `internal/doctype` | document types and their checks |
| `internal/extract` | schema validation, citations, schema drafting |
| `internal/store` | CockroachDB and MongoDB |
| `internal/webui` | embeds the built web app |

## Development

```bash
make test            # unit tests, no services needed
make e2e             # end to end against a running stack (leaves e2e-* accounts)
scripts/demo.sh      # separate copy with its own database and only the dummy documents
python3 samples/make.py   # redraw the dummy documents (needs Google Chrome)
```

To add a document type, add its fields and a check function in
`internal/doctype`. The web app builds its screens from those fields.

## Deploying

`docker compose --profile app up -d --build` runs the API and databases (clone
the web app into `web/` first; run the model server separately).

**The compose file is not production ready:** CockroachDB runs `--insecure`,
MongoDB has no password, and there is no TLS. Keep ports on localhost until you
have fixed that, do not expose `/admin/`, and back up both volumes.

## Ideas and known gaps

Good places to contribute:

- Measure accuracy on real documents and publish the method.
- Skip pages that hold no data (a small decision model, with a "read anyway" button).
- One record per page, for PDFs that bundle many documents.
- Read the text layer of digital PDFs instead of running OCR.
- Export reviewed corrections as an evaluation or training set (opt-in).
- Credit card statements, more document types, DOCX and XLSX input.
- User logins and roles, billing, signed webhooks, metrics, CI.
- PostgreSQL as an alternative to CockroachDB.

See [CONTRIBUTING.md](CONTRIBUTING.md).
