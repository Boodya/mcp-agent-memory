// Markdown rendering for notes. Note bodies are untrusted: raw HTML is disabled in the
// parser and the result is sanitized again before it reaches the DOM.
import { MarkdownIt, DOMPurify, hljs } from '../vendor/markdown.js';
import { noteHref } from './router.js';

// Must match chunker.Slug on the server, so that `path#section` hits from search land on the right heading.
export function slugify(s) {
  let out = '';
  let dash = false;
  for (const ch of s.toLowerCase()) {
    if (/[\p{L}\p{Nd}]/u.test(ch)) { out += ch; dash = false; }
    else if (!dash && out.length > 0) { out += '-'; dash = true; }
  }
  return out.replace(/-+$/, '');
}

const esc = (s) => s.replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const isExternal = (h) => /^[a-z][a-z0-9+.-]*:/i.test(h) || h.startsWith('//');

const md = new MarkdownIt({
  html: false,
  linkify: true,
  breaks: false,
  highlight(code, lang) {
    if (lang && hljs.getLanguage(lang)) {
      try { return hljs.highlight(code, { language: lang, ignoreIllegals: true }).value; } catch { /* fall through */ }
    }
    return esc(code);
  },
});

// [[Target]], [[Target#section]], [[Target|label]]
md.inline.ruler.before('link', 'wikilink', (state, silent) => {
  const src = state.src;
  if (src.charCodeAt(state.pos) !== 0x5b || src.charCodeAt(state.pos + 1) !== 0x5b) return false;
  const end = src.indexOf(']]', state.pos + 2);
  if (end < 0) return false;
  const inner = src.slice(state.pos + 2, end);
  if (!inner.trim() || inner.includes('\n') || inner.includes('[')) return false;
  if (!silent) {
    const [left, label] = inner.split('|');
    const [target, anchor] = left.split('#');
    const t = state.push('wikilink', '', 0);
    t.meta = { target: target.trim(), anchor: (anchor || '').trim(), label: (label || target).trim() };
  }
  state.pos = end + 2;
  return true;
});

function noteLink(env, raw, anchor, wiki) {
  const key = wiki ? 'w:' + raw : raw;
  const resolved = env.refs ? env.refs[key] : undefined;
  if (resolved) return { href: noteHref(resolved, anchor), cls: 'note-link', title: resolved };
  if (resolved === '') return { href: '#', cls: 'broken', title: 'Note not found: ' + raw };
  return null;
}

md.renderer.rules.wikilink = (tokens, i, _o, env) => {
  const { target, anchor, label } = tokens[i].meta;
  const l = noteLink(env, target, anchor, true);
  if (!l) return esc(label);
  return `<a class="${l.cls}" href="${esc(l.href)}" title="${esc(l.title)}">${esc(label)}</a>`;
};

md.renderer.rules.link_open = (tokens, i, opts, env, self) => {
  const t = tokens[i];
  const href = t.attrGet('href') || '';
  if (href.startsWith('#')) return self.renderToken(tokens, i, opts);
  if (isExternal(href)) {
    t.attrSet('target', '_blank');
    t.attrSet('rel', 'noopener noreferrer nofollow');
    if (/^https?:/i.test(href)) t.attrJoin('class', 'ext');
    return self.renderToken(tokens, i, opts);
  }
  const [raw, anchor] = href.split('#');
  const l = noteLink(env, raw, anchor || '', false);
  if (l) {
    t.attrSet('href', l.href);
    t.attrJoin('class', l.cls);
    t.attrSet('title', l.title);
  }
  return self.renderToken(tokens, i, opts);
};

// External images are not loaded (the CSP forbids it as well): a note must not be able to call out when opened.
md.renderer.rules.image = (tokens, i) => {
  const t = tokens[i];
  const src = t.attrGet('src') || '';
  const alt = t.content || src;
  if (/^data:image\//i.test(src)) return `<img src="${esc(src)}" alt="${esc(alt)}">`;
  return `<span class="img-blocked" title="${esc(src)}">image: ${esc(alt)}</span>`;
};

md.renderer.rules.table_open = () => '<div class="table-wrap"><table>\n';
md.renderer.rules.table_close = () => '</table></div>\n';

md.renderer.rules.fence = (tokens, i) => {
  const t = tokens[i];
  const lang = (t.info || '').trim().split(/\s+/)[0];
  const inner = md.options.highlight(t.content, lang);
  return `<div class="code"><button type="button" class="copy">Copy</button><pre><code class="hljs${lang ? ' language-' + esc(lang) : ''}">${inner}</code></pre></div>\n`;
};

// Headings: stable ids (same slug rule as the search index), table of contents, anchor links.
md.renderer.rules.heading_open = (tokens, i, _o, env) => {
  const t = tokens[i];
  const title = tokens[i + 1].content;
  let id = slugify(title) || 'section';
  env.seen = env.seen || {};
  env.seen[id] = (env.seen[id] || 0) + 1;
  if (env.seen[id] > 1) id += '-' + env.seen[id];
  env.toc.push({ level: Number(t.tag.slice(1)), title, id });
  t.meta = { id };
  return `<${t.tag} id="${esc(id)}">`;
};
md.renderer.rules.heading_close = (tokens, i) => {
  let j = i - 1;
  while (j >= 0 && tokens[j].type !== 'heading_open') j--;
  const id = j >= 0 ? tokens[j].meta.id : '';
  return `<a class="anchor" href="#${esc(id)}" aria-label="Link to this section">#</a></${tokens[i].tag}>\n`;
};

// Task lists: "- [ ] item" / "- [x] item"
md.core.ruler.after('inline', 'tasks', (state) => {
  const toks = state.tokens;
  for (let i = 2; i < toks.length; i++) {
    if (toks[i].type !== 'inline' || toks[i - 1].type !== 'paragraph_open' || toks[i - 2].type !== 'list_item_open') continue;
    const first = toks[i].children && toks[i].children[0];
    const m = first && first.type === 'text' && /^\[([ xX])\]\s+/.exec(first.content);
    if (!m) continue;
    first.content = first.content.slice(m[0].length);
    const done = m[1] !== ' ';
    toks[i - 2].attrJoin('class', done ? 'task done' : 'task');
    const box = new state.Token('html_inline', '', 0);
    box.content = `<input type="checkbox" disabled${done ? ' checked' : ''}> <span>`;
    const close = new state.Token('html_inline', '', 0);
    close.content = '</span>';
    toks[i].children.unshift(box);
    toks[i].children.push(close);
  }
});

DOMPurify.addHook('afterSanitizeAttributes', (node) => {
  if (node.tagName === 'A' && node.getAttribute('target') === '_blank') node.setAttribute('rel', 'noopener noreferrer nofollow');
});

/**
 * @param {string} body markdown source
 * @param {{refs?: Record<string,string>}} ctx link targets resolved by the server
 * @returns {{html: string, toc: {level:number,title:string,id:string}[]}}
 */
export function renderMarkdown(body, ctx = {}) {
  const env = { refs: ctx.refs || {}, toc: [] };
  const raw = md.render(body, env);
  const html = DOMPurify.sanitize(raw, {
    USE_PROFILES: { html: true },
    ADD_ATTR: ['target'],
    FORBID_TAGS: ['style', 'form', 'iframe', 'object', 'embed'],
    FORBID_ATTR: ['style'],
    // Heading ids like "title" or "location" collide with document properties and would be stripped.
    // The app never looks elements up by name on document, so DOM clobbering has nothing to hit.
    SANITIZE_DOM: false,
  });
  return { html, toc: env.toc };
}
