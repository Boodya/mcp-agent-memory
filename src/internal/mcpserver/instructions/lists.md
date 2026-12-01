# Memory: lists

Notes of type `list` hold checklists (shopping, todo, reading list), one per topic: `/lists/shopping.md`.

Format:
```
# Shopping
- [ ] milk
- [x] coffee
```
- Add an item: `memory_append(path, "- [ ] bread", if_version)`.
- Tick an item: `memory_edit(path, "- [ ] milk", "- [x] milk", if_version)`.
- Remove an item: `memory_edit(path, "- [ ] milk\n", "", if_version)`.
- Several actions at once: read the list once, then do one `memory_write` with the whole new body.
- Before creating a list, look for an existing one: `memory_search(type="list")`.
- Do not delete finished items unless the user asks; ticking is enough.
