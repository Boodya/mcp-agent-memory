import { html, useState, useEffect, useMemo, useRef } from '../../vendor/ui.js';
import { api } from '../api.js';
import { useIndex, refresh } from '../data.js';
import { drafts } from '../drafts.js';
import { Editor } from './editor.js';
import { History } from './history.js';
import { renderMarkdown } from '../md.js';
import { noteHref, href, navigate } from '../router.js';
import { GraphCanvas } from '../graphcanvas.js';
import { Icon } from '../icons.js';
import { TypeDot, TypeBadge, ago, fullDate } from '../util.js';

function Crumbs({ path }) {
  const segs = path.split('/').filter(Boolean);
  let acc = '';
  return html`<nav class="crumbs" aria-label="Location">
    <a href=${href('notes')}>Notes</a>
    ${segs.slice(0, -1).map((s) => { acc += '/' + s; return html`<${Icon} name="chevron" size=${12} /><a href=${href('notes', { prefix: acc })}>${s}</a>`; })}
    <${Icon} name="chevron" size=${12} /><span class="path">${segs[segs.length - 1]}</span>
  </nav>`;
}

function LinkList({ items, withContext }) {
  return html`<div class="rel">${items.map((l) => html`<a class="r" href=${noteHref(l.path, l.anchors && l.anchors[0])}>
    <div class="rt"><${TypeDot} type=${l.type} /><span>${l.title}</span></div>
    ${withContext && l.contexts && l.contexts[0] && html`<div class="ctx">${l.contexts[0]}</div>`}
  </a>`)}</div>`;
}

// Local neighbourhood (1 hop) for the rail.
function useMiniGraph(note, ix) {
  return useMemo(() => {
    if (!note) return null;
    const ids = new Set([note.path]);
    const edges = [];
    for (const l of note.links) { ids.add(l.path); edges.push({ source: note.path, target: l.path }); }
    for (const l of note.backlinks) { ids.add(l.path); edges.push({ source: l.path, target: note.path }); }
    const nodes = [...ids].map((id) => {
      const n = ix.byPath.get(id);
      return n ? { id, label: n.title, type: n.type, deg: Math.min(n.in + n.out, 6), summary: n.summary } : null;
    }).filter(Boolean);
    return { nodes, edges };
  }, [note, ix.byPath]);
}

