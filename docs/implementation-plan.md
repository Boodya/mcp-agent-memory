# Implementation plan (Go)

Decisions layered on top of [mcp-memory-design.md](./mcp-memory-design.md) and [mcp-memory-tools-and-search.md](./mcp-memory-tools-and-search.md). If the documents disagree, this file takes precedence.

## Decisions

- **Stack:** Go, a single static binary. SQLite via `modernc.org/sqlite` (pure Go; FTS5, trigram and fts5vocab verified by a spike). Snowball: `kljensen/snowball` (ru, en). MCP: the official `modelcontextprotocol/go-sdk`.
- **Language of model-facing text:** tool descriptions, `instructions` and `get_instructions` are in English (cheaper in tokens). Notes are written in the user's language.
- **Launch:** `mcp-memory stdio` (the client starts the process itself) and `mcp-memory serve` (HTTP `127.0.0.1:8765/mcp`, bearer token from a file in the data dir).
- **Data:** `~/.mcp-memory/` (`memory.db`, `token`), overridable with `--data` or `MCP_MEMORY_HOME`. WAL + `busy_timeout`, writes in `IMMEDIATE` transactions, so several stdio processes on the same file are safe.
- **Note paths** are normalized to lowercase `/a/b.md`; duplicates are rejected by a unique index over live notes.

## Layout

```
src/                     Go module root (go.mod, Dockerfile, .goreleaser.yaml)
src/mcp-memory/          CLI: stdio, serve, install, export, backup, misses, version
src/internal/analyzer/   normalization, tokenization, Snowball ru+en, stop words
src/internal/chunker/    markdown → sections and chunks
src/internal/store/      SQLite schema, note CRUD, events
src/internal/search/     query parsing, stages 1-5, ranking, snippets
src/internal/secrets/    secret detector
src/internal/mcpserver/  tools, instructions (embed), session reminders, HTTP+auth
src/internal/export/     export to markdown
src/internal/install/    client configs
src/testdata/            fixture notes and golden queries
docs/, README.md, .github/   stay in the repository root
```

## Stages

| # | Stage | Result |
|---|---|---|
| 0 | Spike | FTS5, trigram, fts5vocab and Russian stemming work in modernc (done) |
| 1 | Analyzer + chunker | Shared pipeline for the index and the query, unit tests |
| 2 | Store | Schema, notes, chunks, optimistic locking, soft delete, events |
| 3 | Search | Stages 1-5, ranking, diversification, snippets, `approx`, did-you-mean |
| 4 | MCP tools | 8 tools, dense responses, `get_instructions` reminder, canary |
| 5 | Transport | stdio and HTTP with a token, DNS rebinding protection |
| 6 | Golden set | Recall@5, MRR, share of zero-result queries as a test, regression threshold |
| 7 | Distribution | `install`, `export`, `backup`, GoReleaser, GitHub Actions, Dockerfile, README |
| 8 | Web UI | Read-only browser interface embedded in `serve`: notes, search, rendered markdown, link graph. Design: [web-ui-design.md](./web-ui-design.md) |
| 9 | Agent hub | Agents, messages, shared tasks, wake-up triggers and their UI section, separate from the notes. Design: [agent-hub.md](./agent-hub.md) |

## Status

Stages 0-9 are implemented (the MVP and most of phase 1 from the design doc). Differences from the docs:

- Model-facing text (tool schemas, `instructions`, `get_instructions`) is in English.
- The `get_instructions` reminder lives in process memory: once per MCP session.
- Limits: note size 20 KB, summary 150 characters, profile 300 words. Per-client rate limiting was not implemented.
- `similar:` in the write response: overlap threshold 0.34 for a new path, 0.6 for an overwrite.
- Export to a folder (`export --out`); zip was not implemented.

## Out of scope for v1

Embeddings and hybrid search, revisions and rollback, OAuth and remote deployment, server-side LLM, per-client rate limiting. Queries with misses are written to `events`; the `misses` command shows them so they can be added to the golden set and `aliases`.
