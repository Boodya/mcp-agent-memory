// Thin fetch wrapper for the JSON API.
const BASE = '/ui/api/';

export class ApiError extends Error {
  constructor(status, message, data) { super(message); this.status = status; this.data = data; }
}

async function call(path, opts = {}) {
  const res = await fetch(BASE + path, { credentials: 'same-origin', ...opts });
  let data = null;
  try { data = await res.json(); } catch { /* empty or non-JSON body */ }
  if (res.status === 401 && path !== 'login') window.dispatchEvent(new Event('mm:unauthorized'));
  if (!res.ok) throw new ApiError(res.status, (data && data.error) || res.statusText, data);
  return data;
}

const post = (path, body) => call(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });

export const api = {
  session: () => call('session'),
  login: (creds) => call('login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(creds) }),
  logout: () => call('logout', { method: 'POST' }),
  notes: () => call('notes'),
  note: (path) => call('note?path=' + encodeURIComponent(path)),
  graph: () => call('graph'),
  saveNote: (n) => post('note/save', n),
  deleteNote: (path, version) => post('note/delete', { path, version }),
  trash: () => call('trash'),
  due: () => call('due'),
  capture: (text) => post('capture', { text }),
  mark: (path, outdated, replacedBy = '') => post('note/mark', { path, outdated, replacedBy }),
  history: (path) => call('history?path=' + encodeURIComponent(path)),
  revision: (path, version) => call(`revision?path=${encodeURIComponent(path)}&version=${version}`),
  revert: (path, version, ifVersion) => post('history/restore', { path, version, ifVersion }),
  restoreNote: (id) => post('trash/restore', { id }),
  search: (q, { type = '', tag = '', limit = 15 } = {}) => {
    const p = new URLSearchParams({ q, limit });
    if (type) p.set('type', type);
    if (tag) p.append('tag', tag);
    return call('search?' + p);
  },
  hub: {
    state: (rev = 0, wait = 0, signal) => call(`hub/state?rev=${rev}&wait=${wait}`, { signal }),
    task: (id) => call('hub/task?id=' + encodeURIComponent(id)),
    send: (m) => post('hub/send', m),
    read: (upTo) => post('hub/read', { upTo }),
    createTask: (t) => post('hub/task/create', t),
    updateTask: (c) => post('hub/task/update', c),
    removeAgent: (name) => post('hub/agent/remove', { name }),
    saveTrigger: (t) => post('hub/trigger/save', t),
    deleteTrigger: (id) => post('hub/trigger/delete', { id }),
    testTrigger: (id) => post('hub/trigger/test', { id }),
  },
};
