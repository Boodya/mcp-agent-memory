// Thin fetch wrapper for the read-only JSON API.
const BASE = '/ui/api/';

export class ApiError extends Error {
  constructor(status, message) { super(message); this.status = status; }
}

async function call(path, opts = {}) {
  const res = await fetch(BASE + path, { credentials: 'same-origin', ...opts });
  let data = null;
  try { data = await res.json(); } catch { /* empty or non-JSON body */ }
  if (res.status === 401 && path !== 'login') window.dispatchEvent(new Event('mm:unauthorized'));
  if (!res.ok) throw new ApiError(res.status, (data && data.error) || res.statusText);
  return data;
}

export const api = {
  session: () => call('session'),
  login: (creds) => call('login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(creds) }),
  logout: () => call('logout', { method: 'POST' }),
  notes: () => call('notes'),
  note: (path) => call('note?path=' + encodeURIComponent(path)),
  graph: () => call('graph'),
  search: (q, { type = '', tag = '', limit = 15 } = {}) => {
    const p = new URLSearchParams({ q, limit });
    if (type) p.set('type', type);
    if (tag) p.append('tag', tag);
    return call('search?' + p);
  },
};
