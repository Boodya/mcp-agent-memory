// Create and edit a note. Saving goes through the same checks and version lock as
// the agents' tools: if an agent changed the note meanwhile, the person decides.
import { html, useState, useEffect, useMemo, useRef } from '../../vendor/ui.js';
import { api } from '../api.js';
import { useIndex, refresh } from '../data.js';
import { drafts } from '../drafts.js';
import { renderMarkdown, slugify } from '../md.js';
import { noteHref, href, navigate } from '../router.js';
import { typeLabel, TYPE_ORDER } from '../util.js';

const MAX_BYTES = 20 * 1024;
const MAX_SUMMARY = 150;
const TYPE_DIR = { profile: '', project: '/projects', area: '/areas', topic: '/topics', person: '/people', list: '/lists', idea: '/ideas' };

const formOf = (n) => ({ path: n.path, type: n.type, summary: n.summary, tags: n.tags.join(', '), aliases: n.aliases.join(', '), body: n.body });
const blank = (query) => ({ path: '', type: TYPE_ORDER.includes(query.type) ? query.type : 'topic', summary: '', tags: '', aliases: '', body: '# ' });
const list = (s) => s.split(',').map((x) => x.trim()).filter(Boolean);
const same = (a, b) => Object.keys(a).every((k) => a[k] === b[k]);

// base is what the edit started from; version 0 means the note does not exist yet.
function start(key, note, query) {
  const d = drafts.get(key);
  if (d) return { ...d, restored: true };
  const f = note ? formOf(note) : blank(query);
  return { f, base: { from: note ? note.path : '', version: note ? note.version : 0, f }, pathTouched: !!note };
}

