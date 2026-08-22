import type { RecordsApi, RecordChange, RecordWrite, SavedRecord } from './records'
import { recordIdentity } from './records'
import type { Awaitable, JsonValue } from './types'

export type SyncState = 'idle' | 'syncing' | 'error'

export interface SyncAdapter<TValue = JsonValue> {
  readCursor(): Awaitable<number>
  writeCursor(cursor: number): Awaitable<void>
  applyChanges(changes: readonly RecordChange<TValue>[]): Awaitable<void>
  acknowledgeWrites?(
    saved: readonly SavedRecord[],
    submitted: readonly RecordWrite<TValue>[]
  ): Awaitable<void>
}

export interface SyncManagerOptions<TValue = JsonValue> {
  readonly records: RecordsApi
  readonly adapter: SyncAdapter<TValue>
  readonly spaceId?: string
  readonly batchSize?: number
  readonly pullLimit?: number
  readonly normalize?: (item: RecordWrite<TValue>) => RecordWrite<TValue> | null
  readonly onStateChange?: (state: SyncState, error?: unknown) => void
}

export interface SyncRunOptions {
  readonly signal?: AbortSignal
  readonly maxBatches?: number
}

export interface SyncRunResult {
  readonly uploaded: number
  readonly downloaded: number
  readonly batches: number
  readonly cursor: number
  readonly serverTime: number
  readonly pending: number
}

interface PendingEntry<TValue> {
  readonly revision: number
  readonly item: RecordWrite<TValue>
}

export interface PendingSnapshot<TValue> {
  readonly revision: number
  readonly item: RecordWrite<TValue>
}

export class MemoryPendingQueue<TValue = JsonValue> {
  private readonly entries = new Map<string, PendingEntry<TValue>>()
  private nextRevision = 1

  get size(): number {
    return this.entries.size
  }

  enqueue(item: RecordWrite<TValue>): void {
    this.entries.set(recordIdentity(item), {
      revision: this.nextRevision,
      item,
    })
    this.nextRevision += 1
  }

  snapshot(limit: number): readonly PendingSnapshot<TValue>[] {
    if (!Number.isInteger(limit) || limit < 1) {
      throw new TypeError('limit must be a positive integer')
    }
    const result: PendingSnapshot<TValue>[] = []
    for (const entry of this.entries.values()) {
      result.push(entry)
      if (result.length >= limit) break
    }
    return result
  }

  values(): readonly RecordWrite<TValue>[] {
    return Array.from(this.entries.values(), (entry) => entry.item)
  }

  acknowledge(
    snapshot: readonly PendingSnapshot<TValue>[],
    saved: readonly SavedRecord[]
  ): number {
    const savedIdentities = new Set(saved.map(recordIdentity))
    let removed = 0
    for (const entry of snapshot) {
      const identity = recordIdentity(entry.item)
      const current = this.entries.get(identity)
      if (
        savedIdentities.has(identity) &&
        current !== undefined &&
        current.revision === entry.revision
      ) {
        this.entries.delete(identity)
        removed += 1
      }
    }
    return removed
  }
}

export class SyncManager<TValue = JsonValue> {
  readonly pending = new MemoryPendingQueue<TValue>()
  private readonly records: RecordsApi
  private readonly adapter: SyncAdapter<TValue>
  private readonly spaceId?: string
  private readonly batchSize: number
  private readonly pullLimit: number
  private readonly normalize?: (item: RecordWrite<TValue>) => RecordWrite<TValue> | null
  private readonly onStateChange?: (state: SyncState, error?: unknown) => void
  private readonly selfWritesBySequence = new Map<number, string>()
  private activeRun: Promise<SyncRunResult> | null = null

  get isRunning(): boolean {
    return this.activeRun !== null
  }

  constructor(options: SyncManagerOptions<TValue>) {
    this.records = options.records
    this.adapter = options.adapter
    this.spaceId = options.spaceId
    this.batchSize = options.batchSize ?? 800
    this.pullLimit = options.pullLimit ?? this.batchSize
    this.normalize = options.normalize
    this.onStateChange = options.onStateChange
    if (!Number.isInteger(this.batchSize) || this.batchSize < 1) {
      throw new TypeError('batchSize must be a positive integer')
    }
    if (!Number.isInteger(this.pullLimit) || this.pullLimit < 1) {
      throw new TypeError('pullLimit must be a positive integer')
    }
  }

