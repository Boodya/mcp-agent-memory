# Memory: note types

Pick the `type` that fits; it is used for filtering and ranking.

| type | use for | notes |
|---|---|---|
| `profile` | who the user is, preferences, working style | exactly one note, `/profile.md`, max 300 words |
| `project` | a live project: status, decisions, next steps | `/projects/<name>.md`; keep decisions with the reason |
| `area` | an ongoing responsibility or domain | `/areas/<name>.md` |
| `topic` | knowledge on a subject | `/topics/<name>.md` |
| `person` | a person and how to work with them | `/people/<name>.md` |
| `list` | checklists | see topic `lists` |
| `idea` | ideas not yet a project | `/ideas/<name>.md` |

Default type is `topic`. When a note changes nature (an idea becomes a project), write the new content to the new path and delete the old one.
