// Ctrl/Cmd+K: instant title matches merged with the server's full-text search.
import { html, useState, useEffect, useMemo, useRef } from '../vendor/ui.js';
import { api } from './api.js';
import { useIndex } from './data.js';
import { noteHref, href, navigate } from './router.js';
import { Icon } from './icons.js';
import { TypeDot, Highlight, plain, debounce } from './util.js';

const score = (n, q) => {
  const t = n.title.toLowerCase(), p = n.path.toLowerCase();
  if (t === q) return 100;
  if (t.startsWith(q)) return 80;
  if (t.includes(q)) return 60;
  if (n.aliases.some((a) => a.toLowerCase().includes(q))) return 55;
  if (p.includes(q)) return 40;
  if (n.tags.some((x) => x.includes(q))) return 30;
  return 0;
};

export function Palette({ onClose }) {
  const ix = useIndex();
  const [q, setQ] = useState('');
  const [hits, setHits] = useState([]);
  const [i, setI] = useState(0);
  const input = useRef(null);
  const listRef = useRef(null);

  const runSearch = useMemo(() => debounce((v) => {
    if (!v.trim()) { setHits([]); return; }
    api.search(v, { limit: 8 }).then((r) => setHits(r.hits)).catch(() => setHits([]));
  }, 140), []);
  useEffect(() => { input.current && input.current.focus(); return () => runSearch.cancel(); }, []);

  const items = useMemo(() => {
    const v = q.trim().toLowerCase();
    if (!v) {
      return [{ h: 'Recent' }, ...[...ix.notes].sort((a, b) => b.updated - a.updated).slice(0, 7).map((n) => ({ ...n, to: noteHref(n.path) })),
        { h: 'Go to' }, { title: 'Home', to: href('home'), nav: true }, { title: 'All notes', to: href('notes'), nav: true }, { title: 'Graph', to: href('graph'), nav: true },
        { title: 'New note', to: href('new'), nav: true }, { title: 'Trash', to: href('trash'), nav: true }];
    }
    const local = ix.notes.map((n) => [score(n, v), n]).filter(([s]) => s > 0).sort((a, b) => b[0] - a[0]).slice(0, 6).map(([, n]) => ({ ...n, to: noteHref(n.path) }));
    const seen = new Set(local.map((n) => n.path));
    const text = hits.filter((h) => !seen.has(h.path + '#' + (h.anchor || '')) && !(seen.has(h.path) && !h.anchor)).slice(0, 7)
      .map((h) => ({ ...h, to: noteHref(h.path, h.anchor), snippet: h.snippet }));
    return [...(local.length ? [{ h: 'Notes' }, ...local] : []), ...(text.length ? [{ h: 'In the text' }, ...text] : []),
      { title: `Search all notes for “${q.trim()}”`, to: href('search', { q: q.trim() }), nav: true }];
  }, [q, hits, ix.notes]);

  const selectable = items.map((x, idx) => (x.h ? -1 : idx)).filter((x) => x >= 0);
  const cur = selectable.includes(i) ? i : selectable[0];
  useEffect(() => { const el = listRef.current && listRef.current.querySelector('.sel'); el && el.scrollIntoView({ block: 'nearest' }); }, [cur, items]);

  const open = (it) => { onClose(); navigate(it.to); };
  const onKey = (e) => {
    const pos = selectable.indexOf(cur);
    if (e.key === 'ArrowDown') { e.preventDefault(); setI(selectable[Math.min(selectable.length - 1, pos + 1)]); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); setI(selectable[Math.max(0, pos - 1)]); }
    else if (e.key === 'Enter') { e.preventDefault(); items[cur] && open(items[cur]); }
    else if (e.key === 'Escape') { e.preventDefault(); onClose(); }
  };

  return html`<div class="overlay" onMouseDown=${(e) => e.target === e.currentTarget && onClose()}>
    <div class="palette" role="dialog" aria-modal="true" aria-label="Search">
      <input ref=${input} value=${q} placeholder="Search notes, sections and text…" aria-label="Search" onKeyDown=${onKey}
        onInput=${(e) => { setQ(e.target.value); setI(0); runSearch(e.target.value); }} />
      <div class="pal-list" ref=${listRef}>
        ${items.map((it, idx) => it.h ? html`<div class="pal-h">${it.h}</div>` : html`<a class=${'pal-item' + (idx === cur ? ' sel' : '')} href=${it.to}
          onClick=${(e) => { e.preventDefault(); open(it); }} onMouseMove=${() => setI(idx)}>
          ${it.nav ? html`<${Icon} name="search" size=${15} />` : html`<${TypeDot} type=${it.type} />`}
          <div class="tx"><div class="ti">${it.nav ? it.title : html`<${Highlight} text=${it.title} query=${q} />`}${it.anchor && html` <span class="sec">› ${it.anchor}</span>`}</div>
            ${!it.nav && (it.snippet ? html`<div class="snip"><${Highlight} text=${plain(it.snippet)} query=${q} /></div>` : html`<div class="path">${it.path}</div>`)}</div>
        </a>`)}
      </div>
      <div class="pal-foot"><span><kbd>↑</kbd> <kbd>↓</kbd> move</span><span><kbd>Enter</kbd> open</span><span><kbd>Esc</kbd> close</span></div>
    </div>
  </div>`;
}
