# MCP Memory Server: Toolset and Search (v0.2)

Replaces sections 4-6 of v0.1 (`mcp-memory-design.md`). **The inbox and `capture` are removed entirely** and are not planned. Everything else (three instruction layers, optimistic locking, transport, security) stays as in v0.1 (`mcp-memory-design.md`). See also `implementation-plan.md`.

Focus: a small set of tools, every response cheap in tokens, and full-text search without an LLM, tuned to find the right thing on the first try.

---

## 1. Principles

1. **Tokens are spent not by the server but by responses and schemas.** We budget both: tool schemas sit in the context permanently, responses are added on every call.
2. **Search finds, read reads.** Search never returns whole notes, only pointers and short snippets. You can read a piece of a note, not the whole file.
3. **The best token is the one that is not spent.** If the snippet from search is enough to answer, `memory_read` is not needed.
4. **Search quality is decided by the index and text analysis, not by a model.** A good tokenizer, stemming for Russian and English, chunks, field weights, tiered queries.
5. **An honest bar.** "Like Google" is impossible: they have clicks, links and ranking models. But on a personal corpus of hundreds or thousands of notes, BM25 with correct text analysis and several fallback tiers works very well. A big gain also comes from the calling model formulating the query itself (see section 4.6).

---

## 2. Toolset (8 tools)

Fewer tools means fewer tokens in schemas and less confusion for the model. Listing and search are merged: `memory_search` without a query works as a list.

| # | Tool | What it does | Response |
|---|---|---|---|
| 1 | `get_instructions(topic?)` | Detailed rules by topic | Markdown ≤ ~1200 tokens |
| 2 | `memory_search(q?, type?, tags?, path_prefix?, since?, limit=5)` | Search; without `q`, a listing by filters | Compact lines, no bodies |
| 3 | `memory_read(path, section?, max_chars=4000)` | Read a note or its section | Text + version |
| 4 | `memory_write(path, body, summary, type?, tags?, aliases?, if_version)` | Create or replace entirely | version + similar notes |
| 5 | `memory_append(path, text, if_version)` | Append to the end (or to a section) | version |
| 6 | `memory_edit(path, old, new, if_version)` | Targeted string replacement | version |
| 7 | `memory_delete(path, if_version)` | Soft delete | confirmation |
| 8 | `get_link(path, section?)` | Web UI link to a note or one section, for the user to open in a browser | URL |

Optionally later: `memory_move(path, new_path)`. For now, renaming is done as write+delete.

### 2.1 Schemas: what they cost

Goal: all memory schemas together ≤ ~1400 tokens (raised from 1200 when `memory_brief`, `memory_log`, `memory_history` and `memory_mark` were added: eight tools became twelve). Rules:
- A tool description is 1-2 sentences. A parameter description is at most one phrase.
- Rules that must take effect are written right here (layer 1 from v0.1), but in telegraphic style.
- Optional parameters have sensible defaults so that the model does not fill them in.

Example (draft):

```
memory_search
  "Search notes. Pass 2-5 keywords (not a question sentence). Without q: list by filters.
   Returns paths and snippets; for the full text call memory_read."
  q: "keywords; several variants allowed, separated by |"
  type, tags, path_prefix, since: filters
  limit: default 5, maximum 15

memory_write
  "Create/replace a note entirely. Run memory_search first: do not create duplicates.
   Do not write secrets. Write only facts provided by the user."
  summary: "one line ≤150 characters"
  if_version: "version from the last read; 'new' for a new note"
```

### 2.2 Response formats (dense, no JSON wrappers)

`memory_search`:
```
3 results (query: "azure функции") 
1. /projects/mcp-memory.md#storage  [project]  upd 2026-12-01  ·  SQLite as the source of truth, export to md...
2. /topics/azure.md#functions  [topic]  upd 2026-11-20  ·  Azure Functions on the consumption plan for webhooks...
3. /areas/shop-app.md#hosting  [area]  upd 2026-11-02  ·  the app backend, hosted on Azure...
```
(The query `azure функции` means "azure functions".)

Each line: `path#section [type] date · snippet ≤ 160 characters`. No score (the model does not need it), no bodies. If there are no results, a single line with a hint: `0 results. Try: other words | without type | q=...` (see the tiers, 4.4).

`memory_read`:
```
/projects/mcp-memory.md  v7  [project]  1840 chars
<text of the section or note>
[truncated: 5200 chars left, use section="…"]
```
At the end of a note, the server may emit a table of contents of sections (only on truncation), so the model immediately knows what to read next.

`memory_write` / `append` / `edit`: a single line `ok v8` plus, only on a write to a new path or on high similarity, up to 3 lines `similar: path (summary)`. The body is never returned.

Version conflict error: returns the current version and the current text so the agent can merge without an extra call. This is the only case in which a write returns a body.

---

## 3. Storage for search: chunks

The key token optimization: **we index and find chunks, not whole notes.**

