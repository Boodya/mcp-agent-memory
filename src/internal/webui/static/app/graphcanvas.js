// Force-directed graph on a canvas: pan, zoom, drag, hover and selection highlighting.
// Props: nodes [{id,label,type,deg,summary,tags,kind?}], edges [{source,target,kind?}],
//        selected, focus (id), labels ('auto'|'all'|'none'), onSelect(id|null), onOpen(id), compact
import { html, useEffect, useRef, useState } from '../vendor/ui.js';
import { forceSimulation, forceLink, forceManyBody, forceCenter, forceCollide, forceX, forceY } from '../vendor/force.js';

const reduceMotion = () => matchMedia('(prefers-reduced-motion: reduce)').matches;
const radius = (n) => (n.kind === 'tag' ? 5 : 4.5 + Math.sqrt(n.deg) * 2.4);

function readColors() {
  const cs = getComputedStyle(document.documentElement);
  const v = (k) => cs.getPropertyValue(k).trim();
  const type = {};
  for (const t of ['profile', 'project', 'area', 'topic', 'person', 'list', 'idea', 'tag']) type[t] = v('--t-' + t) || '#888';
  return { type, edge: v('--edge'), surface: v('--surface'), text: v('--text'), text2: v('--text-2'), accent: v('--accent') };
}

