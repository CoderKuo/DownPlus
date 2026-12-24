import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Call } from '@wailsio/runtime'
import { CircleAlert, Film, LoaderCircle, Play, X } from 'lucide-react'
import { IconButton } from '@/components/ui/button'
import { protocolOf } from '@/lib/tasks'
import type { Task } from '@/types/task'
import './preview.css'

const localPreview = /^\/__downplus_preview\/[0-9a-f]{64}$/
type Notice = 'opening' | 'buffering' | 'unavailable' | 'expired' | 'error' | ''

function revoke(path: string) {
  void Call.ByName('main.TaskService.CloseVideoPreview', path).catch(() => {})
}

export function VideoPreview({ task }: { task: Task }) {
  if (task.trashed || task.issue || task.total <= 0 || protocolOf(task) !== 'http' ||
    (task.status !== 'downloading' && task.status !== 'completed') ||
    (task.status === 'completed' && task.downloaded !== task.total) || !/\.(mp4|m4v|webm|ogv)$/i.test(task.name)) return null

  // Keep playback across progress events and publication of the same file,
  // but never let another task or file inherit a player or pending open.
  return <Player key={JSON.stringify([task.id, task.directory, task.name, task.url, task.total])} task={task} />
}

function Player({ task }: { task: Task }) {
  const [source, setSource] = useState('')
  const [notice, setNotice] = useState<Notice>('')
  const current = useRef<{ path: string } | null>(null)
  const video = useRef<HTMLVideoElement>(null)
  const downloading = task.status === 'downloading'
  const pending = notice === 'opening'

  const release = useCallback(() => {
    const lease = current.current
    current.current = null
    if (lease?.path) revoke(lease.path)
  }, [])

  const close = useCallback((message: Notice = '') => {
    release()
    setSource('')
    setNotice(message)
  }, [release])

  useLayoutEffect(() => {
    const hide = () => close()
    window.addEventListener('pagehide', hide)
    return () => {
      window.removeEventListener('pagehide', hide)
      release()
    }
  }, [close, release])

  useLayoutEffect(() => {
    const player = video.current
    if (!player) return
    return () => {
      // Removing a playing element alone can leave audio or a pending GET alive.
      player.pause()
      player.removeAttribute('src')
      player.load()
    }
  }, [source])

  useEffect(() => {
    if (!source) return
    const renew = async () => {
      const valid = await Call.ByName('main.TaskService.RenewVideoPreview', source).catch(() => false)
      if (current.current?.path === source && valid !== true) close('expired')
    }
    const timer = window.setInterval(() => void renew(), 35_000)
    return () => window.clearInterval(timer)
  }, [source, close])

  async function open() {
    if (current.current) return
    const request = { path: '' }
    current.current = request
    setNotice('opening')
    const path: unknown = await Call.ByName('main.TaskService.OpenVideoPreview', task.id).catch(() => null)
    if (typeof path !== 'string' || !localPreview.test(path)) {
      if (current.current === request) close('unavailable')
      return
    }
    if (current.current !== request) {
      revoke(path)
      return
    }
    request.path = path
    setSource(path)
    setNotice('buffering')
  }

  return <section className="video-preview" aria-label="视频预览">
    {source || pending ? <>
      <div className="video-preview-heading">
        <Film size={15} aria-hidden="true" />
        <strong>{downloading ? '边下边播' : '预览视频'}</strong>
        <IconButton label="关闭预览" size="xs" className="ml-auto" onClick={() => close()}><X size={15} /></IconButton>
      </div>
      {source && <video ref={video} src={source} aria-label="视频预览" controls playsInline autoPlay
        controlsList="nodownload noremoteplayback" disableRemotePlayback disablePictureInPicture
        onContextMenu={event => event.preventDefault()}
        onWaiting={() => setNotice('buffering')} onSeeking={() => setNotice('buffering')}
        onCanPlay={() => setNotice('')} onPlaying={() => setNotice('')}
        onError={() => { if (current.current?.path === source) close('error') }} />}
      <p className="video-preview-note" role="status">
        {notice && <LoaderCircle aria-hidden="true" size={14} className="motion-safe:animate-spin" />}
        {pending ? '正在准备视频…' : notice === 'buffering' ? '正在缓冲视频…' : downloading ? '拖动进度条可优先下载对应片段。' : '播放已完成的本地视频。'}
      </p>
    </> : <>
      <button type="button" className="video-preview-launch" onClick={() => void open()}>
        <span aria-hidden="true"><Play size={14} fill="currentColor" /></span>
        {notice ? '重试预览' : downloading ? '边下边播' : '预览视频'}
        <small aria-hidden="true">{task.name.split('.').at(-1)?.toUpperCase()}</small>
      </button>
      {notice && <p className="video-preview-note" role="alert">
        <CircleAlert aria-hidden="true" size={14} />
        {notice === 'expired' ? '预览已过期，请重新打开。' : notice === 'unavailable' ? '视频开头尚未就绪，或文件已更改。请稍后重试。'
          : '所需片段尚未就绪或编码不受支持，请稍后重试。'}
      </p>}
    </>}
  </section>
}
