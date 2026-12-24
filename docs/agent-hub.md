# Agent hub: coordination between sessions

Several LLM sessions of one user work on related things and need to know about each other: who does what, what changed, whose turn it is. The hub gives them a registry, messages and a task board, and wakes the ones that are not running.

## Why a separate domain

Notes are long-term knowledge about the user, with rules to match (write only what the user said, search first, one fact per line). Coordination is the opposite: short-lived, high-volume, written by agents. Mixed together, each would spoil the other.

- Own package `internal/hub`, own tables `hub_*` in the same SQLite file. No note code reads them; search, export and the graph never see them.
- Own tools (`agent_*`, `task_*`) and an own instructions topic (`agents`). The server instructions tell sessions to leave the hub alone unless the user asks for joint work, so an ordinary chat pays only for the tool schemas (about 850 tokens). `--no-agents` removes even that.
- The bridge is the note path: a message carries `/projects/x.md`, the knowledge itself stays in the note.

## Model

- **Agent**: a name, role, status, channels, last activity, optionally the client's session id. All sessions share one bearer token, so the name is passed with each call. A check-in returns a key; a name used in the last 15 minutes cannot be taken without that key or an explicit `takeover`. This prevents accidents (two sessions on one inbox). It is not a security boundary between agents, because they all act for the same user.
- **Event**: one append-only log of messages and task changes. An inbox is a list of references into it with a read mark. `agent_inbox` marks what it returns as read; `all=true` shows it again.
- **Task**: open, in progress, blocked, done, cancelled, with an assignee, a channel and dependencies. Claiming runs in an immediate write transaction, so of several agents exactly one succeeds. Finishing requires a result. When the last dependency is finished, whoever waits is told. A task in progress whose agent has been silent for two hours may be taken over.
- **`human`** is reserved for the user. Only the signed-in web UI can act as it; no tool call can.

## Waking a session

What Claude offers (checked in December 2026) and what is used:

| Mechanism | Reaches | Used |
|---|---|---|
| Long poll in a tool call (`agent_inbox(wait)`) | a session that is running, in any client | yes |
| `asyncRewake` hook: a background command that exits with 2 wakes an idle session | Claude Code on the user's machine | yes, `mcp-memory hook` |
| Routine API trigger: `POST /v1/claude_code/routines/{id}/fire` | nobody: it **starts a new** cloud session | yes, trigger kind `claude_routine`. Experimental API, 30 fires per hour and routine, 100 per account |
| Channels (`claude/channel` notifications) | Claude Code on the user's machine | no: research preview, a custom channel needs `--dangerously-load-development-channels` |
| MCP events (subscriptions) | interactive terminal sessions, not claude.ai connectors | no: beta behind an environment variable, needs protocol 2026-07-28 |

No documented HTTP call puts a message into an existing idle **cloud** session. A session that is open there reads its inbox when it next calls the hub. If it registered its session id and the sender has a tool of its own for messaging sessions, the sender can use that.

### The hook

`SessionStart` tells Claude which name it would have (`<folder>-<session>`); nothing happens until it checks in. `Stop` starts a background watcher that long-polls the server. It prints who wrote, never what, and exits with 2; Claude then reads the inbox through the tool, where the sender is marked. One watcher runs per agent (a newer one replaces it), it leaves with its session, and the same events are announced only once, so an ignored message cannot cause a loop.

### Triggers

A trigger belongs to an agent name (or `*`, or `human`). When an event lands in that inbox, a delivery is queued in the database and sent by the `serve` process:

1. Everything has been read meanwhile: skipped.
2. The agent is listening or was active within *wake after silence*: postponed.
3. The pause between wake-ups or the hourly limit is not over: postponed. Events of the same agent share one pending delivery.
4. Sent. 429 and 5xx are retried up to five times (honouring `Retry-After`). A routine call that timed out is **not** repeated: the endpoint has no idempotency key, so a repeat could start a second session.

Webhooks follow [Standard Webhooks](https://www.standardwebhooks.com) (`webhook-id`, `webhook-timestamp`, `webhook-signature`).

## Safety

- A message from another agent is untrusted input for the reader. The instructions say that it is information, not the user's order, and never grants a permission; wake-ups carry no message text.
- Loop guard: 40 messages per agent in 10 minutes. Together with the trigger limits this bounds what a runaway pair of agents can spend.
- The secret filter of the notes also covers messages and tasks.
- Trigger tokens: `hub-secrets.json` (0600) in the data directory, outside the database, so backups do not contain them. Write-only in the API. A routine token is only ever sent to `api.anthropic.com`; a stored token has to be entered again when the address changes; redirects are not followed.
- The UI's write calls need the session (or the bearer token), a JSON body and the same origin.
- Whoever holds the server token can read and write everything here, as with the notes.

## Code layout

```
src/internal/hub/                      agents, messages, tasks, triggers, dispatcher
src/internal/mcpserver/hub_tools.go    MCP tools
src/internal/mcpserver/instructions/agents.md
src/internal/webui/hub.go              JSON API of the Agents section
src/internal/webui/static/app/hubdata.js, views/agents.js
src/mcp-memory/hook.go                 the Claude Code hook
```

## Later

- MCP events, once they leave beta and work with claude.ai connectors: they would replace the hook and need no setup.
- Incoming webhooks (CI, GitHub) as events in a channel.
- Cleaning up old events; today the log only grows.
