import { useEffect, useRef, useState } from 'react'
import qrcode from 'qrcode-generator'
import { ArrowLeft, BellRing, MessageCircle, Send, Smartphone, Building2, Link } from 'lucide-react'
import { api } from '@/api/client'
import { notifyApi, useNotifyConfig, useRefreshChannels } from '@/api/hooks'
import type { ChannelName } from '@/api/types'
import { Button } from '@/ui/Button'
import { Modal } from '@/ui/Modal'
import { Field, inputClass } from '@/ui/misc'
import { toast } from '@/ui/toast'
import { cn } from '@/ui/cn'

const CHANNELS: { id: ChannelName; label: string; hint: string; icon: React.ReactNode }[] = [
  {
    id: 'webpush',
    label: 'Web Push',
    hint: '当前浏览器收通知（需 HTTPS）',
    icon: <BellRing className="size-5" />,
  },
  {
    id: 'ilink',
    label: '微信 iLink',
    hint: '扫码，收发消息',
    icon: <MessageCircle className="size-5" />,
  },
  {
    id: 'telegram',
    label: 'Telegram',
    hint: '自己的 bot，收发消息',
    icon: <Send className="size-5" />,
  },
  {
    id: 'url',
    label: '自定义 URL',
    hint: '调用你的链接，收通知',
    icon: <Link className="size-5" />,
  },
  { id: 'wecom', label: '企业微信', hint: '收通知', icon: <Building2 className="size-5" /> },
  {
    id: 'wechat',
    label: '微信公众号',
    hint: '通过 openid 路由消息',
    icon: <Smartphone className="size-5" />,
  },
]

const deviceDefault = () => {
  const platform =
    (navigator as Navigator & { userAgentData?: { platform?: string } }).userAgentData?.platform ||
    navigator.platform
  return `${platform} · ${navigator.userAgent.match(/(Chrome|Safari|Firefox|Edg)\/?[\d.]*/)?.[0] || 'Browser'}`
}

