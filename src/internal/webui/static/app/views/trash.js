import { html, useState, useEffect } from '../../vendor/ui.js';
import { api } from '../api.js';
import { refresh } from '../data.js';
import { noteHref, navigate } from '../router.js';
import { TypeDot, ago, fullDate } from '../util.js';

export function Trash() {
  const [notes, setNotes] = useState(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const load = () => api.trash().then((r) => setNotes(r.notes)).catch((e) => setError(e.message));
  useEffect(() => { load(); }, []);

  const restore = async (n) => {
    setBusy(true); setError('');
    try {
      const r = await api.restoreNote(n.id);
      await refresh();
      navigate(noteHref(r.path));
    } catch (e) {
      setError(e.message);
      load();
    } finally {
      setBusy(false);
    }
  };

  return html`<div class="page">
    <div class="page-h"><h1>Trash</h1><span class="sub">${notes ? notes.length : ''}</span></div>
    ${error && html`<div class="notice bad" role="alert">${error}</div>`}
    <div class="card">
      ${!notes ? html`<div class="empty">Loading…</div>` : notes.length === 0 ? html`<div class="empty">The trash is empty</div>`
        : html`<ul class="list">${notes.map((n) => html`<li key=${n.id}><div class="item">
          <${TypeDot} type=${n.type} />
          <div class="body"><div class="ttl">${n.title}</div><div class="sum">${n.summary}</div><div class="meta"><span class="path">${n.path}</span><span title=${fullDate(n.deleted)}>deleted ${ago(n.deleted)}</span></div></div>
          <button type="button" class="btn sm" disabled=${busy} onClick=${() => restore(n)}>Restore</button>
        </div></li>`)}</ul>`}
    </div>
  </div>`;
}