export function Note({ path, hash, editing, history }) {
  const ix = useIndex();
  const [note, setNote] = useState(null);
  const [error, setError] = useState(null);
  const [active, setActive] = useState('');
  const bodyRef = useRef(null);

  const shown = useRef('');
  useEffect(() => {
    let live = true;
    if (shown.current !== path) { setNote(null); setError(null); }   // keep the page while a background refresh runs
    api.note(path).then((n) => { if (live) { shown.current = path; setNote(n); setError(null); document.title = n.title + ' · Memory'; } })
      .catch((e) => live && setError(e));
    return () => { live = false; document.title = 'Memory'; };
  }, [path, ix.at]);

  const rendered = useMemo(() => (note ? renderMarkdown(note.body, { refs: note.refs }) : null), [note]);
  const mini = useMiniGraph(note, ix);

  // Jump to #section after render, and follow the heading in view for the table of contents.
  useEffect(() => {
    if (!rendered || editing) return;
    const el = hash && document.getElementById(hash);
    if (el) el.scrollIntoView({ block: 'start' });
    else document.querySelector('.main').scrollTo(0, 0);
  }, [rendered, hash, editing]);
  useEffect(() => {
    if (!rendered || !bodyRef.current) return;
    const heads = [...bodyRef.current.querySelectorAll('h2[id],h3[id],h4[id]')];
    if (!heads.length) return;
    const io = new IntersectionObserver((entries) => {
      const vis = entries.filter((e) => e.isIntersecting).sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top)[0];
      if (vis) setActive(vis.target.id);
    }, { root: document.querySelector('.main'), rootMargin: '0px 0px -75% 0px' });
    heads.forEach((h) => io.observe(h));
    return () => io.disconnect();
  }, [rendered, editing]);

  const remove = async () => {
    const n = note.backlinks.length;
    if (!confirm(`Move "${note.title}" to the trash?` + (n ? ` ${n} ${n === 1 ? 'note links' : 'notes link'} to it.` : ''))) return;
    try {
      await api.deleteNote(note.path, note.version);
      drafts.delete(note.path);
      await refresh();
      navigate(href('notes'), { replace: true });
    } catch (e) {
      alert(e.status === 409 ? 'The note was just changed. Look at it again before deleting.' : e.message);
      refresh();
    }
  };

  const toggleOutdated = async () => {
    const outdated = note.tags.includes('outdated');
    if (!outdated && !confirm('Mark this note as outdated? It stays findable, but agents see that it no longer holds.')) return;
    try {
      await api.mark(note.path, !outdated);
      await refresh();
    } catch (e) {
      alert(e.message);
    }
  };

  const onBodyClick = (e) => {
    const t = e.target;
    if (t.classList && t.classList.contains('copy')) {
      const code = t.parentElement.querySelector('code');
      navigator.clipboard && navigator.clipboard.writeText(code.textContent).then(() => { t.textContent = 'Copied'; setTimeout(() => (t.textContent = 'Copy'), 1200); });
      return;
    }
    const a = t.closest && t.closest('a[href^="#"]');
    if (a) {
      e.preventDefault();
      const id = decodeURIComponent(a.getAttribute('href').slice(1));
      if (id) { history.replaceState(null, '', location.pathname + '#' + encodeURIComponent(id)); const el = document.getElementById(id); el && el.scrollIntoView(); }
    }
  };

  // The editor keeps its own copy of the text: background reloads do not touch it,
  // and it stays open if the note disappears under it.
  const loaded = note && shown.current === path ? note : null;
  if (editing && loaded && (!error || drafts.has(path))) return html`<${Editor} key=${path} note=${loaded} />`;

  if (history && loaded && !error) return html`<${History} key=${path} note=${loaded} />`;

  if (error) return html`<div class="page"><div class="card empty">
    ${error.status === 404 ? html`<p><b>This note does not exist.</b></p><p class="path">${path}</p>` : html`<p>Could not load the note: ${error.message}</p>`}
    <p><a href=${href('notes')}>Back to all notes</a></p></div></div>`;
  if (!note) return html`<div class="page"><div class="empty">Loading…</div></div>`;

  const toc = rendered.toc.filter((h) => h.level > 1);
  return html`<div class=${'note-wrap t-' + note.type}>
    <article>
      <${Crumbs} path=${note.path} />
      <div class="note-h"><h1 class="note-title">${note.title}</h1>
        <div class="acts"><a class="btn" href=${noteHref(note.path) + '?edit=1'}><${Icon} name="edit" size=${14} />Edit</a>
          <a class="btn" href=${noteHref(note.path) + '?history=1'} title="Version history" aria-label="Version history"><${Icon} name="history" size=${14} /></a>
          <button type="button" class="btn" title=${note.tags.includes('outdated') ? 'Mark as current' : 'Mark as outdated'} aria-label=${note.tags.includes('outdated') ? 'Mark as current' : 'Mark as outdated'}
            aria-pressed=${note.tags.includes('outdated')} onClick=${toggleOutdated}><${Icon} name="archive" size=${14} /></button>
          <button type="button" class="btn danger" title="Delete" aria-label="Delete" onClick=${remove}><${Icon} name="trash" size=${14} /></button></div></div>
      ${note.tags.includes('outdated') && html`<div class="notice bad">This note is marked as outdated.</div>`}
      ${drafts.has(note.path) && html`<div class="notice">You have unsaved changes. <a href=${noteHref(note.path) + '?edit=1'}>Continue editing</a></div>`}
      <div class="meta-row">
        <${TypeBadge} type=${note.type} href=${href('notes', { type: note.type })} />
        <span title=${fullDate(note.updated)}>Updated ${ago(note.updated)}</span>
        <span>v${note.version}</span><span>${note.words} words</span>
        ${note.tags.map((t) => html`<a class="chip" href=${href('notes', { tag: t })}>#${t}</a>`)}
      </div>
      ${note.aliases.length > 0 && html`<div class="meta-row">Also known as: ${note.aliases.join(' · ')}</div>`}
      ${note.summary && html`<p class="summary">${note.summary}</p>`}
      <div class="md" ref=${bodyRef} onClick=${onBodyClick} dangerouslySetInnerHTML=${{ __html: rendered.html }}></div>
    </article>
    <aside class="rail" aria-label="Note details">
      ${toc.length > 1 && html`<section class="block"><h3>On this page</h3><nav class="toc">
        ${toc.map((h) => html`<a class=${(h.id === active ? 'on ' : '') + 'l' + h.level} href=${'#' + h.id}
          onClick=${(e) => { e.preventDefault(); history.replaceState(null, '', location.pathname + '#' + encodeURIComponent(h.id)); document.getElementById(h.id)?.scrollIntoView(); setActive(h.id); }}>${h.title}</a>`)}</nav></section>`}
      <section class="block"><h3><${Icon} name="link" size=${13} /> Linked from <span class="count">${note.backlinks.length}</span></h3>
        ${note.backlinks.length ? html`<${LinkList} items=${note.backlinks} withContext=${true} />` : html`<div style="color:var(--text-3)">No other note links here.</div>`}</section>
      <section class="block"><h3><${Icon} name="link" size=${13} /> Links to <span class="count">${note.links.length}</span></h3>
        ${note.links.length ? html`<${LinkList} items=${note.links} />` : html`<div style="color:var(--text-3)">This note does not link anywhere.</div>`}
        ${note.broken.length > 0 && html`<div class="brk" style="margin-top:8px"><${Icon} name="alert" size=${13} /> Broken: ${note.broken.map((b) => b.target).join(', ')}</div>`}</section>
      ${note.related.length > 0 && html`<section class="block"><h3><${Icon} name="tag" size=${13} /> Related by tags</h3>
        <div class="rel">${note.related.map((r) => html`<a class="r" href=${noteHref(r.path)}><div class="rt"><${TypeDot} type=${r.type} /><span>${r.title}</span></div>
          <div class="ctx">${r.shared.map((t) => '#' + t).join(' ')}</div></a>`)}</div></section>`}
      ${mini && mini.nodes.length > 1 && html`<section class="block"><h3><${Icon} name="graph" size=${13} /> Neighbourhood</h3>
        <div class="mini"><${GraphCanvas} compact=${true} nodes=${mini.nodes} edges=${mini.edges} focus=${note.path}
          onSelect=${(id) => id && id !== note.path && navigate(noteHref(id))} onOpen=${(id) => navigate(noteHref(id))} /></div>
        <p style="margin:6px 0 0"><a href=${href('graph', { focus: note.path })}>Open in graph →</a></p></section>`}
    </aside>
  </div>`;
}
