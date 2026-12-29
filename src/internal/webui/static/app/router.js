// History API router under /ui/. Routes: / , /notes , /note/<path>[?edit=1] , /new , /trash , /graph , /search , /agents
import { useState, useEffect } from '../vendor/ui.js';

const ROOT = '/ui';

export function parseLocation(loc = location) {
  let p = loc.pathname.startsWith(ROOT) ? loc.pathname.slice(ROOT.length) : loc.pathname;
  p = p.replace(/\/+$/, '') || '/';
  const query = Object.fromEntries(new URLSearchParams(loc.search));
  const hash = decodeURIComponent((loc.hash || '').replace(/^#/, ''));
  if (p.startsWith('/note/')) {
    let notePath;
    try { notePath = '/' + decodeURIComponent(p.slice('/note/'.length)); } catch { notePath = '/' + p.slice('/note/'.length); }
    return { name: 'note', path: notePath, query, hash };
  }
  const name = { '/': 'home', '/notes': 'notes', '/graph': 'graph', '/search': 'search', '/agents': 'agents', '/new': 'new', '/trash': 'trash' }[p] || 'notfound';
  return { name, query, hash };
}

export function noteHref(path, anchor) {
  return ROOT + '/note' + encodeURI(path) + (anchor ? '#' + encodeURIComponent(anchor) : '');
}

export function href(name, query = {}) {
  const base = { home: '/', notes: '/notes', graph: '/graph', search: '/search', agents: '/agents', new: '/new', trash: '/trash' }[name];
  const q = new URLSearchParams(Object.entries(query).filter(([, v]) => v !== '' && v != null));
  return ROOT + base + (q.size ? '?' + q : '');
}

let listeners = new Set();
export function navigate(to, { replace = false } = {}) {
  if (replace) history.replaceState(null, '', to); else history.pushState(null, '', to);
  listeners.forEach((f) => f());
  window.dispatchEvent(new Event('mm:navigated'));
}

export function useRoute() {
  const [route, setRoute] = useState(parseLocation());
  useEffect(() => {
    const f = () => setRoute(parseLocation());
    listeners.add(f);
    window.addEventListener('popstate', f);
    return () => { listeners.delete(f); window.removeEventListener('popstate', f); };
  }, []);
  return route;
}

// One document-level handler turns every same-app link into a client-side navigation.
export function installLinkHandler() {
  document.addEventListener('click', (e) => {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    const a = e.target.closest && e.target.closest('a[href]');
    if (!a || a.target === '_blank' || a.hasAttribute('download')) return;
    const url = new URL(a.href, location.href);
    if (url.origin !== location.origin || !url.pathname.startsWith(ROOT + '/') && url.pathname !== ROOT) return;
    e.preventDefault();
    navigate(url.pathname + url.search + url.hash);
  });
}
