import { useEffect, useState } from 'react'
import { Activity, SlidersHorizontal } from 'lucide-react'
import { Select } from '@/components/ui/select'
import { desktop, type TransferStats } from '@/services/desktop'
import { useTaskStore } from '@/stores/tasks'
import { notify, useView } from '@/stores/view'
import { errorText, formatBytes } from '@/lib/utils'
import { formatSpeedLimit } from '@/lib/speed'
import { getLocale } from '@/i18n'
import type { Task } from '@/types/task'
import './transfer-panel.css'

// One active detail pane, one outstanding read, no polling in hidden windows.
function useTransfer(task: Task) {
  const [value, setValue] = useState<TransferStats>()
  const [unavailable, setUnavailable] = useState(false)
  const { id, status } = task
  useEffect(() => {
    let disposed = false, pending = false
    let timer: number | undefined
    const live = status === 'downloading' || status === 'connecting' || status === 'verifying'
    async function refresh() {
      window.clearTimeout(timer)
      if (document.hidden || pending || disposed) return
      pending = true
      try {
        const next = await desktop.TransferStats(id)
        if (!disposed) { setValue(next); setUnavailable(false) }
      } catch {
        if (!disposed) { setValue(undefined); setUnavailable(true) }
      } finally {
        pending = false
        if (live && !disposed && !document.hidden) timer = window.setTimeout(refresh, 650)
      }
    }
    void refresh()
    document.addEventListener('visibilitychange', refresh)
    return () => { disposed = true; window.clearTimeout(timer); document.removeEventListener('visibilitychange', refresh) }
  }, [id, status])
  return { value, unavailable }
}

export function ConnectionSetting({ task }: { task: Task }) {
  const [saving, setSaving] = useState(false)
  const busy = useView(state => state.batchBusy || state.busy[task.id])
  if (task.trashed || task.status === 'completed' || task.status === 'pausing') return null
  const current = task.maxConnections ?? 0
  const choices = [...new Set([1, 2, 4, 8, 16, 32, 64, current])].filter(Boolean).sort((a, b) => a - b)
  async function change(n: number) {
    if (saving || busy || n === current) return
    setSaving(true)
    try { await desktop.SetMaxConnections(task.id, n) }
    catch (error) { notify(errorText(error), true) }
    finally { setSaving(false) }
  }
  return <label className="connection-setting">
    <SlidersHorizontal size={15} />调整连接数
    <Select value={current} disabled={busy || saving} onValueChange={n => void change(n)} options={[
      { value: 0, label: '自动（推荐）' }, ...choices.map(n => ({ value: n, label: `最多 ${n} 个` })),
    ]} />
  </label>
}

const kinds: Record<string, string> = { a: '传输中', w: '已写入', p: '部分保存', s: '已保存', '.': '空缺' }
const modes: Record<string, string> = {
  checking: '正在检查文件与分段能力。', segmented: '服务器已返回有效的分段数据。',
  unsupported: '服务器声明不支持分段，正在使用单流。', ignored: '服务器忽略了范围请求，已回退单流。',
  unknown: '文件大小未知，无法安全拆分。', small: '剩余数据不足以再拆分。', single: '已手动设为单流。',
  recovering: '正在核对中断前的尾部数据。', strict: '严格模式下缺少可靠校验信息，保留单流。',
  'probe-range': '范围响应不符合预期，已回退单流。', 'probe-network': '分段探测未成功，保留原连接。',
  'probe-auth': '服务器拒绝了分段请求，保留原连接。', 'probe-backoff': '服务器要求延后请求，不再尝试增加连接。',
}
const decisions: Record<string, string> = {
  sampling: '正在采样下载速度。', trial: '正在试增连接，比较总速度。',
  'no-gain': '增加连接未明显提速，已退回。', slower: '实测速率下降，已减少连接。',
  limited: '速度接近限速，已收紧并发。', steady: '当前保持并发数不变。', manual: '按手动上限和剩余数据分配。',
}