```sql
notes(id, path UNIQUE, type, title, summary, tags, aliases, version,
      created_at, updated_at, deleted_at)

chunks(id, note_id, ord, heading_path, text, char_start, char_end)
  -- chunk = a section under a heading or a group of lines of ~300-600 characters,
  -- never cut in the middle of a sentence/list

chunks_fts  USING fts5(
  title_s, heading_s, text_s, tags_s, aliases_s,   -- already STEMMED tokens (see 4.1)
  tokenize = "unicode61 remove_diacritics 2",
  prefix   = '2 3 4'
)

chunks_tri  USING fts5(text_raw, tokenize = "trigram")  -- fallback index for typos and substrings
```

Why chunks:
- Search returns exactly the paragraph where the match occurred, not a 5000-character note.
- `memory_read(path, section)` reads exactly that piece.
- Ranking is more accurate: a short chunk with the needed words beats a long note where they are scattered.

For small notes (a profile, a list of 10 lines) the chunk is the whole note.

Indexes are maintained transactionally in the same code as the write (not by triggers with side effects): write the note → re-split into chunks → rebuild FTS records only for changed chunks (compared by text hash).

---

## 4. Full-text search without an LLM

### 4.1 Text analysis (the most important part)

SQLite's built-in tokenizers know nothing about Russian morphology (`porter` is English-only). Without it, "функции", "функцию", "функций" (forms of "function") are three different words. Solution: **we do the analysis in the application and put already normalized tokens into FTS**; the query goes through the same analyzer.

Pipeline (the same for the index and for the query):
1. Unicode normalization (NFKC), lowercase, `ё → е`, diacritics stripping.
2. Tokenization on word boundaries; keep tokens with digits and dots as they are (`.net`, `v2`, `1.5`), and additionally split identifiers such as `snake_case` into parts.
3. Detect the token language by alphabet: Cyrillic → Russian stemmer, Latin → English. Mixed notes work without choosing a language at the document level.
4. Stemming: Snowball for Russian and English (ready-made Snowball ports exist for .NET; choose the specific package at the start and check its license and support).
5. Stop words: a short list for both languages. They can be left in the index (BM25 will downweight them itself), but we strip them from the query, otherwise a question phrase like "что я писал про azure" ("what did I write about azure") turns into noise.
6. Transliteration aliases (optional): `азур ↔ azure` through an explicit `aliases` dictionary on the note, not through automation.

What this gives: "функции/функция/функцию" match each other, Russian and English words in one note do not break each other, and `ё/е` does not get in the way.

### 4.2 Ranking

BM25 in FTS5 with per-column weights (higher weight = more important; in practice we set them in this order):

```
bm25(chunks_fts, title_s=10, heading_s=6, text_s=1, tags_s=8, aliases_s=8)
```

On top of BM25, small multipliers computed in the application over the top-50 candidates (cheap):
- **Freshness**: a soft boost for recently updated notes (exponential decay with a half-life of ~90 days, the contribution is capped so that it does not drown an old exact match).
- **Type**: `profile`/`project` slightly above ordinary topics for general queries.
- **Phrase match**: if the query words are adjacent in the chunk, a boost (checked by positions or a simple window search).
- **Whole match in `path`/`title`**: a strong boost (if someone searches for a name, it must come first).
- **Coverage**: a chunk containing all the query words ranks above a chunk with one rare word.
- **Diversification**: no more than 2 chunks from one note in the top 5, otherwise the results are flooded by a single note.

Weights are chosen not by eye but with a test set (section 6).

### 4.3 Query processing

1. Parse `q`: the `|` separator gives several query variants (OR between variants), quotes give a phrase, `-word` is an exclusion, the rest are words.
2. Run it through the analyzer from 4.1.
3. The last word gets a prefix (`word*`), because the agent often writes truncated words; for the others, an exact stem match.
4. Execute by tiers (4.4).

### 4.4 Query tiers (so that "0 results" is rare)

Each next tier runs only if the previous one returned few (fewer than `limit`) results:

| Tier | Query | Idea |
|---|---|---|
| 1 | All words via AND, FTS on stems | Exact hit |
| 2 | AND over the rarest query words (drop the most frequent) | An extra word in the query must not kill the results |
| 3 | OR over all words, BM25 sorts it out itself | Expansion, but with coverage in the ranking |
| 4 | Trigram index over the raw text | Typos, concatenations, substrings, names |
| 5 | Fuzzy matching of the query words against the index vocabulary (`fts5vocab`) by Levenshtein distance ≤ 1-2, then repeat tier 1 with the corrected words | "azrue" → "azure" |

The results are flagged if tier ≥3 fired (`approx` in the header line), so that the model understands there are no exact hits. If a match was found at tier 4-5, the server may add a hint `did you mean: azure`.

### 4.5 Snippet

- Take the winning chunk and find a window of ~160 characters around the first and densest match of words (positions are computed while analyzing the original text with stem matching, without relying on the built-in `snippet()`, because it would work on the stemmed column).
- The window is cut at word boundaries, with `…` added.
- Highlighting is not needed (tokens), but matches can be wrapped in `«…»` only if it really helps the model; off by default.

### 4.6 Hints for the calling model (cheap and very effective)

