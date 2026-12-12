# Contributing

Bug reports, ideas and pull requests are all welcome.

1. For anything large, open an issue first so we can agree the approach.
2. Fork, branch, and keep each pull request to one change.
3. Run `gofmt -l internal cmd`, `make test`, and `make e2e` if you touched the API or jobs.
4. For web changes, work in the `paperlane-web` repository and run `bun run build`.

**Never commit real documents or data.** Use made-up names and figures in tests
and samples. `.env`, `.run/` and `models/` are ignored; keep it that way.

A good bug report says which model and engine you used, what you expected and
what happened. For a misread document, attach a made-up one that shows the same
problem.

**Security problems:** please report them privately through GitHub's "Report a
vulnerability" on the repository, not in a public issue.
