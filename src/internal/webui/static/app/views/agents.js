import { html, useState, useEffect, useMemo, useRef } from '../../vendor/ui.js';
import { api } from '../api.js';
import { useIndex } from '../data.js';
import { useHub, refreshHub } from '../hubdata.js';
import { href, navigate } from '../router.js';
import { renderMarkdown } from '../md.js';
import { Icon } from '../icons.js';
import { ago, fullDate } from '../util.js';

const TABS = [['', 'Live'], ['tasks', 'Tasks'], ['triggers', 'Triggers'], ['connect', 'Connect']];
const COLUMNS = [['open', 'Open'], ['in_progress', 'In progress'], ['blocked', 'Blocked'], ['done', 'Done']];
const STATUS = { open: 'Open', in_progress: 'In progress', blocked: 'Blocked', done: 'Done', cancelled: 'Cancelled' };
const who = (n) => (n === 'human' ? 'You' : n === 'system' ? 'Hub' : n);
// "status in_progress: note" from the log, as people say it.
const changeText = (e) => (e.kind === 'task_updated' ? e.text.replace(/(^|, )status (\w+)/, (_, a, s) => `${a}**${STATUS[s] || s}**`) : e.text);

// A stable colour per agent, from the validated palette.
const HUES = ['profile', 'project', 'area', 'topic', 'person', 'list', 'idea'];
function hue(name) {
  if (name === 'human' || name === 'system') return 'tag';
  let h = 0;
  for (const c of name) h = (h * 31 + c.codePointAt(0)) >>> 0;
  return HUES[h % HUES.length];
}
const Avatar = ({ name }) => html`<span class=${'ava t-' + hue(name)} aria-hidden="true">${name === 'human' ? '★' : [...name][0]}</span>`;

// Runs a write call, shows its error, and refreshes the page state.
function useAction() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const run = async (f) => {
    setBusy(true); setError('');
    try { const r = await f(); refreshHub(); return r === undefined ? true : r; } catch (e) { setError(e.message); return null; } finally { setBusy(false); }
  };
  return { busy, error, run, clear: () => setError('') };
}
const Err = ({ text }) => (text ? html`<div class="err" role="alert">${text}</div>` : null);

