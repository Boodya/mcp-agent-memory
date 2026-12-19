import { html, useState } from '../../vendor/ui.js';
import { api } from '../api.js';
import { Icon } from '../icons.js';

export function Login({ onDone, passwordLogin }) {
  const [user, setUser] = useState('');
  const [secret, setSecret] = useState('');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const submit = async (e) => {
    e.preventDefault();
    setBusy(true); setErr('');
    try {
      await api.login(passwordLogin ? { user: user.trim(), password: secret } : { token: secret.trim() });
      onDone();
    } catch (x) { setErr(x.message); } finally { setBusy(false); }
  };
  return html`<div class="login"><form class="card" onSubmit=${submit}>
    <div class="brand"><span class="logo"><${Icon} name="graph" size=${16} /></span> Memory</div>
    <h1>Sign in</h1>
    ${passwordLogin
      ? html`<input class="input" type="text" name="username" autocomplete="username" autofocus autocapitalize="none" spellcheck="false" placeholder="Login" value=${user} onInput=${(e) => setUser(e.target.value)} aria-label="Login" />
             <input class="input" type="password" name="password" autocomplete="current-password" placeholder="Password" value=${secret} onInput=${(e) => setSecret(e.target.value)} aria-label="Password" />`
      : html`<p>Paste the server token. Run <code>mcp-memory token</code> to print it, or <code>mcp-memory ui</code> to open this page already signed in.</p>
             <input class="input" type="password" autocomplete="current-password" autofocus placeholder="Token" value=${secret} onInput=${(e) => setSecret(e.target.value)} aria-label="Token" />`}
    ${err && html`<div class="err" role="alert">${err}</div>`}
    <button class="btn primary" type="submit" disabled=${busy || !secret.trim() || (passwordLogin && !user.trim())}>${busy ? 'Checking…' : 'Sign in'}</button>
  </form></div>`;
}
