import { MoEngineError } from './error'
import { TOMBSTONE_STATUS } from './records'
import type { RecordsApi, RecordWrite } from './records'
import { SyncManager } from './sync'
import type { SyncAdapter, SyncRunResult } from './sync'
import type { MoEngineSpace } from './spaces'
import type { Awaitable, JsonValue } from './types'

export class NotEnumerableError extends MoEngineError {
  constructor() {
    super('This space does not allow enumerating its records', {
      kind: 'invalid_usage',
      url: '',
    })
    this.name = 'NotEnumerableError'
  }
}

export class ReadOnlySpaceError extends MoEngineError {
  constructor() {
    super('This space is read-only', { kind: 'invalid_usage', url: '' })
    this.name = 'ReadOnlySpaceError'
  }
}

export interface KvStorage {
  readCursor(): Awaitable<number>
  writeCursor(cursor: number): Awaitable<void>
  set(key: string, value: JsonValue): Awaitable<void>
  delete(key: string): Awaitable<void>
  get(key: string): Awaitable<JsonValue | undefined>
  getAll(): Awaitable<readonly [string, JsonValue][]>
  clear(): Awaitable<void>
  size(): Awaitable<number>
}

export class MemoryKvStorage implements KvStorage {
  private readonly values = new Map<string, JsonValue>()
  private cursor = 0

  readCursor(): number {
    return this.cursor
  }

  async writeCursor(cursor: number): Promise<void> {
    this.cursor = cursor
  }

  async set(key: string, value: JsonValue): Promise<void> {
    this.values.set(key, value)
  }

  async delete(key: string): Promise<void> {
    this.values.delete(key)
  }

  async get(key: string): Promise<JsonValue | undefined> {
    return this.values.get(key)
  }

  async getAll(): Promise<readonly [string, JsonValue][]> {
    return Array.from(this.values.entries())
  }

  async clear(): Promise<void> {
    this.values.clear()
  }

  async size(): Promise<number> {
    return this.values.size
  }
}

export interface IndexedDbKvStorageOptions {
  readonly dbName?: string
  readonly storeName?: string
}

const CURSOR_KEY = '__cursor'

export class IndexedDbKvStorage implements KvStorage {
  private readonly dbName: string
  private readonly storeName: string
  private database: IDBDatabase | null = null

  constructor(options: IndexedDbKvStorageOptions = {}) {
    this.dbName = options.dbName ?? 'moengine-kv'
    this.storeName = options.storeName ?? 'kv'
  }

  private async open(): Promise<IDBDatabase> {
    if (this.database !== null) return this.database
    if (typeof indexedDB === 'undefined') {
      throw new MoEngineError('IndexedDB is not available in this environment', {
        kind: 'invalid_usage',
        url: '',
      })
    }
    const database = await new Promise<IDBDatabase>((resolve, reject) => {
      const request = indexedDB.open(this.dbName, 1)
      request.onupgradeneeded = () => {
        if (!request.result.objectStoreNames.contains(this.storeName)) {
          request.result.createObjectStore(this.storeName)
        }
      }
      request.onsuccess = () => resolve(request.result)
      request.onerror = () => reject(request.error)
      request.onblocked = () => reject(new Error('IndexedDB open was blocked'))
    })
    this.database = database
    return database
  }

  private async write(mutate: (store: IDBObjectStore) => void): Promise<void> {
    const database = await this.open()
    const transaction = database.transaction(this.storeName, 'readwrite')
    mutate(transaction.objectStore(this.storeName))
    await new Promise<void>((resolve, reject) => {
      transaction.oncomplete = () => resolve()
      transaction.onerror = () => reject(transaction.error)
      transaction.onabort = () => reject(transaction.error ?? new Error('IndexedDB transaction aborted'))
    })
  }

  private async read<T>(request: (store: IDBObjectStore) => IDBRequest<T>): Promise<T> {
    const database = await this.open()
    const transaction = database.transaction(this.storeName, 'readonly')
    const pending = request(transaction.objectStore(this.storeName))
    return await new Promise<T>((resolve, reject) => {
      pending.onsuccess = () => resolve(pending.result)
      pending.onerror = () => reject(pending.error)
    })
  }

  async readCursor(): Promise<number> {
    const value = await this.read<string | undefined>((store) => store.get(CURSOR_KEY))
    if (value === undefined) return 0
    const cursor = Number.parseInt(value, 10)
    return Number.isFinite(cursor) && cursor >= 0 ? cursor : 0
  }

