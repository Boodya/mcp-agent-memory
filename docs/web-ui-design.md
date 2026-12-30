# Web UI: read and edit notes, search and see the links between them

A graphical way to read and write the memory without going through an AI chat. Embedded in the same binary, served by `mcp-memory serve` next to `/mcp`.

## Principle: a read model, not a new storage

The memory stays exactly as flexible as it is. The UI changes **nothing** in the schema, the tools or the instructions that agents depend on, and writes through the same store methods as they do.

| Concern | Decision | Why it keeps the memory flexible |
|---|---|---|
| Links between notes | **Derived** from the markdown: `[text](/path.md#section)` (what the importer already writes) and `[[wikilinks]]` (path, title or alias) | No new field, no required structure. Notes that do not link to anything are still first-class; the graph only gets richer as links appear |
| Backlinks, orphans, broken links, related notes | Computed from the same derived link set and from tags | Nothing to keep in sync; delete the UI and the data is untouched |
| Topics and sections | Existing `type`, `tags`, folder segments of `path` | Faceted browsing over fields that already exist |
| Storage | No new tables. The link graph is rebuilt in memory from `notes` and cached by a cheap fingerprint (`count`, `max(updated_at)`, `sum(version)`) | A personal memory is small; a rebuild is milliseconds; no migration, no drift |
| Writes | The same `Put`/`Delete` with the version the edit started from, so conflicts with agents are handled by the existing optimistic locking; validation, limits and secret detection are identical | One writer path |
| Agents section | Writes only to the hub tables ([agent-hub.md](./agent-hub.md)) | Hub data never mixes with notes |

## Serving and security

- Everything lives under `/ui/` (pages) and `/ui/api/` (JSON). `/mcp` and `/healthz` are untouched. `--no-ui` turns the UI off.
- A public deployment must opt in at the reverse proxy: forward `/ui/*` explicitly. The current Caddy config forwards only `/mcp`, so the UI is not exposed until you add the route.
- Password login (for a public host): `mcp-memory ui-passwd --user NAME` stores a salted PBKDF2-HMAC-SHA256 hash (600k iterations, stdlib only) in `<data>/ui-credentials.json` (0600); the password is read from stdin, never from argv. Once a login exists it is the only way into the UI: the token no longer opens the login form. Failed attempts are limited per client address (6 per 15 minutes; the address comes from `X-Forwarded-For` when the proxy is on loopback), unknown users and wrong passwords cost the same time, and sessions are bound to the stored hash, so a password change signs everybody out.
- Token login (local use, no login configured): paste the bearer token once. The server answers with a signed, `HttpOnly`, `SameSite=Strict` (and `Secure` over HTTPS) cookie. The cookie is an HMAC of an expiry time keyed by the token, so rotating the token logs everyone out. `mcp-memory ui` opens `http://127.0.0.1:8765/ui/#token=...`; the fragment never reaches the server or its logs, and the page exchanges it for the cookie and removes it from the address bar.
- `Authorization: Bearer` also works on the JSON API (curl, scripts).
- Strict CSP: scripts and styles only from `self`, **no external images** (a note written by an agent could otherwise phone home through an image URL when you open it), no framing, no inline script.
- Note bodies are untrusted input: markdown-it with raw HTML disabled, then DOMPurify.
- Libraries are vendored and embedded: no CDN, works offline, one binary.
- Installable (PWA): `manifest.webmanifest`, `sw.js` and the icons in `static/img/` are public static files (a browser fetches them without the session cookie). The service worker (scope `/ui/`) caches only the app shell and static assets, network first so a deploy shows up at once; it never touches `/ui/api/`, so no note content is stored on the device. CSP adds `manifest-src` and `worker-src` for `self`. The icon is regenerated from `static/img/icon.svg` (PNG sizes 192/512, a full-bleed maskable 512 and a 180 px Apple touch icon).

## Editing

- **Calls**: `POST note/save` (version 0 creates; `from` moves a note to `path`; absent `tags`/`aliases` keep the stored ones, empty lists clear them), `POST note/delete`, `GET trash`, `POST trash/restore`. Writes require a JSON content type and a same-origin request, and are logged in `events` with the client `web-ui`.
- **Conflicts**: a stale version is answered with 409 and the current note. The editor keeps the typed text and offers to save over the new version or to take it.
- **Moving** changes the path only; links in other notes are not rewritten (the editor warns when there are backlinks).
- **Delete** is soft. Trash lists the 200 latest deleted notes; restore is refused while another note uses the path.
- **Drafts** live in page memory only: they survive navigation and a sign-in prompt, a reload asks first, and nothing is written to the device.

## Link extraction rules

- Fenced code blocks and inline code are ignored.
- `[text](/projects/x.md#sec)` and relative `[text](../x.md)` resolve to a note path. `http(s)://`, `mailto:` and images are not note links.
- `[[Target]]`, `[[Target#section]]`, `[[Target|label]]` resolve in this order: exact path, then a **unique** match on file name, title or alias. An ambiguous or unknown target is reported as broken, never guessed.
- Self links are ignored. Several links between the same pair collapse into one edge with a count and up to three contexts (the line the link sits on), shown as backlink context.

## What the UI shows

- **Editor** (`/ui/note/<path>?edit=1`, `/ui/new`): summary, type, path (suggested from the folder and the first heading for a new note), tags, aliases, markdown with preview, size counter, `Ctrl+S`.
- **Trash**: deleted notes with a restore button.
- **History** (`?history=1` on a note): earlier versions with author, diff against the current text, restore.
- **Home** also has a quick capture box (to `/inbox.md`) and the reminders. A note can be marked outdated from its page.
- Calls for these: `GET due|history|revision`, `POST capture|note/mark|history/restore`.
- **Home**: counts, recently updated, notes with no links (orphans), broken links, top tags, type mix.
- **Notes**: filter by type, tag and folder, sort by updated or title, a compact list that is also the text alternative to the graph.
- **Note**: rendered markdown (GFM tables, task lists, code highlighting, heading anchors that match the `path#section` hits of `memory_search`), table of contents, metadata, outgoing links, backlinks with context, related notes by shared tags, a local graph.
- **Graph**: force-directed canvas, colour by type (validated categorical palette, legend doubles as a filter), size by connections, labels for hubs and on hover, tag hubs on demand, zoom and pan, focus on one note with 1-3 hops.
- **Search**: `Ctrl+K` palette and a results page, backed by the same staged search the agents use, with section anchors and highlighted terms.

## Code layout

```
src/internal/graph/     link extraction, resolution, graph + cache (pure functions, unit tested)
src/internal/webui/     embedded static app + JSON API + session cookie
  static/               index.html, css/, app/ (ES modules), vendor/ (bundled libraries)
  vendor-src/           package.json + build.mjs to regenerate vendor/ (not needed to build the Go code)
```

## Later

- Revisions view once revisions exist.
- Semantic "similar notes" edges once embeddings exist.
