'use strict';
const $ = (s) => document.querySelector(s);
let me = null, logApp = null;

async function api(method, path, body) {
  const res = await fetch(path, {
    method,
    credentials: 'same-origin',
    headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 401) { location.href = '/login?return_to=' + encodeURIComponent(location.pathname); throw new Error('请先登录'); }
  if (res.status === 204) return null;
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

function toast(text) {
  const el = $('#toast');
  el.textContent = text; el.style.display = 'block';
  clearTimeout(toast.t); toast.t = setTimeout(() => (el.style.display = 'none'), 4000);
}

function el(tag, attrs = {}, ...children) {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k.startsWith('on')) node.addEventListener(k.slice(2), v);
    else if (v !== undefined && v !== null && v !== false) node.setAttribute(k, v === true ? '' : v);
  }
  for (const child of children.flat()) if (child !== null && child !== undefined && child !== false) node.append(child);
  return node;
}

// 按钮执行异步操作期间禁用，失败时提示。
function action(label, fn, attrs = {}) {
  return el('button', { ...attrs, onclick: async (ev) => {
    const button = ev.currentTarget;
    button.disabled = true;
    try { await fn(); } catch (e) { toast(e.message); } finally { button.disabled = false; }
  } }, label);
}

const fmtTime = (s) => (s && !s.startsWith('0001') ? new Date(s).toLocaleString() : '—');

// ---- 我的账户 ----

async function loadMe() {
  ({ user: me } = await api('GET', '/api/v1/me'));
  $('#whoami').textContent = `${me.username}${me.is_admin ? '（管理员）' : ''}`;
  $('#tz').value = me.timezone;
  const zones = Intl.supportedValuesOf ? Intl.supportedValuesOf('timeZone') : [];
  $('#tz-list').replaceChildren(...['UTC', ...zones].map((z) => el('option', { value: z })));
  $('#admin').hidden = !me.is_admin;
}

$('#save-tz').onclick = async () => {
  try { await api('PUT', '/api/v1/me/timezone', { timezone: $('#tz').value.trim() }); toast('时区已保存'); }
  catch (e) { toast(e.message); }
};

async function loadTokens() {
  const { tokens } = await api('GET', '/api/v1/me/tokens');
  $('#tokens').replaceChildren(...(tokens.length ? tokens.map((t) => el('tr', {},
    el('td', {}, t.app_id, el('div', { class: 'muted' }, t.device_name || '')),
    el('td', { class: 'muted' }, `创建 ${fmtTime(t.created_at)}`, el('br'), `最近使用 ${fmtTime(t.last_used_at)}`),
    el('td', {}, action('吊销', async () => { await api('DELETE', `/api/v1/me/tokens/${t.id}`); loadTokens(); }))))
    : [el('tr', {}, el('td', { class: 'muted' }, '没有'))]));
}

// ---- 应用 ----

const stateLabel = { running: '运行中', starting: '启动中', backoff: '等待重启', failed: '已失败', stopping: '停止中', stopped: '已停止' };
const kindLabel = { static: '静态', backend: '后端', 'static+backend': '静态 + 后端', api: '仅平台接口' };
const sourceLabel = { manifest: '来自 moe.yaml', database: '控制台设置', default: '默认' };

function statusBadge(app) {
  if (app.load_failed) return el('span', { class: 'badge error' }, '加载失败');
  if (app.kind === 'static' || app.kind === 'api') return el('span', { class: 'badge ' + app.kind }, kindLabel[app.kind]);
  const s = app.status.state;
  return el('span', { class: 'badge ' + s, title: app.status.last_exit || '' }, stateLabel[s] || s);
}

function accessCell(app) {
  const fromManifest = app.access_source === 'manifest';
  const select = el('select', { disabled: fromManifest, title: fromManifest ? '在 moe.yaml 中设置，需修改文件后部署' : '' },
    ...['public', 'login', 'private'].map((m) => el('option', { value: m, selected: m === app.access }, m)));
  select.onchange = async () => {
    try { await api('PUT', `/api/v1/admin/apps/${app.id}/access`, { access: select.value }); toast(`${app.id} 访问模式：${select.value}`); refreshApps(); }
    catch (e) { toast(e.message); refreshApps(); }
  };
  const input = el('input', { size: 10, placeholder: '用户名' });
  const add = action('添加成员', async () => {
    await api('POST', `/api/v1/admin/apps/${app.id}/members`, { username: input.value });
    refreshApps();
  });
  return [
    el('div', { class: 'row' }, select, el('span', { class: 'muted' }, sourceLabel[app.access_source])),
    el('div', { class: 'row', style: 'margin-top:6px' }, ...app.members.map((m) => el('span', { class: 'chip' }, m.username,
      action('×', async () => { await api('DELETE', `/api/v1/admin/apps/${app.id}/members/${m.user_id}`); refreshApps(); }, { title: '移除成员' })))),
    el('div', { class: 'row', style: 'margin-top:6px' }, input, add),
  ];
}