  async writeCursor(cursor: number): Promise<void> {
    await this.write((store) => void store.put(String(cursor), CURSOR_KEY))
  }

  async set(key: string, value: JsonValue): Promise<void> {
    await this.write((store) => void store.put(value, key))
  }

  async delete(key: string): Promise<void> {
    await this.write((store) => void store.delete(key))
  }

  async get(key: string): Promise<JsonValue | undefined> {
    return this.read<JsonValue | undefined>((store) => store.get(key))
  }

  async getAll(): Promise<readonly [string, JsonValue][]> {
    const database = await this.open()
    const transaction = database.transaction(this.storeName, 'readonly')
    const entries: [string, JsonValue][] = []
    const pending = transaction.objectStore(this.storeName).openCursor()
    await new Promise<void>((resolve, reject) => {
      pending.onsuccess = () => {
        const cursor = pending.result
        if (cursor !== null) {
          if (cursor.key !== CURSOR_KEY) entries.push([String(cursor.key), cursor.value as JsonValue])
          cursor.continue()
        } else {
          resolve()
        }
      }
      pending.onerror = () => reject(pending.error)
    })
    return entries
  }

  async clear(): Promise<void> {
    const keys = (await this.getAll()).map(([key]) => key)
    for (const key of keys) await this.delete(key)
  }

  async size(): Promise<number> {
    return (await this.getAll()).length
  }
}

export interface KvChangeEvent {
  readonly type: 'set' | 'delete' | 'clear'
  readonly key: string
  readonly value: JsonValue | null
}

export interface OpenKvOptions {
  readonly spaceId?: string
  readonly namespace?: string
  readonly collection?: string
  readonly storage?: KvStorage
  readonly space?: MoEngineSpace
  readonly batchSize?: number
  readonly pullLimit?: number
  readonly autoSync?: boolean
  readonly onChange?: (event: KvChangeEvent) => void
  readonly signal?: AbortSignal
}

export class KvStore<TValue = JsonValue> {
  private readonly records: RecordsApi
  private readonly spaceId: string | undefined
  private readonly namespace: string
  private readonly collection: string
  private readonly storage: KvStorage
  private readonly autoSync: boolean
  private readonly onChange?: (event: KvChangeEvent) => void
  private readonly batchSize: number
  private readonly pullLimit: number
  private readonly enumerable: boolean
  private readonly writable: boolean
  private syncManager: SyncManager<JsonValue> | null = null
  private opened = false
  private opening: Promise<void> | null = null

  constructor(records: RecordsApi, options: OpenKvOptions = {}) {
    this.records = records
    this.namespace = options.namespace ?? 'kv'
    this.collection = options.collection ?? 'main'
    this.storage = options.storage ?? new MemoryKvStorage()
    this.autoSync = options.autoSync ?? true
    this.onChange = options.onChange
    this.batchSize = options.batchSize ?? 800
    this.pullLimit = options.pullLimit ?? this.batchSize
    const space = options.space
    this.spaceId = options.spaceId ?? space?.id
    if (space) {
      this.enumerable = space.enumerable
      this.writable = space.access_mode === 'private' || space.access_mode === 'public_rw'
    } else {
      this.enumerable = true
      this.writable = true
    }
  }

  get isEnumerable(): boolean {
    return this.enumerable
  }

  get isWritable(): boolean {
    return this.writable
  }

  get spaceIdOrNull(): string | null {
    return this.spaceId ?? null
  }

  open(options: { signal?: AbortSignal } = {}): Promise<void> {
    if (this.opened) return Promise.resolve()
    if (this.opening !== null) return this.opening
    this.opening = this.performOpen(options.signal).finally(() => {
      this.opening = null
    })
    return this.opening
  }

  private async performOpen(signal?: AbortSignal): Promise<void> {
    if (this.enumerable) {
      await this.manager().run({ signal })
    }
    this.opened = true
  }

  async getItem(key: string, options: { signal?: AbortSignal } = {}): Promise<TValue | null> {
    await this.open()
    if (this.enumerable) {
      const value = await this.storage.get(key)
      return value === undefined ? null : (value as TValue)
    }
    return this.records.getRecord<TValue>({
      spaceId: this.requireSpaceId(),
      namespace: this.namespace,
      collection: this.collection,
      key,
      signal: options.signal,
    })
  }

