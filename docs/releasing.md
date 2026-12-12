# Releasing dir2mcp

Releases are automated via GoReleaser and triggered by pushing a version tag. The tag **must point to a commit on `main`** — tagging mid-PR or branch commits will release whatever that commit contains.

```bash
# 1. Merge all PRs first, then:
git checkout main && git pull
git tag v0.1.0
git push origin v0.1.0
```

## Pre-release smoke gate (run before tagging)

`make ci`/`make check` validate code, but they do NOT exercise the live
retrieval surface (`ask`/`search`/`open_file`) end-to-end — the surface that
broke repeatedly across v0.9.x (empty embeddings, broken docling, BM25 NULL,
open_file page reads). Before tagging, build the candidate binary, (re)index a
representative corpus with it, wait for indexing to finish (`pending=0`), then
run the gate against the running daemon:

```bash
make build
# point a daemon at a freshly-reindexed corpus on THIS binary, wait for pending=0, then:
make release-smoke STATE_DIR=/path/to/corpus/.dir2mcp                  # server contract (HTTP)
make release-smoke STATE_DIR=/path/to/corpus/.dir2mcp TRANSPORT=stdio  # full mcp-remote bridge
# the default questions are for the stas-legal corpus; for another corpus pass its own:
make release-smoke STATE_DIR=... ARGS='--question "What is the leave policy?"'
```

It speaks MCP to the daemon and asserts: indexing stopped + `errors=0` +
`embedded_ok>0`; each question returns a grounded answer **with citations**;
`search` returns hits; `open_file page=1` on an extracted PDF returns text. Any
failure exits non-zero: do not tag until it is all-pass. Four rules (#1101):

- Every `--question` must be one the corpus can answer. An answer that
  abstains ("there is no information", "the context does not contain", a
  server refusal, `evidence=insufficient`) is a FAIL, even with citations.
- Each answer must come from the generator. When you test a deployment that
  deliberately has no generator, add `ARGS='--expect-retrieval-only'`. That mode
  requires a cited excerpt with the reason `generator_not_configured`. A
  provider that fails or is unavailable is a FAIL in both modes.
- `open_file` text that is raw PDF syntax (`%PDF-`, `endobj`, `endstream`,
  `xref`) is a FAIL, and so is a corpus whose PDFs were all skipped.
- A corpus with no PDF reports the open_file check as `SKIPPED`. A skip exits
  0, but the summary reads `PASS with 1 SKIPPED`, not `ALL PASS`. Tag only on
  `ALL PASS`, from a corpus that holds a PDF. Run **both** transports:
`TRANSPORT=http` (default) hits the daemon directly; `TRANSPORT=stdio` drives the
same `bunx mcp-remote` bridge Claude Desktop uses, so it also catches
client/bridge-layer regressions (the "Failed to call tool" class). (Manual gate:
needs a live daemon + the corpus's provider credentials, so it is not part of
`make ci`.)

The release workflow will build binaries for `darwin/linux × amd64/arm64` (tar.gz) and `windows × amd64/arm64` (zip), publish a GitHub release with checksums, and push the updated `dir2mcp` formula to `elsefind/homebrew-tap` automatically. For `dir2mcp-full` it only opens a pull request in `elsefind/homebrew-tap`: merge it to publish that formula. The Homebrew formula and the nix derivation take only the darwin/linux archives; Windows ships as release zips only.

The release needs two repository secrets. Each one is a PAT with `repo` scope on one repository:

- `HOMEBREW_TAP_GITHUB_TOKEN`: `elsefind/homebrew-tap`
- `NIX_USER_REPOSITORY_GITHUB_TOKEN`: `elsefind/nix-user-repository`