export function ChannelWizard({
  open,
  onOpenChange,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const [channel, setChannel] = useState<ChannelName | null>(null)
  const close = (next: boolean) => {
    onOpenChange(next)
    if (!next) setChannel(null)
  }
  const current = CHANNELS.find((c) => c.id === channel)
  return (
    <Modal
      open={open}
      onOpenChange={close}
      title={current ? `添加${current.label}` : '添加通知渠道'}
      description={current ? undefined : '选一种渠道。'}
    >
      {current ? (
        <div className="space-y-4">
          <button
            type="button"
            onClick={() => setChannel(null)}
            className="-ml-1 inline-flex cursor-pointer items-center gap-1 text-[13px] font-semibold text-muted hover:text-ink"
          >
            <ArrowLeft className="size-4" />
            换一种
          </button>
          {current.id === 'ilink' && <IlinkForm done={() => close(false)} />}
          {current.id === 'telegram' && <TelegramForm done={() => close(false)} />}
          {current.id === 'webpush' && <WebPushForm done={() => close(false)} />}
          {current.id === 'url' && <UrlForm done={() => close(false)} />}
          {current.id === 'wecom' && <WeComForm done={() => close(false)} />}
          {current.id === 'wechat' && <WeChatForm done={() => close(false)} />}
        </div>
      ) : (
        <div className="grid gap-2">
          {CHANNELS.map((c) => (
            <button
              key={c.id}
              type="button"
              onClick={() => setChannel(c.id)}
              className="flex cursor-pointer items-center gap-3 rounded-2xl border border-line bg-surface p-3.5 text-left transition hover:bg-surface-2 hover:shadow-card active:scale-[0.98]"
            >
              <span className="grid size-10 shrink-0 place-items-center rounded-xl bg-brand-soft text-brand-strong">
                {c.icon}
              </span>
              <span>
                <span className="block text-sm font-bold">{c.label}</span>
                <span className="block text-[13px] text-muted">{c.hint}</span>
              </span>
            </button>
          ))}
        </div>
      )}
    </Modal>
  )
}

/** 提交一个只要名字加一个值的渠道（企业微信、公众号、Web Push）。 */
function useSubmit(done: () => void) {
  const refresh = useRefreshChannels()
  const [busy, setBusy] = useState(false)
  const submit = async (fn: () => Promise<void>) => {
    setBusy(true)
    try {
      await fn()
      await refresh()
      done()
    } catch (err) {
      toast.error(err)
    } finally {
      setBusy(false)
    }
  }
  return { busy, submit }
}

function Submit({
  busy,
  disabled,
  onClick,
  children,
}: {
  busy: boolean
  disabled?: boolean
  onClick: () => void
  children: React.ReactNode
}) {
  return (
    <Button
      variant="primary"
      className="w-full"
      loading={busy}
      disabled={disabled}
      onClick={onClick}
    >
      {children}
    </Button>
  )
}

function UrlForm({ done }: { done: () => void }) {
  const [name, setName] = useState('自定义 URL')
  const [url, setUrl] = useState('')
  const { busy, submit } = useSubmit(done)
  const ready = !!name.trim() && !!url.trim()
  const go = () =>
    submit(() =>
      notifyApi.addEndpoint('url', name.trim(), { url: url.trim() }).then(() => undefined),
    )
  return (
    <form className="space-y-3" onSubmit={(e) => (e.preventDefault(), ready && go())}>
      <Field label="渠道名称">
        <input
          value={name}
          onChange={(e) => setName(e.target.value)}
          maxLength={120}
          className={inputClass}
        />
      </Field>
      <Field
        label="URL（GET）"
        hint="发送时用 GET 请求。可用 {title} {body} {app} {app_id} {url}，会自动编码。添加后只显示域名。"
      >
        <textarea
          value={url}
          placeholder="https://example.com/push?title={title}&body={body}"
          onChange={(e) => setUrl(e.target.value)}
          maxLength={2000}
          rows={3}
          autoCapitalize="off"
          spellCheck={false}
          className={cn(inputClass, 'h-auto resize-y py-2.5 break-all md:h-auto')}
        />
      </Field>
      <Submit busy={busy} disabled={!ready} onClick={go}>
        添加
      </Submit>
    </form>
  )
}

function WeComForm({ done }: { done: () => void }) {
  const config = useNotifyConfig()
  const [name, setName] = useState('企业微信')
  const [userId, setUserId] = useState('')
  const { busy, submit } = useSubmit(done)
  const go = () =>
    submit(() =>
      notifyApi.addEndpoint('wecom', name.trim(), { user_id: userId.trim() }).then(() => undefined),
    )
  return (
    <form
      className="space-y-3"
      onSubmit={(e) => (e.preventDefault(), name.trim() && userId.trim() && go())}
    >
      <Field label="渠道名称">
        <input
          value={name}
          onChange={(e) => setName(e.target.value)}
          maxLength={120}
          className={inputClass}
        />
      </Field>
      <Field
        label="企业微信成员 userid"
        hint={
          config.data?.wecom_configured
            ? '企业微信密钥已配置，填写你的成员 userid 即可收通知。'
            : '服务器未配置企业微信密钥，添加后无法送达。'
        }
      >
        <input
          value={userId}
          onChange={(e) => setUserId(e.target.value)}
          maxLength={64}
          autoCapitalize="off"
          placeholder="如 JerryZhang"
          className={inputClass}
        />
      </Field>
      <Submit busy={busy} disabled={!name.trim() || !userId.trim()} onClick={go}>
        添加
      </Submit>
    </form>
  )
}

function WeChatForm({ done }: { done: () => void }) {
  const [name, setName] = useState('微信公众号')
  const [openid, setOpenid] = useState('')
  const { busy, submit } = useSubmit(done)
  const go = () =>
    submit(() =>
      notifyApi.addEndpoint('wechat', name.trim(), { openid: openid.trim() }).then(() => undefined),
    )
  return (
    <form
      className="space-y-3"
      onSubmit={(e) => (e.preventDefault(), name.trim() && openid.trim() && go())}
    >
      <Field label="渠道名称">
        <input
          value={name}
          onChange={(e) => setName(e.target.value)}
          maxLength={120}
          className={inputClass}
        />
      </Field>
      <Field
        label="openid"
        hint="先给公众号发送任意消息，回复会包含你的 openid，填到这里即可绑定，用于把消息路由进来。"
      >
        <input
          value={openid}
          onChange={(e) => setOpenid(e.target.value)}
          maxLength={128}
          autoCapitalize="off"
          className={inputClass}
        />
      </Field>
      <Submit busy={busy} disabled={!name.trim() || !openid.trim()} onClick={go}>
        添加
      </Submit>
    </form>
  )
}

function WebPushForm({ done }: { done: () => void }) {
  const config = useNotifyConfig()
  const [name, setName] = useState(deviceDefault)
  const { busy, submit } = useSubmit(done)
  const go = () =>
    submit(async () => {
      const key = config.data?.vapid_public_key
      if (!key) throw new Error('服务器尚未配置 VAPID')
      if (!navigator.serviceWorker) throw new Error('这个浏览器不支持 Service Worker（需要 HTTPS）')
      const registration = await navigator.serviceWorker.register('/console/sw.js', {
        scope: '/console/',
      })
      const subscription = await registration.pushManager.subscribe({
        userVisibleOnly: true,
        applicationServerKey: key,
      })
      await notifyApi.addEndpoint('webpush', name.trim(), subscription.toJSON())
    })
  return (
    <div className="space-y-3">
      <Field label="渠道名称">
        <input
          value={name}
          onChange={(e) => setName(e.target.value)}
          maxLength={120}
          className={inputClass}
        />
      </Field>
      <p className="text-[13px] text-muted">注册当前浏览器接收通知（需 HTTPS）。</p>
      <Submit busy={busy} disabled={!name.trim()} onClick={go}>
        注册并订阅
      </Submit>
    </div>
  )
}

function IlinkForm({ done }: { done: () => void }) {
  const refresh = useRefreshChannels()
  const [name, setName] = useState('微信 iLink')
  const nameRef = useRef(name)
  nameRef.current = name
  const [qr, setQr] = useState<{ svg: string; code: string } | null>(null)
  const [hint, setHint] = useState('正在获取二维码…')
  const [attempt, setAttempt] = useState(0)
  const [expired, setExpired] = useState(false)

  useEffect(() => {
    let stopped = false
    let timer: ReturnType<typeof setInterval> | undefined
    setQr(null)
    setExpired(false)
    setHint('正在获取二维码…')
    ;(async () => {
      let code: { qrcode: string; qrcode_img_content?: string }
      try {
        code = await notifyApi.ilinkQr()
      } catch (err) {
        if (!stopped) setHint(`获取失败：${err instanceof Error ? err.message : err}`)
        return
      }
      if (stopped) return
      const q = qrcode(0, 'M')
      q.addData(code.qrcode_img_content || code.qrcode)
      q.make()
      setQr({ svg: q.createSvgTag({ cellSize: 4, margin: 2, scalable: true }), code: code.qrcode })
      setHint('请使用微信扫码，然后在该微信号中确认登录。')
      let binding = false
      timer = setInterval(async () => {
        if (binding) return
        let status
        try {
          status = await notifyApi.ilinkStatus(code.qrcode)
        } catch {
          return
        }
        if (stopped) return
        if (status.status === 'scaned') setHint('已扫码，请在微信中确认登录')
        else if (status.status === 'confirmed') {
          binding = true
          clearInterval(timer)
          setHint('登录成功，正在绑定…')
          try {
            await notifyApi.ilinkBind({
              bot_token: status.bot_token,
              ilink_bot_id: status.ilink_bot_id,
              ilink_user_id: status.ilink_user_id,
              base_url: status.base_url,
              device_name: nameRef.current.trim() || '微信 iLink',
            })
            await refresh()
            done()
          } catch (err) {
            setHint(`绑定失败：${err instanceof Error ? err.message : err}`)
          }
        } else if (status.status === 'expired') {
          clearInterval(timer)
          setExpired(true)
          setHint('二维码已过期')
        }
      }, 2000)
    })()
    return () => {
      stopped = true
      clearInterval(timer)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [attempt])

  return (
    <div className="space-y-3">
      <Field label="渠道名称">
        <input
          value={name}
          onChange={(e) => setName(e.target.value)}
          maxLength={120}
          className={inputClass}
        />
      </Field>
      <div className="grid place-items-center">
        {qr ? (
          <div
            className="size-56 rounded-2xl border border-line bg-white p-2 shadow-card [&>svg]:size-full"
            dangerouslySetInnerHTML={{ __html: qr.svg }}
            aria-label="iLink 登录二维码"
          />
        ) : (
          <div className="skeleton size-56 rounded-2xl" />
        )}
      </div>
      <p className="text-center text-[13px] text-muted">{hint}</p>
      {expired && (
        <Button className="w-full" onClick={() => setAttempt((n) => n + 1)}>
          重新获取二维码
        </Button>
      )}
    </div>
  )
}

function TelegramForm({ done }: { done: () => void }) {
  const refresh = useRefreshChannels()
  const [name, setName] = useState('Telegram Bot')
  const [token, setToken] = useState('')
  const [bound, setBound] = useState<{ username: string; code: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const existing = useRef(0)

  const count = async () =>
    (
      await api<{ endpoints: { channel: string }[] }>('GET', '/api/v1/notifications/endpoints')
    ).endpoints.filter((e) => e.channel === 'telegram').length

  const start = async () => {
    setBusy(true)
    try {
      existing.current = await count().catch(() => 0)
      setBound(await notifyApi.telegramBind(token.trim(), name.trim()))
    } catch (err) {
      toast.error(err)
    } finally {
      setBusy(false)
    }
  }

  // 用户把绑定码发给 bot 后，服务端会新增一个 telegram 渠道：轮询到数量增加就算成功。
  useEffect(() => {
    if (!bound) return
    const timer = setInterval(async () => {
      if ((await count().catch(() => existing.current)) > existing.current) {
        clearInterval(timer)
        await refresh()
        done()
      }
    }, 2500)
    return () => clearInterval(timer)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [bound])

  if (bound)
    return (
      <div className="space-y-3 text-center">
        <p className="text-sm text-muted">
          请向 <b className="text-ink">@{bound.username}</b> 发送下面的 6 位绑定码：
        </p>
        <div className="text-4xl font-extrabold tracking-[0.5em] text-brand-strong">
          {bound.code}
        </div>
        <p className="text-[13px] text-muted">绑定码 15 分钟内有效，收到后会立即绑定并开始轮询。</p>
      </div>
    )
  return (
    <form
      className="space-y-3"
      onSubmit={(e) => (e.preventDefault(), name.trim() && token.trim() && start())}
    >
      <Field label="渠道名称">
        <input
          value={name}
          onChange={(e) => setName(e.target.value)}
          maxLength={120}
          className={inputClass}
        />
      </Field>
      <Field
        label="Bot Token"
        hint="在 @BotFather 创建自己的 bot 并获取 token。同一个 bot 可以和熟人共用，各自绑定各自收通知。"
      >
        <input
          value={token}
          onChange={(e) => setToken(e.target.value)}
          maxLength={128}
          autoCapitalize="off"
          spellCheck={false}
          className={inputClass}
        />
      </Field>
      <Submit busy={busy} disabled={!name.trim() || !token.trim()} onClick={start}>
        获取绑定码
      </Submit>
    </form>
  )
}
