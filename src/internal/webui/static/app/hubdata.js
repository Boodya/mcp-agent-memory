// State of the agent hub. While the Agents page is open a long poll keeps it live;
// elsewhere it is only refreshed now and then for the unread badge.
import { useState, useEffect } from '../vendor/ui.js';
import { api } from './api.js';

const state = { loaded: false, error: null, rev: 0, skew: 0, agents: [], tasks: [], events: [], inbox: [], triggers: [], deliveries: [] };
const subs = new Set();
let live = 0;        // mounted live views
let running = null;  // AbortController of the live loop
const emit = () => subs.forEach((f) => f());
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function apply(s) {
  Object.assign(state, s, { loaded: true, error: null, skew: s.now - Date.now() / 1000 });
  emit();
}

export async function refreshHub() {
  try { apply(await api.hub.state()); } catch (e) { state.error = e.message; emit(); }
}

async function loop() {
  if (running) return;
  const ctl = running = new AbortController();
  let bad = 0;
  while (live > 0 && !ctl.signal.aborted) {
    try {
      apply(await api.hub.state(state.loaded ? state.rev : 0, state.loaded ? 25 : 0, ctl.signal));
      bad = 0;
    } catch (e) {
      if (ctl.signal.aborted || e.status === 401) break;
      state.error = 'Connection lost, retrying: ' + e.message; emit();
      await sleep(Math.min(++bad * 2000, 20000));
    }
  }
  if (running === ctl) running = null;
}

export function useHub({ follow = false } = {}) {
  const [, tick] = useState(0);
  useEffect(() => {
    const f = () => tick((x) => x + 1);
    subs.add(f);
    let timer;
    if (follow) { live++; loop(); timer = setInterval(f, 15000); } // re-render so that "2 minutes ago" stays true
    else {
      if (!state.loaded) refreshHub();
      timer = setInterval(() => { if (!document.hidden && !live) refreshHub(); }, 60000);
    }
    return () => {
      subs.delete(f);
      clearInterval(timer);
      if (follow && --live === 0 && running) { running.abort(); running = null; }
    };
  }, [follow]);
  return state;
}