export function Editor({ note = null, query = {} }) {
  const ix = useIndex();
  const key = note ? note.path : '';
  const [s, setS] = useState(() => start(key, note, query));
  const [tab, setTab] = useState('write');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [conflict, setConflict] = useState(null);
  const [gone, setGone] = useState(false);
  const done = useRef(false);
  const area = useRef(null);
  const { f, base } = s;
  const isNew = base.version === 0;
  const dirty = !same(f, base.f);

  const set = (k) => (e) => { const v = e.target.value; setS((x) => ({ ...x, f: { ...x.f, [k]: v }, pathTouched: x.pathTouched || k === 'path' })); };

  // A new note gets its path from the folder and the first heading until the person types one.
  const heading = /^#[ \t]+(.+)$/m.exec(f.body);
  const name = heading ? slugify(heading[1]) : '';
  const dir = query.prefix || TYPE_DIR[f.type] || '';
  const path = s.pathTouched ? f.path : name ? `${dir}/${name}.md` : '';

  useEffect(() => {
    if (done.current) return;
    if (dirty) drafts.set(key, { f, base, pathTouched: s.pathTouched });
    else drafts.delete(key);
  }, [s]);
  useEffect(() => {
    document.title = (note ? 'Edit ' + note.title : 'New note') + ' · Memory';
    const el = area.current;
    if (!note && el) { el.focus(); el.setSelectionRange(el.value.length, el.value.length); }
    return () => { document.title = 'Memory'; };
  }, []);

  const bytes = useMemo(() => new TextEncoder().encode(f.body).length, [f.body]);
  const preview = useMemo(() => (tab === 'preview' ? renderMarkdown(f.body, { refs: note ? note.refs : {} }).html : ''), [tab, f.body]);
  const moved = !isNew && path.trim() !== base.from;
  const incoming = note ? note.backlinks.length : 0;

  const leave = (to) => { done.current = true; drafts.delete(key); navigate(to, { replace: true }); };
  const cancel = () => {
    if (dirty && !confirm('Discard unsaved changes?')) return;
    leave(note ? noteHref(note.path) : href('notes', { prefix: query.prefix }));
  };

  const save = async (over) => {
    if (busy) return;
    const b = over || base;
    if (!path.trim()) { setError('Give the note a path or a "# Title" heading'); return; }
    if (!f.summary.trim()) { setError('The summary is required'); return; }
    // Untouched lists are left out, so the stored ones are kept exactly as they are.
    const changed = (k) => b.version === 0 || f[k] !== b.f[k];
    const body = { path: path.trim(), from: b.from, version: b.version, type: f.type, summary: f.summary, body: f.body };
    if (changed('tags')) body.tags = list(f.tags);
    if (changed('aliases')) body.aliases = list(f.aliases);
    setBusy(true); setError(''); setConflict(null); setGone(false);
    try {
      const r = await api.saveNote(body);
      done.current = true;
      drafts.delete(key);
      await refresh();
      navigate(noteHref(r.path), { replace: true });
    } catch (e) {
      if (e.status === 409) setConflict(e.data.current);
      else if (e.status === 404) setGone(true);
      else setError(e.message);
    } finally {
      setBusy(false);
    }
  };

  const overwrite = () => {
    const b = { ...base, version: conflict.version };
    setS((x) => ({ ...x, base: b }));
    save(b);
  };
  const takeTheirs = () => {
    if (!confirm('Replace your text with the current note?')) return;
    const theirs = formOf(conflict);
    setS({ f: theirs, base: { from: conflict.path, version: conflict.version, f: theirs }, pathTouched: true });
    setConflict(null);
  };
  const saveAsNew = () => {
    const b = { from: '', version: 0, f: base.f };
    setS((x) => ({ ...x, base: b, f: { ...x.f, path }, pathTouched: true }));
    save(b);
  };
  const startOver = () => {
    if (!confirm('Drop this draft?')) return;
    drafts.delete(key);
    setS(start(key, note, query));
    setError(''); setConflict(null); setGone(false);
  };
  const onKey = (e) => {
    if ((e.ctrlKey || e.metaKey) && (e.key.toLowerCase() === 's' || e.key === 'Enter')) { e.preventDefault(); save(); }
  };

  return html`<form class="page editor" onSubmit=${(e) => { e.preventDefault(); save(); }} onKeyDown=${onKey}>
    <div class="page-h"><h1>${isNew ? 'New note' : 'Edit note'}</h1>${!isNew && html`<span class="sub">v${base.version}</span>`}
      <div class="acts"><button type="button" class="btn" onClick=${cancel}>Cancel</button>
        <button type="submit" class="btn primary" disabled=${busy || (!isNew && !dirty)} title="Ctrl+S">${busy ? 'Saving…' : 'Save'}</button></div></div>

    ${s.restored && dirty && html`<div class="notice">Unsaved changes restored. <button type="button" class="linkish" onClick=${startOver}>Drop them</button></div>`}
    ${error && html`<div class="notice bad" role="alert">${error}</div>`}
    ${gone && html`<div class="notice bad" role="alert">The note was deleted or moved while you were editing it.
      <button type="button" class="btn sm" onClick=${saveAsNew}>Save as a new note</button></div>`}
    ${conflict && html`<div class="notice bad" role="alert">
      <div>The note was changed while you were editing: it is now v${conflict.version}. Your text is still here.</div>
      <div class="toolbar"><button type="button" class="btn sm" onClick=${overwrite}>Save mine over it</button>
        <button type="button" class="btn sm" onClick=${takeTheirs}>Take the current one</button></div>
      <details><summary>Show the current text</summary><p>${conflict.summary}</p><pre>${conflict.body}</pre></details></div>`}

    <div class="card form">
      <div class="fgrid">
        <label class="wide"><span>Summary <span class="count">${f.summary.length}/${MAX_SUMMARY}</span></span>
          <input class="input" maxlength=${MAX_SUMMARY} value=${f.summary} onInput=${set('summary')} placeholder="One line that says what is inside" autocomplete="off" /></label>
        <label>Type<select class="select" value=${f.type} onChange=${set('type')}>${TYPE_ORDER.map((t) => html`<option value=${t}>${typeLabel(t)}</option>`)}</select></label>
        <label class="two">Path<input class="input mono" value=${path} onInput=${set('path')} placeholder="/topics/name.md" autocomplete="off" autocapitalize="off" spellcheck="false" list="ed-folders" />
          <datalist id="ed-folders">${[...new Set(ix.notes.map((n) => n.path.slice(0, n.path.lastIndexOf('/') + 1)))].sort().map((d) => html`<option value=${d}></option>`)}</datalist></label>
        <label class="wide">Tags<input class="input" value=${f.tags} onInput=${set('tags')} placeholder="comma separated, up to 10" autocomplete="off" autocapitalize="off" /></label>
        <label class="wide">Also known as<input class="input" value=${f.aliases} onInput=${set('aliases')} placeholder="other names to find it by, comma separated" autocomplete="off" /></label>
      </div>
      ${moved && incoming > 0 && html`<div class="brk">${incoming} ${incoming === 1 ? 'note links' : 'notes link'} to the old path. Links by path will break.</div>`}
    </div>

    <div class="ed-bar"><nav class="tabs" role="tablist">
        ${[['write', 'Write'], ['preview', 'Preview']].map(([t, label]) => html`<button type="button" role="tab" aria-selected=${tab === t} class=${tab === t ? 'on' : ''} onClick=${() => setTab(t)}>${label}</button>`)}</nav>
      <span class=${'count' + (bytes > MAX_BYTES ? ' brk' : '')}>${(bytes / 1024).toFixed(1)} of 20 KB</span></div>
    ${tab === 'write'
      ? html`<textarea class="input ed-body" ref=${area} value=${f.body} onInput=${set('body')} aria-label="Note text (markdown)" placeholder="# Title"></textarea>`
      : html`<div class="card ed-preview"><div class="md" dangerouslySetInnerHTML=${{ __html: preview }}></div></div>`}
  </form>`;
}
