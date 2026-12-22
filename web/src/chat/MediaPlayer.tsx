import { useEffect, useRef, useState } from 'react'
import { downloadURL, type Presentation } from './client'
import { registerReader } from './shared'
import './viewers.css'

export default function MediaPlayer({ panel }: { panel: Presentation; active: boolean }) {
  const [launch] = useState(panel)
  const ref = useRef<HTMLVideoElement & HTMLAudioElement>(null)
  const [failed, fail] = useState(false)
  useEffect(() => {
    const el = ref.current!
    let requested: number | undefined
    function register() {
      if (reader || el.error || !el.readyState) return
      reader = registerReader(
        launch,
        () => ({
          currentTime: el.currentTime,
          duration: Number.isFinite(el.duration) ? el.duration : null,
          paused: el.paused,
        }),
        (value) => {
          const t = (value as { currentTime?: unknown })?.currentTime
          if (
            typeof t !== 'number' ||
            Object.keys(value as object).length !== 1 ||
            !Number.isFinite(t) ||
            t < 0 ||
            t > el.duration
          )
            throw Error('Expected currentTime in seconds within the media duration.')
          if (el.error || !el.readyState) throw Error('Media unavailable.')
          requested = t === el.currentTime ? undefined : t
          el.currentTime = t
        },
        'Media player: set currentTime in seconds to seek without starting playback. duration and paused are read-only. The snapshot contains no audio, video frames or transcript.',
      )
    }
    let reader: ReturnType<typeof registerReader> | undefined
    function seeked() {
      const target = requested
      requested = undefined
      if (target === undefined || Math.abs(el.currentTime - target) > 0.25) reader?.changed()
    }
    function pause() {
      reader?.changed()
    }
    function error() {
      fail(true)
      reader?.close()
      reader = undefined
    }
    el.addEventListener('loadedmetadata', register)
    el.addEventListener('seeked', seeked)
    el.addEventListener('pause', pause)
    el.addEventListener('error', error)
    if (el.error) error()
    else register()
    return () => {
      reader?.close()
      el.removeEventListener('loadedmetadata', register)
      el.removeEventListener('seeked', seeked)
      el.removeEventListener('pause', pause)
      el.removeEventListener('error', error)
    }
  }, [launch])
  const Tag = /\.(mp4|m4v|webm|mov|ogv)$/i.test(launch.name) ? 'video' : 'audio'
  return (
    <div className="node-player">
      <Tag
        ref={ref}
        controls
        playsInline
        preload="metadata"
        src={'/api/lite/document/' + launch.resource}
      />
      {failed && (
        <p role="alert">
          无法解码或读取媒体。
          <a download href={downloadURL(launch.id)}>
            下载原件
          </a>
        </p>
      )}
    </div>
  )
}