function appRow(app) {
  const hasBackend = !app.load_failed && (app.kind === 'backend' || app.kind === 'static+backend');
  const portInput = el('input', { type: 'number', min: 1024, max: 65535, value: app.port || '' });
  return el('tr', {},
    el('td', {},
      el('div', {}, app.url ? el('a', { href: app.url, target: '_blank', rel: 'noreferrer' }, app.id) : app.id),
      el('div', { class: 'muted' }, (app.hosts || []).join(', ')),
      app.command && el('div', { class: 'muted' }, el('code', {}, app.command)),
      app.error && el('div', { class: 'err' }, app.error)),
    el('td', {},
      el('div', {}, statusBadge(app)),
      el('div', { class: 'muted' }, kindLabel[app.kind] || ''),
      hasBackend && app.status.pid ? el('div', { class: 'muted' }, `pid ${app.status.pid} · 重启 ${app.status.restarts} 次`) : null),
    el('td', {}, accessCell(app)),
    el('td', {}, hasBackend ? el('div', { class: 'row' }, portInput, action('保存', async () => {
      const port = Number(portInput.value);
      if (!Number.isInteger(port)) throw new Error('端口必须是整数');
      await api('PUT', `/api/v1/admin/apps/${app.id}/port`, { port });
      toast(`${app.id} 已改为端口 ${port}`); refreshApps();
    })) : el('span', { class: 'muted' }, '—')),
    el('td', {}, el('div', { class: 'row' },
      hasBackend && action('重启', async () => { await api('POST', `/api/v1/admin/apps/${app.id}/restart`); toast(`${app.id} 正在重启`); refreshApps(); }),
      el('button', { onclick: () => openLog(app.id) }, '日志'))));
}

async function refreshApps() {
  // 正在编辑时不重绘，否则输入会被覆盖。
  const active = document.activeElement;
  if (active && $('#apps').contains(active) && (active.tagName === 'INPUT' || active.tagName === 'SELECT')) return;
  try {
    const { apps } = await api('GET', '/api/v1/admin/apps');
    $('#apps').replaceChildren(...(apps.length ? apps.map(appRow)
      : [el('tr', {}, el('td', { colspan: 5, class: 'muted' }, '没有应用（apps/<id>/current/moe.yaml）'))]));
  } catch (e) { toast('加载应用失败：' + e.message); }
}

async function loadLog() {
  if (!logApp) return;
  try {
    const { lines } = await api('GET', `/api/v1/admin/apps/${logApp}/logs?n=500`);
    const pre = $('#log');
    const atBottom = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 8;
    pre.textContent = lines.join('\n') || '（暂无日志）';
    if (atBottom) pre.scrollTop = pre.scrollHeight;
  } catch (e) { $('#log').textContent = e.message; }
}

function openLog(id) {
  logApp = id;
  $('#log-title').textContent = `${id} 日志`;
  $('#log-section').hidden = false;
  loadLog().then(() => { const pre = $('#log'); pre.scrollTop = pre.scrollHeight; });
  $('#log-section').scrollIntoView({ behavior: 'smooth' });
}

$('#close-log').onclick = () => { logApp = null; $('#log-section').hidden = true; };
$('#reload').onclick = async () => {
  try {
    const r = await api('POST', '/api/v1/admin/apps/reload');
    const errs = Object.entries(r.errors || {}).map(([k, v]) => `${k}: ${v}`);
    toast(errs.length ? errs.join('；') : `已扫描：启动 ${r.started?.length || 0}，停止 ${r.stopped?.length || 0}`);
    refreshApps();
  } catch (e) { toast(e.message); }
};

// ---- 用户 ----

async function loadUsers() {
  const { users } = await api('GET', '/api/v1/admin/users');
  $('#users').replaceChildren(...users.map((u) => {
    const box = el('input', { type: 'checkbox', checked: u.is_admin, disabled: u.id === me.id });
    box.onchange = async () => {
      try { await api('PUT', `/api/v1/admin/users/${u.id}/admin`, { admin: box.checked }); }
      catch (e) { toast(e.message); box.checked = !box.checked; }
    };
    return el('tr', {}, el('td', { class: 'muted' }, String(u.id)), el('td', {}, u.username), el('td', { class: 'muted' }, u.timezone), el('td', {}, box));
  }));
}

$('#new-code').onclick = async () => {
  try {
    const { url, expires_at } = await api('POST', '/api/v1/admin/account-codes');
    const box = $('#code-box');
    box.hidden = false;
    box.replaceChildren(
      el('div', { class: 'muted' }, `一次性链接，${new Date(expires_at * 1000).toLocaleString()} 前有效。对方打开后可注册新账户，或重设已有账户的密码。`),
      el('div', { class: 'row', style: 'margin-top:6px' }, el('code', {}, url),
        el('button', { onclick: () => navigator.clipboard.writeText(url).then(() => toast('已复制')) }, '复制')));
  } catch (e) { toast(e.message); }
};

(async () => {
  try {
    await loadMe();
    await loadTokens();
    if (me.is_admin) {
      await Promise.all([refreshApps(), loadUsers()]);
      setInterval(refreshApps, 3000);
      setInterval(() => { if ($('#follow').checked) loadLog(); }, 2000);
    }
  } catch (e) { toast(e.message); }
})();
