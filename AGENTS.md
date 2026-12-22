# AGENTS.md

Instructions for every coding agent in this repository. `CLAUDE.md` imports this file.

dir2mcp is a single-binary Go service. It indexes a directory and serves it over MCP with retrieval tools, citations, and optional x402 request gating (an HTTP 402 payment challenge). The canonical spec is `dirstral-spec/docs/SPEC.md` in the `dirstral-spec` submodule. The spec files in `docs/` are only pointers to it.

## Where things are

- `cmd/dir2mcp`: binary entrypoint
- `internal/cli`: CLI command orchestration (`up`, `status`, `ask`, `reindex`, `config`, `version`)
- `internal/config`: config load/merge/validation
- `internal/ingest`: file discovery, OCR/transcription/annotation representation generation
- `internal/pdfutil`: pure-Go PDF helpers (page count, per-page extraction) for multimodal media chunks
- `internal/avutil`: audio/video helpers (ffprobe duration, ffmpeg time-window extraction) for multimodal media chunks
- `internal/retrieval`: search/ask/open_file logic
- `internal/secretmatch`: the secret pattern and allow pattern matcher that every secret screen uses (SPEC §7.2)
- `internal/mcp`: JSON-RPC/MCP server and tools
- `internal/mistral`: Mistral client adapters
- `internal/x402`: x402 types + facilitator client
- `internal/store`: sqlite-backed metadata persistence
- `tests/*`: integration-style suites by subsystem
- `docs/`: user guides (install, configuration, cli, mcp-tools, security, deployment, x402, dual-machine-deployment) plus pointer stubs for the normative docs (SPEC, VISION, ECOSYSTEM, x402 adapter), which live in the `dirstral-spec` git submodule (`dirstral-spec/docs/`). The README stays short: put reference material in a guide and link it.

## Build and test

- Build: `make build`
- Full checks: `make check` (the local merge-readiness gate: Go plus the Python
  annotator suite)
- CI-safe checks: `make ci`
- Focused suites:
  - `go test ./tests/mcp -run X402`
  - `go test ./tests/x402`
  - `go test ./tests/ingest`
  - `make test-annotator` (Python annotator suite on its own)

### Gate rules

- `make check` and `make ci` never rewrite the tree. `fmt-check` reports
  unformatted files and fails; `make fmt` is the separate developer target that
  formats in place. Do not put `fmt` back in front of a gate.
- `make test-annotator` installs into `annotator/.venv-test`, a venv it owns.
  A PEP 668 interpreter (Homebrew, Debian) refuses a `pip install` into itself,
  so the suite must never install into the ambient python. Rebuild the venv with
  `rm -rf annotator/.venv-test` or `make clean-all`.

### Integration tests

Integration tests are skipped by default. To run them:

```bash
RUN_INTEGRATION_TESTS=1 MISTRAL_API_KEY=... go test -v ./tests/mistral -run Integration
RUN_INTEGRATION_TESTS=1 MISTRAL_API_KEY=... MISTRAL_OCR_SAMPLE=/path/to/file.pdf go test -v ./tests/mistral -run MistralOCR
RUN_INTEGRATION_TESTS=1 MISTRAL_API_KEY=... MISTRAL_STT_SAMPLE=/path/to/file.mp3 go test -v ./tests/mistral -run Transcribe_Integration_MistralAPI
```

## Rules

- Read `dirstral-spec/docs/SPEC.md` and the affected packages before you change behavior. Check that the plan still matches the code. Follow the architecture and the test patterns that are there.
- A change to observable behavior is spec-first: merge it in the spec repository, then move the submodule in the code PR (see `CONTRIBUTING.md`). A bug fix that makes the code match the spec needs no spec change.
- Keep each change scoped to its issue. No unrelated refactors.
- Keep tool, schema and error contracts stable, and errors machine-parseable on the MCP and x402 paths.
- Never hardcode keys, tokens or provider base URLs. Never log secrets or raw sensitive payloads.
- Prefer deterministic behavior and explicit error handling.
- Keep the secure defaults: local bind, and auth in public mode.
- Keep new dependencies few and justified.
- Put new tests under `tests/`, not in `cmd/` or `internal/`.
- When behavior changes, update the tests and docs in the same PR. Put reference material in a guide in `docs/` and keep the README short. Add a new markdown file only when the task asks for one.

## Git and pull requests

- Work on an issue branch from the latest `main` (`issue-<number>-<short-slug>`). Never push to `main`.
- Use Conventional Commits, one logical change per commit. Do not mention yourself.
- Put the issue number in the PR title.
- Before hand-off: `coderabbit review` with every finding addressed, `make check` green, tests for new behavior, `README.md` and `docs/` still true, no unrelated files.
- To make a release, follow `docs/releasing.md`. The tag must point to a commit on `main`, after the smoke gate reads `ALL PASS`.

## Known gotchas

- `dir2mcp` has no `help` subcommand; usage is printed when `dir2mcp` is invoked without arguments, or with `-h`/`-help`/`--help` anywhere before a `--` terminator.
- `--public` requires auth unless `--force-insecure` is explicitly set.
- The client name `claude` means Claude Desktop. Claude Code is `claude-code`,
  and Cursor is `cursor` (`install`, `uninstall`, `doctor`, `print-config`).
- x402 mode semantics:
  - `off`: disabled
  - `on`: fail-open on incomplete config
  - `required`: strict config validation/gating
