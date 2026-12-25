'use strict';
// Homie's web app: plain JavaScript, no build step.

const root = document.getElementById('root');
const S = { me: null, state: null, runtimes: [], convs: [], lab: null, alerts: null, page: null, timers: [] };

// ---------------------------------------------------------------- helpers

function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === null || v === undefined || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2).toLowerCase(), v);
    else if (k === 'class') el.className = v;
    else if (k === 'style' && typeof v === 'object') Object.assign(el.style, v);
    else if (k === 'html') el.innerHTML = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  add(el, kids);
  return el;
}
function add(el, kids) {
  for (const k of kids) {
    if (k === null || k === undefined || k === false) continue;
    if (Array.isArray(k)) add(el, k);
    else el.append(k instanceof Node ? k : document.createTextNode(String(k)));
  }
}
// set replaces an element's children, skipping null and false.
function set(el, ...kids) { el.replaceChildren(); add(el, kids); return el; }
function svgEl(tag, attrs) {
  const el = document.createElementNS('http://www.w3.org/2000/svg', tag);
  for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
  return el;
}

async function api(method, path, body) {
  const session = S.me;
  const opt = { method, headers: { 'X-Homie': '1' }, credentials: 'same-origin' };
  if (body !== undefined) { opt.body = JSON.stringify(body); opt.headers['Content-Type'] = 'application/json'; }
  const res = await fetch(path, opt);
  let data = null;
  try { data = await res.json(); } catch (e) { /* empty */ }
  if (res.status === 401 && path !== '/api/login') {
    // A late dashboard response must not replace the sign-in form or a newer session.
    if (session?.authed && S.me === session) { S.me = null; boot(); }
    throw new Error('Sign in first');
  }
  if (!res.ok) throw new Error((data && data.error) || ('HTTP ' + res.status));
  return data;
}

let toastTimer = null;
function toast(msg) {
  document.querySelectorAll('.toast').forEach((t) => t.remove());
  const t = h('div', { class: 'toast', role: 'status' }, msg);
  document.body.append(t);
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.remove(), 4000);
}

function sheet(build, canClose = () => true) {
  const previous = document.activeElement;
  const veil = h('div', { class: 'veil', onclick: (e) => { if (e.target === veil) close(); } });
  const box = h('div', { class: 'sheet', role: 'dialog', 'aria-modal': 'true' });
  veil.append(box);
  const close = () => {
    if (!canClose()) return;
    veil.remove();
    document.removeEventListener('keydown', esc);
    if (previous?.isConnected) previous.focus({preventScroll:true});
  };
  const esc = (e) => {
    if ([...document.querySelectorAll('.veil')].at(-1) !== veil) return;
    if (e.key === 'Escape') { e.stopImmediatePropagation(); close(); }
    if (e.key === 'Tab') {
      const items = [...box.querySelectorAll('button,input,textarea,select,a[href],summary')].filter(el=>!el.disabled && el.getClientRects().length);
      if (!items.length) return;
      const first=items[0], last=items.at(-1);
      if (document.activeElement === (e.shiftKey ? first : last)) { e.preventDefault(); (e.shiftKey ? last : first).focus(); }
    }
  };
  document.addEventListener('keydown', esc);
  build(box, close);
  document.body.append(veil);
  const heading = box.querySelector('h2');
  if (heading) box.setAttribute('aria-label', heading.textContent);
  const f = box.querySelector('textarea,input,button');
  if (f) f.focus();
  return close;
}

function busy(btn, fn) {
  return async (e) => {
    if (e) e.preventDefault();
    if (btn.disabled) return;
    const old = [...btn.childNodes];
    btn.disabled = true;
    btn.setAttribute('aria-busy','true');
    set(btn, h('span', {class:'spin'}), old.filter(n => n.nodeType === Node.TEXT_NODE));
    try { await fn(); } catch (err) { toast(err.message); } finally { btn.disabled = false; btn.removeAttribute('aria-busy'); set(btn,old); }
  };
}

function button(label, cls, fn, attrs) {
  const b = h('button', Object.assign({ class: 'btn ' + (cls || ''), type: 'button' }, attrs || {}), label);
  b.addEventListener('click', busy(b, fn));
  return b;
}

function gb(n) {
  if (!n) return '0';
  const g = n / 1073741824;
  return g >= 100 ? g.toFixed(0) : g >= 10 ? g.toFixed(0) : g.toFixed(1);
}
function ago(t) {
  const ms = Date.now() - (typeof t === 'number' ? t : Date.parse(t));
  if (ms < 60e3) return 'just now';
  if (ms < 3600e3) return Math.round(ms / 60e3) + ' min ago';
  if (ms < 86400e3) return Math.round(ms / 3600e3) + ' h ago';
  return new Date(Date.now() - ms).toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
}
function when(t) {
  const d = new Date(typeof t === 'number' ? t : Date.parse(t));
  const today = new Date().toDateString() === d.toDateString();
  const time = d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
  return today ? 'Today ' + time : d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' }) + ' ' + time;
}
function rtName(r) { return r === 'claude' ? 'Claude' : 'Codex'; }

// ---------------------------------------------------------------- markdown (escaped first, then formatted)