function Coverage({ value, total }: { value: TransferStats; total: number }) {
  const [index, setIndex] = useState(0)
  const cells = value.cells ?? ''
  if (!cells || total <= 0) return <p className="insight-note">暂无可显示的实时区间。</p>
  const width = value.cellBytes
  const current = Math.min(index, cells.length - 1)
  const bounds = (i: number) => `${(i * width).toLocaleString(getLocale())} – ${(Math.min(total, (i + 1) * width) - 1).toLocaleString(getLocale())} B`
  return <figure className="piece-atlas">
    <figcaption><b>实时分段</b><span>已保存 {formatBytes(value.synced)}</span></figcaption>
    <div className="piece-grid" role="group" aria-label="文件区间" style={{ gridTemplateColumns: `repeat(${Math.min(cells.length, 16)}, 1fr)` }}>
      {Array.from(cells, (cell, i) => <button key={i} type="button" tabIndex={i === current ? 0 : -1} data-cell={cell}
        aria-label={`${bounds(i)} · ${kinds[cell]}`} aria-pressed={i === current}
        onMouseEnter={() => setIndex(i)} onFocus={() => setIndex(i)} onClick={() => setIndex(i)} onKeyDown={e => {
          const keys: Record<string, number> = { ArrowLeft: i - 1, ArrowRight: i + 1, ArrowUp: i - 16, ArrowDown: i + 16, Home: 0, End: cells.length - 1 }
          if (!Object.hasOwn(keys, e.key)) return
          e.preventDefault()
          const next = Math.max(0, Math.min(cells.length - 1, keys[e.key]!))
          ;(e.currentTarget.parentElement?.children[next] as HTMLButtonElement)?.focus()
        }} />)}
    </div>
    <div className="piece-cursor"><span>{bounds(current)}</span><b>{kinds[cells[current]!]}</b></div>
    <div className="piece-key">{Object.entries(kinds).map(([code, name]) => <span key={code}><i data-cell={code} />{name}</span>)}</div>
  </figure>
}

export function TransferPanel({ task, map = false }: { task: Task; map?: boolean }) {
  const { value, unavailable } = useTransfer(task)
  const global = useTaskStore(s => s.globalSpeedLimit)
  if (map) return unavailable ? <p role="status" className="insight-note">无法读取实时区间。</p>
    : value && task.status === 'downloading' ? <Coverage value={value} total={task.total} /> : null
  const live = task.status === 'downloading' || task.status === 'connecting'
  return <section className="transfer-check">
    <h3><Activity size={16} />下载诊断</h3>
    <dl>
      <div><dt>活跃请求</dt><dd>{task.connections ?? 0} 个</dd></div>
      {live && !!value?.target && <div><dt>目标并发 / 当前上限</dt><dd>{value.target} / {value.ceiling}</dd></div>}
      <div><dt>全局限速</dt><dd>{formatSpeedLimit(global)}</dd></div>
      {!!task.mirrors?.length && <div><dt>已验证可用镜像</dt><dd>{value?.mirrors ?? 0} / {task.mirrors.length}</dd></div>}
      {!!value?.replaced && <div><dt>失速替换</dt><dd>{value.replaced} 次</dd></div>}
    </dl>
    {task.status === 'retry_wait' ? <p>{task.retry?.reason || task.error || '正在等待重试。'}</p> : live && value?.mode ?
      <p>{modes[value.mode]} {decisions[value.decision]}</p> : null}
    {live && !!task.mirrors?.length && !value?.mirrors && <p>镜像并行需要整文件摘要、空闲连接和一致的抽样结果。</p>}
    {unavailable && <p role="status">无法读取传输状态。</p>}
    {value?.decision !== 'limited' && <p className="insight-note">仅凭当前速度无法判断瓶颈。</p>}
  </section>
}
