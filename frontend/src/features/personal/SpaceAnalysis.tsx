import { useEffect, useMemo, useRef, useState } from 'react'
import { Call } from '@wailsio/runtime'
import { ChartNoAxesColumn, Folder, LoaderCircle } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { categories } from '@/lib/tasks'
import { formatBytes } from '@/lib/utils'
import { useTaskStore } from '@/stores/tasks'
import { summarizeUsage, type UsageReport } from './usage'
import './usage.css'

const tones = { video: 'var(--brand)', audio: '#bd7134', document: '#128b78', image: '#a864a1', archive: '#9c8625', other: '#728698' }

function Breakdown({ report }: { report: UsageReport }) {
  const { allocated, bytes, files, rows } = summarizeUsage(report.groups)
  return <div className="usage-result" role="status">
    <div className="usage-total"><strong>{formatBytes(allocated)}</strong>磁盘占用<span>{files} 个文件，逻辑大小 {formatBytes(bytes)}</span></div>
    {report.partial && <p className="text-danger">已达扫描上限，仅显示前 25 万项的统计。</p>}
    {report.skipped > 0 && <p>已跳过 {report.skipped} 项，包括链接、特殊文件或无法读取的项目。</p>}
    {report.links > 0 && <p>已合并 {report.links} 个重复硬链接。</p>}
    {files > 0 ? <>
      <div className="usage-chart" aria-hidden>{rows.map(row => <i key={row.category} style={{ width: `${row.percent}%`, background: tones[row.category] }} />)}</div>
      <div className="usage-key">
        {rows.map(row => <div key={row.category}>
          <i style={{ background: tones[row.category] }} />{categories[row.category]}<small>× {row.files}</small>
          <strong>{formatBytes(row.allocated)}</strong><small>{row.percent.toFixed(1)}%</small>
        </div>)}
      </div>
      <details>
        <summary>占用最大的文件</summary>
        {report.largest.map(file => <div key={file.name} className="usage-large">
          <span className="truncate" title={file.name}>{file.name}</span><small>文件大小 {formatBytes(file.bytes)}</small><strong>{formatBytes(file.allocated)}</strong>
        </div>)}
      </details>
    </> : <p>未发现可统计的普通文件。</p>}
  </div>
}

export function SpaceAnalysis() {
  const directory = useTaskStore(state => state.directory)
  const revision = useTaskStore(state => state.listRevision)
  const choices = useMemo(() => {
    const paths = new Map<string, string>([[directory, '']])
    for (const task of Object.values(useTaskStore.getState().tasks)) {
      if (!task.trashed && task.directory && !paths.has(task.directory)) paths.set(task.directory, task.id)
    }
    return [...paths].map(([label, value]) => ({ label, value }))
  }, [directory, revision])
  const [selected, setSelected] = useState('')
  const choice = choices.find(option => option.value === selected) ?? choices[0]!
  return <ScanDirectory key={`${choice.value}:${choice.label}`} value={choice.value} choices={choices} choose={setSelected} />
}

function ScanDirectory({ value, choices, choose }: { value: string; choices: { label: string; value: string }[]; choose: (id: string) => void }) {
  const pending = useRef<ReturnType<typeof Call.ByName> | null>(null)
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState(false)
  const [report, setReport] = useState<UsageReport>()
  function stop() {
    const request = pending.current
    pending.current = null
    void request?.cancel?.()
  }
  useEffect(() => stop, [])
  async function analyze() {
    if (pending.current) return
    setFailed(false)
    setBusy(true)
    setReport(undefined)
    const request = Call.ByName('main.TaskService.AnalyzeDownloadSpace', value)
    pending.current = request
    try {
      const result = await request as UsageReport
      if (!Array.isArray(result?.groups) || !Array.isArray(result.largest) || result.directory !== choices.find(item => item.value === value)?.label) throw new Error()
      if (pending.current === request) setReport(result)
    } catch {
      if (pending.current === request) setFailed(true)
    } finally {
      if (pending.current === request) { pending.current = null; setBusy(false) }
    }
  }
  return <section className="usage-analysis" aria-label="下载目录空间分析">
    <h3><ChartNoAxesColumn size={16} className="text-brand" />下载目录空间分析</h3>
    <p>只读统计目录及其子目录中的所有普通文件，包含临时文件和未登记的下载。</p>
    <div className="usage-controls field">
      <Select aria-label="选择下载目录" icon={<Folder size={14} />} disabled={busy} options={choices} value={value} onValueChange={choose} />
      {busy ? <Button size="sm" variant="outline" onClick={() => { stop(); setBusy(false) }}><LoaderCircle size={14} className="animate-spin" />取消分析</Button>
        : <Button size="sm" variant="outline" onClick={analyze}>{report ? '重新分析' : '分析空间'}</Button>}
    </div>
    {failed && <p role="alert" className="text-danger">无法分析此下载目录，请检查本地路径和读取权限。</p>}
    {report && <Breakdown report={report} />}
  </section>
}
