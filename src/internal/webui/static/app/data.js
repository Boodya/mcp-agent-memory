// Shared index of all notes (metadata only), refreshed on demand.
import { useState, useEffect } from '../vendor/ui.js';
import { api } from './api.js';
import { folderOf, TYPE_ORDER } from './util.js';

const state = { loaded: false, loading: false, error: null, at: 0, notes: [], broken: [], edges: 0, byPath: new Map(), tags: [], folders: null, types: [] };
const subs = new Set();
const emit = () => subs.forEach((f) => f());

function derive(res) {
  const byPath = new Map(res.notes.map((n) => [n.path, n]));
  const tagCount = new Map();
  for (const n of res.notes) for (const t of n.tags) tagCount.set(t, (tagCount.get(t) || 0) + 1);
  const tags = [...tagCount].map(([tag, count]) => ({ tag, count })).sort((a, b) => b.count - a.count || a.tag.localeCompare(b.tag));
  const root = { name: '', path: '', count: 0, kids: new Map() };
  for (const n of res.notes) {
    const dir = folderOf(n.path);
    let node = root;
    node.count++;
    let acc = '';
    for (const seg of dir.split('/').filter(Boolean)) {
      acc += '/' + seg;
      if (!node.kids.has(seg)) node.kids.set(seg, { name: seg, path: acc, count: 0, kids: new Map() });
      node = node.kids.get(seg);
      node.count++;
    }
  }
  const typeCount = new Map();
  for (const n of res.notes) typeCount.set(n.type, (typeCount.get(n.type) || 0) + 1);
  const types = [...new Set([...TYPE_ORDER, ...typeCount.keys()])].map((type) => ({ type, count: typeCount.get(type) || 0 }));
  return { byPath, tags, folders: root, types };
}

// A call during a running refresh asks for one more round, so that the promise
// always resolves with data fetched after the call (saving relies on this).
let pending = null;
let again = false;
export function refresh() {
  if (pending) { again = true; return pending; }
  state.loading = true; emit();
  pending = (async () => {
    do {
      again = false;
      try {
        const res = await api.notes();
        Object.assign(state, { notes: res.notes, broken: res.broken || [], edges: res.edges, error: null, loaded: true, at: Date.now() }, derive(res));
      } catch (e) {
        state.error = e.message;
      }
    } while (again);
    pending = null; state.loading = false; emit();
  })();
  return pending;
}

export function useIndex() {
  const [, tick] = useState(0);
  useEffect(() => {
    const f = () => tick((x) => x + 1);
    subs.add(f);
    if (!state.loaded && !state.loading) refresh();
    return () => subs.delete(f);
  }, []);
  return state;
}

// Notes change while the page is open (agents write all the time): refresh when it regains focus.
document.addEventListener('visibilitychange', () => {
  if (!document.hidden && state.loaded && Date.now() - state.at > 30000) refresh();
});
