import { html, useMemo } from '../../vendor/ui.js';
import { useIndex } from '../data.js';
import { noteHref, href, navigate } from '../router.js';
import { Icon } from '../icons.js';
import { TypeDot, TypeBadge, typeLabel, ago, fullDate } from '../util.js';

const SORTS = { updated: 'Recently updated', title: 'Title', links: 'Most connected', created: 'Newest' };

export function Notes({ query }) {
  const ix = useIndex();
  const { type = '', tag = '', prefix = '', q = '', sort = 'updated' } = query;
  const set = (patch) => navigate(href('notes', { type, tag, prefix, q, sort: sort === 'updated' ? '' : sort, ...patch }), { replace: true });

  const rows = useMemo(() => {
    const needle = q.trim().toLowerCase();
    let r = ix.notes.filter((n) =>
      (!type || n.type === type) && (!tag || n.tags.includes(tag)) && (!prefix || n.path.startsWith(prefix + '/')) &&
      (!needle || (n.title + ' ' + n.path + ' ' + n.summary + ' ' + n.aliases.join(' ') + ' ' + n.tags.join(' ')).toLowerCase().includes(needle)));
    const by = {
      updated: (a, b) => b.updated - a.updated,
      created: (a, b) => b.created - a.created,
      title: (a, b) => a.title.localeCompare(b.title),
      links: (a, b) => (b.in + b.out) - (a.in + a.out) || b.updated - a.updated,
    }[sort] || ((a, b) => b.updated - a.updated);
    return r.sort(by);
  }, [ix.notes, type, tag, prefix, q, sort]);

  if (!ix.loaded) return html`<div class="page"><div class="empty">Loading…</div></div>`;
  const filters = [type && ['type', typeLabel(type)], prefix && ['prefix', prefix], tag && ['tag', '#' + tag]].filter(Boolean);
  return html`<div class="page">
    <div class="page-h"><h1>Notes</h1><span class="sub">${rows.length}${rows.length !== ix.notes.length ? ' of ' + ix.notes.length : ''}</span>
      <div class="acts"><a class="btn primary" href=${href('new', { prefix, type })}><${Icon} name="plus" size=${14} />New note</a></div></div>
    <div class="toolbar">
      <input class="input grow" type="search" placeholder="Filter by title, path, summary, tag…" value=${q} onInput=${(e) => set({ q: e.target.value })} aria-label="Filter notes" />
      <select class="select" value=${type} onChange=${(e) => set({ type: e.target.value })} aria-label="Type">
        <option value="">All types</option>${ix.types.filter((t) => t.count).map((t) => html`<option value=${t.type}>${typeLabel(t.type)} (${t.count})</option>`)}
      </select>
      <select class="select" value=${sort} onChange=${(e) => set({ sort: e.target.value === 'updated' ? '' : e.target.value })} aria-label="Sort">
        ${Object.entries(SORTS).map(([k, v]) => html`<option value=${k}>${v}</option>`)}
      </select>
    </div>
    ${filters.length > 0 && html`<div class="toolbar">${filters.map(([k, label]) => html`<span class="chip on">${label}
      <span class="x" role="button" tabindex="0" aria-label=${'Remove filter ' + label} onClick=${() => set({ [k]: '' })} onKeyDown=${(e) => e.key === 'Enter' && set({ [k]: '' })}><${Icon} name="x" size=${12} /></span></span>`)}</div>`}
    <div class="card">
      ${rows.length === 0 ? html`<div class="empty">No notes match</div>` : html`<ul class="list">${rows.map((n) => html`<li><a class="item" href=${noteHref(n.path)}>
        <${TypeDot} type=${n.type} />
        <div class="body">
          <div class="ttl">${n.title}</div>
          <div class="sum">${n.summary}</div>
          <div class="meta"><span class="path">${n.path}</span>${n.tags.slice(0, 5).map((t) => html`<span>#${t}</span>`)}</div>
        </div>
        <div class="right"><div title=${fullDate(n.updated)}>${ago(n.updated)}</div>${n.in + n.out > 0 && html`<div title="links in / out">↘${n.in} ↗${n.out}</div>`}</div>
      </a></li>`)}</ul>`}
    </div>
  </div>`;
}
