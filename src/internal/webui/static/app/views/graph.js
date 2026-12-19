import { html, useState, useMemo, useEffect } from '../../vendor/ui.js';
import { api } from '../api.js';
import { useIndex } from '../data.js';
import { GraphCanvas } from '../graphcanvas.js';
import { noteHref, href, navigate } from '../router.js';
import { Icon } from '../icons.js';
import { TypeBadge, TypeDot, typeLabel, ago } from '../util.js';

export function GraphView({ query }) {
  const ix = useIndex();
  const [data, setData] = useState(null);
  const [off, setOff] = useState(new Set());           // hidden types
  const [showOrphans, setShowOrphans] = useState(false);
  const [showTags, setShowTags] = useState(false);
  const [labels, setLabels] = useState('auto');
  const [selected, setSelected] = useState(null);
  const [find, setFind] = useState('');
  const focus = query.focus || '';
  const depth = Math.min(3, Math.max(1, Number(query.depth) || 1));

  useEffect(() => { api.graph().then(setData); }, [ix.at]);
  useEffect(() => { if (focus) setSelected(focus); }, [focus]);

  const model = useMemo(() => {
    if (!data) return null;
    const deg = new Map(data.nodes.map((n) => [n.path, n.in + n.out]));
    let keep = data.nodes.filter((n) => !off.has(n.type));
    let ids = new Set(keep.map((n) => n.path));
    let edges = data.edges.filter((e) => ids.has(e.from) && ids.has(e.to));
    if (focus && ids.has(focus)) {          // local neighbourhood, up to `depth` hops
      const adj = new Map();
      for (const e of edges) { (adj.get(e.from) || adj.set(e.from, []).get(e.from)).push(e.to); (adj.get(e.to) || adj.set(e.to, []).get(e.to)).push(e.from); }
      const seen = new Set([focus]); let frontier = [focus];
      for (let d = 0; d < depth; d++) { const next = []; for (const id of frontier) for (const o of adj.get(id) || []) if (!seen.has(o)) { seen.add(o); next.push(o); } frontier = next; }
      ids = seen; keep = keep.filter((n) => seen.has(n.path)); edges = edges.filter((e) => seen.has(e.from) && seen.has(e.to));
    } else if (!showOrphans) {
      const linked = new Set(); for (const e of edges) { linked.add(e.from); linked.add(e.to); }
      keep = keep.filter((n) => linked.has(n.path)); ids = new Set(keep.map((n) => n.path));
    }
    const nodes = keep.map((n) => ({ id: n.path, label: n.title, type: n.type, deg: deg.get(n.path) || 0, summary: n.summary, tags: n.tags }));
    const links = edges.map((e) => ({ source: e.from, target: e.to }));
    if (showTags) {                          // tags as hubs, only those shared by 2+ visible notes
      const by = new Map();
      for (const n of keep) for (const t of n.tags) (by.get(t) || by.set(t, []).get(t)).push(n.path);
      for (const [t, list] of by) if (list.length >= 2) {
        nodes.push({ id: 'tag:' + t, label: '#' + t, type: 'tag', kind: 'tag', deg: list.length, summary: list.length + ' notes' });
        for (const p of list) links.push({ source: 'tag:' + t, target: p, kind: 'tag' });
      }
    }
    return { nodes, links, hidden: data.nodes.length - keep.length };
  }, [data, off, showOrphans, showTags, focus, depth]);

  const sel = selected && ix.byPath.get(selected);
  const toggle = (t) => setOff((o) => { const n = new Set(o); n.has(t) ? n.delete(t) : n.add(t); return n; });
  const found = find.trim() ? ix.notes.filter((n) => n.title.toLowerCase().includes(find.trim().toLowerCase())).slice(0, 6) : [];
  const setFocus = (p, d = depth) => navigate(href('graph', { focus: p, depth: p ? d : '' }), { replace: true });

  return html`<div class="graph-page">
    <div class="graph-bar">
      <div class="legend">${ix.types.filter((t) => t.count).map((t) => html`<button type="button" class=${'lg t-' + t.type + (off.has(t.type) ? ' off' : '')}
        aria-pressed=${!off.has(t.type)} onClick=${() => toggle(t.type)}><${TypeDot} type=${t.type} />${typeLabel(t.type)} ${t.count}</button>`)}</div>
      <label class="check"><input type="checkbox" checked=${showOrphans && !focus} disabled=${!!focus} onChange=${(e) => setShowOrphans(e.target.checked)} /> Unlinked notes</label>
      <label class="check"><input type="checkbox" checked=${showTags} onChange=${(e) => setShowTags(e.target.checked)} /> Tags</label>
      <select class="select" value=${labels} onChange=${(e) => setLabels(e.target.value)} aria-label="Labels">
        <option value="auto">Labels: hubs</option><option value="all">Labels: all</option><option value="none">Labels: none</option></select>
      ${focus ? html`<span class="check">Around <b>${(ix.byPath.get(focus) || {}).title || focus}</b>
        <select class="select" value=${depth} onChange=${(e) => setFocus(focus, e.target.value)} aria-label="Hops">${[1, 2, 3].map((d) => html`<option value=${d}>${d} hop${d > 1 ? 's' : ''}</option>`)}</select>
        <button class="btn" type="button" onClick=${() => setFocus('')}>Show all</button></span>` : ''}
      <div style="position:relative;margin-left:auto">
        <input class="input" type="search" placeholder="Find a note…" value=${find} onInput=${(e) => setFind(e.target.value)} aria-label="Find a note in the graph" />
        ${found.length > 0 && html`<div class="card" style="position:absolute;right:0;top:36px;width:280px;z-index:6;box-shadow:var(--shadow)"><ul class="list">${found.map((n) => html`<li>
          <a class="item" href="#" onClick=${(e) => { e.preventDefault(); setSelected(n.path); setFind(''); }}><${TypeDot} type=${n.type} /><div class="body"><div class="ttl">${n.title}</div></div></a></li>`)}</ul></div>`}
      </div>
    </div>
    <div class="graph-stage">
      <div class="graph-area">
        ${!model ? html`<div class="empty">Loading…</div>` : model.nodes.length === 0 ? html`<div class="empty">
          <p><b>No links to draw yet.</b></p><p>Links appear when notes reference each other, for example <code>[text](/topics/x.md)</code> or <code>[[Title]]</code>.</p>
          <p><label class="check"><input type="checkbox" checked=${showOrphans} onChange=${(e) => setShowOrphans(e.target.checked)} /> Show unlinked notes</label></p></div>` :
          html`<${GraphCanvas} nodes=${model.nodes} edges=${model.links} selected=${selected} focus=${focus} labels=${labels}
            onSelect=${(id) => setSelected(id && id.startsWith('tag:') ? null : id)} onOpen=${(id) => !id.startsWith('tag:') && navigate(noteHref(id))} />
            <div class="hint">Drag to move · scroll to zoom · double-click opens a note</div>`}
      </div>
      ${sel && html`<aside class=${'gpanel t-' + sel.type}>
        <${TypeBadge} type=${sel.type} /><h2>${sel.title}</h2>
        <div class="path">${sel.path}</div>
        ${sel.summary && html`<p class="sum">${sel.summary}</p>`}
        <div class="meta" style="color:var(--text-3);margin-bottom:10px">${sel.in} in · ${sel.out} out · updated ${ago(sel.updated)}</div>
        <div class="tagcloud" style="padding:0 0 12px">${sel.tags.map((t) => html`<a class="chip" href=${href('notes', { tag: t })}>#${t}</a>`)}</div>
        <div style="display:flex;gap:8px;flex-wrap:wrap"><a class="btn primary" href=${noteHref(sel.path)} style="text-decoration:none">Open note</a>
          <button class="btn" type="button" onClick=${() => setFocus(sel.path, 1)}><${Icon} name="focus" size=${14} /> Focus here</button></div>
      </aside>`}
    </div>
  </div>`;
}