  async setItem(
    key: string,
    value: TValue,
    options: { signal?: AbortSignal } = {}
  ): Promise<void> {
    await this.open()
    this.requireWritable()
    await this.storage.set(key, value as JsonValue)
    this.onChange?.({ type: 'set', key, value: value as JsonValue })
    const write: RecordWrite<JsonValue> = {
      namespace: this.namespace,
      collection: this.collection,
      key,
      value: value as JsonValue,
    }
    if (this.enumerable) {
      this.manager().enqueue(write)
      if (this.autoSync) {
        void this.manager().run({ signal: options.signal }).catch(() => undefined)
      }
    } else {
      await this.writeDirect([write], options.signal)
    }
  }

  async removeItem(key: string, options: { signal?: AbortSignal } = {}): Promise<void> {
    await this.open()
    this.requireWritable()
    await this.storage.delete(key)
    this.onChange?.({ type: 'delete', key, value: null })
    const write: RecordWrite<JsonValue> = {
      namespace: this.namespace,
      collection: this.collection,
      key,
      value: null,
      status: TOMBSTONE_STATUS,
    }
    if (this.enumerable) {
      this.manager().enqueue(write)
      if (this.autoSync) {
        void this.manager().run({ signal: options.signal }).catch(() => undefined)
      }
    } else {
      await this.writeDirect([write], options.signal)
    }
  }

  async clear(options: { signal?: AbortSignal } = {}): Promise<void> {
    await this.open()
    this.requireEnumerable()
    this.requireWritable()
    const keys = (await this.storage.getAll()).map(([key]) => key)
    await this.storage.clear()
    this.onChange?.({ type: 'clear', key: '', value: null })
    for (const key of keys) {
      this.manager().enqueue({
        namespace: this.namespace,
        collection: this.collection,
        key,
        value: null,
        status: TOMBSTONE_STATUS,
      })
    }
    if (this.autoSync) {
      void this.manager().run({ signal: options.signal }).catch(() => undefined)
    }
  }

  async keys(): Promise<string[]> {
    await this.open()
    this.requireEnumerable()
    const entries = await this.storage.getAll()
    return entries.map(([key]) => key)
  }

  async entries(): Promise<readonly [string, TValue][]> {
    await this.open()
    this.requireEnumerable()
    const entries = await this.storage.getAll()
    return entries.map(([key, value]) => [key, value as TValue])
  }

  async size(): Promise<number> {
    await this.open()
    this.requireEnumerable()
    return this.storage.size()
  }

  async sync(options: { signal?: AbortSignal } = {}): Promise<SyncRunResult> {
    await this.open()
    if (!this.enumerable) {
      return { uploaded: 0, downloaded: 0, batches: 0, cursor: 0, serverTime: 0, pending: 0 }
    }
    return this.manager().run({ signal: options.signal })
  }

  private manager(): SyncManager<JsonValue> {
    if (this.syncManager === null) {
      this.syncManager = new SyncManager<JsonValue>({
        records: this.records,
        adapter: kvAdapter(this.storage),
        spaceId: this.spaceId,
        batchSize: this.batchSize,
        pullLimit: this.pullLimit,
      })
    }
    return this.syncManager
  }

  private async writeDirect(
    items: readonly RecordWrite<JsonValue>[],
    signal?: AbortSignal
  ): Promise<void> {
    await this.records.sync<JsonValue>({
      cursor: 0,
      limit: 1,
      spaceId: this.requireSpaceId(),
      read: false,
      items,
      signal,
    })
  }

  private requireWritable(): void {
    if (!this.writable) throw new ReadOnlySpaceError()
  }

  private requireEnumerable(): void {
    if (!this.enumerable) throw new NotEnumerableError()
  }

  private requireSpaceId(): string {
    if (this.spaceId === undefined) {
      throw new MoEngineError('A spaceId is required for this KV store', {
        kind: 'invalid_usage',
        url: '',
      })
    }
    return this.spaceId
  }
}

function kvAdapter(storage: KvStorage): SyncAdapter {
  return {
    readCursor: () => storage.readCursor(),
    writeCursor: (cursor) => storage.writeCursor(cursor),
    applyChanges: async (changes) => {
      for (const change of changes) {
        if (change.status === TOMBSTONE_STATUS) {
          await storage.delete(change.key)
        } else {
          await storage.set(change.key, change.value as JsonValue)
        }
      }
    },
  }
}
