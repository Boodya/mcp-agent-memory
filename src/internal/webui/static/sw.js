// Service worker: makes the UI installable and lets the app shell open without
// a network. It caches ONLY the public static files (scripts, styles, icons).
// Notes, search results and everything under /ui/api/ always go to the network
// and are never stored, so no memory content ends up in a browser cache.
const CACHE = 'mm-shell-v2';
const SHELL = ['/ui/', '/ui/css/app.css', '/ui/app/main.js', '/ui/app/theme.js', '/ui/manifest.webmanifest', '/ui/img/icon-192.png'];

self.addEventListener('install', (e) => {
  e.waitUntil(caches.open(CACHE).then((c) => c.addAll(SHELL)).then(() => self.skipWaiting()));
});

self.addEventListener('activate', (e) => {
  e.waitUntil(
    caches.keys().then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim()),
  );
});

const isStatic = (u) => /^\/ui\/(app|css|vendor|img)\//.test(u.pathname) || u.pathname === '/ui/manifest.webmanifest';

self.addEventListener('fetch', (e) => {
  const req = e.request;
  if (req.method !== 'GET') return;
  const url = new URL(req.url);
  if (url.origin !== location.origin || !url.pathname.startsWith('/ui/') || url.pathname.startsWith('/ui/api/')) return;

  if (req.mode === 'navigate') {
    // Every page is the same shell; the router and the API do the rest.
    e.respondWith(fetch(req).catch(() => caches.match('/ui/')));
    return;
  }
  if (isStatic(url)) {
    // Network first, so a new deploy is picked up at once; the cache is the offline fallback.
    e.respondWith(
      fetch(req).then((res) => {
        if (res.ok) { const copy = res.clone(); caches.open(CACHE).then((c) => c.put(req, copy)); }
        return res;
      }).catch(() => caches.match(req)),
    );
  }
});
