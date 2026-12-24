import { useEffect, useLayoutEffect, useRef, useState, type Ref } from 'react'
import { ArrowUp, CircleCheck, Copy, FileBox, FilePlus2, FolderOpen, LoaderCircle, Square, UsersRound } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Failure, Loading, useResource } from '@/features/centers/shared'
import { playMotion } from '@/lib/motion'
import { formatBytes } from '@/lib/utils'
import { notify } from '@/stores/view'
import { active, bridge, type MakerStatus } from './bridge'
import { MakerForm } from './MakerForm'
import './torrent-maker.css'

function MakerFailure({ issue }: { issue: MakerStatus['issue'] }) {
  return <Failure message={
    issue === 'source' ? '无法读取源文件，请检查权限并移除链接。' :
    issue === 'changed' ? '制作期间源文件发生了变化，请等文件写入完成后重新选择。' :
    issue === 'empty' ? '所选内容为空，请选择有数据的文件或文件夹。' :
    issue === 'limit' ? '文件数量或大小超出限制，请缩小选择范围。' :
    issue === 'output' ? '种子保存失败，请检查写入权限并使用未占用的文件名。' :
    '制作失败，请检查源文件和保存位置。'
  } />
}

function Progress({ job }: { job: MakerStatus }) {
  const { size, done, pieceLength, pieces } = job
  const percent = size > 0 ? Math.max(0, Math.min(100, done / size * 100)) : 0
  // Keep boundaries aligned with full pieces, including a shorter final piece.
  const step = pieces > 1 && pieces <= 64 && size > 0 ? pieceLength / size * 100 : 0
  return <>
    {job.phase === 'hashing' && size > 0 && <div className="maker-progress">
      <div><span>已哈希 {formatBytes(done)} / {formatBytes(size)}</span><b>{Math.floor(percent * 10) / 10}%</b></div>
      <div className="maker-meter" role="progressbar" aria-label="哈希进度" aria-valuenow={percent}
        style={step ? { maskSize: `${step}% 100%` } : undefined} data-divided={!!step}>
        <span style={{ width: `${percent}%` }} />
      </div>
    </div>}
    <p>离开工具箱后仍会继续制作。</p>
  </>
}

function Result({ job, ref }: { job: MakerStatus; ref: Ref<HTMLDivElement> }) {
  async function copy() {
    try {
      await navigator.clipboard.writeText(job.magnet)
      notify('已复制磁力链接。')
    } catch { notify('无法写入剪贴板，请手动复制磁力链接。', true) }
  }
  return <>
    <div ref={ref} className="maker-result">
      <span>Info Hash</span><code>{job.hash}</code>
      <label htmlFor="maker-magnet">磁力链接</label>
      <div className="flex items-center gap-2 min-w-0">
        <div className="field flex-1">
          <input id="maker-magnet" value={job.magnet} readOnly onFocus={e => e.currentTarget.select()} />
        </div>
        <Button size="sm" onClick={copy} disabled={!job.magnet}><Copy size={15} />复制磁力链接</Button>
      </div>
    </div>
    {job.issue === 'seed' && <p role="alert" className="maker-caution">种子已保存，但做种失败。</p>}
    {job.phase === 'seeding' && <div className="maker-sharing">
      <span><ArrowUp size={15} />累计上传{' '}<b>{formatBytes(job.uploaded)}</b></span>
      <span><UsersRound size={15} />连接数{' '}<b>{job.peers}</b></span>
      <p>离开工具箱后仍会做种，退出应用时停止。</p>
    </div>}
  </>
}

