import { html, render, useState, useEffect } from '../vendor/ui.js';
import { api } from './api.js';
import { useIndex, refresh } from './data.js';
import { useRoute, installLinkHandler, href, navigate } from './router.js';
import { Icon } from './icons.js';
import { TypeDot, typeLabel } from './util.js';
import { Palette } from './palette.js';
import { Login } from './views/login.js';
import { Home } from './views/home.js';
import { Notes } from './views/notes.js';
import { Note } from './views/note.js';
import { GraphView } from './views/graph.js';
import { SearchView } from './views/search.js';
import { AgentsView } from './views/agents.js';
import { Editor } from './views/editor.js';
import { Trash } from './views/trash.js';
import { useHub } from './hubdata.js';
import { registerPwa } from './pwa.js';

function FolderNode({ node, depth, open, toggle, active }) {
  const kids = [...node.kids.values()].sort((a, b) => a.name.localeCompare(b.name));
  const isOpen = open.has(node.path);
  return html`<div>
    <div class="row">
      ${kids.length ? html`<button class=${'tw' + (isOpen ? ' open' : '')} type="button" aria-label=${(isOpen ? 'Collapse ' : 'Expand ') + node.name} aria-expanded=${isOpen} onClick=${() => toggle(node.path)}><${Icon} name="chevron" size=${12} /></button>` : html`<span class="tw"></span>`}
      <a href=${href('notes', { prefix: node.path })} class=${active === node.path ? 'active' : ''} style=${active === node.path ? { background: 'var(--accent-soft)', color: 'var(--accent-ink)' } : {}}>
        <${Icon} name="folder" size=${14} /><span class="name">${node.name}</span><span class="count">${node.count}</span></a>
    </div>
    ${isOpen && kids.length > 0 && html`<div class="kids">${kids.map((k) => html`<${FolderNode} node=${k} depth=${depth + 1} open=${open} toggle=${toggle} active=${active} />`)}</div>`}
  </div>`;
}

// Its own component: only when the server has the agent hub may its state be polled.
function AgentsNav({ active }) {
  const n = useHub().inbox.length;
  return html`<a href=${href('agents')} class=${active ? 'active' : ''}><${Icon} name="agents" />Agents${n > 0 && html`<span class="nbadge" title="Unread messages for you">${n}</span>`}</a>`;
}

function Sidebar({ route, openPalette, theme, setTheme, onLogout, session }) {
  const ix = useIndex();
  const [open, setOpen] = useState(new Set());
  const toggle = (p) => setOpen((o) => { const n = new Set(o); n.has(p) ? n.delete(p) : n.add(p); return n; });
  // keep the folder of the note being read expanded
  useEffect(() => {
    if (route.name !== 'note') return;
    const parts = route.path.split('/').filter(Boolean).slice(0, -1);
    setOpen((o) => { const n = new Set(o); let acc = ''; for (const s of parts) { acc += '/' + s; n.add(acc); } return n; });
  }, [route.name, route.path]);
  const nav = (name, label, icon) => html`<a href=${href(name)} class=${route.name === name ? 'active' : ''}><${Icon} name=${icon} />${label}</a>`;
  const folders = ix.folders ? [...ix.folders.kids.values()].sort((a, b) => a.name.localeCompare(b.name)) : [];
  const activePrefix = route.name === 'notes' ? route.query.prefix || '' : '';
  return html`<aside class="sidebar">
    <div class="sb-top">
      <a class="brand" href=${href('home')}><span class="logo"><${Icon} name="graph" size=${16} /></span>Memory</a>
      <button class="search-btn" type="button" onClick=${openPalette}><${Icon} name="search" size=${15} /><span>Search…</span><kbd>Ctrl K</kbd></button>
      <a class="btn primary new-btn" href=${href('new', { prefix: route.name === 'notes' ? route.query.prefix : '', type: route.name === 'notes' ? route.query.type : '' })}><${Icon} name="plus" size=${15} />New note</a>
    </div>
    <div class="sb-scroll">
      <nav class="nav">${nav('home', 'Home', 'home')}${nav('notes', 'All notes', 'notes')}${nav('graph', 'Graph', 'graph')}${session.hub && html`<${AgentsNav} active=${route.name === 'agents'} />`}${nav('trash', 'Trash', 'trash')}</nav>
      ${ix.loaded && html`
        <div class="sb-h">Types</div>
        <nav class="tree">${ix.types.filter((t) => t.count).map((t) => html`<a href=${href('notes', { type: t.type })}><span class=${'dot t-' + t.type}></span>${typeLabel(t.type)}<span class="count">${t.count}</span></a>`)}</nav>
        <div class="sb-h">Folders</div>
        <nav class="tree">${folders.map((f) => html`<${FolderNode} node=${f} depth=${0} open=${open} toggle=${toggle} active=${activePrefix} />`)}</nav>
        ${ix.tags.length > 0 && html`<div class="sb-h">Tags</div><div class="tagcloud">${ix.tags.slice(0, 14).map((t) => html`<a class="chip" href=${href('notes', { tag: t.tag })}>${t.tag}<span class="count">${t.count}</span></a>`)}</div>`}`}
    </div>
    <div class="sb-foot">
      <button class="icon-btn" type="button" title="Refresh" aria-label="Refresh" onClick=${() => refresh()}><${Icon} name="refresh" /></button>
      <button class="icon-btn" type="button" title="Toggle theme" aria-label="Toggle theme" onClick=${() => setTheme(theme === 'dark' ? 'light' : 'dark')}><${Icon} name=${theme === 'dark' ? 'sun' : 'moon'} /></button>
      ${session.authRequired && html`<button class="icon-btn" type="button" title="Sign out" aria-label="Sign out" onClick=${onLogout}><${Icon} name="logout" /></button>`}
      <span class="ver">${session.version || ''}</span>
    </div>
  </aside>`;
}

