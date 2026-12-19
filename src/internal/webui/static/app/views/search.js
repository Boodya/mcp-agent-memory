import { html, useState, useEffect } from '../../vendor/ui.js';
import { api } from '../api.js';
import { useIndex } from '../data.js';
import { noteHref, href, navigate } from '../router.js';
import { TypeDot, Highlight, plain, debounce, typeLabel, ago } from '../util.js';

export function SearchView({ query }) {
  const ix = useIndex();
  const q = query.q || '';
  const type = query.type || '';
  const [res, setRes] = useState(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!q.trim()) { setRes(null); return; }
    let live = true;
    setBusy(true);
    api.search(q, { type }).then((r) => live && setRes(r)).catch(() => live && setRes({ hits: [] })).finally(() => live && setBusy(false));
    return () => { live = false; };
  }, [q, type, ix.at]);

  const go = debounce((v) => navigate(href('search', { q: v, type }), { replace: true }), 250);
  return html`<div class="page">
    <div class="page-h"><h1>Search</h1></div>
    <div class="toolbar">
      <input class="input grow" type="search" autofocus placeholder="Search all notes…" value=${q} onInput=${(e) => go(e.target.value)} aria-label="Search" />
      <select class="select" value=${type} onChange=${(e) => navigate(href('search', { q, type: e.target.value }), { replace: true })} aria-label="Type">
        <option value="">All types</option>${ix.types.filter((t) => t.count).map((t) => html`<option value=${t.type}>${typeLabel(t.type)}</option>`)}
      </select>
    </div>
    ${!q.trim() ? html`<div class="empty">Type to search titles, sections and text. Same engine the agents use: stemming, typo tolerance, aliases.</div>` :
      !res ? html`<div class="empty">Searching…</div>` : html`<div class="card">
        ${res.hits.length === 0 ? html`<div class="empty">Nothing found for <b>${q}</b>.${res.didYouMean && res.didYouMean.length ? html` Did you mean ${res.didYouMean.map((w, i) => html`${i ? ', ' : ''}<a href=${href('search', { q: w })}>${w}</a>`)}?` : ''}</div>` :
          html`<ul class="list" style=${{ opacity: busy ? 0.6 : 1 }}>${res.hits.map((h) => html`<li><a class="item" href=${noteHref(h.path, h.anchor)}>
            <${TypeDot} type=${h.type} />
            <div class="body">
              <div class="ttl"><${Highlight} text=${h.title} query=${q} />${h.anchor && html` <span class="sec">› ${h.anchor}</span>`}</div>
              <div class="snip"><${Highlight} text=${plain(h.snippet)} query=${q} /></div>
              <div class="meta"><span class="path">${h.path}</span></div>
            </div>
            <div class="right">${ago(h.updated)}</div></a></li>`)}</ul>`}
        ${res.approx && res.hits.length > 0 && html`<div class="empty" style="padding:8px">Approximate matches (typo-tolerant).</div>`}
      </div>`}
  </div>`;
}
