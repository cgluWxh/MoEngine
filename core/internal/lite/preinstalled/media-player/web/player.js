import { createClient } from '/_moe/client.mjs'

const moe = createClient()
const file = moe.document
const error = document.getElementById('error')

if (file) open()
else error.textContent = '请从资源库选择音频或视频打开。'

function open() {
  const video = /\.(mp4|m4v|webm|mov|ogv)$/i.test(file.name)
  const player = document.createElement(video ? 'video' : 'audio')
  player.controls = true
  player.playsInline = true
  player.preload = 'metadata'

  let shared, wanted
  let expected // A seek requested by the workbench is not a user action.
  function share() {
    if (shared) return
    shared = moe.sharedState(
      {
        get currentTime() {
          return player.currentTime
        },
        set currentTime(value) {
          wanted = value
        },
        get duration() {
          return Number.isFinite(player.duration) ? player.duration : null
        },
        get paused() {
          return player.paused
        },
      },
      seek,
      {
        writable: ['currentTime'],
        description:
          'Media player: set currentTime in seconds to seek without starting playback. duration and paused are read-only. The snapshot contains no audio, video frames or transcript.',
      },
    )
  }
  // Async, so a rejected request is reported to the assistant, not to the user.
  async function seek() {
    const time = wanted
    if (player.error || !player.readyState) throw new Error('Media unavailable.')
    if (!Number.isFinite(time) || time < 0 || time > player.duration)
      throw new Error('Expected currentTime in seconds within the media duration.')
    expected = time === player.currentTime ? undefined : time
    player.currentTime = time
  }
  // Tell the workbench there is something new to share, not every tick.
  function acted(type) {
    if (shared) shared.lastUserAction = { type, currentTime: player.currentTime }
  }
  player.onloadedmetadata = share
  player.onseeked = () => {
    const target = expected
    expected = undefined
    if (target === undefined || Math.abs(player.currentTime - target) > 0.25) acted('seek')
  }
  player.onpause = () => acted('pause')
  player.onerror = () => {
    error.textContent = '无法解码或读取媒体。可从右上角菜单下载原件。'
  }
  player.src = file.url
  document.body.prepend(player)
}