export function GraphCanvas({ nodes, edges, selected, focus, labels = 'auto', onSelect, onOpen, compact = false }) {
  const canvas = useRef(null);
  const box = useRef(null);
  const S = useRef({ k: 1, tx: 0, ty: 0, hover: null, drag: null, pan: null, w: 0, h: 0, dirty: true, pos: new Map(), sim: null, nodes: [], links: [], adj: new Map(), colors: null, fitted: false });
  const props = useRef({});
  props.current = { selected, focus, labels, onSelect, onOpen, compact };
  const [tip, setTip] = useState(null);

  const mark = () => { S.current.dirty = true; };

  // (Re)build the simulation when the data changes; keep positions of nodes that stay.
  useEffect(() => {
    const s = S.current;
    if (s.sim) { for (const n of s.nodes) s.pos.set(n.id, { x: n.x, y: n.y }); s.sim.stop(); }
    s.nodes = nodes.map((n) => {
      const p = s.pos.get(n.id);
      return { ...n, r: radius(n), x: p ? p.x : (Math.random() - 0.5) * 240, y: p ? p.y : (Math.random() - 0.5) * 240 };
    });
    const byId = new Map(s.nodes.map((n) => [n.id, n]));
    s.links = edges.filter((e) => byId.has(e.source) && byId.has(e.target)).map((e) => ({ ...e }));
    s.adj = new Map(s.nodes.map((n) => [n.id, new Set()]));
    for (const l of s.links) { s.adj.get(l.source).add(l.target); s.adj.get(l.target).add(l.source); }
    s.sim = forceSimulation(s.nodes)
      .force('link', forceLink(s.links).id((d) => d.id).distance((l) => (l.kind === 'tag' ? 80 : compact ? 70 : 64)).strength((l) => (l.kind === 'tag' ? 0.18 : 0.5)))
      .force('charge', forceManyBody().strength((d) => (d.kind === 'tag' ? -90 : (compact ? -260 : -150) - d.deg * 14)).distanceMax(420))
      .force('collide', forceCollide().radius((d) => d.r + 3))
      .force('center', forceCenter(0, 0))
      .force('x', forceX(0).strength(0.045))
      .force('y', forceY(0).strength(0.045))
      .alphaDecay(0.04)
      .on('tick', mark);
    const fresh = s.pos.size === 0;
    if (fresh || reduceMotion()) { s.sim.stop(); for (let i = 0; i < 220; i++) s.sim.tick(); }
    else s.sim.alpha(0.5).restart();
    if (!s.fitted || fresh) fit();
    mark();
    return () => s.sim && s.sim.stop();
  }, [nodes, edges]);

  function fit(pad = 48) {
    const s = S.current;
    if (!s.w || !s.nodes.length) return;
    let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
    for (const n of s.nodes) { x0 = Math.min(x0, n.x - n.r); y0 = Math.min(y0, n.y - n.r); x1 = Math.max(x1, n.x + n.r); y1 = Math.max(y1, n.y + n.r); }
    const gw = Math.max(x1 - x0, 80), gh = Math.max(y1 - y0, 80);
    const room = props.current.compact ? 70 : 0; // labels sit to the right of their nodes
    s.k = Math.min(props.current.compact ? 1.3 : 2.2, Math.max(0.15, Math.min((s.w - pad * 2 - room) / gw, (s.h - pad * 2) / gh)));
    s.tx = (s.w - room) / 2 - ((x0 + x1) / 2) * s.k;
    s.ty = s.h / 2 - ((y0 + y1) / 2) * s.k;
    s.fitted = true;
    mark();
  }

  // Canvas size, theme colours, render loop and pointer handling (set up once).
  useEffect(() => {
    const cv = canvas.current, s = S.current;
    const ctx = cv.getContext('2d');
    s.colors = readColors();
    const resize = () => {
      const r = box.current.getBoundingClientRect();
      const dpr = window.devicePixelRatio || 1;
      s.w = r.width; s.h = r.height;
      cv.width = Math.round(r.width * dpr); cv.height = Math.round(r.height * dpr);
      cv.style.width = r.width + 'px'; cv.style.height = r.height + 'px';
      if (!s.fitted) fit();
      mark();
    };
    const ro = new ResizeObserver(resize); ro.observe(box.current); resize();
    const mo = new MutationObserver(() => { s.colors = readColors(); mark(); });
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
    const mq = matchMedia('(prefers-color-scheme: dark)');
    const onScheme = () => { s.colors = readColors(); mark(); };
    mq.addEventListener('change', onScheme);

    let raf;
    const loop = () => { raf = requestAnimationFrame(loop); if (s.dirty) { s.dirty = false; draw(ctx); } };
    loop();

    const toWorld = (px, py) => [(px - s.tx) / s.k, (py - s.ty) / s.k];
    const pick = (px, py, slop = 5) => {
      const [wx, wy] = toWorld(px, py);
      let best = null, bd = Infinity;
      for (const n of s.nodes) {
        const d = Math.hypot(n.x - wx, n.y - wy) - n.r;
        if (d < slop / s.k && d < bd) { best = n; bd = d; }
      }
      return best;
    };
    const rel = (e) => { const r = cv.getBoundingClientRect(); return [e.clientX - r.left, e.clientY - r.top]; };
    let moved = 0;
    // Two fingers pinch-zoom around their midpoint; a finger needs a bigger hit area than a mouse.
    const ptrs = new Map();
    let pinch = null;
    const startPinch = () => {
      const [a, b] = [...ptrs.values()];
      const mx = (a[0] + b[0]) / 2, my = (a[1] + b[1]) / 2;
      pinch = { d: Math.hypot(a[0] - b[0], a[1] - b[1]) || 1, k: s.k, wx: (mx - s.tx) / s.k, wy: (my - s.ty) / s.k };
    };
    const down = (e) => {
      cv.setPointerCapture(e.pointerId);
      const [px, py] = rel(e);
      ptrs.set(e.pointerId, [px, py]);
      if (ptrs.size === 2) {
        if (s.drag) { s.drag.fx = null; s.drag.fy = null; s.sim.alphaTarget(0); }
        s.drag = null; s.pan = null; moved = 99;
        startPinch();
        return;
      }
      moved = 0;
      const n = pick(px, py, e.pointerType === 'touch' ? 16 : 5);
      if (n) { s.drag = n; n.fx = n.x; n.fy = n.y; s.sim.alphaTarget(0.25).restart(); }
      else s.pan = { x: px, y: py, tx: s.tx, ty: s.ty };
    };
    const move = (e) => {
      const [px, py] = rel(e);
      if (ptrs.has(e.pointerId)) ptrs.set(e.pointerId, [px, py]);
      if (pinch && ptrs.size >= 2) {
        const [a, b] = [...ptrs.values()];
        const mx = (a[0] + b[0]) / 2, my = (a[1] + b[1]) / 2;
        s.k = Math.min(5, Math.max(0.1, pinch.k * (Math.hypot(a[0] - b[0], a[1] - b[1]) / pinch.d)));
        s.tx = mx - pinch.wx * s.k; s.ty = my - pinch.wy * s.k;
        mark(); return;
      }
      if (s.drag) {
        moved++;
        const [wx, wy] = toWorld(px, py);
        s.drag.fx = wx; s.drag.fy = wy;
        mark(); return;
      }
      if (s.pan) {
        moved++;
        s.tx = s.pan.tx + (px - s.pan.x); s.ty = s.pan.ty + (py - s.pan.y);
        mark(); return;
      }
      const n = pick(px, py);
      if (n !== s.hover) { s.hover = n; cv.style.cursor = n ? 'pointer' : 'grab'; mark(); }
      setTip(n ? { n, x: px, y: py } : null);
    };
    const up = (e) => {
      cv.releasePointerCapture(e.pointerId);
      ptrs.delete(e.pointerId);
      if (pinch) { if (ptrs.size < 2) pinch = null; return; } // lifting a finger after a pinch selects nothing
      const wasNode = s.drag, wasPan = s.pan;
      if (s.drag) { s.drag.fx = null; s.drag.fy = null; s.sim.alphaTarget(0); }
      s.drag = null; s.pan = null;
      if (moved < 4) {
        if (wasNode) props.current.onSelect && props.current.onSelect(wasNode.id);
        else if (wasPan) props.current.onSelect && props.current.onSelect(null);
      }
    };
    const dbl = (e) => {
      const [px, py] = rel(e);
      const n = pick(px, py);
      if (n && props.current.onOpen) props.current.onOpen(n.id);
    };
    const wheel = (e) => {
      e.preventDefault();
      const [px, py] = rel(e);
      const [wx, wy] = toWorld(px, py);
      s.k = Math.min(5, Math.max(0.1, s.k * Math.exp(-e.deltaY * 0.0015)));
      s.tx = px - wx * s.k; s.ty = py - wy * s.k;
      mark();
    };
    const leave = () => { s.hover = null; setTip(null); mark(); };
    cv.style.cursor = 'grab';
    cv.addEventListener('pointerdown', down);
    cv.addEventListener('pointermove', move);
    cv.addEventListener('pointerup', up);
    cv.addEventListener('pointerleave', leave);
    cv.addEventListener('dblclick', dbl);
    cv.addEventListener('wheel', wheel, { passive: false });
    s.api = {
      zoom: (f) => { const cx = s.w / 2, cy = s.h / 2, [wx, wy] = toWorld(cx, cy); s.k = Math.min(5, Math.max(0.1, s.k * f)); s.tx = cx - wx * s.k; s.ty = cy - wy * s.k; mark(); },
      fit: () => fit(),
    };
    return () => {
      cancelAnimationFrame(raf); ro.disconnect(); mo.disconnect(); mq.removeEventListener('change', onScheme);
      cv.removeEventListener('pointerdown', down); cv.removeEventListener('pointermove', move); cv.removeEventListener('pointerup', up);
      cv.removeEventListener('pointerleave', leave); cv.removeEventListener('dblclick', dbl); cv.removeEventListener('wheel', wheel);
    };
  }, []);

  useEffect(mark, [selected, focus, labels]);

  function draw(ctx) {
    const s = S.current, c = s.colors, P = props.current;
    const dpr = window.devicePixelRatio || 1;
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, s.w, s.h);
    const active = s.hover ? s.hover.id : P.selected;
    const near = active ? s.adj.get(active) : null;
    const dim = (id) => active && id !== active && !(near && near.has(id));

    ctx.save();
    ctx.translate(s.tx, s.ty); ctx.scale(s.k, s.k);
    for (const l of s.links) {
      const a = l.source, b = l.target;
      if (typeof a !== 'object') continue;
      const hot = active && (a.id === active || b.id === active);
      ctx.beginPath(); ctx.moveTo(a.x, a.y); ctx.lineTo(b.x, b.y);
      ctx.strokeStyle = hot ? c.accent : c.edge;
      ctx.globalAlpha = hot ? 0.95 : active ? 0.1 : l.kind === 'tag' ? 0.22 : 0.45;
      ctx.lineWidth = (hot ? 1.8 : 1) / Math.sqrt(s.k);
      ctx.setLineDash(l.kind === 'tag' ? [3 / s.k, 3 / s.k] : []);
      ctx.stroke();
    }
    ctx.setLineDash([]);
    for (const n of s.nodes) {
      ctx.globalAlpha = dim(n.id) ? 0.22 : 1;
      const col = c.type[n.kind === 'tag' ? 'tag' : n.type] || '#888';
      if (n.id === P.selected || n.id === P.focus) {
        ctx.beginPath(); ctx.arc(n.x, n.y, n.r + 4, 0, 6.2832);
        ctx.strokeStyle = c.accent; ctx.lineWidth = 2 / s.k; ctx.stroke();
      }
      ctx.beginPath();
      if (n.kind === 'tag') {
        const r = n.r; ctx.roundRect(n.x - r, n.y - r, r * 2, r * 2, 2);
      } else ctx.arc(n.x, n.y, n.r, 0, 6.2832);
      ctx.fillStyle = col; ctx.fill();
      ctx.strokeStyle = c.surface; ctx.lineWidth = 1.5 / s.k; ctx.stroke(); // surface ring keeps overlapping marks apart
    }
    ctx.restore();

    // Labels, in screen space, greedy by importance so they do not pile up.
    if (P.labels !== 'none') {
      ctx.font = '12px ' + getComputedStyle(document.body).fontFamily;
      ctx.textBaseline = 'middle';
      const cand = s.nodes.filter((n) => {
        if (n.id === active || n.id === P.selected || n.id === P.focus || (near && near.has(n.id))) return true;
        if (dim(n.id)) return false;
        if (P.labels === 'all') return true;
        return n.deg >= 3 || s.k > 1.5 || (n.kind === 'tag' && s.k > 0.9);
      }).sort((a, b) => (b.id === active) - (a.id === active) || b.deg - a.deg);
      const placed = [];
      // In "hubs" mode the number of ordinary labels grows with zoom, so a big graph stays readable.
      let budget = P.labels === 'all' ? Infinity : Math.round(12 + 26 * s.k * s.k);
      for (const n of cand) {
        const text = n.label.length > 34 ? n.label.slice(0, 33) + '…' : n.label;
        const x = n.x * s.k + s.tx + n.r * s.k + 5, y = n.y * s.k + s.ty;
        if (x < -50 || y < -10 || x > s.w + 50 || y > s.h + 10) continue;
        const w = ctx.measureText(text).width;
        const r = [x - 2, y - 8, x + w + 2, y + 8];
        const must = n.id === active || n.id === P.selected || n.id === P.focus;
        if (!must && (budget <= 0 || placed.some((p) => r[0] < p[2] && r[2] > p[0] && r[1] < p[3] && r[3] > p[1]))) continue;
        if (!must) budget--;
        placed.push(r);
        ctx.globalAlpha = 1;
        ctx.lineWidth = 3.5; ctx.lineJoin = 'round';
        ctx.strokeStyle = c.surface; ctx.strokeText(text, x, y);
        ctx.fillStyle = must ? c.text : c.text2; ctx.fillText(text, x, y);
      }
    }
    ctx.globalAlpha = 1;
  }

  const t = tip && tip.n;
  return html`<div class="gc-box" ref=${box}>
    <canvas class="gc" ref=${canvas} role="img" aria-label="Graph of linked notes. A list of the same notes is available on the Notes page."></canvas>
    ${t && !compact && html`<div class="tip" style=${{ left: Math.min(tip.x + 14, S.current.w - 290) + 'px', top: Math.min(tip.y + 14, S.current.h - 110) + 'px' }}>
      <div class="tt">${t.label}</div>
      ${t.summary && html`<div class="ts">${t.summary}</div>`}
      <div class="tm">${t.kind === 'tag' ? 'tag' : t.type} · ${t.deg} link${t.deg === 1 ? '' : 's'}</div>
    </div>`}
    ${!compact && html`<div class="zoom">
      <button title="Zoom in" aria-label="Zoom in" onClick=${() => S.current.api.zoom(1.3)}>+</button>
      <button title="Zoom out" aria-label="Zoom out" onClick=${() => S.current.api.zoom(1 / 1.3)}>−</button>
      <button title="Fit to screen" aria-label="Fit to screen" onClick=${() => S.current.api.fit()}>⤢</button>
    </div>`}
  </div>`;
}