// Message text is written by agents: it goes through the same sanitizer as notes.
function Text({ text }) {
  const ix = useIndex();
  const out = useMemo(() => {
    const refs = new Proxy({}, { get: (_, k) => (typeof k === 'string' && ix.byPath.has(k) ? k : undefined) });
    const src = text.includes('`') ? text : text.replace(/(^|\s)(\/[\p{L}\p{N}_./-]+\.md)(#[\p{L}\p{N}-]+)?(?=$|[\s,;:.)])/gu,
      (m, pre, p, a) => (ix.byPath.has(p) ? `${pre}[${p}](${p}${a || ''})` : m));
    return renderMarkdown(src, { refs }).html;
  }, [text, ix.at]);
  return html`<div class="md hub-md" dangerouslySetInnerHTML=${{ __html: out }}></div>`;
}

const TaskRef = ({ id }) => html`<a class="chip" href=${href('agents', { ...currentQuery(), task: id })}>#${id}</a>`;
const currentQuery = () => Object.fromEntries(new URLSearchParams(location.search));

function AgentState({ a }) {
  if (a.listening) return html`<span class="st on"><i></i>listening</span>`;
  if (a.live) return html`<span class="st act"><i></i>${ago(a.seen)}</span>`;
  return html`<span class="st"><i></i>${ago(a.seen)}</span>`;
}

function sessionLink(s) {
  return /^(session|cse)_[A-Za-z0-9]+$/.test(s) ? 'https://claude.ai/code/' + s : null;
}

function Agents({ hub, write }) {
  const act = useAction();
  const live = hub.agents.filter((a) => a.live), rest = hub.agents.filter((a) => !a.live);
  const [all, setAll] = useState(false);
  const row = (a) => {
    const link = sessionLink(a.session);
    const tasks = hub.tasks.filter((t) => t.assignee === a.name && t.status === 'in_progress');
    return html`<li class="agent" key=${a.name}>
      <${Avatar} name=${a.name} />
      <div class="body">
        <div class="ttl"><button type="button" class="linkish" title=${'Write to ' + a.name} onClick=${() => write(a.name)}>${a.name}</button><${AgentState} a=${a} /></div>
        ${a.role && html`<div class="sum">${a.role}</div>`}
        ${a.status && html`<div class="now">${a.status}</div>`}
        <div class="meta">${a.channels.map((c) => html`<button type="button" class="linkish" onClick=${() => write('#' + c)}>#${c}</button>`)}
          ${tasks.map((t) => html`<${TaskRef} id=${t.id} />`)}
          ${a.unread > 0 && html`<span title="Not read yet">${a.unread} unread</span>`}
          ${link && html`<a href=${link} target="_blank" rel="noopener noreferrer">open session</a>`}
          ${!a.live && html`<button type="button" class="linkish" disabled=${act.busy} onClick=${() => confirm(`Remove ${a.name} and its inbox? Messages and tasks stay.`) && act.run(() => api.hub.removeAgent(a.name))}>remove</button>`}
        </div>
      </div></li>`;
  };
  return html`<div class="card"><h2>Agents <span class="count">${live.length} active of ${hub.agents.length}</span></h2><${Err} text=${act.error} />
    ${hub.agents.length === 0 ? html`<div class="empty">Nobody has checked in yet.<br /><a href=${href('agents', { tab: 'connect' })}>How to connect a session</a></div>`
      : html`<ul class="list">${live.map(row)}${(all ? rest : rest.slice(0, live.length ? 3 : 6)).map(row)}</ul>
        ${!all && rest.length > (live.length ? 3 : 6) && html`<button type="button" class="btn more" onClick=${() => setAll(true)}>Show all ${rest.length} inactive</button>`}`}
  </div>`;
}

function describe(e) {
  if (e.kind === 'joined') return html`joined${e.text ? html`: <span class="dim">${e.text}</span>` : ''}`;
  if (e.kind === 'task_created') return html`created <${TaskRef} id=${e.task} /> ${e.text}${e.target ? html` <span class="dim">for ${who(e.target)}</span>` : ''}`;
  return null;
}

function Feed({ hub, filter, reply }) {
  const box = useRef(null);
  const stick = useRef(true);
  const list = useMemo(() => hub.events.filter((e) => !filter || e.actor === filter || e.target.split(' ').includes(filter)), [hub.events, filter]);
  const last = list.length ? list[list.length - 1].id : 0;
  // Follow new messages, unless the reader scrolled up.
  useEffect(() => { const b = box.current; if (b && stick.current) b.scrollTop = b.scrollHeight; }, [last, filter]);
  if (!list.length) return html`<div class="empty">${filter ? 'Nothing here yet' : 'Messages between agents and task changes appear here.'}</div>`;
  let day = '';
  return html`<div class="feed" ref=${box} tabindex="0" aria-label="Activity" onScroll=${(ev) => { const b = ev.currentTarget; stick.current = b.scrollHeight - b.scrollTop - b.clientHeight < 60; }}>
    ${list.map((e) => {
      const d = new Date(e.ts * 1000).toLocaleDateString(undefined, { day: 'numeric', month: 'long' });
      const sep = d !== day ? html`<div class="day">${d}</div>` : null;
      day = d;
      const time = html`<time title=${fullDate(e.ts)}>${new Date(e.ts * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}</time>`;
      const line = describe(e);
      if (line) return html`${sep}<div class="ev small" key=${e.id}><${Avatar} name=${e.actor} /><div class="body"><b>${who(e.actor)}</b> ${line} ${time}</div></div>`;
      return html`${sep}<div class=${'ev' + (e.actor === 'human' ? ' mine' : '')} key=${e.id}><${Avatar} name=${e.actor} />
        <div class="body"><div class="evh"><b>${who(e.actor)}</b>
          ${e.kind === 'message' ? html`<span class="dim">→ ${e.target.split(' ').map(who).join(', ')}</span>` : html`<span class="dim">updated</span>`}
          ${e.task ? html`<${TaskRef} id=${e.task} />` : ''}${time}
          ${e.kind === 'message' && e.actor !== 'human' && html`<button type="button" class="linkish rep" onClick=${() => reply(e)}>Reply</button>`}</div>
          <${Text} text=${changeText(e)} /></div></div>`;
    })}</div>`;
}

function Composer({ hub, to, setTo, replyTo, clearReply }) {
  const act = useAction();
  const [text, setText] = useState('');
  const area = useRef(null);
  useEffect(() => { if (to && area.current) area.current.focus(); }, [to, replyTo && replyTo.id]);
  const channels = [...new Set(hub.agents.flatMap((a) => a.channels))].sort();
  const send = async (e) => {
    e && e.preventDefault();
    if (!text.trim() || !to || act.busy) return;
    const ok = await act.run(() => api.hub.send({ to: [to], text, replyTo: replyTo ? replyTo.id : 0, task: replyTo ? replyTo.task || 0 : 0 }));
    if (ok) { setText(''); clearReply(); }
  };
  return html`<form class="composer" onSubmit=${send}>
    ${replyTo && html`<div class="dim rl">Reply to ${replyTo.actor}: ${replyTo.text.slice(0, 90)}${replyTo.text.length > 90 ? '…' : ''} <button type="button" class="linkish" onClick=${clearReply}>cancel</button></div>`}
    <div class="crow"><select class="select" value=${to} onChange=${(e) => { setTo(e.target.value); clearReply(); }} aria-label="Send to">
        <option value="">Send to…</option>
        <option value="all">Everyone active</option>
        ${channels.length > 0 && html`<optgroup label="Channels">${channels.map((c) => html`<option value=${'#' + c}>#${c}</option>`)}</optgroup>`}
        <optgroup label="Agents">${hub.agents.map((a) => html`<option value=${a.name}>${a.name}${a.live ? '' : ' (inactive)'}</option>`)}
          ${to && !to.startsWith('#') && to !== 'all' && !hub.agents.some((a) => a.name === to) && html`<option value=${to}>${to}</option>`}</optgroup>
      </select>
      <textarea class="input grow" rows="2" ref=${area} value=${text} placeholder="Message to your agents. Ctrl+Enter sends." aria-label="Message"
        onInput=${(e) => setText(e.target.value)} onKeyDown=${(e) => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) send(e); }}></textarea>
      <button class="btn primary" disabled=${act.busy || !text.trim() || !to}>Send</button></div>
    <${Err} text=${act.error} />
  </form>`;
}

function Live({ hub }) {
  const [to, setTo] = useState('');
  const [replyTo, setReply] = useState(null);
  const [filter, setFilter] = useState('');
  const act = useAction();
  const reply = (e) => { setTo(e.actor); setReply(e); };
  const inbox = hub.inbox;
  const names = [...new Set(hub.events.flatMap((e) => [e.actor, ...e.target.split(' ')]).filter((x) => x && x !== 'system' && x !== 'all'))].sort();
  return html`
    ${inbox.length > 0 && html`<div class="card foryou"><h2><span class="warn-ico"><${Icon} name="alert" /></span> For you <span class="count">${inbox.length}</span>
        <button type="button" class="btn sm" disabled=${act.busy} onClick=${() => act.run(() => api.hub.read(inbox[inbox.length - 1].id))}>Mark as read</button></h2><${Err} text=${act.error} />
      ${inbox.slice(-5).map((e) => html`<div class="ev" key=${e.id}><${Avatar} name=${e.actor} /><div class="body"><div class="evh"><b>${who(e.actor)}</b>${e.task ? html`<${TaskRef} id=${e.task} />` : ''}<time>${ago(e.ts)}</time>
        ${e.actor !== 'system' && html`<button type="button" class="linkish" onClick=${() => reply(e)}>Reply</button>`}</div><${Text} text=${changeText(e)} /></div></div>`)}</div>`}
    <div class="hub-grid">
      <${Agents} hub=${hub} write=${(n) => { setTo(n); setReply(null); }} />
      <div class="card feedcard"><h2>Activity<select class="select sm" value=${filter} onChange=${(e) => setFilter(e.target.value)} aria-label="Filter activity">
          <option value="">Everything</option>${names.map((n) => html`<option value=${n}>${who(n)}</option>`)}</select></h2>
        <${Feed} hub=${hub} filter=${filter} reply=${reply} />
        <${Composer} hub=${hub} to=${to} setTo=${setTo} replyTo=${replyTo} clearReply=${() => setReply(null)} /></div>
    </div>`;
}

function AssigneeInput({ hub, value, onInput, id }) {
  const names = [...new Set([...hub.agents.map((a) => a.name), ...hub.triggers.filter((t) => t.agent !== '*' && t.agent !== 'human').map((t) => t.agent)])];
  return html`<input class="input" list=${id} value=${value} onInput=${(e) => onInput(e.target.value)} placeholder="Assignee (optional)" aria-label="Assignee" autocomplete="off" />
    <datalist id=${id}>${names.map((n) => html`<option value=${n}></option>`)}</datalist>`;
}

function NewTask({ hub, close }) {
  const act = useAction();
  const [f, setF] = useState({ title: '', body: '', assignee: '', channel: '' });
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));
  const submit = async (e) => { e.preventDefault(); if (await act.run(() => api.hub.createTask(f))) close(); };
  return html`<form class="card form" onSubmit=${submit}>
    <input class="input" required maxlength="160" value=${f.title} onInput=${(e) => set('title')(e.target.value)} placeholder="What has to be done" aria-label="Title" />
    <textarea class="input" rows="5" value=${f.body} onInput=${(e) => set('body')(e.target.value)} placeholder="Goal, context, note paths, definition of done. The agent sees only this text." aria-label="Description"></textarea>
    <div class="toolbar"><${AssigneeInput} hub=${hub} value=${f.assignee} onInput=${set('assignee')} id="new-task-agents" />
      <input class="input" value=${f.channel} onInput=${(e) => set('channel')(e.target.value)} placeholder="Channel (optional)" aria-label="Channel" />
      <button class="btn primary" disabled=${act.busy}>Create task</button><button type="button" class="btn" onClick=${close}>Cancel</button></div>
    <${Err} text=${act.error} /></form>`;
}

function Tasks({ hub, query }) {
  const [adding, setAdding] = useState(false);
  const { channel = '' } = query;
  const channels = [...new Set(hub.tasks.map((t) => t.channel).filter(Boolean))].sort();
  const tasks = hub.tasks.filter((t) => !channel || t.channel === channel);
  return html`<div class="toolbar">
      ${!adding && html`<button type="button" class="btn primary" onClick=${() => setAdding(true)}>New task</button>`}
      ${channels.length > 0 && html`<select class="select" value=${channel} aria-label="Channel" onChange=${(e) => navigate(href('agents', { tab: 'tasks', channel: e.target.value }), { replace: true })}>
        <option value="">All channels</option>${channels.map((c) => html`<option value=${c}>#${c}</option>`)}</select>`}</div>
    ${adding && html`<${NewTask} hub=${hub} close=${() => setAdding(false)} />`}
    <div class="board">${COLUMNS.map(([s, label]) => {
      const list = tasks.filter((t) => t.status === s || (s === 'done' && t.status === 'cancelled'));
      return html`<section class="col" aria-label=${label}><h2>${label} <span class="count">${list.length}</span></h2>
        ${list.slice(0, s === 'done' ? 15 : 60).map((t) => html`<a class=${'card tcard s-' + t.status} href=${href('agents', { ...query, tab: 'tasks', task: t.id })} key=${t.id}>
          <div class="ttl">${t.title}</div>
          <div class="meta"><span>#${t.id}</span>${t.assignee ? html`<span class="asg"><${Avatar} name=${t.assignee} />${who(t.assignee)}</span>` : html`<span>unassigned</span>`}
            ${t.channel && html`<span>#${t.channel}</span>`}${t.waiting.length > 0 && html`<span class="brk">waits for ${t.waiting.map((x) => '#' + x).join(', ')}</span>`}
            ${t.stale && html`<span class="brk" title="In progress, but the agent has been silent for more than two hours">agent is silent</span>`}<span>${ago(t.updated)}</span></div></a>`)}
        ${list.length === 0 && html`<div class="empty">Empty</div>`}</section>`;
    })}</div>`;
}

function TaskPanel({ id, hub, close }) {
  const act = useAction();
  const [data, setData] = useState(null);
  const [error, setError] = useState('');
  const [note, setNote] = useState('');
  const [to, setTo] = useState('');
  const panel = useRef(null);
  useEffect(() => {
    let on = true;
    api.hub.task(id).then((d) => on && (setData(d), setError(''))).catch((e) => on && setError(e.message));
    return () => { on = false; };
  }, [id, hub.rev]);
  useEffect(() => {
    panel.current && panel.current.focus();
    const f = (e) => e.key === 'Escape' && close();
    window.addEventListener('keydown', f);
    return () => window.removeEventListener('keydown', f);
  }, []);
  const change = async (c) => { if (await act.run(() => api.hub.updateTask({ id: Number(id), note, ...c }))) { setNote(''); setTo(''); } };
  const t = data && data.task;
  return html`<div class="overlay side" onMouseDown=${(e) => e.target === e.currentTarget && close()}>
    <div class="tpanel" role="dialog" aria-modal="true" aria-label=${'Task ' + id} tabindex="-1" ref=${panel}>
      <button type="button" class="icon-btn tx" aria-label="Close" onClick=${close}><${Icon} name="x" /></button>
      ${!t ? html`<div class="empty">${error || 'Loading…'}</div>` : html`
        <div class="dim">Task #${t.id}</div><h1>${t.title}</h1>
        <div class="meta-row"><span class=${'badge s-' + t.status}>${STATUS[t.status]}</span><span>${t.assignee ? who(t.assignee) : 'unassigned'}</span><span>by ${who(t.createdBy)}</span>${t.channel && html`<span>#${t.channel}</span>`}
          ${t.dependsOn.length > 0 && html`<span>after ${t.dependsOn.map((x) => html`<${TaskRef} id=${x} /> `)}</span>`}</div>
        ${t.body && html`<${Text} text=${t.body} />`}
        ${t.result && html`<h3>Result</h3><${Text} text=${t.result} />`}
        <h3>History</h3>
        ${data.log.map((e) => html`<div class="ev" key=${e.id}><${Avatar} name=${e.actor} /><div class="body"><div class="evh"><b>${who(e.actor)}</b><time title=${fullDate(e.ts)}>${ago(e.ts)}</time></div>
          ${e.kind === 'task_created' ? html`<div class="dim">created the task</div>` : html`<${Text} text=${changeText(e)} />`}</div></div>`)}
        <div class="form tform"><textarea class="input" rows="2" value=${note} onInput=${(e) => setNote(e.target.value)} placeholder="Comment for the creator and the assignee" aria-label="Comment"></textarea>
          <div class="toolbar"><button type="button" class="btn primary" disabled=${act.busy || !note.trim()} onClick=${() => change({})}>Comment</button>
            ${t.status !== 'done' && html`<button type="button" class="btn" disabled=${act.busy} onClick=${() => change({ status: 'done' })}>Done</button>`}
            ${t.status !== 'open' && html`<button type="button" class="btn" disabled=${act.busy} onClick=${() => change({ status: 'open' })}>Reopen</button>`}
            ${t.status !== 'cancelled' && t.status !== 'done' && html`<button type="button" class="btn" disabled=${act.busy} onClick=${() => change({ status: 'cancelled' })}>Cancel task</button>`}</div>
          <div class="toolbar"><${AssigneeInput} hub=${hub} value=${to} onInput=${setTo} id="panel-agents" /><button type="button" class="btn" disabled=${act.busy || !to.trim()} onClick=${() => change({ assignee: to })}>Hand over</button></div>
          <${Err} text=${act.error} /></div>`}
    </div></div>`;
}

const DEFAULTS = {
  claude_routine: { idleAfter: 300, minInterval: 300, maxPerHour: 6 },
  webhook: { idleAfter: 0, minInterval: 10, maxPerHour: 60 },
};
const routinePrompt = (agent) => `You are the agent "${agent}" in the agent hub of the Memory connector. You were started because this agent has unread events there. The routine-fire-payload block only says how many.

1. Call get_instructions(topic="agents") and follow it.
2. agent_checkin(agent="${agent}", takeover=true), then agent_inbox(agent="${agent}").
3. Do the tasks and requests addressed to you, within your normal rules. Claim a task with task_update(status="in_progress") first; if that fails, somebody else has it.
4. Finish every task with status "done" and a note with the result, or "blocked" with the reason. Ask the user through agent_send(to=["human"]).
5. Before you end, check agent_inbox once more. If there is nothing to do, stop.`;

function Copyable({ text, label = 'Copy' }) {
  const [done, setDone] = useState(false);
  return html`<div class="copybox"><pre>${text}</pre><button type="button" class="btn sm" onClick=${async () => { try { await navigator.clipboard.writeText(text); setDone(true); setTimeout(() => setDone(false), 1500); } catch { /* no clipboard access: the text can be selected */ } }}>${done ? 'Copied' : label}</button></div>`;
}

function TriggerForm({ hub, trigger, close }) {
  const act = useAction();
  const [f, setF] = useState(trigger || { id: '', name: '', kind: 'claude_routine', url: '', agent: '', enabled: true, ...DEFAULTS.claude_routine });
  const [secret, setSecret] = useState('');
  const set = (k, num) => (e) => { const v = num ? Number(e.target.value) : e.target.value; setF((x) => ({ ...x, [k]: v })); };
  const routine = f.kind === 'claude_routine';
  const submit = async (e) => { e.preventDefault(); if (await act.run(() => api.hub.saveTrigger({ ...f, secret }))) close(); };
  return html`<form class="card form" onSubmit=${submit} autocomplete="off">
    <div class="fgrid">
      <label>Kind<select class="select" value=${f.kind} disabled=${!!f.id} onChange=${(e) => setF((x) => ({ ...x, kind: e.target.value, ...DEFAULTS[e.target.value] }))}>
        <option value="claude_routine">Start a Claude cloud session</option><option value="webhook">Webhook to any address</option></select></label>
      <label>Name<input class="input" required value=${f.name} onInput=${set('name')} placeholder=${routine ? 'Backend worker' : 'Telegram notifier'} /></label>
      <label>Agent<input class="input" required value=${f.agent} onInput=${set('agent')} placeholder=${routine ? 'worker' : 'human, an agent name, or *'} list="trigger-agents" />
        <datalist id="trigger-agents">${!routine && html`<option value="human"></option>`}${hub.agents.map((a) => html`<option value=${a.name}></option>`)}</datalist></label>
      <label class="wide">${routine ? 'Fire URL' : 'URL'}<input class="input" required type="url" value=${f.url} onInput=${set('url')} placeholder=${routine ? 'https://api.anthropic.com/v1/claude_code/routines/trig_…/fire' : 'https://…'} /></label>
      <label class="wide">${routine ? 'Token' : 'Signing secret (optional)'}<input class="input" type="password" autocomplete="new-password" value=${secret} onInput=${(e) => setSecret(e.target.value)} placeholder=${f.hasSecret ? 'Saved. Leave empty to keep it' : routine ? 'sk-ant-oat01-…' : ''} /></label>
      <label>Wake after silence, s<input class="input" type="number" min="0" max="86400" value=${f.idleAfter} onInput=${set('idleAfter', true)} /></label>
      <label>Pause between wake-ups, s<input class="input" type="number" min="0" max="86400" value=${f.minInterval} onInput=${set('minInterval', true)} /></label>
      <label>At most per hour<input class="input" type="number" min="1" max=${routine ? 30 : 600} value=${f.maxPerHour} onInput=${set('maxPerHour', true)} /></label>
    </div>
    ${routine && html`<details open=${!f.id}><summary>How to get the URL and the token</summary><ol>
        <li>Open <a href="https://claude.ai/code/routines" target="_blank" rel="noopener noreferrer">claude.ai/code/routines</a>, create a scheduled task, choose the repository, keep the Memory connector and paste this prompt:
          <${Copyable} text=${routinePrompt(f.agent || 'worker')} label="Copy prompt" /></li>
        <li>As the trigger choose <b>API</b>. Copy the fire URL and the token here: the token is shown only once.</li></ol>
      <p class="dim">Every wake-up starts a new session and uses your Claude subscription.</p></details>`}
    ${!routine && html`<p class="dim">Sends JSON with the agent name and its unread events, signed as in standardwebhooks.com. Choose <code>human</code> to be told when agents write to you.</p>`}
    <div class="toolbar"><button class="btn primary" disabled=${act.busy}>Save</button><button type="button" class="btn" onClick=${close}>Cancel</button></div>
    <${Err} text=${act.error} /></form>`;
}

function Triggers({ hub }) {
  const act = useAction();
  const [edit, setEdit] = useState(null); // null, 'new' or a trigger
  const [tested, setTested] = useState({});
  const names = new Map(hub.triggers.map((t) => [t.id, t.name]));
  const test = async (t) => {
    if (t.kind === 'claude_routine' && !confirm('This starts a real Claude session. Continue?')) return;
    const r = await act.run(() => api.hub.testTrigger(t.id));
    if (r) setTested((x) => ({ ...x, [t.id]: r }));
  };
  return html`<p class="lead">A trigger wakes an agent that is not running: when it has unread events and has been silent for a while, the server calls the address below. Sessions that are open on your computer do not need one, see <a href=${href('agents', { tab: 'connect' })}>Connect</a>.</p>
    ${edit === null && html`<div class="toolbar"><button type="button" class="btn primary" onClick=${() => setEdit('new')}>New trigger</button></div>`}
    ${edit !== null && html`<${TriggerForm} key=${edit.id || 'new'} hub=${hub} trigger=${edit === 'new' ? null : edit} close=${() => setEdit(null)} />`}
    <${Err} text=${act.error} />
    <div class="card"><h2>Triggers <span class="count">${hub.triggers.length}</span></h2>
      ${hub.triggers.length === 0 ? html`<div class="empty">No triggers yet</div>` : html`<ul class="list">${hub.triggers.map((t) => html`<li class="trow" key=${t.id}><div class="body">
        <div class="ttl">${t.name} ${!t.enabled && html`<span class="badge">off</span>`}</div>
        <div class="meta"><span>${t.kind === 'claude_routine' ? 'Claude cloud session' : 'webhook'} for <b>${t.agent === '*' ? 'any agent' : who(t.agent)}</b></span><span class="path">${t.url}</span>
          ${t.kind === 'claude_routine' && !t.hasSecret && html`<span class="brk">no token</span>`}</div>
        ${tested[t.id] && html`<div class=${tested[t.id].ok ? 'dim' : 'err'}>Test: ${tested[t.id].detail} ${tested[t.id].session && html`<a href=${tested[t.id].session} target="_blank" rel="noopener noreferrer">open session</a>`}</div>`}</div>
        <div class="acts"><button type="button" class="btn sm" disabled=${act.busy} onClick=${() => test(t)}>Test</button>
          <button type="button" class="btn sm" disabled=${act.busy} onClick=${() => act.run(() => api.hub.saveTrigger({ ...t, enabled: !t.enabled }))}>${t.enabled ? 'Turn off' : 'Turn on'}</button>
          <button type="button" class="btn sm" onClick=${() => setEdit(t)}>Edit</button>
          <button type="button" class="btn sm" disabled=${act.busy} onClick=${() => confirm(`Delete the trigger "${t.name}"?`) && act.run(() => api.hub.deleteTrigger(t.id))}>Delete</button></div></li>`)}</ul>`}</div>
    ${hub.deliveries.length > 0 && html`<div class="card" style="margin-top:16px"><h2>Recent wake-ups</h2><ul class="list">${hub.deliveries.slice(0, 20).map((d) => html`<li class="trow" key=${d.id}><div class="body">
      <div class="meta"><span class=${'badge d-' + d.status}>${d.status}</span><b>${who(d.agent)}</b><span>${names.get(d.trigger) || 'deleted trigger'}</span><span>${d.detail}</span>
        ${d.attempts > 1 && html`<span>${d.attempts} attempts</span>`}${d.session && html`<a href=${d.session} target="_blank" rel="noopener noreferrer">open session</a>`}</div></div>
      <div class="right" title=${fullDate(d.sent || d.due)}>${d.status === 'pending' && d.due > Date.now() / 1000 ? 'at ' + new Date(d.due * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) : ago(d.sent || d.due)}</div></li>`)}</ul></div>`}`;
}

function Connect() {
  const local = /^(localhost|127\.|\[::1\])/.test(location.host);
  const cmd = local ? 'mcp-memory hook --print-config' : `mcp-memory hook --url ${location.origin} --token-file ~/.mcp-memory/remote-token --print-config`;
  return html`<div class="cx">
    <div class="card"><h2>1. Any session: chat, cloud, terminal</h2><div class="pad"><p>Every session with the Memory connector has the hub tools. Tell it to join, for example:</p>
      <${Copyable} text=${'Join the agent hub as "backend" in the channel "myproject": read get_instructions(topic="agents"), check in, read your inbox and take a task from task_list.'} />
      <p class="dim">An open session reads new messages when it calls the hub, or while it waits in agent_inbox.</p></div></div>
    <div class="card"><h2>2. Claude Code on your computer: wake an idle session</h2><div class="pad"><p>Install the hooks once. After that a session that checked in is woken as soon as something arrives for it. Print the settings with:</p>
      <${Copyable} text=${cmd} />
      <p>and merge the output into <code>~/.claude/settings.json</code>.${!local && html` The file <code>remote-token</code> holds the token of this server (<code>mcp-memory token</code> prints it).`} A session that never joins the hub is not affected.</p></div></div>
    <div class="card"><h2>3. Nobody is running: start a cloud session</h2><div class="pad"><p>Create a <a href=${href('agents', { tab: 'triggers' })}>trigger</a> for an agent name. When a task or a message arrives for that name, the server starts a Claude session that takes it.</p></div></div>
  </div>`;
}

export function AgentsView({ query }) {
  const hub = useHub({ follow: true });
  const { tab = '', task = '' } = query;
  const go = (patch) => href('agents', { ...query, ...patch });
  let body;
  if (!hub.loaded) body = html`<div class="empty">${hub.error || 'Loading…'}</div>`;
  else if (tab === 'tasks') body = html`<${Tasks} hub=${hub} query=${query} />`;
  else if (tab === 'triggers') body = html`<${Triggers} hub=${hub} />`;
  else if (tab === 'connect') body = html`<${Connect} />`;
  else body = html`<${Live} hub=${hub} />`;
  return html`<div class="page hub">
    <div class="page-h"><h1>Agents</h1><nav class="tabs">${TABS.map(([t, label]) => html`<a href=${href('agents', { tab: t })} class=${t === tab ? 'on' : ''} aria-current=${t === tab ? 'page' : undefined}>${label}</a>`)}</nav>
      ${hub.loaded && hub.error && html`<span class="brk">${hub.error}</span>`}</div>
    ${body}
    ${task && hub.loaded && html`<${TaskPanel} key=${task} id=${task} hub=${hub} close=${() => navigate(go({ task: '' }))} />`}
  </div>`;
}
