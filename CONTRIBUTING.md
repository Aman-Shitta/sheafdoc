# Contributing

Bug reports, ideas and pull requests are all welcome.

1. For anything large, open an issue first so we can agree the approach.
2. Fork, branch, and keep each pull request to one change.
3. Run `gofmt -l internal cmd` and `make test`. GitHub runs the same checks on every
   pull request. If you touched the API, the jobs or parsing, also run `make e2e`,
   which needs the models and databases and so cannot run in CI.
4. For web changes, work in [paperlane-web](https://github.com/Aman-Shitta/paperlane-web)
   and run `bun run build`.
5. If you change how documents are read, run `bench/run.py` before and after and
   include the numbers in your pull request.

## Using a different OCR model

Every OCR setup is an adapter: page image in, blocks out. Three are built in.

| You have | Do this |
|---|---|
| A model that reads a cropped image (GLM-OCR and similar) | `ENGINE_KIND=regions`. Set `LLAMA_ARGS`, `OCR_TEXT_PROMPT` and `OCR_TABLE_PROMPT`. Tables may come back as HTML or Markdown. No code |
| A different layout detector | `ENGINE_KIND=regions`. Serve the API in `services/layout/server.py` and set `LAYOUT_LABELS`. No code |
| A model that returns a whole page as Markdown | `ENGINE_KIND=markdown` and `OCR_PROMPT`. No code, but no positions on the page |
| A model with its own layout output format | Add `internal/engine/adapter_<name>.go`, implementing `Adapter`. `adapter_chandra.go` is the shortest example |

`bench/` measures accuracy on public datasets. Please include the numbers in a
pull request that adds or changes an adapter.

**Never commit real documents or data.** Use made-up names and figures in tests
and samples. `.env`, `.run/` and `models/` are ignored; keep it that way.

A good bug report says which model and engine you used, what you expected and
what happened. For a misread document, attach a made-up one that shows the same
problem.

**Security problems:** please report them privately through GitHub's "Report a
vulnerability" on the repository, not in a public issue.