function Session({ initial }: { initial: MakerStatus }) {
  const [job, setJob] = useState<MakerStatus | null>(initial)
  const [stopping, setStopping] = useState(false)
  const [problem, setProblem] = useState<'stop' | 'poll'>()

  useEffect(() => {
    if (!job || !active(job) || stopping) return
    // Schedule after each reply. Leaving the tool or stopping the job invalidates
    // an in-flight read without interrupting work on the desktop.
    let disposed = false
    let timer = window.setTimeout(poll, 800)
    async function poll() {
      try {
        const next = await bridge.status()
        if (disposed) return
        setJob(next)
        setProblem(previous => previous === 'stop' && active(next) ? previous : undefined)
      } catch {
        if (disposed) return
        setProblem('poll')
        timer = window.setTimeout(poll, 1600)
      }
    }
    return () => { disposed = true; window.clearTimeout(timer) }
  }, [job, stopping])

  async function stop(id: string) {
    setProblem(undefined)
    setStopping(true)
    try { setJob(await bridge.stop(id)) }
    catch { setProblem('stop') }
    finally { setStopping(false) }
  }

  // Restoring an already saved session, polling peers and stopping a seed
  // all keep the same result. Only celebrate a newly available output.
  const saved = job?.phase === 'seeding' || job?.phase === 'done'
  const savedId = saved ? job.id : null
  const previous = useRef(savedId)
  const icon = useRef<SVGSVGElement>(null)
  const result = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const changed = savedId !== previous.current
    previous.current = savedId
    if (!changed || savedId === null) return
    playMotion(icon.current, [{ transform: 'scale(.8)', opacity: .4 }, { transform: 'scale(1.06)', offset: .68 }, { transform: 'none', opacity: 1 }], 220)
    playMotion(result.current, [{ transform: 'translateY(4px)', opacity: 0 }, { transform: 'none', opacity: 1 }])
  }, [savedId])
  if (!job || job.phase === 'idle') return <MakerForm started={setJob} />
  const { phase, name, directory, output } = job
  const Icon = saved ? CircleCheck : directory ? FolderOpen : FileBox
  return <>
    <header className="maker-source" data-saved={saved}>
      <Icon ref={icon} size={32} aria-hidden />
      <div>
        <h2 title={saved ? output : name}>{saved ? output : name}</h2>
        <p role="status">
          {active(job) && phase !== 'seeding' && <LoaderCircle className="animate-spin" size={14} />}
          {phase === 'scanning' && '正在扫描文件…'}
          {phase === 'hashing' && '正在计算哈希…'}
          {phase === 'seeding' && '正在做种'}
          {phase === 'done' && '制作完成'}
          {phase === 'cancelled' && '已取消制作'}
          {phase === 'failed' && '制作失败'}
        </p>
      </div>
      {active(job) ? <Button size="sm" variant="outline" disabled={stopping} onClick={() => stop(job.id)}>
        <Square size={13} />{phase === 'seeding' ? '停止做种' : '取消制作'}
      </Button> : <Button size="sm" variant="outline" onClick={() => setJob(null)}><FilePlus2 size={15} />重新制作</Button>}
    </header>
    {problem === 'poll' && <Failure message="无法更新制作状态，正在重试…" />}
    {problem === 'stop' && <Failure message="未能确认已停止，请重试。" />}
    {phase === 'failed' && <MakerFailure issue={job.issue} />}
    {(saved || active(job)) && <dl className="maker-stats">
      <div><dt>文件数</dt><dd>{job.files}</dd></div>
      <div><dt>总大小</dt><dd>{formatBytes(job.size)}</dd></div>
      <div><dt>分片大小</dt><dd>{job.pieceLength ? formatBytes(job.pieceLength) : '—'}</dd></div>
      <div><dt>分片数</dt><dd>{job.pieces || '—'}</dd></div>
    </dl>}
    {saved ? <Result ref={result} job={job} /> : active(job) && <Progress job={job} />}
  </>
}

export function TorrentMaker() {
  const { data, error, refresh } = useResource(bridge.status)
  return <div className="torrent-maker">
    {error ? <Failure message="无法读取制作状态，请重试。" retry={refresh} /> :
      data ? <Session initial={data} /> : <Loading />}
  </div>
}
