import { useEffect, useMemo, useState } from 'react'
import { CalendarDays, ChevronLeft, ChevronRight, HardDrive, Pencil } from 'lucide-react'
import { Call } from '@wailsio/runtime'
import { Button } from '@/components/ui/button'
import { errorText } from '@/lib/utils'
import { useLocale } from '@/i18n'
import { useTaskStore } from '@/stores/tasks'
import { setView } from '@/stores/view'
import type { Task } from '@/types/task'
import { localDayKey, scheduledForDay } from './model'
import './planning.css'

const localNoon = (key: string) => new Date(`${key}T12:00:00`)

export function Planning() {
  const locale = useLocale()
  const weekStart = locale === 'zh-CN' ? 1 : 0
  const weekdayFormatter = new Intl.DateTimeFormat(locale, { weekday: 'short', timeZone: 'UTC' })
  const weekdays = Array.from({ length: 7 }, (_, index) => weekdayFormatter.format(Date.UTC(2025, 0, 5 + (index + weekStart) % 7)))
  const ids = useTaskStore(state => state.ids)
  const taskMap = useTaskStore(state => state.tasks)
  const tasks = useMemo(
    () => ids.map(id => taskMap[id]!).filter(task => !task.trashed && task.status === 'scheduled' && !!task.startAt),
    [ids, taskMap],
  )
  const [month, setMonth] = useState(() => new Date(new Date().getFullYear(), new Date().getMonth(), 1))
  const [selected, setSelected] = useState(localDayKey(new Date()))
  const [space, setSpace] = useState<{ free: number; total: number } | null>(null)
  const [threshold, setThreshold] = useState('')
  const [savedThreshold, setSavedThreshold] = useState(0)
  const [saved, setSaved] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(true)
  const directory = useTaskStore(state => state.directory)
  const [probe, setProbe] = useState(0)

  const cells = useMemo(() => {
    const first = new Date(month.getFullYear(), month.getMonth(), 1)
    const offset = (first.getDay() - weekStart + 7) % 7
    return Array.from({ length: 42 }, (_, index) => {
      const date = new Date(first)
      date.setDate(index - offset + 1)
      return date
    })
  }, [month, weekStart])
  const plannedDays = new Set(tasks.map(task => localDayKey(new Date(task.startAt!))))
  const selectedTasks = scheduledForDay(tasks, selected)

  useEffect(() => {
    let active = true
    setBusy(true)
    setError('')
    setSpace(null)
    setSaved(false)
    void Promise.allSettled([
      Call.ByName('main.TaskService.GetSpaceWarning') as Promise<{ threshold: number }>,
      Call.ByName('main.TaskService.DiskSpace', directory) as Promise<{ free: number; total: number }>,
    ]).then(([warning, usage]) => {
      if (!active) return
      if (warning.status === 'fulfilled' && warning.value) {
        setSavedThreshold(warning.value.threshold)
        setThreshold(String(warning.value.threshold / 1024 ** 3))
      } else if (warning.status === 'rejected') setError(errorText(warning.reason))
      if (usage.status === 'fulfilled') setSpace(usage.value)
      else setError(errorText(usage.reason))
      setBusy(false)
    })
    return () => { active = false }
  }, [directory, probe])

  async function saveThreshold() {
    if (busy) return
    setError('')
    setSaved(false)
    const bytes = Number(threshold) * 1024 ** 3
    if (!threshold.trim() || !Number.isSafeInteger(bytes) || bytes < 0) {
      setError('请输入有效的非负字节数。')
      return
    }
    setBusy(true)
    try {
      await Call.ByName('main.TaskService.SaveSpaceWarning', bytes)
      setSavedThreshold(bytes)
      setSaved(true)
    } catch (cause) { setError(errorText(cause)) }
    finally { setBusy(false) }
  }

  function editSchedule(task: Task) {
    setView({ page: 'tasks', modal: { kind: 'Schedule', id: task.id } })
  }

  function shiftMonth(delta: number) {
    setMonth(current => new Date(current.getFullYear(), current.getMonth() + delta, 1))
  }

  const formatGiB = (bytes: number) => new Intl.NumberFormat(locale, { maximumFractionDigits: 1 })
    .format(bytes / 1024 ** 3)

  return <main className="planning">
    <header>
      <div>
        <span className="planning-kicker">LOCAL QUEUE / STORAGE</span>
        <h2>下载计划</h2>
      </div>
      <CalendarDays size={22} />
    </header>

    <section className="planning-space">
      <div className="planning-space-icon"><HardDrive size={19} /></div>
      <div className="planning-space-main">
        <b>磁盘空间预警</b>
        <span>{space ? `剩余 ${formatGiB(space.free)} GiB / ${formatGiB(space.total)} GiB` : '检查下载目录所在磁盘的可用空间'}</span>
      </div>
      <Button size="sm" variant="outline" disabled={busy} onClick={() => setProbe(value => value + 1)}>检查空间</Button>
      <div className="planning-threshold">
        <label htmlFor="space-threshold">低于此值时预警（GiB，0 关闭）</label>
        <input
          id="space-threshold"
          type="number"
          min="0"
          max={Math.floor(Number.MAX_SAFE_INTEGER / 1024 ** 3)}
          step="any"
          disabled={busy}
          value={threshold}
          placeholder="例如 5"
          onChange={event => { setSaved(false); setThreshold(event.target.value) }}
        />
        <Button size="sm" disabled={busy} onClick={() => void saveThreshold()}>保存阈值</Button>
      </div>
      {space && savedThreshold > space.free && <p className="planning-warning" role="status">剩余空间已低于预警阈值。</p>}
      {saved && <p className="planning-saved" role="status">设置已保存。</p>}
      {error && <p className="planning-error" role="alert">{error}</p>}
    </section>

    <section className="planning-calendar" aria-label="计划日历">
      <div className="planning-month">
        <Button variant="ghost" size="sm" aria-label="上个月" onClick={() => shiftMonth(-1)}>
          <ChevronLeft size={17} />
        </Button>
        <strong>{new Intl.DateTimeFormat(locale, { year: 'numeric', month: 'long' }).format(month)}</strong>
        <Button variant="ghost" size="sm" aria-label="下个月" onClick={() => shiftMonth(1)}>
          <ChevronRight size={17} />
        </Button>
      </div>
      <div className="planning-grid" role="grid" aria-label="计划日历">
        {weekdays.map((weekday, index) =>
          <span key={index} className="planning-weekday">{weekday}</span>)}
        {cells.map(date => {
          const key = localDayKey(date)
          const hasTasks = plannedDays.has(key)
          return <button
            key={key}
            type="button"
            role="gridcell"
            aria-label={key}
            aria-selected={selected === key}
            data-outside={date.getMonth() !== month.getMonth()}
            data-planned={hasTasks}
            onClick={() => {
              setSelected(key)
              if (date.getMonth() !== month.getMonth()) setMonth(new Date(date.getFullYear(), date.getMonth(), 1))
            }}
          >
            {date.getDate()}
            {hasTasks && <i />}
          </button>
        })}
      </div>
    </section>

    <section className="planning-agenda">
      <h3>
        {localNoon(selected).toLocaleDateString(locale, { weekday: 'long', year: 'numeric', month: 'long', day: 'numeric' })}
        <span>{selectedTasks.length} 个计划任务</span>
      </h3>
      {selectedTasks.length ? selectedTasks.map(task => <article key={task.id}>
        <time>{new Date(task.startAt!).toLocaleTimeString(locale, { hour: '2-digit', minute: '2-digit' })}</time>
        <div>
          <b>{task.name || task.url}</b>
          <small>{task.directory}</small>
        </div>
        <Button size="sm" variant="ghost" aria-label={`修改计划：${task.name}`} onClick={() => editSchedule(task)}>
          <Pencil size={15} />
        </Button>
      </article>) : <p className="planning-empty">这一天没有计划任务。</p>}
    </section>
  </main>
}
