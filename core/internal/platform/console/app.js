'use strict'
// MoEngine 控制台：通知中心、设置中心（时区、快速通知、渠道、通知分配、已授权设备）、系统管理（仅管理员）。
// 只用平台会话 cookie；改变状态的请求由浏览器带上 Origin，core 校验同源。

const $ = (s) => document.querySelector(s)
const esc = (s) =>
  String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c])
const NOTIFY = '/api/v1/notifications'

async function api(method, path, body) {
  const res = await fetch(path, {
    method,
    credentials: 'same-origin',
    headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (res.status === 401) {
    location.href = '/login?return_to=' + encodeURIComponent(location.pathname + location.hash)
    throw new Error('请先登录')
  }
  if (res.status === 204) return null
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error(data.message || data.error || `HTTP ${res.status}`)
  return data
}

function toast(text) {
  const el = $('#toast')
  el.textContent = text
  el.style.display = 'block'
  clearTimeout(toast.t)
  toast.t = setTimeout(() => (el.style.display = 'none'), 4000)
}

// 按钮执行期间禁用，失败时提示。
function bindAction(button, fn) {
  button.onclick = async () => {
    button.disabled = true
    try {
      await fn()
    } catch (err) {
      toast(err?.message || String(err))
    } finally {
      button.disabled = false
    }
  }
}

const fmtUnix = (s) => (s ? new Date(s * 1000).toLocaleString() : '—')
const fmtISO = (s) => (s && !s.startsWith('0001') ? new Date(s).toLocaleString() : '—')

let me = null
let channelConfig = {}

// ---- 通知中心 ----

const notificationUrl = (n) => {
  const raw = n?.data?.url
  if (typeof raw !== 'string' || !raw.trim()) return null
  try {
    const url = new URL(raw, location.origin)
    return ['http:', 'https:'].includes(url.protocol) ? url.href : null
  } catch {
    return null
  }
}

async function notifications() {
  const { notifications: list } = await api('GET', `${NOTIFY}/history?limit=100`)
  const root = $('#notification-list')
  if (!list.length) {
    root.className = 'empty'
    root.textContent = '最近没有通知'
    return
  }
  root.className = ''
  root.innerHTML = list
    .map((n) => {
      const url = notificationUrl(n)
      return `<article class="card"><div class="row"><strong>${esc(n.title)}</strong><span class="muted">${fmtUnix(n.created_at)}</span></div><p>${esc(n.body)}</p>${url ? `<a class="notification-url" href="${esc(url)}" target="_blank" rel="noopener noreferrer">${esc(url)}</a>` : ''}<div class="deliveries">${n.deliveries.length ? n.deliveries.map((d) => `<div class="delivery"><span>${esc(d.device_name || d.channel)}</span><span>${esc(d.channel)}</span><span class="${esc(d.status)}">${esc(d.status)}${d.last_error ? ' · ' + esc(d.last_error) : ''}</span></div>`).join('') : '<span class="muted">没有可投递的设备</span>'}</div></article>`
    })
    .join('')
}

bindAction($('#send-test'), async () => {
  await api('POST', `${NOTIFY}/test`, {})
  toast('已发送测试通知')
  setTimeout(() => notifications().catch(() => {}), 1500)
})

// ---- 设置中心 ----

const CHANNEL_LABELS = { webpush: 'Web Push', wecom: '企业微信', wechat: '微信公众号', ilink: '微信 iLink', telegram: 'Telegram' }

async function refreshChannels() {
  await Promise.all([endpoints(), deliverySettings()])
}

async function endpoints() {
  const { endpoints: list } = await api('GET', `${NOTIFY}/endpoints`)
  const root = $('#endpoint-list')
  if (!list.length) {
    root.className = 'empty'
    root.textContent = '尚未注册通知渠道'
    return
  }
  root.className = ''
  root.innerHTML = list
    .map((e) => {
      const ka =
        e.channel === 'ilink'
          ? `<button class="btn" data-keepalive="${esc(e.id)}" data-on="${e.keep_alive}">保活 ${e.keep_alive ? '开' : '关'}</button>`
          : ''
      return `<article class="card row endpoint"><div><strong>${esc(e.device_name)}</strong><div class="muted">${esc(CHANNEL_LABELS[e.channel] || e.channel)} · ${e.enabled ? '启用' : '停用'}</div></div><div class="endpoint-actions">${ka}${e.capabilities.includes('inbound') ? `<button class="btn" data-routes="${esc(e.id)}">路由</button>` : ''}<button class="btn" data-toggle="${esc(e.id)}" data-enabled="${e.enabled}">${e.enabled ? '停用' : '启用'}</button><button class="btn" data-delete="${esc(e.id)}">删除</button></div></article>`
    })
    .join('')
  const patch = (id, body) => api('PATCH', `${NOTIFY}/endpoints/${encodeURIComponent(id)}`, body)
  root.querySelectorAll('[data-routes]').forEach((b) => bindAction(b, () => showRoutes(b.dataset.routes)))
  root.querySelectorAll('[data-toggle]').forEach((b) =>
    bindAction(b, async () => {
      await patch(b.dataset.toggle, { enabled: b.dataset.enabled !== 'true' })
      await refreshChannels()
    })
  )
  root.querySelectorAll('[data-keepalive]').forEach((b) =>
    bindAction(b, async () => {
      await patch(b.dataset.keepalive, { keep_alive: b.dataset.on !== 'true' })
      await refreshChannels()
    })
  )
  root.querySelectorAll('[data-delete]').forEach((b) =>
    bindAction(b, async () => {
      if (!confirm('删除这个通知渠道？')) return
      await api('DELETE', `${NOTIFY}/endpoints/${encodeURIComponent(b.dataset.delete)}`)
      await refreshChannels()
    })
  )
}

const quickUrl = (endpoint) => location.origin + endpoint.path

async function quickEndpoint() {
  const { endpoint } = await api('GET', `${NOTIFY}/quick-endpoint`)
  $('#quick-endpoint').value = quickUrl(endpoint)
}

$('#copy-quick').onclick = async () => {
  await navigator.clipboard.writeText($('#quick-endpoint').value)
  $('#copy-quick').textContent = '已复制'
  setTimeout(() => ($('#copy-quick').textContent = '复制'), 1200)
}

bindAction($('#rotate-quick'), async () => {
  if (!confirm('重新生成后，旧的快速通知 URL 会立即失效。继续？')) return
  const { endpoint } = await api('POST', `${NOTIFY}/quick-endpoint`)
  $('#quick-endpoint').value = quickUrl(endpoint)
})

let currentDeliverySettings = null

async function deliverySettings() {
  const settings = await api('GET', `${NOTIFY}/delivery-settings`)
  const root = $('#notification-preferences')
  currentDeliverySettings = settings
  if (!settings.endpoints.length) {
    root.className = 'empty'
    root.textContent = '请先添加一个支持发送通知的渠道'
    return
  }
  root.className = ''
  root.innerHTML = settings.sources
    .map(
      (source) =>
        `<article class="card preference-source"><div class="row"><div><strong>${esc(source.display_name)}</strong><div class="muted">${esc(source.app_id)}${source.app_id === 'default' ? ' · 未配置来源的默认设置' : source.installed ? ' · 已安装 App' : ' · 外部来源'}</div></div>${source.deletable ? `<button class="btn" data-delete-source="${esc(source.app_id)}">删除外部来源</button>` : ''}</div><div class="preference-grid">${settings.endpoints.map((endpoint) => `<label class="preference-row"><input type="checkbox" data-source="${esc(source.app_id)}" data-endpoint="${esc(endpoint.id)}" ${source.endpoints[endpoint.id] ? 'checked' : ''} ${endpoint.enabled ? '' : 'disabled'}><span>${esc(endpoint.device_name)} · ${esc(CHANNEL_LABELS[endpoint.channel] || endpoint.channel)}${endpoint.enabled ? '' : '（总开关已关闭）'}</span></label>`).join('')}</div></article>`
    )
    .join('')
  root.querySelectorAll('[data-source]').forEach(
    (input) =>
      (input.onchange = async () => {
        const appId = input.dataset.source
        const values = {}
        root
          .querySelectorAll(`[data-source="${CSS.escape(appId)}"]`)
          .forEach((item) => (values[item.dataset.endpoint] = item.checked))
        root.querySelectorAll('input').forEach((item) => (item.disabled = true))
        try {
          await api('PUT', `${NOTIFY}/delivery-settings`, { app_id: appId, endpoints: values })
        } catch (err) {
          toast('保存失败：' + err.message)
        }
        await deliverySettings()
      })
  )
  root.querySelectorAll('[data-delete-source]').forEach((button) =>
    bindAction(button, async () => {
      const appId = button.dataset.deleteSource
      if (!confirm(`删除外部来源 ${appId} 的独立通知分配？之后会改用 default。`)) return
      await api('DELETE', `${NOTIFY}/delivery-settings`, { app_id: appId })
      await deliverySettings()
    })
  )
}

bindAction($('#add-notification-source'), async () => {
  const appId = prompt('输入外部 app_id')?.trim()
  if (!appId) return
  const settings = currentDeliverySettings || (await api('GET', `${NOTIFY}/delivery-settings`))
  if (!settings.endpoints.length) return toast('请先添加一个支持发送通知的渠道')
  if (settings.sources.some((source) => source.app_id === appId)) return toast('这个来源已经存在')
  const fallback = settings.sources.find((source) => source.app_id === 'default')
  const values = Object.fromEntries(
    settings.endpoints.map((endpoint) => [endpoint.id, fallback?.endpoints[endpoint.id] ?? true])
  )
  await api('PUT', `${NOTIFY}/delivery-settings`, { app_id: appId, endpoints: values })
  await deliverySettings()
})

async function showRoutes(endpointId) {
  const dialog = $('#routes-dialog')
  const root = $('#route-list')
  const form = $('#route-form')
  // {app_id: [{path, prefix, fallback}]}，来自各 App 的 moe.yaml
  const inbound = channelConfig.inbound || {}
  const routesPath = `${NOTIFY}/endpoints/${encodeURIComponent(endpointId)}/routes`
  async function refresh() {
    const { routes: list } = await api('GET', routesPath)
    root.innerHTML = list.length
      ? list
          .map(
            (r) =>
              `<div class="card row"><span>${r.is_fallback ? `<span class="route-tag">fallback</span>` : `“${esc(r.prefix)}”`} → ${esc(r.target_app_id)} <code>${esc(r.handler_name)}</code></span><button class="btn" data-remove-route="${esc(r.id)}">删除</button></div>`
          )
          .join('')
      : '<div class="empty">没有路由，未匹配的消息不会派发</div>'
    root.querySelectorAll('[data-remove-route]').forEach((b) =>
      bindAction(b, async () => {
        await api('DELETE', `${NOTIFY}/routes/${encodeURIComponent(b.dataset.removeRoute)}`)
        await refresh()
      })
    )
  }
  function updatePaths() {
    const paths = [...new Set((inbound[$('#route-app').value] || []).map((d) => d.path))]
    $('#route-handler').innerHTML = paths.length
      ? paths.map((p) => `<option value="${esc(p)}">${esc(p)}</option>`).join('')
      : '<option value="">（该应用没有声明 inbound）</option>'
  }
  const apps = Object.keys(inbound)
  $('#route-app').innerHTML = apps.length
    ? apps.map((id) => `<option value="${esc(id)}">${esc(id)}</option>`).join('')
    : '<option value="">（暂无声明 inbound 的应用）</option>'
  $('#route-app').onchange = updatePaths
  updatePaths()
  function showForm(fallback) {
    form.dataset.fallback = fallback ? '1' : '0'
    $('#route-prefix').classList.toggle('hidden', fallback)
    $('label[for="route-prefix"]').classList.toggle('hidden', fallback)
    $('#route-prefix').value = ''
    form.classList.remove('hidden')
    if (!fallback) $('#route-prefix').focus()
  }
  form.classList.add('hidden')
  $('#add-prefix').onclick = () => showForm(false)
  $('#add-fallback').onclick = () => showForm(true)
  $('#route-cancel').onclick = () => form.classList.add('hidden')
  bindAction($('#route-confirm'), async () => {
    const fallback = form.dataset.fallback === '1'
    const prefix = $('#route-prefix').value
    if (!fallback && !prefix.trim()) return toast('请填写 Prefix')
    const targetAppId = $('#route-app').value
    const path = $('#route-handler').value
    if (!targetAppId || !path) return toast('请选择应用和 inbound 路径')
    await api('POST', routesPath, {
      prefix: fallback ? undefined : prefix,
      target_app_id: targetAppId,
      path,
      strip_prefix: true,
      is_fallback: fallback,
    })
    form.classList.add('hidden')
    await refresh()
  })
  await refresh()
  dialog.showModal()
}

const TIMEZONES = [
  'UTC',
  'Asia/Shanghai',
  'Asia/Hong_Kong',
  'Asia/Tokyo',
  'Asia/Singapore',
  'Asia/Seoul',
  'Asia/Kolkata',
  'Europe/London',
  'Europe/Paris',
  'Europe/Berlin',
  'America/New_York',
  'America/Chicago',
  'America/Denver',
  'America/Los_Angeles',
  'America/Vancouver',
  'Australia/Sydney',
  'Australia/Melbourne',
  'Australia/Perth',
]

function timezoneSetting() {
  const select = $('#timezone')
  const zones = TIMEZONES.includes(me.timezone) ? TIMEZONES : [...TIMEZONES, me.timezone]
  select.innerHTML = zones.map((z) => `<option value="${esc(z)}">${esc(z)}</option>`).join('')
  select.value = me.timezone
  select.onchange = async () => {
    try {
      await api('PUT', '/api/v1/me/timezone', { timezone: select.value })
      me.timezone = select.value
      $('#timezone-saved').textContent = '已保存'
      setTimeout(() => ($('#timezone-saved').textContent = ''), 1500)
    } catch (err) {
      toast('保存失败：' + err.message)
      select.value = me.timezone
    }
  }
}

async function tokens() {
  const { tokens: list } = await api('GET', '/api/v1/me/tokens')
  const root = $('#token-list')
  if (!list.length) {
    root.className = 'empty'
    root.textContent = '没有已授权的设备'
    return
  }
  root.className = ''
  root.innerHTML = list
    .map(
      (t) =>
        `<article class="card row endpoint"><div><strong>${esc(t.device_name || t.app_id)}</strong><div class="muted">${t.app_id === '_cli' ? 'moe 命令行' : esc(t.app_id)} · 创建于 ${fmtISO(t.created_at)} · 最近使用 ${fmtISO(t.last_used_at)}</div></div><div class="endpoint-actions"><button class="btn" data-revoke="${esc(t.id)}">吊销</button></div></article>`
    )
    .join('')
  root.querySelectorAll('[data-revoke]').forEach((b) =>
    bindAction(b, async () => {
      if (!confirm('吊销后该设备需要重新登录。继续？')) return
      await api('DELETE', `/api/v1/me/tokens/${encodeURIComponent(b.dataset.revoke)}`)
      await tokens()
    })
  )
}

// ---- 添加通知渠道 ----

// 已有的 WebPush 订阅绑在这个 scope 上，路径不能改。
const swRegistration = navigator.serviceWorker?.register('/console/sw.js', { scope: '/console/' }).catch(() => null)

let currentChannel = null
let qrTimer = null
let telegramTimer = null

function stopTimers() {
  clearInterval(qrTimer)
  qrTimer = null
  clearInterval(telegramTimer)
  telegramTimer = null
}

function resetWizard() {
  stopTimers()
  $('#channel-pick').classList.remove('hidden')
  $('#channel-form').classList.add('hidden')
  $('#channel-specific').innerHTML = ''
  $('#channel-form-hint').textContent = ''
}

$('#channel-dialog').addEventListener('close', resetWizard)

const deviceDefault = () =>
  (navigator?.userAgentData?.platform || navigator.platform) +
  ' · ' +
  (navigator.userAgent.match(/(Chrome|Safari|Firefox|Edg)\/?[\d.]*/)?.[0] || 'Browser')

async function registerEndpoint(channel, deviceName, endpoint) {
  await api('POST', `${NOTIFY}/endpoints`, { channel, device_name: deviceName, endpoint })
}

async function submitChannel() {
  if (currentChannel === 'wecom') {
    const userId = $('#wecom-user-id').value.trim()
    const deviceName = $('#wecom-device-name').value.trim()
    if (!deviceName) return toast('请填写渠道名称')
    if (!userId) return toast('请填写企业微信成员 userid')
    await registerEndpoint('wecom', deviceName, { user_id: userId })
  } else if (currentChannel === 'wechat') {
    const openid = $('#wechat-openid').value.trim()
    const deviceName = $('#wechat-device-name').value.trim()
    if (!deviceName) return toast('请填写渠道名称')
    if (!openid) return toast('请填写 openid')
    await registerEndpoint('wechat', deviceName, { openid })
  } else if (currentChannel === 'webpush') {
    const deviceName = $('#channel-device-name').value.trim()
    if (!deviceName) return toast('请填写渠道名称')
    if (!channelConfig.vapid_public_key) return toast('服务器尚未配置 VAPID')
    const registration = await swRegistration
    if (!registration) return toast('无法注册 Service Worker')
    const subscription = await registration.pushManager.subscribe({
      userVisibleOnly: true,
      applicationServerKey: channelConfig.vapid_public_key,
    })
    await registerEndpoint('webpush', deviceName, subscription.toJSON())
  }
  $('#channel-dialog').close()
  await refreshChannels()
}

function onEnter(input, fn) {
  input.onkeydown = (e) => {
    if (e.key === 'Enter') {
      e.preventDefault()
      fn().catch((err) => toast(err.message))
    }
  }
}

$('#channel-pick')
  .querySelectorAll('[data-channel]')
  .forEach(
    (b) =>
      (b.onclick = () => {
        currentChannel = b.dataset.channel
        $('#channel-pick').classList.add('hidden')
        $('#channel-form').classList.remove('hidden')
        const specific = $('#channel-specific')
        const hint = $('#channel-form-hint')
        if (currentChannel === 'ilink') {
          specific.innerHTML =
            '<label for="ilink-device-name">渠道名称</label><input id="ilink-device-name" maxlength="120" value="微信 iLink"><div class="qr-box" id="ilink-qr-box"></div><div class="muted" id="ilink-qr-hint">正在获取二维码…</div>'
          startIlinkQr()
        } else if (currentChannel === 'wecom') {
          specific.innerHTML =
            '<label for="wecom-device-name">渠道名称</label><input id="wecom-device-name" maxlength="120" value="企业微信"><label for="wecom-user-id">企业微信成员 userid</label><input id="wecom-user-id" maxlength="64" placeholder="如 JerryZhang，输入后回车添加">'
          hint.textContent = channelConfig.wecom_configured
            ? '企业微信密钥已配置，填写你的成员 userid 即可收通知。'
            : '服务器未配置企业微信密钥，添加后无法送达。'
          onEnter($('#wecom-user-id'), submitChannel)
        } else if (currentChannel === 'wechat') {
          specific.innerHTML =
            '<label for="wechat-device-name">渠道名称</label><input id="wechat-device-name" maxlength="120" value="微信公众号"><label for="wechat-openid">openid</label><input id="wechat-openid" maxlength="128" placeholder="先给公众号发消息取 openid，输入后回车添加">'
          hint.textContent = '先给公众号发送任意消息，回复会包含你的 openid，填到此处即可绑定，用于把消息路由进来。'
          onEnter($('#wechat-openid'), submitChannel)
        } else if (currentChannel === 'webpush') {
          specific.innerHTML =
            '<label for="channel-device-name">渠道名称</label><input id="channel-device-name" maxlength="120"><button class="btn primary" id="webpush-register" style="margin-top:10px">注册并订阅</button>'
          hint.textContent = '注册当前浏览器接收通知（需 HTTPS）。'
          $('#channel-device-name').value = deviceDefault()
          bindAction($('#webpush-register'), submitChannel)
        } else if (currentChannel === 'telegram') {
          specific.innerHTML =
            '<label for="telegram-device-name">渠道名称</label><input id="telegram-device-name" maxlength="120" value="Telegram Bot"><label for="telegram-token">Bot Token</label><input id="telegram-token" maxlength="128" placeholder="从 @BotFather 创建的 bot token"><div class="muted" id="telegram-preview"></div><button class="btn primary" id="telegram-bind" style="margin-top:10px">获取绑定码</button><div id="telegram-code-box" class="hidden" style="text-align:center"><div class="muted">请向该 bot 发送下面的 6 位绑定码：</div><div id="telegram-code" style="font-size:36px;letter-spacing:10px;margin:12px 0"></div><div class="muted">绑定码 15 分钟内有效，收到后会立即绑定并开始轮询。</div></div>'
          hint.textContent = '在 @BotFather 创建自己的 bot 并获取 token 填入此处。同一 bot 可与熟人共用，各自绑定各自收通知。'
          onEnter($('#telegram-token'), startTelegramBind)
          bindAction($('#telegram-bind'), startTelegramBind)
        }
      })
  )

$('#channel-back').onclick = () => {
  stopTimers()
  $('#channel-pick').classList.remove('hidden')
  $('#channel-form').classList.add('hidden')
}
$('#channel-close').onclick = () => $('#channel-dialog').close()
$('#add-channel').onclick = () => {
  resetWizard()
  $('#channel-dialog').showModal()
}

function renderQr(text, container) {
  const qr = window.qrcode(0, 'M')
  qr.addData(text)
  qr.make()
  container.innerHTML = `<img alt="iLink 登录二维码" src="${qr.createDataURL(4, 8)}">`
}

async function startIlinkQr() {
  const box = $('#ilink-qr-box')
  const hint = $('#ilink-qr-hint')
  box.innerHTML = ''
  hint.textContent = '正在获取二维码…'
  let qr
  try {
    qr = await api('GET', `${NOTIFY}/ilink/qr`)
  } catch (err) {
    box.innerHTML = `<div class="empty">获取失败：${esc(err.message)}</div>`
    hint.textContent = ''
    return
  }
  renderQr(qr.qrcode_img_content || qr.qrcode, box)
  hint.textContent = '请使用微信扫码，然后在该微信号中确认登录。'
  clearInterval(qrTimer)
  qrTimer = setInterval(async () => {
    let status
    try {
      status = await api('GET', `${NOTIFY}/ilink/qr/${encodeURIComponent(qr.qrcode)}/status`)
    } catch {
      return
    }
    if (status.status === 'scaned') {
      hint.textContent = '已扫码，请在微信中确认登录'
    } else if (status.status === 'confirmed') {
      clearInterval(qrTimer)
      hint.textContent = '登录成功，正在绑定…'
      try {
        await api('POST', `${NOTIFY}/ilink/bind`, {
          bot_token: status.bot_token,
          ilink_bot_id: status.ilink_bot_id,
          ilink_user_id: status.ilink_user_id,
          base_url: status.base_url,
          device_name: $('#ilink-device-name').value.trim() || '微信 iLink',
        })
        $('#channel-dialog').close()
        await refreshChannels()
      } catch (err) {
        hint.textContent = '绑定失败：' + err.message
      }
    } else if (status.status === 'expired') {
      clearInterval(qrTimer)
      box.innerHTML = '<div class="empty">二维码已过期</div>'
      hint.textContent = ''
    }
  }, 2000)
}

async function startTelegramBind() {
  const token = $('#telegram-token').value.trim()
  const deviceName = $('#telegram-device-name').value.trim()
  if (!deviceName) return toast('请填写渠道名称')
  if (!token) return toast('请填写 Bot Token')
  const countTelegram = async () =>
    (await api('GET', `${NOTIFY}/endpoints`)).endpoints.filter((e) => e.channel === 'telegram').length
  const existing = await countTelegram().catch(() => 0)
  const result = await api('POST', `${NOTIFY}/telegram/bind`, { bot_token: token, device_name: deviceName })
  $('#telegram-preview').textContent = `@${result.username}`
  $('#telegram-token').disabled = true
  $('#telegram-bind').classList.add('hidden')
  $('#telegram-code-box').classList.remove('hidden')
  $('#telegram-code').textContent = result.code
  clearInterval(telegramTimer)
  telegramTimer = setInterval(async () => {
    const count = await countTelegram().catch(() => existing)
    if (count > existing) {
      clearInterval(telegramTimer)
      telegramTimer = null
      $('#channel-dialog').close()
      await refreshChannels()
    }
  }, 2500)
}

// ---- 系统管理 ----

const STATE_LABELS = { running: '运行中', starting: '启动中', backoff: '等待重启', failed: '已失败', stopping: '停止中', stopped: '已停止', unknown: '未知' }
const KIND_LABELS = { static: '静态', backend: '后端', 'static+backend': '静态 + 后端', api: '仅平台接口', external: '外部应用' }
const SOURCE_LABELS = { manifest: '来自 moe.yaml', database: '控制台设置', default: '默认' }

let logTarget = null // 运行日志 { title, path }，或部署日志 { title, deploy, app, offset, text, done }

const DEPLOY_LABELS = { running: '部署中', success: '成功', failed: '失败' }
const DEPLOY_SOURCES = { git: 'git', upload: '上传', pull: 'git 刷新' }

function sourceText(source) {
  if (!source) return ''
  if (source.type === 'git') return `git ${source.branch}@${(source.commit || '').slice(0, 7)}`
  if (source.type === 'external') return '外部应用，文件自己管理'
  return source.type === 'upload' ? '上传（未对应 commit）' : '手动放置'
}

function deployLine(app) {
  if (!app.source) return ''
  const last = app.last_deploy
  return `<div class="muted" title="${esc(app.source.repo || '')}">代码：${esc(sourceText(app.source))}${
    last ? ` · 上次部署 ${fmtISO(last.created_at)} <span class="${last.status === 'failed' ? 'err' : ''}">${esc(DEPLOY_LABELS[last.status] || last.status)}</span>` : ''
  }</div>`
}

function statusBadge(app) {
  if (app.load_failed) return '<span class="badge error">加载失败</span>'
  if (!app.enabled) return '<span class="badge">已禁用</span>'
  // 外部应用只代理时没有状态可显示。
  if (app.kind === 'static' || app.kind === 'api' || (app.external && !app.status.state)) return `<span class="badge">${esc(KIND_LABELS[app.kind])}</span>`
  const s = app.status.state
  return `<span class="badge ${esc(s)}" title="${esc(app.status.last_exit || '')}">${esc(STATE_LABELS[s] || s)}</span>`
}

function appCard(app) {
  const hasBackend = !app.load_failed && (app.kind === 'backend' || app.kind === 'static+backend')
  // managed：core 能启停它的进程（MoEngine 后端、外部应用的 run 或 control）。
  const managed = !app.load_failed && app.managed
  const running = ['running', 'starting'].includes(app.status.state)
  const fromManifest = app.access_source === 'manifest'
  const id = esc(app.id)
  const title = app.url ? `<a href="${esc(app.url)}" target="_blank" rel="noreferrer">${id}</a>` : id
  // 没有端口的外部应用没有访问控制和成员，只有启用开关。
  const noProxy = app.external && !app.port
  const accessControls = noProxy
    ? ''
    : `      <span>访问</span>
      <select data-access ${fromManifest ? 'disabled title="在 moe.yaml 中设置，需修改文件后部署"' : ''}>${['public', 'login', 'private'].map((m) => `<option value="${m}" ${m === app.access ? 'selected' : ''}>${m}</option>`).join('')}</select>
      <span class="muted">${esc(SOURCE_LABELS[app.access_source] || '')}</span>
      ${hasBackend && !app.external ? `<span style="margin-left:8px">端口</span><input type="number" min="1024" max="65535" data-port value="${esc(app.port || '')}"><button class="btn small" data-save-port>保存</button>` : ''}
      ${app.external && app.port ? `<span style="margin-left:8px">端口</span><code>${esc(app.port)}</code><span class="muted">在 moe_external.yaml 中设置</span>` : ''}
`
  const enableBox = app.load_failed ? '' : `<label class="preference-row" style="margin-left:8px" title="禁用后 core 启动时不拉起，网关返回 503"><input type="checkbox" data-enabled ${app.enabled ? 'checked' : ''}>启用</label>`
  const membersRow = noProxy
    ? ''
    : `    <div class="app-meta">
      <span>成员</span>
      ${app.members.map((m) => `<span class="chip">${esc(m.username)}<button title="移除成员" data-remove-member="${esc(m.user_id)}">×</button></span>`).join('') || '<span class="muted">无</span>'}
      <input data-member placeholder="用户名" style="width:120px"><button class="btn small" data-add-member>添加</button>
    </div>`
  return `<article class="card" data-app="${id}">
    <div class="app-head">
      <div>
        <div class="row" style="justify-content:flex-start">${title} ${statusBadge(app)}</div>
        <div class="muted" style="margin-top:4px">${esc(KIND_LABELS[app.kind] || '')}${(app.hosts || []).length ? ' · ' + esc(app.hosts.join(', ')) : ''}${hasBackend && app.status.pid ? ` · pid ${app.status.pid} · 重启 ${app.status.restarts} 次` : ''}</div>
        ${app.command ? `<div class="muted"><code>${esc(app.command)}</code></div>` : ''}
        ${deployLine(app)}
        ${app.error ? `<div class="err">${esc(app.error)}</div>` : ''}
      </div>
      <div class="app-actions">
        ${app.source?.type === 'git' ? `<button class="btn small" data-pull ${app.last_deploy?.status === 'running' ? 'disabled' : ''}>git 刷新${hasBackend ? '并重启' : ''}</button>` : ''}
        ${app.last_deploy ? '<button class="btn small" data-deploys>部署记录</button>' : ''}
        ${managed && app.enabled ? `<button class="btn small" ${running ? 'data-stop' : 'data-start'}>${running ? '停止' : '启动'}</button>` : ''}
        ${managed && app.enabled ? '<button class="btn small" data-restart>重启</button>' : ''}
        ${hasBackend && !app.external ? '<button class="btn small" data-cron>定时任务</button>' : ''}
        <button class="btn small" data-log>日志</button>
      </div>
    </div>
    <div class="app-meta">
      ${accessControls}
      ${enableBox}
    </div>
    ${membersRow}
    <div class="jobs hidden" data-deploy-list></div>
    <div class="jobs hidden" data-jobs></div>
  </article>`
}

async function loadAdminApps() {
  // 正在编辑时不重绘，否则输入会被覆盖。
  const active = document.activeElement
  if (active && $('#admin-app-list').contains(active) && ['INPUT', 'SELECT'].includes(active.tagName)) return
  const openJobs = [...document.querySelectorAll('[data-app] [data-jobs]:not(.hidden)')].map(
    (el) => el.closest('[data-app]').dataset.app
  )
  const openDeploys = [...document.querySelectorAll('[data-app] [data-deploy-list]:not(.hidden)')].map(
    (el) => el.closest('[data-app]').dataset.app
  )
  const { apps } = await api('GET', '/api/v1/admin/apps')
  const root = $('#admin-app-list')
  if (!apps.length) {
    root.className = 'empty'
    root.textContent = '没有应用（apps/<id>/current/moe.yaml）'
    return
  }
  root.className = ''
  root.innerHTML = apps.map(appCard).join('')
  for (const app of apps) {
    const card = root.querySelector(`[data-app="${CSS.escape(app.id)}"]`)
    const base = `/api/v1/admin/apps/${encodeURIComponent(app.id)}`
    const q = (s) => card.querySelector(s)
    if (q('[data-restart]'))
      bindAction(q('[data-restart]'), async () => {
        await api('POST', `${base}/restart`)
        toast(`${app.id} 正在重启`)
        await loadAdminApps()
      })
    for (const [selector, verb, text] of [['[data-start]', 'start', '正在启动'], ['[data-stop]', 'stop', '已停止']]) {
      if (q(selector))
        bindAction(q(selector), async () => {
          await api('POST', `${base}/${verb}`)
          toast(`${app.id} ${text}`)
          await loadAdminApps()
        })
    }
    if (q('[data-enabled]'))
      q('[data-enabled]').onchange = async (e) => {
        const on = e.target.checked
        e.target.blur() // 焦点在输入框上时 loadAdminApps 不重绘
        try {
          await api('POST', `${base}/${on ? 'enable' : 'disable'}`)
          toast(`${app.id} 已${on ? '启用' : '禁用'}`)
        } catch (err) {
          toast(err.message)
        }
        await loadAdminApps()
      }
    if (q('[data-cron]')) bindAction(q('[data-cron]'), () => toggleJobs(app.id, card))
    if (q('[data-pull]'))
      bindAction(q('[data-pull]'), async () => {
        if (confirm(`从 git 更新 ${app.id}？`)) await startPull(app.id, false)
      })
    if (q('[data-deploys]'))
      bindAction(q('[data-deploys]'), async () => {
        const box = q('[data-deploy-list]')
        if (!box.classList.contains('hidden')) return box.classList.add('hidden')
        await showDeploys(app.id, card)
      })
    q('[data-log]').onclick = () => openLog(`${app.id} 日志`, `${base}/logs?n=500`)
    // 没有端口的外部应用没有访问控制和成员，对应的元素不存在。
    if (q('[data-access]'))
      q('[data-access]').onchange = async (e) => {
        try {
          await api('PUT', `${base}/access`, { access: e.target.value })
          toast(`${app.id} 访问模式：${e.target.value}`)
        } catch (err) {
          toast(err.message)
        }
        await loadAdminApps()
      }
    if (q('[data-save-port]'))
      bindAction(q('[data-save-port]'), async () => {
        const port = Number(q('[data-port]').value)
        if (!Number.isInteger(port)) throw new Error('端口必须是整数')
        await api('PUT', `${base}/port`, { port })
        toast(`${app.id} 已改为端口 ${port}`)
        await loadAdminApps()
      })
    if (q('[data-add-member]'))
      bindAction(q('[data-add-member]'), async () => {
        await api('POST', `${base}/members`, { username: q('[data-member]').value.trim() })
        q('[data-member]').value = ''
        q('[data-member]').blur()
        await loadAdminApps()
      })
    card.querySelectorAll('[data-remove-member]').forEach((b) =>
      bindAction(b, async () => {
        await api('DELETE', `${base}/members/${b.dataset.removeMember}`)
        await loadAdminApps()
      })
    )
    if (openJobs.includes(app.id)) await showJobs(app.id, card)
    if (openDeploys.includes(app.id)) await showDeploys(app.id, card)
  }
}

async function showDeploys(appId, card) {
  const box = card.querySelector('[data-deploy-list]')
  const { deploys } = await api('GET', `/api/v1/admin/apps/${encodeURIComponent(appId)}/deploys`)
  box.classList.remove('hidden')
  box.innerHTML = deploys
    .map(
      (d) =>
        `<div class="job"><div><strong>#${esc(d.id)}</strong><div class="muted">${fmtISO(d.created_at)}</div></div><div>${esc(DEPLOY_SOURCES[d.source] || d.source)}${d.commit ? ` <code>${esc(d.commit.slice(0, 7))}</code>` : ''}</div><div class="${d.status === 'failed' ? 'err' : 'muted'}">${esc(DEPLOY_LABELS[d.status] || d.status)}${d.error ? ' · ' + esc(d.error) : ''}</div><div class="endpoint-actions"><button class="btn small" data-deploy-log="${esc(d.id)}">日志</button></div></div>`
    )
    .join('')
  box.querySelectorAll('[data-deploy-log]').forEach((b) => (b.onclick = () => openDeployLog(appId, Number(b.dataset.deployLog))))
}

async function startPull(appId, force) {
  const { deploy_id } = await api('POST', `/api/v1/admin/apps/${encodeURIComponent(appId)}/deploy`, { source: 'pull', force })
  openDeployLog(appId, deploy_id)
  await loadAdminApps()
}

function openDeployLog(appId, deployId) {
  logTarget = { title: `${appId} 部署 #${deployId}`, app: appId, deploy: deployId, offset: 0, text: '', done: false }
  showLogDialog()
}

async function toggleJobs(appId, card) {
  const box = card.querySelector('[data-jobs]')
  if (!box.classList.contains('hidden')) return box.classList.add('hidden')
  await showJobs(appId, card)
}

async function showJobs(appId, card) {
  const box = card.querySelector('[data-jobs]')
  const base = `/api/v1/admin/apps/${encodeURIComponent(appId)}/cron`
  const { jobs } = await api('GET', base)
  box.classList.remove('hidden')
  if (!jobs.length) {
    box.innerHTML = '<div class="muted">没有定时任务</div>'
    return
  }
  box.innerHTML = jobs
    .map(
      (j) =>
        `<div class="job"><div><strong>${esc(j.name)}</strong><div class="muted">${j.source === 'manifest' ? 'moe.yaml' : '运行时创建'} · <code>${esc(j.path)}</code></div></div><div>${j.schedule ? `<code>${esc(j.schedule)}</code> <span class="muted">${esc(j.tz || '')}</span>` : `一次 · ${fmtISO(j.at)}`}</div><div class="muted">下次 ${j.enabled ? fmtISO(j.next_run_at) : '已停用'}<br>上次 ${fmtISO(j.last_run_at)}${j.last_status ? ' · ' + esc(j.last_status) : ''}${j.failures ? ` · 连续失败 ${j.failures} 次` : ''}</div><div class="endpoint-actions"><button class="btn small" data-run="${j.id}">立即执行</button><button class="btn small" data-enable="${j.id}" data-on="${j.enabled}">${j.enabled ? '停用' : '启用'}</button></div></div>`
    )
    .join('')
  box.querySelectorAll('[data-run]').forEach((b) =>
    bindAction(b, async () => {
      const result = await api('POST', `${base}/${b.dataset.run}/run`)
      toast(`${result.ok ? '执行成功' : '执行失败'}：${result.status}`)
      await showJobs(appId, card)
    })
  )
  box.querySelectorAll('[data-enable]').forEach((b) =>
    bindAction(b, async () => {
      await api('PUT', `${base}/${b.dataset.enable}/enabled`, { enabled: b.dataset.on !== 'true' })
      await showJobs(appId, card)
    })
  )
}

async function loadNotifyStatus() {
  const info = await api('GET', '/api/v1/admin/notify?n=1')
  const root = $('#notify-card')
  if (!info.enabled) {
    root.innerHTML = '<article class="card"><strong>通知服务</strong> <span class="badge">未启用</span><div class="muted" style="margin-top:4px">通知、渠道和 inbound 不可用（moe-core --notifications=false）。</div></article>'
    return
  }
  root.innerHTML = `<article class="card"><div class="app-head"><div><div class="row" style="justify-content:flex-start"><strong>通知服务</strong> <span class="badge running">运行中</span></div><div class="muted" style="margin-top:4px">通知、渠道、inbound${info.polling ? '' : ' · 未轮询 iLink / Telegram（--channel-polling=false）'}</div></div><div class="app-actions"><button class="btn small" id="notify-log">日志</button></div></div></article>`
  $('#notify-log').onclick = () => openLog('通知服务日志', '/api/v1/admin/notify?n=500')
}

async function loadUsers() {
  const { users } = await api('GET', '/api/v1/admin/users')
  const root = $('#user-list')
  root.innerHTML = users
    .map(
      (u) =>
        `<div class="user-row"><span class="muted">${esc(u.id)}</span><strong>${esc(u.username)}</strong><span class="muted">${esc(u.timezone)}</span><label class="preference-row"><input type="checkbox" data-admin="${esc(u.id)}" ${u.is_admin ? 'checked' : ''} ${u.id === me.id ? 'disabled' : ''}>管理员</label></div>`
    )
    .join('')
  root.querySelectorAll('[data-admin]').forEach(
    (box) =>
      (box.onchange = async () => {
        try {
          await api('PUT', `/api/v1/admin/users/${box.dataset.admin}/admin`, { admin: box.checked })
        } catch (err) {
          toast(err.message)
          box.checked = !box.checked
        }
      })
  )
}

bindAction($('#generate-account-auth'), async () => {
  const { url, expires_at } = await api('POST', '/api/v1/admin/account-codes')
  $('#account-auth-url').value = url
  $('#account-auth-expiry').textContent = `有效期至 ${fmtUnix(expires_at)}`
  $('#copy-account-auth').classList.remove('hidden')
})

$('#copy-account-auth').onclick = async () => {
  await navigator.clipboard.writeText($('#account-auth-url').value)
  $('#copy-account-auth').textContent = '已复制'
  setTimeout(() => ($('#copy-account-auth').textContent = '复制'), 1500)
}

bindAction($('#detect-apps'), async () => {
  $('#detect-apps').textContent = '检测中…'
  try {
    const r = await api('POST', '/api/v1/admin/apps/reload')
    const errors = Object.entries(r.errors || {}).map(([k, v]) => `${k}: ${v}`)
    $('#app-change-result').textContent =
      `启动 ${r.started?.length || 0} · 停止 ${r.stopped?.length || 0}` + (errors.length ? ` · 错误：${errors.join('；')}` : '')
    await loadAdminApps()
  } finally {
    $('#detect-apps').textContent = '检测 App 变化'
  }
})

async function loadLog() {
  const target = logTarget
  if (!target || target.loading) return
  const pre = $('#log-output')
  const atBottom = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 8
  target.loading = true
  try {
    if (target.deploy) await loadDeployLog(target)
    else {
      const { lines } = await api('GET', target.path)
      if (logTarget === target) pre.textContent = lines.join('\n') || '（暂无日志）'
    }
    if (atBottom && logTarget === target) pre.scrollTop = pre.scrollHeight
  } catch (err) {
    // 部署日志出错时保留已经读到的内容，下次再试。
    if (target.deploy) toast(err.message)
    else pre.textContent = err.message
  } finally {
    target.loading = false
  }
}

async function loadDeployLog(target) {
  let result
  do {
    result = await api('GET', `/api/v1/admin/deploys/${target.deploy}?offset=${target.offset}`)
    target.offset = result.offset
    target.text += result.log
  } while (result.log && logTarget === target)
  if (logTarget !== target) return
  const { status, error } = result.deploy
  $('#log-title').textContent = `${target.title} · ${DEPLOY_LABELS[status] || status}`
  $('#log-output').textContent = target.text || '（暂无日志）'
  if (status === 'running') return
  target.done = true
  // 服务器检出里有本地改动、或不能快进时，可以丢弃后重试。
  $('#log-force').classList.toggle('hidden', !(status === 'failed' && error?.includes('use force')))
  loadAdminApps().catch(() => {})
}

function showLogDialog() {
  $('#log-title').textContent = logTarget.title
  $('#log-output').textContent = '读取中…'
  $('#log-force').classList.add('hidden')
  $('#log-follow-label').classList.toggle('hidden', Boolean(logTarget.deploy))
  if (!$('#log-dialog').open) $('#log-dialog').showModal()
  loadLog().then(() => ($('#log-output').scrollTop = $('#log-output').scrollHeight))
}

function openLog(title, path) {
  logTarget = { title, path }
  showLogDialog()
}

$('#log-close').onclick = () => $('#log-dialog').close()
$('#log-dialog').addEventListener('close', () => (logTarget = null))
bindAction($('#log-force'), async () => {
  const appId = logTarget?.app
  if (appId && confirm(`丢弃服务器上 ${appId} 代码里的改动和本地提交，再从 git 更新？丢弃后无法找回。`)) await startPull(appId, true)
})

// ---- 页面切换 ----

const PAGES = ['notifications', 'settings', 'admin']
let currentPage = null

function pageFromHash() {
  const page = location.hash.slice(1)
  return PAGES.includes(page) && (page !== 'admin' || me.is_admin) ? page : 'notifications'
}

async function activatePage(page) {
  currentPage = page
  document.querySelectorAll('[data-page]').forEach((b) => b.classList.toggle('active', b.dataset.page === page))
  PAGES.forEach((name) => $(`#${name}`).classList.toggle('hidden', name !== page))
  try {
    if (page === 'notifications') await notifications()
    else if (page === 'settings') {
      timezoneSetting()
      await Promise.all([endpoints(), quickEndpoint(), deliverySettings(), tokens()])
    } else await Promise.all([loadUsers(), loadNotifyStatus(), loadAdminApps()])
  } catch (err) {
    toast('读取页面失败：' + err.message)
  }
}

function syncPageFromHash() {
  const page = pageFromHash()
  if (location.hash !== `#${page}`) history.replaceState({}, '', `#${page}`)
  activatePage(page)
}

document.querySelectorAll('[data-page]').forEach(
  (button) =>
    (button.onclick = () => {
      const page = button.dataset.page
      if (location.hash === `#${page}`) syncPageFromHash()
      else location.hash = page
    })
)
window.addEventListener('hashchange', syncPageFromHash)

;(async () => {
  try {
    ;({ user: me } = await api('GET', '/api/v1/me'))
  } catch (err) {
    $('#identity').textContent = err.message
    return
  }
  $('#identity').textContent = `${me.username} · 用户 ID ${me.id}`
  $('#username').textContent = me.username
  $('#user-id').textContent = `用户 ID：${me.id}`
  if (me.is_admin) $('#admin-tab').classList.remove('hidden')
  channelConfig = await api('GET', `${NOTIFY}/config`).catch(() => ({}))
  syncPageFromHash()
  // 系统管理页自动刷新应用状态；日志窗口打开时跟随刷新。
  setInterval(() => {
    if (currentPage === 'admin' && !document.hidden && !$('#log-dialog').open) {
      loadAdminApps().catch(() => {})
      loadNotifyStatus().catch(() => {})
    }
  }, 5000)
  setInterval(() => {
    // 部署日志一直跟到结束；运行日志看“自动刷新”。
    if (logTarget && (logTarget.deploy ? !logTarget.done : $('#log-follow').checked)) loadLog()
  }, 2000)
})()
