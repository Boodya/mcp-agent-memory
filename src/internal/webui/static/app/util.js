import { html } from '../vendor/ui.js';

export const TYPE_ORDER = ['profile', 'project', 'area', 'topic', 'person', 'list', 'idea'];
export const typeLabel = (t) => t.charAt(0).toUpperCase() + t.slice(1);

const rtf = new Intl.RelativeTimeFormat(undefined, { numeric: 'auto' });
const UNITS = [['year', 31536000], ['month', 2592000], ['week', 604800], ['day', 86400], ['hour', 3600], ['minute', 60]];
export function ago(ts) {
  const diff = ts - Date.now() / 1000;
  for (const [u, s] of UNITS) if (Math.abs(diff) >= s) return rtf.format(Math.round(diff / s), u);
  return 'just now';
}
export const fullDate = (ts) => new Date(ts * 1000).toLocaleString();

export function folderOf(path) { return path.slice(0, path.lastIndexOf('/')) || '/'; }

// Search snippets are raw markdown chunks: reduce them to readable text.
export function plain(md) {
  return (md || '')
    .replace(/```[\w-]*/g, ' ')
    .replace(/!?\[\[([^\]|#]+)(?:#[^\]|]*)?(?:\|([^\]]*))?\]\]/g, (_, a, b) => b || a)
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/(^|\s)#{1,6}\s+/g, '$1')
    .replace(/[*_`>|]+/g, ' ')
    .replace(/\s-\s\[[ xX]\]\s/g, ' · ')
    .replace(/\s+-\s+/g, ' · ')
    .replace(/\s+/g, ' ')
    .trim();
}

// Splits text around query words and wraps matches in <mark> (no innerHTML).
export function Highlight({ text, query }) {
  const words = (query || '').split(/\s+/).map((w) => w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).filter((w) => w.length > 1);
  if (!words.length || !text) return html`${text || ''}`;
  const re = new RegExp('(' + words.join('|') + ')', 'giu');
  const parts = text.split(re);
  return html`${parts.map((p, i) => (i % 2 ? html`<mark>${p}</mark>` : p))}`;
}

export function TypeDot({ type }) { return html`<span class=${'dot t-' + type}></span>`; }

export function TypeBadge({ type, href }) {
  const inner = html`<span class=${'dot t-' + type}></span>${typeLabel(type)}`;
  return href ? html`<a class="badge" href=${href}>${inner}</a>` : html`<span class="badge">${inner}</span>`;
}

export function debounce(fn, ms) {
  let t;
  const d = (...a) => { clearTimeout(t); t = setTimeout(() => fn(...a), ms); };
  d.cancel = () => clearTimeout(t);
  return d;
}
