# Memory: searching

`memory_search(q, type?, tags?, path_prefix?, since?, limit=5)`

- Pass 2-5 keywords, not a question. Bad: `what did I write about azure functions hosting`. Good: `azure functions hosting`.
- Unsure about wording? Give variants separated by `|`: `azure functions | функции azure | serverless`.
- `"quoted phrase"` matches words next to each other; `-word` excludes a word.
- Russian and English are both stemmed: word forms match (`функции` finds `функцию`). Typos are tolerated, but the result is marked `approx`.
- Last word also matches as a prefix (`архит` finds `архитектор`).
- No `q`: lists notes by filters, newest first. Use `path_prefix="/projects"` or `type="list"`, `since="7d"` (also `YYYY-MM-DD`, `2w`, `3m`).
- Result line: `path#section [type] upd date · snippet`. If the snippet answers the question, do not read the note.
- `0 results`: try other words or synonyms, fewer words, drop filters. One or two retries, then tell the user nothing was found. Do not run many similar searches in a row.
- `approx` in the header means there was no exact match: check the snippets before trusting them. `did you mean:` suggests a corrected word.

`memory_read(path, section?, max_chars=4000)`
- `path#section` from search results can be passed as `path="/a.md#section"` or with `section`.
- Output is cut at `max_chars` with a note and a list of sections: read the one you need.
