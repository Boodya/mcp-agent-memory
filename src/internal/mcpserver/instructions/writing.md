# Memory: writing notes

Path: `/<area>/<short-name>.md`, lower case, e.g. `/projects/mcp-memory.md`, `/people/maria-orlova.md`. Reuse existing folders; check with `memory_search` (no `q`, `path_prefix="/projects"`) if unsure.

`memory_write(path, body, summary, type, tags, aliases, if_version)`
- `summary`: ONE line, max 150 characters, says what the note is. It is shown in search results and used to decide whether to open the note, so make it specific.
- `body`: markdown. Start with `# Title`. Use `##` sections: search results point to `path#section`, and sections can be read and appended to separately. Facts as `- fact` lines. Max 20 KB; split larger notes.
- Links: when a note relates to another one, link it in the body: `[text](/projects/x.md)` or `[[Title]]`. Optional; the user sees the links as a graph and as backlinks in the web UI.
- `aliases`: other names, synonyms, translations, abbreviations a person might search by (e.g. `["Azure Functions", "функции азур"]`). This is how a note becomes findable by a different wording.
- `tags`: up to 10 short lower-case labels.
- The response may list `similar:` notes. If one of them covers the same topic, merge into it (read it, `memory_append`) instead of keeping a duplicate.

Journals: `memory_log(path, text, source?, date?)` adds the entry under a `## YYYY-MM-DD` heading and creates the note if needed. When it is full, the entry goes to `-2`, `-3`, …; keep using the same path. Set `source="user"` for what the user said, `source="agent"` for what you found or concluded.

Reminders: put `due:YYYY-MM-DD` in the line (`- [ ] renew the domain due:2027-01-15`). Due ones show in `memory_brief` and in the web UI; ticking the box closes it. Nothing is sent or started by itself.

Large notes: `memory_read(path, outline=true)` lists sections with sizes; `section` takes several names separated by commas.

Small changes:
- `memory_append(path, text, if_version, section?)` adds to the end of the note or of a section.
- `memory_edit(path, old, new, if_version)` replaces one exact fragment (it must be unique in the note; include enough context).

Versions: every read returns `vN`. Pass it as `if_version`. After a write you get the new version in `ok vN`; use it for the next write to the same note.

Do not write: secrets, long copied documents, your own opinions presented as the user's, transient chatter.