function esc(s) { return String(s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c])); }
function inline(s) {
  const codes = [];
  s = s.replace(/`([^`\n]+)`/g, (_, c) => { codes.push(c); return '\u0000' + (codes.length - 1) + '\u0000'; });
  s = s.replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>')
    .replace(/(^|[\s(])\*([^*\s][^*\n]*?)\*(?=[\s.,;:!?)]|$)/g, '$1<em>$2</em>')
    .replace(/\[([^\]\n]+)\]\((https?:\/\/[^)\s]+|\/[^)\s]*|#[^)\s]*)\)/g, '<a href="$2" target="_blank" rel="noopener">$1</a>')
    .replace(/(^|[\s(])(https?:\/\/[^\s<)]+)/g, '$1<a href="$2" target="_blank" rel="noopener">$2</a>');
  return s.replace(/\u0000(\d+)\u0000/g, (_, i) => '<code>' + codes[+i] + '</code>');
}
function mdHtml(text) {
  const lines = esc(text || '').split('\n');
  let out = '', para = [], list = null;
  const flushP = () => { if (para.length) { out += '<p>' + inline(para.join('<br>')) + '</p>'; para = []; } };
  const flushL = () => { if (list) { out += '<' + list.t + '>' + list.items.map((i) => '<li>' + inline(i) + '</li>').join('') + '</' + list.t + '>'; list = null; } };
  for (let i = 0; i < lines.length; i++) {
    const l = lines[i];
    const fence = l.match(/^\s*```/);
    if (fence) {
      flushP(); flushL();
      const buf = [];
      for (i++; i < lines.length && !/^\s*```/.test(lines[i]); i++) buf.push(lines[i]);
      out += '<pre><code>' + buf.join('\n') + '</code></pre>';
      continue;
    }
    if (/^\s*\|.*\|\s*$/.test(l)) {
      flushP(); flushL();
      const rows = [];
      for (; i < lines.length && /^\s*\|.*\|\s*$/.test(lines[i]); i++) rows.push(lines[i]);
      i--;
      out += '<table>' + rows.filter((r) => !/^\s*\|[\s:|-]+\|\s*$/.test(r)).map((r, n) =>
        '<tr>' + r.trim().slice(1, -1).split('|').map((c) => (n === 0 ? '<th>' : '<td>') + inline(c.trim()) + (n === 0 ? '</th>' : '</td>')).join('') + '</tr>').join('') + '</table>';
      continue;
    }
    const hd = l.match(/^(#{1,4})\s+(.*)$/);
    if (hd) { flushP(); flushL(); out += '<h4>' + inline(hd[2]) + '</h4>'; continue; }
    const li = l.match(/^\s*([-*+]|\d+[.)])\s+(.*)$/);
    if (li) {
      flushP();
      const t = /\d/.test(li[1]) ? 'ol' : 'ul';
      if (list && list.t !== t) flushL();
      if (!list) list = { t, items: [] };
      list.items.push(li[2]);
      continue;
    }
    if (list && /^\s{2,}\S/.test(l)) { list.items[list.items.length - 1] += ' ' + l.trim(); continue; }
    if (!l.trim()) { flushP(); flushL(); continue; }
    flushL();
    para.push(l);
  }
  flushP(); flushL();
  return out;
}
function md(text) { return h('div', { class: 'md', html: mdHtml(text) }); }

// ---------------------------------------------------------------- boot and routing

function route() { return (location.hash || '').replace(/^#/, ''); }
function go(r) { if (route() === r) render(); else location.hash = r; }

async function boot() {
  try { S.me = await api('GET', '/api/me'); } catch (e) { set(root, h('div', { class: 'narrow' }, h('div', { class: 'err' }, 'Homie is not answering: ' + e.message))); return; }
  if (S.me.needs_setup) { endSession(); return renderSetup(); }
  if (!S.me.authed) return renderLogin();
  await refreshState();
  if (!route()) history.replaceState(null, '', S.me.learn_done ? '#docker' : '#setup');
  render();
}

async function refreshState() {
  const [st, rts, convs] = await Promise.all([api('GET', '/api/state'), api('GET', '/api/runtimes'), api('GET', '/api/conversations')]);
  S.state = st; S.convs = convs;
  updateAccounts(rts);
}

window.addEventListener('hashchange', () => { if (S.me && S.me.authed) render(); });

function clearTimers() { S.timers.forEach((t) => clearInterval(t)); S.timers = []; }
function every(ms, fn) { S.timers.push(setInterval(fn, ms)); }

function render() {
  const r = route();
  const aliases = { guests: 'proxmox', monitor: 'proxmox', stacks: 'docker', containers: 'docker/containers' };
  let [page, arg] = (aliases[r] || r).split('/');
  const pages = { proxmox: pageProxmox, docker: pageDocker, alerts: pageAlerts, settings: pageSettings, learn: renderLearn, setup: renderSetup };
  const deepLink = page === 'chat' || page === 'new';
  if (!S.chat) {
    const chat = S.chat = createChat();
    const tabs = [['docker', 'Docker','box'], ['proxmox', 'Proxmox','server'], ['alerts', 'Alerts','bell'], ['settings', 'Settings','settings']];
    const bar = h('header', { class: 'topbar' },
      h('a', { class: 'brand', href: '#docker' }, icon('terminal',22), 'homie'),
      h('nav', { class: 'nav', 'aria-label': 'Main' }, tabs.map(([key, label, glyph]) =>
        h('a', { href: '#' + key, class: 'navl' }, icon(glyph), label, key === 'alerts' ? h('span', { class: 'pill a', id: 'alert-badge', hidden: true }) : null))),
      chat.toggle);
    set(root, h('div', { class: 'app' }, bar, h('nav', {class:'tree', 'aria-label':'Resources'}), h('div', { class: 'workspace' }), chat.panel));
  }
  if (deepLink) {
    history.replaceState(null, '', '#' + (S.page || 'docker'));
    if (!S.page) render();
    if (page === 'new') S.chat.start();
    else S.chat.open(arg || S.convs[0]?.id);
    return;
  }
  clearTimers();
  if (!Object.hasOwn(pages, page)) page = 'docker';
  S.page = route() || page;
  for (const a of root.querySelectorAll('.navl')) {
    if (a.hash === '#' + page) a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  }
  const resources = page === 'docker' || page === 'proxmox';
  root.querySelector('.tree').hidden = !resources;
  const main = h('main', { class: 'mainp page-' + page });
  set(root.querySelector('.workspace'), main);
  S.chat.page(({ docker:'Docker', proxmox:'Proxmox', settings:'settings', alerts:'alerts', setup:'setup', learn:'your lab' })[page]);
  pages[page](main, arg);
  if (page !== 'alerts') { refreshSide(); every(30000, refreshSide); }
}

function endSession() {
  clearTimers();
  S.chat?.close();
  S.chat = S.page = S.models = S.state = null;
  S.convs = []; S.lab = null; S.alerts = null; S.search = ''; S.settingsGroup = null;
  document.querySelectorAll('.veil').forEach(el => el.remove());
}

async function refreshSide() {
  try {
    const a = await api('GET', '/api/alerts');
    showAlertCount(a);
  } catch (e) { /* keep last count */ }
}
function showAlertCount(a) {
    S.alertCount = (a.alerts || []).length;
    const b = document.getElementById('alert-badge');
    if (b) { b.hidden = !S.alertCount; b.textContent = String(S.alertCount); }
}

// ---------------------------------------------------------------- sign in and first run

function renderLogin() {
  endSession();
  const pw = h('input', { class: 'field', type: 'password', id: 'pw', autocomplete: 'current-password' });
  const err = h('div');
  const submit = async (e) => {
    e.preventDefault();
    set(err);
    try { await api('POST', '/api/login', { password: pw.value }); boot(); } catch (x) { set(err, h('div', { class: 'err' }, x.message)); }
  };
  set(root, h('main', { class: 'narrow', style: 'max-width:420px' },
    h('div', { class: 'brand', style: 'margin-bottom:24px' }, icon('terminal',22), 'homie'),
    h('form', { class: 'card stack', onsubmit: submit, style: 'gap:14px' },
      h('h1', {}, 'Sign in'), err, h('div', {}, h('label', { class: 'lbl', for: 'pw' }, 'Password'), pw),
      h('button', { class: 'btn p', type: 'submit' }, 'Sign in'),
      h('details', {class:'mu small'},h('summary',{},'Forgot your password?'),h('p',{},'On the Homie host, run ', h('code',{},'sudo -u homie homie reset-password'), ' and restart Homie.')))));
  pw.focus();
}

async function renderSetup(main) {
  if (S.me && S.me.needs_setup) {
    const code = new URLSearchParams(location.search).get('code') || '';
    const pw = h('input', { class: 'field', type: 'password', id: 'pw', required: true, minlength: 8, autocomplete: 'new-password', placeholder: 'At least 8 characters' });
    const codeIn = h('input', { class: 'field mono', id: 'code', required: true, value: code, autocomplete: 'off', placeholder: 'Code from the Proxmox installer' });
    const codeField = h('div', { hidden: !!code }, h('label', { class: 'lbl', for: 'code' }, 'Setup code'), codeIn);
    const err = h('div', { role: 'alert' });
    const next = h('button', { class: 'btn p', type: 'submit' }, 'Create password');
    const submit = async (e) => {
      e.preventDefault();
      next.disabled = true;
      try {
        await api('POST', '/api/setup', { code: codeIn.value, password: pw.value });
        history.replaceState(null, '', '/#setup');
        await boot();
      } catch (x) {
        codeField.hidden = false;
        set(err, h('div', { class: 'err' }, x.message));
        next.disabled = false;
      }
    };
    set(root, h('main', { class: 'narrow' },
      h('div', { class: 'brand', style: 'margin-bottom:24px' }, icon('terminal',22), 'homie'),
      h('h1', { class: 'big' }, 'Welcome to Homie'),
      h('p', { class: 'mu' }, 'See your Proxmox guests, Docker services and alerts in one place. You can connect an AI assistant after setup.'),
      h('form', { class: 'card stack', onsubmit: submit },
        err, codeField,
        h('div', {}, h('label', { class: 'lbl', for: 'pw' }, 'Homie admin password'), pw,
          muted('Choose a unique password. Anyone with this password can manage your lab.')),
        next)));
    (code ? pw : codeIn).focus();
    return;
  }
  if (!S.state) await refreshState();
  main.classList.add('reading');
  const connection = h('div', {role:'status'}, muted('Checking Proxmox…'));
  const accounts = h('div');
  const models = modelsEditor();
  const start = h('div');
  let online = false;
  let review, reviewError;
  const drawStart = () => {
    if (reviewError) {
      set(start, actions(h('span', {class:'err'}, reviewError), button('Retry review', 's', resume)));
      return;
    }
    if (review?.conv_id) {
      set(start, jump(review.running ? 'View progress' : 'Resume review', 'learn', 'btn p'));
      return;
    }
    const hint = !review ? 'Checking for an existing review…' : !online ? 'Connect Proxmox to start.' :
      !S.runtimes.some((r) => r.signed_in) ? 'Sign in with one AI account to start.' : '';
    set(start, actions(button('Learn my lab', 'p', async () => {
      await api('POST', '/api/learn/start', {});
      go('learn');
    }, {disabled: !!hint}), hint ? muted(hint) : null));
  };
  const check = async (refresh) => {
    online = false;
    drawStart();
    set(connection, muted('Checking Proxmox…'));
    let lab;
    try { lab = await api('GET', refresh ? '/api/lab?refresh=1' : '/api/lab'); }
    catch (e) { lab = {errors:[e.message]}; }
    const node = lab.nodes?.find((n) => n.status === 'online');
    online = !!node && !lab.stale;
    if (online) {
      const guests = lab.guests?.length || 0;
      const containers = lab.containers?.length || 0;
      set(connection, actions(badge('Connected'), h('strong', {}, node.name)),
        h('p', {}, guests + (guests === 1 ? ' guest' : ' guests') + ' · ' +
          containers + (containers === 1 ? ' Docker container' : ' Docker containers')),
        lab.errors?.length ? h('div', {class:'note'}, 'Some inventory checks failed. ', lab.errors[0]) : null);
    } else {
      set(connection, h('div', {class:'note'}, lab.errors?.[0] || 'No fresh inventory from an online node.',
        h('p', {}, 'In the Homie guest, run ', h('code', {}, 'su - homie -c "lab list"'), ' as root. Check SSH access from this guest to the node.'),
        button('Retry connection', 's', () => check(true))));
    }
    drawStart();
  };
  const resume = async () => {
    reviewError = '';
    try { review = await api('GET', '/api/learn'); } catch (e) { reviewError = e.message; }
    drawStart();
  };
  main.append(h('div', { class: 'setup stack' },
    h('header', {}, h('p', { class: 'kicker' }, 'GET STARTED'), h('h1', { class: 'big' }, 'Connect your lab'),
      h('p', {class:'mu'}, 'Start with the dashboards or connect an assistant to investigate problems and plan changes.')),
    panel('1. Check Proxmox', connection,
      actions(jump('Explore dashboards', 'proxmox', 'btn on'), muted('No AI account needed. Return in Settings → Lab.'))),
    panel('2. Protect important services',
      h('p', {}, 'Add guest, project or container names that should always require approval. Homie matches parts of names, ignoring case.'),
      protectedEditor()),
    panel('3. Connect an assistant',
      h('p', {}, 'Optional. Choose ChatGPT for Codex or Claude for Claude Code. The provider processes your prompts and the lab data the assistant reads.'),
      accounts, h('details', {}, h('summary', {}, 'Model preferences'), models)),
    panel('4. Learn your lab',
      h('p', {}, 'Homie inspects your lab in Read only mode and writes local notes. Review the inventory, conventions and suggested skills before finishing.'),
      start, h('p', {class:'mu small'}, 'You can set up notifications and change the daily check in ', jump('Settings → Lab', 'settings/lab'), '.'))));
  accountsInto(accounts, () => { models.refresh(); drawStart(); });
  check(false);
  resume();
}

function protectedEditor() {
  const wrap = h('div', { class: 'chips' });
  const draw = () => {
    const names = (S.state && S.state.protected) || [];
    const save = async (list) => { S.state = await api('POST', '/api/settings', { protected: list }); draw(); };
    const input = h('input', { class: 'field', style: 'width:200px;height:34px', placeholder: 'container or guest name', 'aria-label': 'Add protected name' });
    set(wrap, ...names.map((n) => h('span', { class: 'pill r chip' }, n,
      h('button', { type: 'button', 'aria-label': 'Remove ' + n, onclick: () => { if (confirm('Stop protecting ' + n + '?')) save(names.filter((x) => x !== n)).catch((e) => toast(e.message)); } }, icon('close',13)))),
    input, button([icon('plus',14),'Add'], 's', async () => { const v = input.value.trim(); if (v) await save(names.concat([v])); }));
  };
  draw();
  return wrap;
}

function updateAccounts(runtimes, force = false) {
  const key = list => JSON.stringify(list.map(r => [r.name, r.signed_in, r.account]));
  const changed = force || key(S.runtimes) !== key(runtimes);
  S.runtimes = runtimes;
  if (changed) {
    S.models = null;
    S.chat?.modelsChanged();
  }
  return changed;
}

function accountsInto(el, onChange) {
  let request = 0;
  const render = () => set(el, ...S.runtimes.map(r => accountRow(r, draw)));
  const draw = async (refreshName, quiet = false) => {
    const id = ++request;
    const session = S.me;
    try {
      const updated = refreshName ? await api('POST', '/api/runtimes/' + refreshName + '/refresh', {}) : null;
      const list = updated ? S.runtimes.map(r => r.name === refreshName ? updated : r) : await api('GET', '/api/runtimes');
      if (id !== request || session !== S.me) return;
      const changed = updateAccounts(list, !!refreshName);
      if (!el.isConnected) return;
      if (changed) onChange();
      if (changed || !quiet) render();
    } catch (e) { if (!quiet) toast(e.message); }
  };
  render();
  every(60000, () => {
    if (!document.hidden && el.offsetWidth && !el.querySelector('[aria-busy=true]')) draw(null, true);
  });
}

function accountRow(r, redraw) {
  const plan = r.name === 'codex' ? 'ChatGPT plan' : 'Claude plan';
  const row = h('div', { class: 'box' },
    h('div', { style: 'flex:1;min-width:180px' }, h('strong', {}, plan), h('span', { class: 'mu' }, ' · runs ' + (r.name === 'codex' ? 'Codex' : 'Claude Code')),
      r.account ? h('div', { class: 'mu small' }, r.account) : null,
      r.error && !r.signed_in ? h('div', { class: 'mu small' }, r.error) : null));
  if (!r.installed) { row.append(h('span', { class: 'pill g' }, 'Not installed')); return row; }
  if (r.signed_in) {
    row.append(h('span', { class: 'pill' }, 'Connected'),
      button('Refresh plan and models', 's', () => redraw(r.name)),
      button('Sign out', 's ghost', async () => {
        if (!confirm('Sign ' + plan + ' out of Homie?')) return;
        await api('POST', '/api/runtimes/' + r.name + '/logout', {});
        await redraw();
      }));
    return row;
  }
  row.append(button(r.name === 'codex' ? 'Sign in with ChatGPT' : 'Sign in with Claude', 's', async () => {
    const l = await api('POST', '/api/runtimes/' + r.name + '/login', {});
    loginSheet(r.name, l, redraw);
  }));
  return row;
}

// ---------------------------------------------------------------- models

const modes = [
  ['read', 'Read only', 'Inspects the lab and updates its own notes.'],
  ['ask', 'Ask before changes', 'Reads freely. Waits for you before making changes.'],
  ['auto', 'Auto', 'Can read secrets and make routine changes. Asks about risky or protected actions.'],
  ['full', 'Full access', 'Can reboot guests and change credentials or firewalls. Still asks about protected targets and destructive commands.'],
];
function modeName(m) { return (modes.find((x) => x[0] === m) || modes[1])[1]; }

const effortName = { low: 'Low', medium: 'Medium', high: 'High', xhigh: 'Extra high', max: 'Max', ultra: 'Ultra', persistent: 'Persistent' };

async function loadModels() {
  if (!S.models) {
    const request = api('GET', '/api/models');
    S.models = request;
    request.catch(() => { if (S.models === request) S.models = null; });
  }
  return S.models;
}

// modelSelects is a model picker plus an effort picker. onPick(model, effort).
function modelSelects(list, cur, onPick, label) {
  const model = h('select', { class: 'field sel', 'aria-label': label + ' model' });
  const effort = h('select', { class: 'field sel', 'aria-label': label + ' effort' });
  const info = h('div', { class: 'mu small', style: 'margin-top:4px' });
  const find = (id) => list.find((m) => m.id === id);
  const fill = () => {
    const m = find(model.value);
    const efforts = (m && m.efforts) || [];
    set(effort, ...efforts.map((e) => h('option', { value: e }, (effortName[e] || e) + ' effort')));
    effort.disabled = !efforts.length;
    set(info, m && m.description ? m.description : '');
  };
  set(model, ...list.map((m) => h('option', { value: m.id }, m.name)));
  model.value = find(cur.model)?.id || list[0]?.id || '';
  fill();
  if (cur.effort && [...effort.options].some((o) => o.value === cur.effort)) effort.value = cur.effort;
  model.onchange = () => {
    const m = find(model.value);
    fill();
    if (m && m.efforts && m.efforts.includes(cur.effort)) effort.value = cur.effort;
    onPick(model.value, effort.value);
  };
  effort.onchange = () => onPick(model.value, effort.value);
  return h('div', {}, h('div', { class: 'row', style: 'gap:8px' }, model, effort), info);
}

// modelsEditor picks the models for each signed-in account: one for chats
// and one for studying the lab, the daily check and writing skills.
function modelsEditor() {
  const wrap = h('div', { class: 'stack', style: 'gap:12px' });
  let revision = 0;
  const draw = async () => {
    const id = ++revision;
    const signed = (S.runtimes || []).filter((r) => r.signed_in);
    if (!signed.length) { set(wrap, h('p', { class: 'mu small', style: 'margin:0' }, 'Connect an account above to choose its models.')); return; }
    set(wrap, h('p', { class: 'mu small', style: 'margin:0' }, h('span', { class: 'spin' }), ' Loading models…'));
    let all;
    try { all = await loadModels(); } catch (e) { if (id === revision) set(wrap, h('div', { class: 'err' }, e.message)); return; }
    if (id !== revision) return;
    const save = async (key, model, effort) => {
      try { await api('POST', '/api/settings', { models: { [key]: { model, effort } } }); S.models = null; S.chat.defaultsChanged(); toast('Saved'); } catch (e) { toast(e.message); }
    };
    set(wrap, ...signed.map((r) => {
      const m = all[r.name];
      if (!m) return null;
      if (!m.models || !m.models.length) return h('div', { class: 'err' }, rtName(r.name) + ': ' + (m.error || 'no models listed'));
      return h('div', { class: 'box', style: 'display:block' },
        h('strong', {}, r.name === 'codex' ? 'ChatGPT (Codex)' : 'Claude (Claude Code)'),
        h('div', { class: 'lbl', style: 'margin:10px 0 4px' }, 'Studying your lab, the daily check and writing skills'),
        modelSelects(m.models, m.deep, (model, effort) => save(r.name + '/deep', model, effort), rtName(r.name) + ' study'),
        h('div', { class: 'lbl', style: 'margin:12px 0 4px' }, 'Chats'),
        modelSelects(m.models, m.chat, (model, effort) => save(r.name, model, effort), rtName(r.name) + ' chat'));
    }));
  };
  wrap.refresh = draw;
  draw();
  return wrap;
}

function loginSheet(name, l, redraw) {
  sheet((box, close) => {
    const status = h('div', { class: 'mu small' });
    if (name === 'codex') {
      box.append(h('h2', {}, 'Sign in with ChatGPT'),
        h('p', {}, '1. Open ', h('a', { href: l.url, target: '_blank', rel: 'noopener' }, l.url), ' on any device and sign in.'),
        h('p', {}, '2. Enter this code:'), h('div', { class: 'cmdbox', style: 'font-size:22px;text-align:center;letter-spacing:.12em' }, l.code),
        h('p', { class: 'mu small' }, 'Homie finishes on its own once you confirm. Codex uses your ChatGPT plan.'), status,
        h('div', { class: 'row', style: 'justify-content:flex-end' }, h('button', { class: 'btn', type: 'button', onclick: () => { close(); redraw(); } }, 'Close')));
      const t = setInterval(async () => {
        if (!document.body.contains(box)) return clearInterval(t);
        const rts = await api('GET', '/api/runtimes').catch(() => []);
        const me = rts.find((x) => x.name === 'codex');
        if (me && me.signed_in) { clearInterval(t); close(); toast('ChatGPT connected'); redraw(); }
        else if (me && me.login && me.login.error) status.textContent = me.login.error;
      }, 3000);
      return;
    }
    const code = h('input', { class: 'field mono', placeholder: 'Paste the code from the Claude page', 'aria-label': 'Code' });
    const tok = h('input', { class: 'field mono', placeholder: 'sk-ant-oat01-…', 'aria-label': 'Token' });
    box.append(h('h2', {}, 'Sign in with Claude'),
      h('p', {}, '1. Open ', h('a', { href: l.url, target: '_blank', rel: 'noopener' }, 'the Claude sign-in page'), ' and approve.'),
      h('p', {}, '2. Paste the code it shows you:'), code,
      h('div', { class: 'row', style: 'justify-content:flex-end;margin-top:10px' }, button('Connect', 'p', async () => {
        const st = await api('POST', '/api/runtimes/claude/code', { code: code.value });
        if (st.signed_in) { close(); toast('Claude connected'); redraw(); } else status.textContent = (st.login && st.login.error) || 'Not connected yet. Check the code and try again.';
      })), status,
      h('details', { style: 'margin-top:16px' }, h('summary', { class: 'mu small' }, 'Or paste a token from `claude setup-token`'),
        h('p', { class: 'mu small' }, 'On a computer with Claude Code, run claude setup-token and paste the token it prints.'), tok,
        h('div', { class: 'row', style: 'justify-content:flex-end;margin-top:8px' }, button('Save token', '', async () => {
          await api('POST', '/api/runtimes/claude/token', { token: tok.value }); close(); toast('Claude token saved'); redraw();
        }))));
  });
}

// ---------------------------------------------------------------- learn your lab

async function renderLearn(main) {
  main.classList.add('reading');
  const page = h('div', { class: 'review' }, muted('Loading lab review…'));
  async function finishReview() {
    await api('POST','/api/learn/done',{});
    S.me.learn_done = true;
    await refreshState();
    go('docker');
  }
  main.append(page);
  let editing = false, learning = true;
  const draw = async () => {
    let L;
    try { L = await api('GET', '/api/learn'); } catch (e) { set(page, h('div', { class: 'err' }, e.message)); return; }
    if (editing || !page.isConnected) return;
    const running = L.running;
    learning = running;
    const std = L.standards && !L.standards.includes('Not learned yet.') && L.standards.trim() && !/^#[^\n]*\n*$/.test(L.standards.trim()) ? L.standards : '';
    const stdCard = h('div', { class: 'card', style: 'flex:3 1 420px;min-width:0' },
      h('div', { class: 'row', style: 'margin-bottom:10px' }, h('h2', { style: 'margin:0;flex:1' }, 'How your lab is built'), h('span', { class: 'mu mono' }, 'standards.md')),
      std ? md(std) : h('p', { class: 'mu' }, running ? 'Homie is still studying your lab. This page fills in as it goes.' : 'Nothing yet.'),
      std ? h('div', { class: 'row', style: 'margin-top:16px' },
        button('Looks right', 'on', async () => { await api('POST', '/api/learn/standards', {}); toast('Saved to the lab notes'); }),
        h('button', { class: 'btn', type: 'button', onclick: () => {
          editing = true;
          const ta = h('textarea', { class: 'field mono', rows: 24, 'aria-label': 'standards.md' });
          ta.value = L.standards;
          set(stdCard, h('h2', {}, 'Edit standards.md'), ta, h('div', { class: 'row', style: 'margin-top:10px' },
            button('Save', 'p', async () => { await api('POST', '/api/learn/standards', { text: ta.value }); editing = false; draw(); }),
            h('button', { class: 'btn', type: 'button', onclick: () => { editing = false; draw(); } }, 'Cancel')));
        } }, 'Edit')) : null);
    const drafts = (L.drafts || []).concat((L.skills || []));
    const skillsCard = h('div', { class: 'card' }, h('h2', { style: 'margin:0 0 4px' }, 'Skills drafted from your standards'),
      h('p', { class: 'mu', style: 'margin:0 0 10px;font-size:13px' }, 'Step-by-step how-tos Homie follows every time. Both AIs use the same skills.'),
      drafts.length ? drafts.map((s) => h('div', { style: 'border-top:1px solid var(--rule);padding:10px 0;display:flex;gap:10px;align-items:center' },
        h('div', { style: 'flex:1;min-width:0' }, h('div', { class: 'mono', style: 'font-weight:500' }, s.name), h('div', { class: 'mu', style: 'font-size:12.5px' }, s.description)),
        s.saved ? h('span', { class: 'pill' }, 'Saved') : [
          button('Save', 's on', async () => { await api('POST', '/api/learn/skill', { name: s.name, action: 'save' }); draw(); }),
          button('Skip', 's', async () => { await api('POST', '/api/learn/skill', { name: s.name, action: 'skip' }); draw(); })])) :
        h('p', { class: 'mu small' }, running ? 'Drafts appear here when Homie is done.' : 'No drafts.'));
    const qs = (L.questions || '').trim();
    const qCard = h('div', { class: 'card' }, h('h2', { style: 'margin:0 0 10px' }, 'Questions for you'),
      qs ? md(qs) : h('p', { class: 'mu small' }, running ? 'Any questions show up here.' : 'No questions.'),
      L.conv_id ? h('a', { class: 'btn s', href: '#chat/' + L.conv_id, style: 'margin-top:10px' }, 'Answer in chat') : null);
    set(page,
      jump([icon('back',14),'Settings'],'settings/lab','back-link'),
      h('h1', { class: 'big', style: 'margin-bottom:6px' }, running ? 'Homie is studying your lab' : 'Review your lab'),
      h('p', { class: 'mu', style: 'margin:0 0 22px' }, running ? [h('span', { class: 'spin' }), ' Read-only so far: ' + L.steps + ' commands. ', L.conv_id ? h('a', { href: '#chat/' + L.conv_id }, 'Watch it work') : null] :
        L.conv_id ? 'Read-only review · ' + L.steps + ' commands. Finish the review to save the lab notes.' : 'Let Homie inspect the lab in read-only mode.'),
      !L.conv_id ? h('div', { class: 'note' }, 'Learning hasn\'t started. ', jump('Continue setup', 'setup', 'btn s')) : null,
      L.inventory && !L.inventory.includes('Not collected yet.') ? h('details', {class:'card review-inventory'}, h('summary', {}, 'Guest and stack inventory'), md(L.inventory)) : null,
      h('div', { style: 'display:flex;flex-wrap:wrap;gap:16px;align-items:flex-start' }, stdCard,
        h('div', { style: 'flex:2 1 300px;min-width:0;display:flex;flex-direction:column;gap:16px' }, skillsCard, qCard)),
      h('div', { class: 'row', style: 'justify-content:flex-end;margin-top:20px' },
        !S.state.learn_done && !running && L.conv_id && S.state.daily_check !== 'off' ?
          muted('Finishing enables the daily AI check at ' + S.state.daily_check + ' (guest time). Change it in Settings → Lab.') : null,
        jump(S.state.learn_done ? 'Back to Docker' : 'Review later','docker','btn ghost'),
        L.conv_id && !running && button(S.state.learn_done?'Save review':'Finish review','p',finishReview)));
  };
  every(5000, () => { if (learning && !document.hidden && !page.contains(document.activeElement) && !editing) draw(); });
  await draw();
}

function adminHead(title, sub, extra) {
  return h('div', { class: 'head' }, h('h1', {}, title), sub ? h('span', { class: 'mu', style: 'font-size:12.5px' }, sub) : null, extra);
}

function labErrors(lab) {
  return lab && lab.errors && lab.errors.length ? h('div', { class: 'note' }, 'Some of the lab didn\'t answer: ' + lab.errors.join('; ')) : null;
}

// confirmRun shows the plan for a button, then runs it.
async function confirmRun(action, after) {
  let plan;
  try { plan = await api('POST', '/api/lab/plan', action); } catch (e) { toast(e.message); return; }
  sheet((box, close) => {
    const out = h('div');
    const runtimeOnly = plan.update?.runtime_only;
    const check = plan.update && !plan.blocked?.length ? h('input', { type: 'checkbox' }) : null;
    if (plan.protected) box.classList.add('prot');
    const run = async () => {
      let res;
      try { res = await api('POST', '/api/lab/run', { ...action, token: plan.token, accept_runtime_only: !!(runtimeOnly && check?.checked) }); }
      catch (e) {
        set(out, h('div',{class:'err'},e.message));
        set(acts,button('Close','',close));
        return;
      }
      const result = runtimeOnly ? 'Container stable' : 'Done';
      set(out, h('div', { class: 'row', style: 'margin:12px 0 6px' }, h('span', { class: res.ok ? (runtimeOnly ? 'pill a' : 'pill') : 'pill r' }, res.ok ? result : 'Failed (exit ' + res.exit + ')')),
        res.output ? h('pre', { class: 'term mono', style: 'font-size:12px' }, res.output) : null);
      set(acts, h('button', { class: 'btn', type: 'button', onclick: () => { close(); if (after && (res.ok || plan.update)) after(); } }, 'Close'));
      if (!plan.read_only) toast(runtimeOnly && res.ok ? 'Container stable. Check the application now.' : plan.title + (res.ok ? ': done' : ': failed'));
    };
    const acts = h('div', { class: 'row', style: 'justify-content:flex-end;margin-top:14px' });
    set(box, h('div', { class: 'row', style: 'margin-bottom:8px' }, plan.protected ? h('span', { class: 'pill r' }, 'Protected') : null, h('h2', { style: 'margin:0' }, plan.title)),
      plan.summary ? h('p', { style: 'margin:0 0 10px' }, plan.summary) : null,
      plan.protected ? h('p', { style: 'margin:0 0 10px;font-size:13.5px' }, plan.protected + ' is protected. Make sure this is what you want.') : null,
      plan.update ? updateReviewDetails(plan) : h('div', { class: 'cmdbox' }, plan.command), out, acts);
    if (plan.blocked?.length) {
      acts.append(button('Close', '', close), button('Ask Homie', 's on', () => {
        close();
        S.chat.start('Review the update for ' + plan.update.service + ' on guest ' + plan.update.host +
          ' from ' + plan.update.from + ' to ' + plan.update.to + '. Check the current Docker mounts, health check and Compose configuration. ' +
          'Explain what is needed for a safe backup and update. Do not change anything. Review findings: ' + plan.blocked.join(' '));
      }));
      return;
    }
    if (plan.read_only) { acts.append(h('button', { class: 'btn', type: 'button', onclick: close }, 'Close')); run().catch((e) => set(out, h('div', { class: 'err' }, e.message))); return; }
    const approve = button(plan.protected ? 'Do it anyway' : plan.title, plan.protected ? 'd' : 'p', run);
    if (plan.update) {
      approve.disabled = true;
      check.onchange = () => { approve.disabled = !check.checked; };
      box.insertBefore(h('label', { class: 'row update-ack' }, check, h('span', { class: 'small' },
        plan.update.mounts?.length ? 'If the checks fail, Homie may restore this service’s data from just before the update. I have covered anything it doesn’t back up.'
          : 'This service is stateless and safe to roll back, including any external dependencies.',
        runtimeOnly ? ' I’ll check that the application works after the update.' : '')), acts);
    }
    acts.append(h('button', { class: 'btn', type: 'button', onclick: close }, 'Cancel'), approve);
  });
}

// ---------------------------------------------------------------- settings

async function pageSettings(main, groupName) {
  main.classList.add('reading');
  main.append(adminHead('Settings',''));
  await refreshState().catch(() => {});
  if (!main.isConnected) return;
  const st = S.state;
  const accounts = h('div', { style: 'display:flex;flex-direction:column;gap:8px' });
  const def = h('div', { class: 'seg', role: 'group', 'aria-label': 'Default AI' });
  const drawDef = () => set(def, ...['codex', 'claude'].map((r) => h('button', { class: 'btn s' + (S.state.default_runtime === r ? ' on' : ''), type: 'button', onclick: async () => { S.state = await api('POST', '/api/settings', { default_runtime: r }); S.chat.defaultsChanged(); drawDef(); } }, rtName(r))));
  drawDef();
  const notifyIn = h('input', { class: 'field', type: 'password', autocomplete:'off', value: st.notify || '', placeholder: 'ntfy topic, Discord webhook or Telegram URL', 'aria-label': 'Where alerts go' });
  const checkIn = h('input', { class: 'field', style: 'max-width:120px', value: st.daily_check || '08:00', 'aria-label': 'Daily check time' });
  const oldPw = h('input', { class: 'field', type: 'password', autocomplete: 'current-password', placeholder: 'Current password', 'aria-label': 'Current password' });
  const newPw = h('input', { class: 'field', type: 'password', autocomplete: 'new-password', placeholder: 'New password', 'aria-label': 'New password' });
  const audit = h('div');
  const settingsModels = modelsEditor();
  const modeCard = h('div', { class: 'stack', style: 'gap:8px' });
  const drawModes = () => set(modeCard, ...modes.map(([v, label, desc]) => h('label', { class: 'box modeopt' + (S.state.default_mode === v ? ' on' : '') },
    h('input', { type: 'radio', name: 'defmode', value: v, checked: S.state.default_mode === v ? true : null, onchange: async () => { S.state = await api('POST', '/api/settings', { default_mode: v }); S.chat.defaultsChanged(); drawModes(); toast('Saved'); } }),
    h('span', {}, h('strong', {}, label), h('div', { class: 'mu small' }, desc)))));
  drawModes();
  const releases = h('section', { class: 'card homie-release', 'data-group':'Updates' });
  const updates = h('section', { class: 'card', 'data-group':'Updates' });
  const sections = h('div',{class:'settings-sections'}, releases, updates,
      h('section', { class: 'card', 'data-group':'AI' }, h('h2', {}, 'AI accounts'), h('p', { class: 'mu small', style: 'margin-top:-4px' }, 'Each conversation uses one of them. New conversations start with the default.'), accounts,
        h('div', { class: 'row', style: 'margin-top:12px' }, h('span', {}, 'Default for new conversations:'), def)),
      h('section', { class: 'card', 'data-group':'Access' }, h('h2', {}, 'Default permissions'),
        h('p', { class: 'mu small', style: 'margin-top:-4px' }, 'The starting mode for new conversations. You can change it in any chat. Studying the lab and the daily check always run read only. Protected names and Homie\'s hard limits (deleting guests, disks or volumes, --remove-orphans) apply in every mode.'),
        modeCard),
      h('section', { class: 'card', 'data-group':'AI' }, h('h2', {}, 'Models'), h('p', { class: 'mu small', style: 'margin-top:-4px' }, 'Used for new conversations. Studying the lab, the daily check and writing skills get their own, stronger setting. You can switch models in any chat.'), settingsModels),
      h('section', { class: 'card', 'data-group':'Access' }, h('h2', {}, 'Protected'), h('p', { class: 'mu small', style: 'margin-top:-4px' }, 'Homie always shows a red warning and asks before touching anything with these names, even from a button.'), protectedEditor()),
      h('section', { class: 'card', 'data-group':'Lab' }, h('h2', {}, 'Notifications'),
        h('p', { class: 'mu small', style: 'margin-top:-4px' }, 'Send alerts and approval requests to an ntfy topic, Discord webhook or Telegram sendMessage URL with chat_id.'),
        notifyIn, h('div', { class: 'row', style: 'margin-top:10px' },
          button('Save', 'p', async () => { S.state = await api('POST', '/api/settings', { notify: notifyIn.value }); toast('Saved'); }),
          button('Send a test', '', async () => { if (!notifyIn.value || notifyIn.value !== S.state.notify) throw new Error('Save the destination before testing.'); await api('POST', '/api/settings/test-notify', {}); toast('Sent'); }))),
      h('section', { class: 'card', 'data-group':'Lab' }, h('h2', {}, 'Daily lab check'),
        !st.learn_done ? h('p', {class:'note'}, 'Daily AI checks are paused until you finish the lab review. ', h('a',{href:'#setup'}, 'Continue setup')) : null,
        h('p', { class: 'mu small', style: 'margin-top:-4px' }, 'Homie checks the lab in read-only mode at this time. Type off to disable the schedule.'),
        h('div', { class: 'row' }, checkIn, button('Save', 'p', async () => { S.state = await api('POST', '/api/settings', { daily_check: checkIn.value.trim() }); toast('Saved'); }),
          button('Run it now', '', async () => { const c = await api('POST', '/api/check/run', {}); location.hash = 'chat/' + c.id; }))),
      h('section', { class: 'card', 'data-group':'Lab' }, h('h2', {}, 'Learn your lab'), h('p', { class: 'mu small', style: 'margin-top:-4px' }, 'Review what Homie learned, its skills and its questions. You can ask it to learn again in any chat.'),
        h('a', { class: 'btn', href: '#learn' }, 'Open the review')),
      h('section', { class: 'card', 'data-group':'Access' }, h('h2', {}, 'Password'), h('div', { class: 'stack', style: 'gap:8px' }, oldPw, newPw,
        h('div', {}, button('Change password', '', async () => { await api('POST', '/api/settings/password', { old: oldPw.value, new: newPw.value }); oldPw.value = newPw.value = ''; toast('Password changed'); })))),
      h('section', { class: 'card', 'data-group':'Activity' }, h('h2', {}, 'Recent actions'), audit),
      h('div', { 'data-group':'Access' }, button('Sign out', '', async () => { await api('POST', '/api/logout', {}); S.me = null; endSession(); location.hash = ''; boot(); })),
  );
  const tabs = h('div',{class:'view-tabs row'});
  const groups = ['AI','Lab','Updates','Access','Activity'];
  function choose(group) {
    S.settingsGroup = group;
    if (group === 'Updates' && !updates.childNodes.length) { homieReleaseCard(releases); loadUpdatePolicy(updates); }
    if ((group !== 'Lab' && route() === 'settings/lab') || (group !== 'Updates' && route() === 'settings/updates')) {
      S.page = 'settings';
      history.replaceState(null, '', '#settings');
    }
    for (const section of sections.children) section.hidden = section.dataset.group !== group;
    for (const tab of tabs.children) tab.setAttribute('aria-pressed',String(tab.textContent===group));
  }
  for (const group of groups) tabs.append(h('button',{type:'button',class:'tab',onclick:()=>choose(group)},group));
  choose(groupName === 'updates' ? 'Updates' : groupName === 'lab' ? 'Lab' : S.settingsGroup || 'AI');
  main.append(tabs,sections);
  accountsInto(accounts, () => settingsModels.refresh());
  try {
    const log = await api('GET', '/api/audit');
    set(audit, log.length ? h('div', { class: 'tblwrap' }, h('table', { class: 'tbl' }, h('tbody', {}, log.slice(0, 30).map((a) => h('tr', {},
      h('td', { class: 'mu' }, when(a.time)), h('td', {}, a.who === 'you' ? 'You (button)' : a.who === 'maintenance' ? 'Maintenance' : h('a', { href: '#chat/' + a.who }, 'Chat')),
      h('td', { class: 'mono wrap', style: 'min-width:240px' }, a.command), h('td', {}, a.note || '', a.exit ? h('span', { class: 'pill r' }, 'exit ' + a.exit) : null)))))) :
      h('p', { class: 'mu small' }, 'Nothing yet. Every change Homie makes in the lab is listed here.'));
  } catch (e) { set(audit, h('div', { class: 'err' }, e.message)); }
}

boot();