Most of the quality comes from the client side, so we build this into the schema and instructions:
- "Pass 2-5 keywords, not a question."
- "Unsure about the wording: give variants via `|`." Example: `q="azure функции | azure functions"`.
- "One search, then decide; do not run 5 similar queries in a row."
- "Found a snippet that answers the question: no need to read the note."
- The note's `aliases` field: when writing, the model adds synonyms and alternative names (one line), and search starts finding the note by any of them. This replaces server-side "understanding of meaning".

### 4.7 What this will not get you (honestly)

- Purely semantic search (a note about "how I wanted to make money" with no words in common) will not work without embeddings. That is phase 2: a local ONNX embedding model (not a generative LLM), hybrid with BM25 via rank fusion (RRF). Enable only if the test set shows failures that cannot be cured by `aliases` and tiers.
- Ranking by behavior (clicks) makes no sense for a single user.

---

## Work tools

- **`memory_brief`**: a project is the notes under `/projects/<name>/`, `/projects/<name>*.md`, or tagged or aliased with the name. The budget (8000 characters by default) is shared: profile, overview (a note named `overview`, `<name>.md` or `-path`, else the latest note that is not a journal), reminders due within 14 days, open checkboxes, then the list of notes; the newest journal sections take what is left (a journal has a date in some `##` heading; a section without one follows the previous section). Outdated notes give nothing but their line in the list.
- **`memory_log`**: optimistic locking is kept but hidden: the server reads, appends and retries. An entry joins the last section if it is today's. Parts are found by name, so any part or the base path works.
- **History**: every overwrite copies the previous state into `revisions` (50 per note) with the client that wrote it. Restore is an ordinary write, so validation applies; the path does not move back.
- **Outdated**: the tag `outdated` plus a line under the title. **Reminders**: `due:YYYY-MM-DD` in an open line; nothing is scheduled or sent.
- Dates use the server's time zone (`TZ`).

## 5. Token budgets (guidelines, verify by measurement)

| Item | Budget |
|---|---|
| Schemas of all tools | ≤ 1400 tokens |
| Server `instructions` | ≤ 2000 characters (~500 tokens) |
| `memory_search` response (5 results) | ≤ 350 tokens |
| `memory_read` default | ≤ ~1200 tokens (4000 characters) |
| Write response | ≤ 20 tokens (+ up to 3 `similar` lines) |
| `get_instructions` | ≤ 1200 tokens at a time, by topic |

Measurement: in tests we log the size of each response in characters and roughly convert to tokens; we flag a regression if a response grew by more than 20% without reason. Session metric: total tool tokens for a typical scenario ("find and extend a note": search → read(section) → append).

Additionally:
- Default `limit=5`, maximum 15; `max_chars` caps any response.
- Truncation is always explicitly marked and includes a hint on how to get the rest.
- Keep `profile` ≤ 300 words so that the agent can read it whole without pain.
- No repeats: a write does not return what was just written.

---

## 6. How to tune search: the test set

Without this, "tuning" is impossible; it would be guesswork.

1. **Golden set.** 30-50 real queries ("what did I decide about storage", "azure функции" ("azure functions"), "the user's stack") and for each the expected path (and preferably the section). It is replenished with real misses.
2. **Metrics.** Recall@5 (was it found in the top 5), MRR (at what position), share of "0 results", average number of tiers.
3. **Run in CI.** A single test that builds the index over fixture notes and computes the metrics. A change to weights or the analyzer is accepted only if the metrics did not drop.
4. **Tune in order.** First text analysis (stemming, normalization), then column weights, then ranking multipliers, then tiers. Change one parameter at a time.
5. **Miss logs.** In `events` we record queries that gave 0 results or hit only tier ≥4. Once a week you review them and extend the golden set or `aliases`.

---

## 7. Implementation plan

**MVP**
- Schema: `notes`, `chunks`, `chunks_fts` (stemmed columns), `events`.
- Text analyzer (normalization, tokenization, Snowball ru+en, stop words), shared by the index and the query.
- Tools: `get_instructions`, `memory_search` (tiers 1-3), `memory_read` (with `section`), `memory_write`, `memory_append`, `memory_edit`, `memory_delete`.
- Chunker by headings.
- Golden set of 20 queries and a metrics script.
- stdio mode, connection to Claude Code, canary test for `instructions`.

**Phase 1**
- Trigram index and fuzzy tiers 4-5.
- Column weights and ranking multipliers chosen by metrics.
- "did you mean" hints, the `approx` flag.
- HTTP transport, OAuth, deployment, export to markdown.
- Token measurement on typical scenarios.

**Phase 2 (if metrics show failures)**
- Embeddings and hybrid rank fusion.
- Revisions and rollback.

---

## 8. Open decisions

1. Which Snowball package for .NET to use (check support and license) and whether lemmatization is needed as a better option than stemming for Russian. For personal notes, stemming is usually enough.
2. Whether match highlighting in snippets is needed. No by default.
3. Chunk size: start by splitting on headings, with a limit of ~600 characters; adjust by metrics.
4. Languages: currently Russian and English. Whether another one such as German is needed; it is added as a third analyzer branch.
5. The freshness half-life of 90 days is a starting value, to be tuned by tests.