  enqueue(item: RecordWrite<TValue>): boolean {
    const normalized = this.normalize ? this.normalize(item) : item
    if (normalized === null) return false
    this.pending.enqueue(normalized)
    return true
  }

  run(options: SyncRunOptions = {}): Promise<SyncRunResult> {
    if (this.activeRun) return this.activeRun
    this.activeRun = this.performRun(options).finally(() => {
      this.activeRun = null
    })
    return this.activeRun
  }

  private async performRun(options: SyncRunOptions): Promise<SyncRunResult> {
    const maxBatches = options.maxBatches ?? 1_000
    if (!Number.isInteger(maxBatches) || maxBatches < 1) {
      throw new TypeError('maxBatches must be a positive integer')
    }
    this.onStateChange?.('syncing')

    let cursor: number
    let uploaded = 0
    let downloaded = 0
    let batches = 0
    let serverTime = 0

    try {
      cursor = await this.adapter.readCursor()
      for (;;) {
        if (batches >= maxBatches) break
        const snapshot = this.pending.snapshot(this.batchSize)
        const page = await this.records.sync<TValue>({
          cursor,
          items: snapshot.map((entry) => entry.item),
          limit: this.pullLimit,
          spaceId: this.spaceId,
          signal: options.signal,
        })
        batches += 1
        uploaded += page.saved.length
        this.pending.acknowledge(snapshot, page.saved)
        for (const saved of page.saved) {
          this.selfWritesBySequence.set(saved.server_seq, recordIdentity(saved))
        }
        const remoteChanges = page.changes.filter(
          (change) =>
            this.selfWritesBySequence.get(change.server_seq) !== recordIdentity(change)
        )
        downloaded += remoteChanges.length
        await this.adapter.applyChanges(remoteChanges)
        await this.adapter.acknowledgeWrites?.(
          page.saved,
          snapshot.map((entry) => entry.item)
        )
        await this.adapter.writeCursor(page.next_cursor)
        cursor = page.next_cursor
        for (const sequence of this.selfWritesBySequence.keys()) {
          if (sequence <= cursor) this.selfWritesBySequence.delete(sequence)
        }
        serverTime = page.server_time

        if (page.has_more) continue
        if (this.pending.size === 0) break
      }

      const result = {
        uploaded,
        downloaded,
        batches,
        cursor,
        serverTime,
        pending: this.pending.size,
      }
      this.onStateChange?.('idle')
      return result
    } catch (error: unknown) {
      this.onStateChange?.('error', error)
      throw error
    }
  }
}

export interface LatestRecordOptions<T> {
  readonly identity: (item: T) => string
  readonly updatedAt: (item: T) => number
  readonly acceptRemoteOnly?: (item: T) => boolean
}

export interface LatestRecordDiff<T> {
  readonly local: ReadonlyMap<string, T>
  readonly remote: ReadonlyMap<string, T>
  readonly toLocal: ReadonlyMap<string, T>
  readonly toRemote: ReadonlyMap<string, T>
  readonly merged: ReadonlyMap<string, T>
}

export function diffLatestRecords<T>(
  localItems: readonly T[],
  remoteItems: readonly T[],
  options: LatestRecordOptions<T>
): LatestRecordDiff<T> {
  const local = toMap(localItems, options.identity)
  const remote = toMap(remoteItems, options.identity)
  const toLocal = newerEntries(remote, local, options.updatedAt, options.acceptRemoteOnly)
  const toRemote = newerEntries(local, remote, options.updatedAt)
  const merged = new Map(local)
  for (const [key, item] of toLocal) merged.set(key, item)
  return { local, remote, toLocal, toRemote, merged }
}

function toMap<T>(items: readonly T[], identity: (item: T) => string): Map<string, T> {
  const result = new Map<string, T>()
  for (const item of items) result.set(identity(item), item)
  return result
}

function newerEntries<T>(
  source: ReadonlyMap<string, T>,
  destination: ReadonlyMap<string, T>,
  updatedAt: (item: T) => number,
  acceptSourceOnly: ((item: T) => boolean) | undefined = undefined
): Map<string, T> {
  const result = new Map<string, T>()
  for (const [key, sourceItem] of source) {
    const destinationItem = destination.get(key)
    if (destinationItem === undefined && acceptSourceOnly?.(sourceItem) === false) continue
    if (
      destinationItem === undefined ||
      updatedAt(sourceItem) > updatedAt(destinationItem)
    ) {
      result.set(key, sourceItem)
    }
  }
  return result
}
