// Safari 把跨源 iframe 的 IndexedDB 只放在内存里，所以设备私钥由顶层页面保存，
// 工作台 iframe 只请求签名。私钥不可导出，按节点分开。
function request<T>(r: IDBRequest<T>) {
  return new Promise<T>((yes, no) => {
    r.onsuccess = () => yes(r.result)
    r.onerror = () => no(r.error)
  })
}
const b64 = (buf: ArrayBuffer) => btoa(String.fromCharCode(...new Uint8Array(buf)))

async function deviceKey(node: string, previous?: CryptoKeyPair) {
  const op = indexedDB.open('moe-device', 1)
  op.onupgradeneeded = () => op.result.createObjectStore('keys')
  const db = await request(op)
  try {
    const saved = await request<CryptoKeyPair | undefined>(
      db.transaction('keys').objectStore('keys').get(node),
    )
    if (saved) return saved
    // iframe 里已配对过的旧密钥直接沿用，避免重新配对。
    const key =
      previous ??
      (await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, false, [
        'sign',
        'verify',
      ]))
    const tx = db.transaction('keys', 'readwrite')
    const done = new Promise<void>((yes, no) => {
      tx.oncomplete = () => yes()
      tx.onabort = () => no(tx.error)
    })
    const keys = tx.objectStore('keys')
    // 另一个标签页可能刚写入，以先写入的为准。
    const winner = await request<CryptoKeyPair | undefined>(keys.get(node))
    if (!winner) keys.put(key, node)
    await done
    return winner ?? key
  } finally {
    db.close()
  }
}

export async function signChallenge(node: string, challenge: unknown, previous?: CryptoKeyPair) {
  // 只签本节点的设备挑战，不给 iframe 当通用签名器。
  if (typeof challenge !== 'string' || !challenge.startsWith(`moe-device-v1:${node}:`))
    throw Error('invalid challenge')
  const key = await deviceKey(node, previous)
  return {
    pub: b64(await crypto.subtle.exportKey('raw', key.publicKey)),
    signature: b64(
      await crypto.subtle.sign(
        { name: 'ECDSA', hash: 'SHA-256' },
        key.privateKey,
        new TextEncoder().encode(challenge),
      ),
    ),
  }
}