function currentTheme() {
  const a = document.documentElement.getAttribute('data-theme');
  return a || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
}

function Shell({ session, onLogout }) {
  const route = useRoute();
  const [palette, setPalette] = useState(false);
  const [menu, setMenu] = useState(false);
  const [theme, setThemeState] = useState(currentTheme());
  const setTheme = (t) => {
    document.documentElement.setAttribute('data-theme', t);
    try { localStorage.setItem('mm-theme', t); } catch { /* storage blocked */ }
    setThemeState(t);
  };

  useEffect(() => {
    const onKey = (e) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); setPalette((p) => !p); return; }
      const tag = (e.target.tagName || '').toLowerCase();
      if (e.key === '/' && tag !== 'input' && tag !== 'textarea' && tag !== 'select') { e.preventDefault(); setPalette(true); }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);
  useEffect(() => setMenu(false), [route.name, route.path]);

  let view;
  switch (route.name) {
    case 'home': view = html`<${Home} />`; break;
    case 'notes': view = html`<${Notes} query=${route.query} />`; break;
    case 'note': view = html`<${Note} key="note" path=${route.path} hash=${route.hash} editing=${!!route.query.edit} history=${!!route.query.history} />`; break;
    case 'new': view = html`<${Editor} key="new" query=${route.query} />`; break;
    case 'trash': view = html`<${Trash} />`; break;
    case 'graph': view = html`<${GraphView} query=${route.query} />`; break;
    case 'search': view = html`<${SearchView} query=${route.query} />`; break;
    case 'agents': if (session.hub) { view = html`<${AgentsView} query=${route.query} />`; break; } // falls through
    default: view = html`<div class="page"><div class="card empty"><p><b>Page not found</b></p><a href=${href('home')}>Go home</a></div></div>`;
  }
  return html`<div class=${'app' + (menu ? ' menu-open' : '')}>
    <${Sidebar} route=${route} openPalette=${() => setPalette(true)} theme=${theme} setTheme=${setTheme} onLogout=${onLogout} session=${session} />
    <div class="scrim" onClick=${() => setMenu(false)}></div>
    <main class="main" id="main">
      <div class="topbar"><button class="icon-btn" type="button" aria-label="Menu" onClick=${() => setMenu(true)}><${Icon} name="menu" /></button><b>Memory</b></div>
      ${view}
    </main>
    ${palette && html`<${Palette} onClose=${() => setPalette(false)} />`}
  </div>`;
}

function App() {
  const [session, setSession] = useState(null);

  const check = async () => {
    // `mcp-memory ui` opens /ui/#token=...: exchange it for a session cookie and drop it from the address bar.
    const m = /^#token=(.+)$/.exec(location.hash);
    if (m) {
      history.replaceState(null, '', location.pathname + location.search);
      try { await api.login({ token: decodeURIComponent(m[1]) }); } catch { /* fall through to the login form */ }
    }
    setSession(await api.session());
  };
  useEffect(() => { check(); }, []);
  useEffect(() => {
    const f = () => setSession((s) => (s ? { ...s, authenticated: false } : s));
    window.addEventListener('mm:unauthorized', f);
    return () => window.removeEventListener('mm:unauthorized', f);
  }, []);

  if (!session) return html`<div class="boot">Loading…</div>`;
  if (!session.authenticated) return html`<${Login} passwordLogin=${session.passwordLogin} onDone=${async () => { setSession(await api.session()); refresh(); }} />`;
  return html`<${Shell} session=${session} onLogout=${async () => { await api.logout(); setSession({ ...session, authenticated: false }); }} />`;
}

installLinkHandler();
registerPwa();
render(html`<${App} />`, document.getElementById('app'));
