import { html, useState, useEffect, useMemo } from '../../vendor/ui.js';
import { api } from '../api.js';
import { useIndex, refresh } from '../data.js';
import { noteHref, href } from '../router.js';
import { Icon } from '../icons.js';
import { TypeDot, typeLabel, ago, fullDate } from '../util.js';

function Stat({ n, l, h, to }) {
  const inner = html`<div class="n">${n}</div><div class="l">${l}</div>${h && html`<div class="h">${h}</div>`}`;
  return to ? html`<a class="card stat" href=${to} style="text-decoration:none;color:inherit">${inner}</a>` : html`<div class="card stat">${inner}</div>`;
}

function NoteRows({ notes, empty, right }) {
  if (!notes.length) return html`<div class="empty">${empty}</div>`;
  return html`<ul class="list">${notes.map((n) => html`<li><a class="item" href=${noteHref(n.path)}>
    <${TypeDot} type=${n.type} />
    <div class="body"><div class="ttl">${n.title}</div><div class="meta"><span class="path">${n.path}</span></div></div>
    <div class="right" title=${fullDate(n.updated)}>${right ? right(n) : ago(n.updated)}</div>
  </a></li>`)}</ul>`;
}

// A thought typed here waits in /inbox.md until a session is asked to sort it.
function Capture() {
  const [text, setText] = useState('');
  const [state, setState] = useState('');
  const save = async (e) => {
    e && e.preventDefault();
    if (!text.trim() || state === 'saving') return;
    setState('saving');
    try {
      await api.capture(text);
      setText('');
      setState('saved');
      refresh();
    } catch (err) {
      setState(err.message);
    }
  };
  return html`<form class="card capture" onSubmit=${save}>
    <textarea class="input grow" rows="1" value=${text} placeholder="Quick note…" title="Saved to the inbox. Ctrl+Enter" aria-label="Quick note"
      onInput=${(e) => { setText(e.target.value); setState(''); }} onKeyDown=${(e) => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) save(e); }}></textarea>
    <button class="btn primary" disabled=${!text.trim() || state === 'saving'}>Capture</button>
    ${state === 'saved' && html`<span class="dim">Saved to <a href=${noteHref('/inbox.md')}>the inbox</a></span>`}
    ${state && state !== 'saved' && state !== 'saving' && html`<span class="err" role="alert">${state}</span>`}
  </form>`;
}

function Due() {
  const ix = useIndex();
  const [due, setDue] = useState([]);
  useEffect(() => { api.due().then((r) => setDue(r.due)).catch(() => setDue([])); }, [ix.at]);
  if (!due.length) return null;
  const today = new Date().toLocaleDateString('sv');
  return html`<div class="card due"><h2>Reminders <span class="count">${due.length}</span></h2>
    <ul class="list">${due.slice(0, 10).map((r) => html`<li><a class="item" href=${noteHref(r.path)}>
      <span class=${'when' + (r.date <= today ? ' brk' : '')}>${r.date}</span>
      <div class="body"><div>${r.text}</div><div class="meta"><span class="path">${r.path}</span></div></div></a></li>`)}</ul></div>`;
}

export function Home() {
  const ix = useIndex();
  const d = useMemo(() => {
    const notes = ix.notes;
    return {
      recent: [...notes].sort((a, b) => b.updated - a.updated).slice(0, 8),
      orphans: notes.filter((n) => n.in + n.out === 0).sort((a, b) => b.updated - a.updated),
      stale: notes.filter((n) => Date.now() / 1000 - n.updated > 90 * 86400).sort((a, b) => a.updated - b.updated),
    };
  }, [ix.notes]);
  if (!ix.loaded) return html`<div class="page"><div class="empty">${ix.error ? 'Could not load notes: ' + ix.error : 'Loading…'}</div></div>`;
  const total = ix.notes.length;
  const brokenBy = new Map();
  for (const b of ix.broken) { if (!brokenBy.has(b.from)) brokenBy.set(b.from, []); brokenBy.get(b.from).push(b); }
  return html`<div class="page">
    <div class="page-h"><h1>Memory</h1><span class="sub">${total} notes, ${ix.edges} links</span></div>
    <${Capture} />
    <${Due} />
    <div class="grid stats">
      <${Stat} n=${total} l="Notes" h=${ix.types.filter((t) => t.count).length + ' types'} to=${href('notes')} />
      <${Stat} n=${ix.edges} l="Links" h="between notes" to=${href('graph')} />
      <${Stat} n=${ix.tags.length} l="Tags" h=${ix.tags[0] ? 'most used: ' + ix.tags[0].tag : ''} />
      <${Stat} n=${d.orphans.length} l="Unlinked notes" h="no links in or out" />
    </div>
    ${total > 0 && html`<div class="card mix">
      <div class="bar" role="img" aria-label=${'Notes by type: ' + ix.types.filter((t) => t.count).map((t) => t.type + ' ' + t.count).join(', ')}>
        ${ix.types.filter((t) => t.count).map((t) => html`<i class=${'t-' + t.type} style=${{ flex: t.count }} title=${typeLabel(t.type) + ': ' + t.count}></i>`)}
      </div>
      <div class="legend">${ix.types.filter((t) => t.count).map((t) => html`<a href=${href('notes', { type: t.type })}><${TypeDot} type=${t.type} />${typeLabel(t.type)} <b>${t.count}</b></a>`)}</div>
    </div>`}
    <div class="grid two">
      <div class="card"><h2>Recently updated</h2><${NoteRows} notes=${d.recent} empty="No notes yet" /></div>
      <div class="card"><h2>Unlinked notes <span class="count">${d.orphans.length}</span></h2>
        <${NoteRows} notes=${d.orphans.slice(0, 8)} empty="Every note is connected" /></div>
    </div>
    <div class="grid two">
      <div class="card"><h2><span class="warn-ico"><${Icon} name="alert" /></span> Broken links <span class="count">${ix.broken.length}</span></h2>
        ${ix.broken.length === 0 ? html`<div class="empty">No broken links</div>` : html`<ul class="list">${[...brokenBy].slice(0, 8).map(([from, list]) => {
          const n = ix.byPath.get(from);
          return html`<li><a class="item" href=${noteHref(from)}><div class="body"><div class="ttl">${n ? n.title : from}</div>
            <div class="meta brk">${list.map((b) => b.target).slice(0, 3).join(', ')}${list.length > 3 ? ' +' + (list.length - 3) : ''}</div></div></a></li>`;
        })}</ul>`}
      </div>
      <div class="card"><h2>Tags</h2><div class="tagcloud" style="padding:12px 16px">
        ${ix.tags.slice(0, 24).map((t) => html`<a class="chip" href=${href('notes', { tag: t.tag })}>${t.tag} <span class="count">${t.count}</span></a>`)}
        ${ix.tags.length === 0 && html`<span class="sub" style="color:var(--text-3)">No tags yet</span>`}
      </div></div>
    </div>
    ${d.stale.length > 0 && html`<div class="card" style="margin-top:16px"><h2>Not touched for 90+ days <span class="count">${d.stale.length}</span></h2>
      <${NoteRows} notes=${d.stale.slice(0, 5)} empty="" /></div>`}
  </div>`;
}
