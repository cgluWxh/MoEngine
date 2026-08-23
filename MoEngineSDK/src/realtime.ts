import { io, type Socket } from 'socket.io-client'

import type { AccessTokenSource, JsonValue } from './types'

export interface RealtimeRoomOptions {
  readonly autoConnect?: boolean
  readonly reconnection?: boolean
}

export interface RealtimeDisconnectNotice {
  readonly reason: string
  readonly reconnect: boolean
}

type RealtimeHandler<T> = (payload: T) => void

export class RealtimeRoom {
  readonly id: string
  private readonly socket: Socket
  private readonly reconnectOnReload: boolean
  private left = false
  private reloadReconnectRequested = false

  constructor(
    baseUrl: string,
    appId: string,
    roomId: string,
    accessToken: () => AccessTokenSource,
    options: RealtimeRoomOptions = {}
  ) {
    validateRoomId(roomId)
    this.id = roomId
    this.reconnectOnReload = options.reconnection ?? true
    this.socket = io(`${baseUrl}/realtime`, {
      autoConnect: options.autoConnect ?? true,
      reconnection: options.reconnection ?? true,
      auth: async (done) => {
        const source = accessToken()
        const token = typeof source === 'function' ? await source() : source
        done({ appId, roomId, protocolVersion: 1, accessToken: token ?? undefined })
      },
    })
    this.socket.on('mo:disconnect', (notice: RealtimeDisconnectNotice) => {
      this.reloadReconnectRequested =
        !this.left && this.reconnectOnReload && notice.reason === 'app_reload' && notice.reconnect
    })
    this.socket.on('disconnect', () => {
      if (!this.reloadReconnectRequested) return
      this.reloadReconnectRequested = false
      setTimeout(() => {
        if (!this.left && !this.socket.connected) this.socket.connect()
      }, 100)
    })
  }

  get connected(): boolean {
    return this.socket.connected
  }

  connect(): void {
    if (this.left) throw new Error('Cannot reconnect a room after leave()')
    this.socket.connect()
  }

  emit<T extends JsonValue>(event: string, payload: T): void {
    validateEvent(event)
    this.socket.emit(event, payload)
  }

  on<T = JsonValue>(event: string, handler: RealtimeHandler<T>): () => void {
    if (!event.startsWith('mo:')) validateEvent(event)
    this.socket.on(event, handler as (...args: unknown[]) => void)
    return () => this.socket.off(event, handler as (...args: unknown[]) => void)
  }

  leave(): void {
    this.left = true
    this.reloadReconnectRequested = false
    this.socket.disconnect()
  }
}

export class RealtimeApi {
  private accessToken: AccessTokenSource

  constructor(
    private readonly baseUrl: string,
    private readonly appId: string,
    accessToken: AccessTokenSource = null
  ) {
    this.accessToken = accessToken
  }

  setAccessToken(accessToken: AccessTokenSource): void {
    this.accessToken = accessToken
  }

  join(roomId: string, options: RealtimeRoomOptions = {}): RealtimeRoom {
    return new RealtimeRoom(
      this.baseUrl,
      this.appId,
      roomId,
      () => this.accessToken,
      options
    )
  }
}

function validateRoomId(roomId: string): void {
  if (!/^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/.test(roomId)) {
    throw new TypeError('roomId must be 1-128 safe characters')
  }
}

function validateEvent(event: string): void {
  if (event.startsWith('mo:') || !/^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/.test(event)) {
    throw new TypeError('event must be 1-128 safe characters and not use the mo: prefix')
  }
}
