# mcp-memory

[![CI](https://github.com/Boodya/mcp-agent-memory/actions/workflows/ci.yml/badge.svg)](https://github.com/Boodya/mcp-agent-memory/actions/workflows/ci.yml)
[![Build Windows](https://github.com/Boodya/mcp-agent-memory/actions/workflows/build-windows.yml/badge.svg)](https://github.com/Boodya/mcp-agent-memory/actions/workflows/build-windows.yml)

Personal long-term memory for LLM agents, as an [MCP](https://modelcontextprotocol.io) server. One binary, one SQLite file, no cloud, no LLM on the server side. Works with any MCP client: GitHub Copilot, Claude, Cursor, Codex and others.

- Markdown notes with sections, tags and aliases, found by full-text search (BM25, Russian and English stemming, typo tolerance).
- 12 small tools and compact answers to keep token use low.
- Journals that split themselves when full, a one-call project brief, version history with restore, reminders, outdated marks. No model runs on the server.
- Optimistic locking, secret detection, soft delete, markdown export, backups.

## Quick start: connect it to your LLM client

The server talks to the client over **stdio**: the client launches `mcp-memory stdio` itself, so there is nothing to host and no port to open. Setup is two steps.

### 1. Get the binary

Download the Windows build from the [latest release](https://github.com/Boodya/mcp-agent-memory/releases/tag/latest) (`mcp-memory-windows-amd64.zip`, or `-arm64` for Windows on ARM) or a versioned archive for Linux, macOS and Windows from [Releases](https://github.com/Boodya/mcp-agent-memory/releases). Unpack it to a permanent folder, for example `C:\Tools\mcp-memory\mcp-memory.exe` (Windows) or `/usr/local/bin/mcp-memory` (Linux, macOS). To build from source, see [Build from source](#build-from-source).

Check that it runs:

```
mcp-memory version
```

In the examples below, replace the `command` path with the real location of the binary. On Windows, escape backslashes in JSON (`C:\\Tools\\mcp-memory\\mcp-memory.exe`).

### 2. Register the server in your client

The memory database is created on first start in `~/.mcp-memory/memory.db`. To keep it somewhere else (a synced folder, another drive), add `"--db", "<path to memory.db>"` to `args`, for example `["stdio", "--db", "D:\\notes\\memory.db"]`. All clients that use the same file share the same memory.

#### GitHub Copilot in VS Code

Open the command palette, run **MCP: Open User Configuration** (or create `.vscode/mcp.json` in a workspace to share the setup with a project) and add:

```json
{
  "servers": {
    "memory": {
      "type": "stdio",
      "command": "C:\\Tools\\mcp-memory\\mcp-memory.exe",
      "args": ["stdio"]
    }
  }
}
```

Save the file and click **Start** above the server entry (or run **MCP: List Servers**). Then open Copilot Chat, switch to **Agent** mode, and enable the `memory` tools in the tools picker. Shortcut: `mcp-memory install vscode --apply` writes this entry for you.

#### GitHub Copilot CLI

Run `/mcp add` in an interactive session, or edit `~/.copilot/mcp-config.json`:

```json
{
  "mcpServers": {
    "memory": {
      "type": "local",
      "command": "/usr/local/bin/mcp-memory",
      "args": ["stdio"],
      "tools": ["*"]
    }
  }
}
```

Restart the CLI and check the server with `/mcp`.

#### Claude Code

```
claude mcp add --scope user memory -- /usr/local/bin/mcp-memory stdio
```

`--scope user` makes the server available in every project; use `--scope project` to store it in the repository's `.mcp.json` instead. Check with `claude mcp list` or `/mcp` inside a session. Shortcut: `mcp-memory install claude-code --apply`.

#### Claude Desktop

Open **Settings → Developer → Edit Config** (the file is `%APPDATA%\Claude\claude_desktop_config.json` on Windows and `~/Library/Application Support/Claude/claude_desktop_config.json` on macOS) and add:

```json
{
  "mcpServers": {
    "memory": {
      "command": "C:\\Tools\\mcp-memory\\mcp-memory.exe",
      "args": ["stdio"]
    }
  }
}
```

Fully quit and restart Claude Desktop. Shortcut: `mcp-memory install claude-desktop --apply`.

#### Cursor

Edit `~/.cursor/mcp.json` (or `.cursor/mcp.json` in a project), or use **Settings → MCP → Add new MCP server**:

```json
{
  "mcpServers": {
    "memory": {
      "command": "C:\\Tools\\mcp-memory\\mcp-memory.exe",
      "args": ["stdio"]
    }
  }
}
```

Shortcut: `mcp-memory install cursor --apply`.

#### OpenAI Codex CLI

Add to `~/.codex/config.toml`:

```toml
[mcp_servers.memory]
command = "/usr/local/bin/mcp-memory"
args = ["stdio"]
```

#### Gemini CLI

Add to `~/.gemini/settings.json`:

```json
{
  "mcpServers": {
    "memory": {
      "command": "/usr/local/bin/mcp-memory",
      "args": ["stdio"]
    }
  }
}
```

#### Any other MCP client

Any client that supports MCP servers over stdio (Windsurf, Cline, Zed, Continue, JetBrains AI Assistant and others) needs the same three values: a **command** (the path to the binary), **args** `["stdio"]` and, optionally, `"--db", "<path>"`. Look for the client's "MCP servers" setting and copy the JSON or TOML shape it expects. If the client supports remote servers only, see [Remote use](#remote-use).

### 3. Verify

Ask the model: *"Call get_instructions from the memory server and tell me what it says."* If it answers with the server's rules, the connection works. Then try *"Remember that my favourite editor is Vim"* followed by *"What is my favourite editor?"*. The model should write a note and then find it.

### 4. Tell the model to use it (recommended)

Add one or two lines to the client's custom instructions (for example `.github/copilot-instructions.md` or the Copilot "personal instructions", `CLAUDE.md`, Cursor rules, `AGENTS.md`):

> For long-term notes use the `memory` MCP server. Call `get_instructions` at the start of a session, search memory before answering, and save durable facts and decisions that I confirm.

Everything else is explained to the model by the server itself.

### Troubleshooting

- **The server does not start.** Run the same command in a terminal: `mcp-memory stdio` should wait silently for input (Ctrl+C to exit). A wrong path or a missing execute permission (`chmod +x`) is the usual cause.
- **The tools do not appear.** Restart the client after changing its config. In VS Code, check **MCP: List Servers** and **Show Output** for errors, and make sure Copilot Chat is in Agent mode.
- **After rebuilding the binary on Windows** the old process keeps the file locked. Restart the MCP server in the client, or use `src\build.ps1`, which renames the running copy aside.
- **Several clients, one database.** Point all of them to the same `--db` path. Writes use optimistic locking, so concurrent clients are safe.

## Design notes

[Design document](docs/mcp-memory-design.md), [tools and search](docs/mcp-memory-tools-and-search.md), [implementation plan](docs/implementation-plan.md).

## Build from source

Requires Go 1.26+. On Windows the script builds a stable path, `src\bin\mcp-memory.exe`, that you can reference from a client config and rebuild at any time (a running copy is renamed aside, restart the MCP server to pick up the new build):

```
powershell -File src\build.ps1
```

Elsewhere:

```
git clone https://github.com/Boodya/mcp-agent-memory
cd mcp-agent-memory/src
go build -o mcp-memory ./mcp-memory   # use -o mcp-memory.exe on Windows
```

## Install helper and shared HTTP server

The `install` command prints (or, with `--apply`, writes) the client configuration shown above:

```
mcp-memory install claude-code --apply      # or: vscode, cursor, claude-desktop
```

Without `--apply` it prints the config snippet instead. Restart the client afterwards.

To run one shared local server instead (several clients, one process):

```
mcp-memory serve                            # http://127.0.0.1:8765/mcp, bearer token auth
mcp-memory install vscode --http --apply    # writes the URL and the token into the client config
```

For a client that you configure by hand, use the URL `http://127.0.0.1:8765/mcp` and the header `Authorization: Bearer <token>`. For example, in VS Code:

```json
{
  "servers": {
    "memory": {
      "type": "http",
      "url": "http://127.0.0.1:8765/mcp",
      "headers": { "Authorization": "Bearer <token>" }
    }
  }
}
```

or in Claude Code: `claude mcp add --transport http memory http://127.0.0.1:8765/mcp --header "Authorization: Bearer <token>"`.

The token lives in the data directory (`mcp-memory token` prints it). Data directory: `~/.mcp-memory` (`--data` or `MCP_MEMORY_HOME` to change it); the database is `memory.db`. To put the SQLite file anywhere, pass `--db PATH` (or `MCP_MEMORY_DB`); the token and backups then live in that file's folder. `install` passes `--db` / `--data` on to the client config, so for example `mcp-memory install vscode --db D:\notes\memory.db --apply` makes the client run `mcp-memory stdio --db D:\notes\memory.db`.

## Tools for long work

| Tool | |
|---|---|
| `memory_brief(project)` | preferences, overview, due reminders, open items, latest journal entries and the list of notes, within a character budget |
| `memory_log(path, text, source)` | dated journal entry without reading or a version; a full note continues in `-2`, `-3`, …; `source` marks what the user said versus what the agent concluded |
| `memory_history(path, version, restore)` | the last 50 earlier versions of a note with their authors: list, diff, restore |
| `memory_mark(path, outdated, replaced_by)` | says a note no longer holds: it sorts last in search and stays out of briefs |

`memory_read` also lists sections with sizes (`outline`) and reads several at once. A line with `due:YYYY-MM-DD` is a reminder, shown in briefs and on the web UI home page until its checkbox is ticked. Thoughts captured in the web UI wait in `/inbox.md` for a session to sort them.

## Web UI

`mcp-memory serve` also serves a browser interface at `http://127.0.0.1:8765/ui/`, embedded in the same binary: write, edit, move and delete notes, browse by type, folder and tag, search (the same engine the agents use), read notes rendered as markdown, and see how notes link to each other (backlinks, a graph, unlinked and broken links).

```
mcp-memory serve
mcp-memory ui          # opens the browser already signed in (the token travels in the URL fragment, never to the server)
```

By default you sign in with the server token (`mcp-memory token`). To use a login and password instead, for example on a public host, run `mcp-memory ui-passwd --user NAME` and type the password on stdin (it is never taken from the command line). Only a salted PBKDF2 hash is stored, in `ui-credentials.json` in the data directory; once set, it is the only way into the UI, failed attempts are rate-limited per client address, and changing the password signs everyone out. `--clear` removes it. `Ctrl+K` opens quick search.

Editing covers the whole note (text with preview, summary, type, tags, aliases, path). Saves go through the same validation, secret detection and version lock as the agents' tools: if an agent changed the note while you were typing, you choose which text to keep. Deleted notes go to the **Trash**, from where they can be restored. Links are derived from the markdown, either `[text](/projects/x.md#section)` or `[[Title]]` (a path, title or alias). A note that links to nothing is fine. `--no-ui` turns the interface off. Design notes: [docs/web-ui-design.md](docs/web-ui-design.md).

The `get_link` tool returns the UI address of a note (or of one section), so you can ask the assistant in chat for a link to a report and open it. The origin comes from `--public-url` (or `$MCP_MEMORY_PUBLIC_URL`); without it, it is taken from the `Host` and `X-Forwarded-Proto` headers of the request, which a reverse proxy such as Caddy sets.

The UI is an installable web app (PWA): over HTTPS, Chrome on Android offers **Install app** in its menu, and the UI then opens full screen from the home screen like any other app. The service worker caches only the public static files (scripts, styles, icons); notes and API responses are never stored on the device.

On a public host the UI is exposed only if your reverse proxy forwards `/ui/*`. Note bodies are treated as untrusted: raw HTML is not rendered, output is sanitized, and a strict Content-Security-Policy blocks external images and scripts.

## Agent hub: several sessions working together

The same server can coordinate several LLM sessions (Claude Code, claude.ai, cloud sessions, any MCP client). They register under a name, write to each other, share a task board, and get woken when something arrives. You watch and take part in the **Agents** section of the web UI. Hub data lives in its own tables and never mixes with your notes. `--no-agents` turns it off.

Tools: `agent_checkin`, `agent_send`, `agent_inbox` (can wait for news), `task_create`, `task_update` (claiming is atomic), `task_list`. To start, tell each session: *Join the agent hub as "backend" in the channel "myproject"*.

How a session learns that something arrived:

| Session | How it is woken | Setup |
|---|---|---|
| Any session that is working or waiting | Every hub call reports unread messages; `agent_inbox(wait=50)` returns at once when one arrives | none |
| Claude Code open on your computer, idle | A background hook waits at the server and wakes the session | `mcp-memory hook --print-config` prints the hooks for `~/.claude/settings.json`; for a remote server add `--url https://host --token-file FILE` |
| Nobody is running | A **trigger** calls the API of a Claude scheduled task (routine), which starts a new cloud session for that agent name | web UI, Agents, Triggers |
| You | A **trigger** for `human` posts signed JSON to any webhook (Telegram bot, n8n, ...) | web UI, Agents, Triggers |

Triggers wake an agent only if it still has unread events and has been silent for a while; bursts are merged, and there is a pause between wake-ups and an hourly limit. Every cloud session uses your Claude subscription. Trigger tokens are kept in `hub-secrets.json` in the data directory, not in the database, and are never shown again. Design notes and limits: [docs/agent-hub.md](docs/agent-hub.md).

## Commands

| Command | |
|---|---|
| `serve`, `stdio` | run the server over HTTP or stdio (`--no-agents` leaves out the agent hub; `--canary WORD` adds a code word to the server instructions to test which clients deliver them; `--no-ui` skips the web UI) |
| `ui` | open the web UI of a running server in the browser, signed in (`--print` prints the URL instead) |
| `ui-passwd --user NAME` | set the web UI login; the password is read from stdin or `MCP_MEMORY_UI_PASSWORD` (`--clear` removes it) |
| `hook` | run by Claude Code hooks: wakes an idle session when the agent hub has something for it (`--print-config` prints the settings) |
| `install <client>` | print or write client configuration |
| `export --out DIR` | all notes as `.md` files with YAML front matter |
| `import DIR [--map FILE] [--dry-run] [--overwrite]` | import a folder of legacy markdown notes (`**Last updated:**` / `**Tags:**` header): maps folders to `/people`, `/projects`, `/areas`, `/topics`, ...; splits notes over 20 KB along headings; rewrites links between notes; redacts secrets; keeps original timestamps. Safe to re-run (existing notes are skipped, `--overwrite` refreshes them). `--map` is a JSON file with `skip` and per-note `notes` overrides (`path`, `type`, `summary`, `tags`, `aliases`) |
| `backup` | consistent copy of the database |
| `search <query>` | run a search from the command line (shows stage and scores) |
| `misses` | searches that found nothing or only approximately: material for `aliases` and the golden test set |

## Remote use

Claude web and mobile need a public HTTPS endpoint. This build is local-first: run a separate instance behind your own TLS and auth (`src/Dockerfile` is provided: `docker build -t mcp-memory src`), or use a tunnel.

## Development

```
cd src
go test ./...
```

The web UI is plain ES modules in `src/internal/webui/static` (no build step for the Go binary). Its third-party libraries are bundled once into `static/vendor`; to update them run `npm install && npm run build` in `src/internal/webui/vendor-src` and commit the result (see [THIRD_PARTY.md](src/internal/webui/THIRD_PARTY.md)).

Search quality is guarded by `src/internal/search/search_test.go` over [src/testdata/golden.json](src/testdata/golden.json): add real misses from `mcp-memory misses` there.
