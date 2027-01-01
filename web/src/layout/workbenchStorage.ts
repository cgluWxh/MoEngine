import { createContext, useContext } from 'react'

// Each workbench keeps a synchronous copy. Only the top page persists it.
type Snapshot = {
  layout: string | null
  read: Record<string, number>
  position: string | null
  autoCollapse?: boolean
}

// The machine panel lives in the top page. Like composer position, this
// preference belongs to the browser, not the selected node or agent.
const collapseKey = 'moe.workbench.autoCollapse'
let memoryCollapse: boolean | undefined
export function autoCollapse() {
  if (memoryCollapse !== undefined) return memoryCollapse
  try {
    const saved = localStorage.getItem(collapseKey)
    if (saved !== null) return saved === 'true'
  } catch {
    /* storage denied */
  }
  return true
}
export function setAutoCollapse(value: boolean) {
  memoryCollapse = value
  try {
    localStorage.setItem(collapseKey, String(value))
  } catch {
    /* memory only */
  }
}
type Change = Partial<Snapshot>
const positionKey = 'moe.workbench.position'
const prefix = 'moe.workbench.v2:'

function mergeRead(current: Snapshot['read'], incoming: Snapshot['read']) {
  for (const [id, at] of Object.entries(incoming)) {
    if (/^[\w-]{1,128}$/.test(id) && Number.isFinite(at) && at >= 0 && at > (current[id] ?? -1))
      current[id] = at
  }
}

// Never accept a storage key from an iframe. The parent supplies the node ID.
function persist(scope: string, change: Change, initial = false): Snapshot {
  const key = prefix + scope
  const layoutKey = key + ':layout'
  const readKey = key + ':read'
  const data: Snapshot = { layout: null, read: {}, position: null }
  if (initial || change.layout != null) {
    data.layout = initial ? localStorage.getItem(layoutKey) : null
    if (data.layout === null && typeof change.layout === 'string') {
      localStorage.setItem(layoutKey, change.layout)
      data.layout = change.layout
    }
  }
  if (initial || change.position != null) {
    data.position = initial ? localStorage.getItem(positionKey) : null
    if (data.position === null && typeof change.position === 'string') {
      localStorage.setItem(positionKey, change.position)
      data.position = change.position
    }
  }
  if (initial || change.read) {
    const raw = localStorage.getItem(readKey)
    if (raw) {
      try {
        mergeRead(data.read, JSON.parse(raw))
      } catch {
        /* Ignore malformed read markers. */
      }
    }
    if (change.read) {
      mergeRead(data.read, change.read)
      if (Object.keys(change.read).length) localStorage.setItem(readKey, JSON.stringify(data.read))
    }
  }
  return data
}

// Called only after checking the workbench window and origin in useNodes.
export function handleStorage(node: string, event: MessageEvent) {
  const { viewer, change } = event.data
  const reply = event.ports[0]
  if (typeof viewer !== 'string' || !/^[a-f0-9]{18}$/.test(viewer) || !change) return
  try {
    const saved = persist(node + ':' + viewer, change, !!reply)
    if (reply) reply.postMessage({ ...saved, autoCollapse: autoCollapse() })
  } catch {
    reply?.postMessage(null)
  }
}

function remoteLoad(core: string, viewer: string, change: Snapshot) {
  return new Promise<Snapshot | null>((resolve) => {
    const { port1, port2 } = new MessageChannel()
    const finish = (value: Snapshot | null) => {
      clearTimeout(timer)
      port1.close()
      resolve(value)
    }
    const timer = setTimeout(() => finish(null), 1500)
    port1.onmessage = (e) => finish(e.data)
    parent.postMessage({ type: 'moe.storage', viewer, change }, core, [port2])
  })
}

export async function openStorage(viewer: string, core?: string) {
  const legacy: Snapshot = { layout: null, read: {}, position: null }
  const old = new Map<string, string>()
  function take(key: string) {
    const value = localStorage.getItem(key)
    if (value !== null) old.set(key, value)
    return value
  }
  try {
    legacy.layout = take('moe.workbench.layout.v1:' + viewer)
    legacy.position = take('zergit.composer.position')
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i)
      if (key?.startsWith('zergit.read:')) {
        const at = Number(take(key))
        mergeRead(legacy.read, { [key.slice('zergit.read:'.length)]: at })
      }
    }
  } catch {
    /* Third-party storage can be unavailable even for reads. */
  }

  let data = legacy
  let connected = false
  try {
    const saved = core ? await remoteLoad(core, viewer, legacy) : persist(viewer, legacy, true)
    if (saved) {
      data = saved
      connected = true
      // Only remove acknowledged values that haven't changed in another tab.
      for (const [key, value] of old)
        if (localStorage.getItem(key) === value) localStorage.removeItem(key)
    }
  } catch {
    /* Keep the in-memory copy and leave unconfirmed legacy keys alone. */
  }

  function update(change: Change) {
    if (!connected) return
    try {
      if (core) parent.postMessage({ type: 'moe.storage', viewer, change }, core)
      else persist(viewer, change)
    } catch {
      /* Storage denied or full: keep working in memory. */
    }
  }
  return {
    get autoCollapse(): boolean {
      return core ? (data.autoCollapse ?? autoCollapse()) : autoCollapse()
    },
    set autoCollapse(value: boolean) {
      data.autoCollapse = value
    },
    get layout(): string | null {
      return data.layout
    },
    set layout(value: string) {
      if (value === data.layout) return
      data.layout = value
      update({ layout: value })
    },
    get position(): string | null {
      return data.position
    },
    set position(value: string) {
      data.position = value
      update({ position: value })
    },
    unread(s: { id: string; at: number }) {
      return (data.read[s.id] ?? s.at) < s.at
    },
    mark(id: string, at: number) {
      if ((data.read[id] ?? -1) >= at) return
      data.read[id] = at
      update({ read: { [id]: at } })
    },
  }
}

export const WorkbenchStorage = createContext<Awaited<ReturnType<typeof openStorage>> | null>(null)
export const useWorkbenchStorage = () => useContext(WorkbenchStorage)!
