// Versions of one note: what changed since each, and a way back.
import { html, useState, useEffect } from '../../vendor/ui.js';
import { api } from '../api.js';
import { refresh } from '../data.js';
import { noteHref, navigate } from '../router.js';
import { ago, fullDate } from '../util.js';

const CLASS = { '+': 'add', '-': 'del', '…': 'gap' };

export function History({ note }) {
  const [versions, setVersions] = useState(null);
  const [picked, setPicked] = useState(null);
  const [diff, setDiff] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    api.history(note.path).then((r) => { setVersions(r.versions); if (r.versions[1]) setPicked(r.versions[1].version); }).catch((e) => setError(e.message));
  }, [note.path, note.version]);
  useEffect(() => {
    if (!picked) return undefined;
    let on = true;
    setDiff('');
    api.revision(note.path, picked).then((r) => on && setDiff(r.diff || ' (the text is the same)')).catch((e) => on && setError(e.message));
    return () => { on = false; };
  }, [picked, note.version]);

  const restore = async () => {
    if (!confirm(`Put back the text of v${picked}? The current one stays in the history.`)) return;
    setBusy(true); setError('');
    try {
      await api.revert(note.path, picked, note.version);
      await refresh();
      navigate(noteHref(note.path), { replace: true });
    } catch (e) {
      setError(e.status === 409 ? 'The note was just changed. Open its history again.' : e.message);
      refresh();
    } finally {
      setBusy(false);
    }
  };

  return html`<div class="page editor">
    <div class="page-h"><h1>History</h1><span class="sub">${note.title}</span>
      <div class="acts"><a class="btn" href=${noteHref(note.path)}>Back to the note</a></div></div>
    ${error && html`<div class="notice bad" role="alert">${error}</div>`}
    <div class="card versions">
      ${!versions ? html`<div class="empty">Loading…</div>` : html`<ul class="list">${versions.map((v, i) => html`<li key=${v.version}>
        <button type="button" class=${'item' + (v.version === picked ? ' on' : '')} disabled=${i === 0} onClick=${() => setPicked(v.version)}>
          <b>v${v.version}</b><span title=${fullDate(v.saved)}>${ago(v.saved)}</span><span class="dim">${v.author}</span><span class="dim">${(v.size / 1024).toFixed(1)} KB</span>
          ${i === 0 && html`<span class="badge">current</span>`}</button></li>`)}</ul>`}
    </div>
    ${versions && versions.length < 2 && html`<div class="notice">No earlier versions yet. They are kept from now on, each time the note changes.</div>`}
    ${picked && html`<div class="ed-bar" style="margin-top:16px"><span class="dim">Changes from v${picked} to the current text</span>
        <button type="button" class="btn" disabled=${busy} onClick=${restore}>Restore v${picked}</button></div>
      <div class="card"><pre class="diff">${diff.split('\n').map((l) => html`<span class=${CLASS[l[0]] || ''}>${l || ' '}</span>`)}</pre></div>`}
  </div>`;
}
