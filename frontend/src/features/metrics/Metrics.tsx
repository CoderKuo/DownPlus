import { useCallback, useEffect, useState } from 'react'
import { Call } from '@wailsio/runtime'
import { CalendarDays, ChevronRight, CircleAlert, Clock3, RefreshCw } from 'lucide-react'
import { IconButton } from '@/components/ui/button'
import { Failure, Loading, useResource } from '@/features/centers/shared'
import { formatBytes } from '@/lib/utils'
import './metrics.css'

interface Summary {
  bytes: number
  average: number | null
  peak: number | null
  successRate: number | null
  successes: number
  failures: number
}

export interface MetricsReport {
  started: string
  updated: string
  from: string
  to: string
  days: (Summary & { date: string })[]
  total: Summary
  saveFailed: boolean
}

function speed(value: number | null) {
  return value === null ? '—' : `${formatBytes(value)}/s`
}

function percent(value: number | null) {
  if (value === null) return '—'
  if (value > 0 && value < .001) return '<0.1%'
  if (value < 1 && value > .999) return '>99.9%'
  return `${Number((value * 100).toFixed(1))}%`
}

function Totals({ total, days }: MetricsReport) {
  return <dl className="metrics-summary" aria-label="区间汇总">
    <div><dt>下载流量</dt><dd>{days.length ? formatBytes(total.bytes) : '—'}</dd></div>
    <div><dt>平均速度</dt><dd>{speed(total.average)}</dd></div>
    <div><dt>峰值速度</dt><dd>{speed(total.peak)}</dd></div>
    <div><dt>成功率</dt><dd>{percent(total.successRate)}</dd></div>
  </dl>
}

function Ledger({ days, total }: MetricsReport) {
  const largest = Math.max(...days.map(day => day.bytes))
  return <>
    <div className="metrics-caption">
      <h2 id="metrics-ledger">每日流量</h2>
      <span>{`完成 ${total.successes} 次 · 失败 ${total.failures} 次`}</span>
    </div>
    <div className="metrics-table">
      <table aria-labelledby="metrics-ledger">
        <thead><tr>
          <th scope="col">本地日期</th><th scope="col">下载流量</th>
          <th scope="col">平均速度</th><th scope="col">峰值速度</th>
          <th scope="col">完成 / 失败</th><th scope="col">成功率</th>
        </tr></thead>
        <tbody>{days.map(day => <tr key={day.date}>
          <th scope="row"><time dateTime={day.date}>{day.date}</time></th>
          <td>
            <div className="metrics-volume">
              <span className="metrics-track" aria-hidden="true">
                <span style={{ width: `${largest ? 100 * day.bytes / largest : 0}%` }} />
              </span>
              <span title={`${day.bytes} B`}>{formatBytes(day.bytes)}</span>
            </div>
          </td>
          <td>{speed(day.average)}</td><td>{speed(day.peak)}</td>
          <td>{day.successes} / {day.failures}</td><td>{percent(day.successRate)}</td>
        </tr>)}</tbody>
      </table>
    </div>
  </>
}

function Notes({ started }: { started: string }) {
  return <footer className="metrics-notes">
    <p><Clock3 size={14} aria-hidden />{`本机自 ${started} 起记录，按本地日期汇总。仅显示有记录的日期。`}</p>
    <details>
      <summary><ChevronRight size={14} aria-hidden />统计口径</summary>
      <ul>
        <li>流量按收到进度的日期累计，只计每个任务超过此前最高进度的字节。启动时的存量、导入的暂停进度和回退后重复的部分不计入。这不是网卡流量。</li>
        <li>收到正下载速度时，汇总当天最近 1 秒内仍在下载的任务速度，取所有此类样本的算术平均和最大值。暂停或零速不采样。</li>
        <li>成功率 = 完成次数 ÷（完成次数 + 失败次数）。首次完成或进入做种计一次完成；失败后重新开始再失败另计。取消、待处理和等待重试不计。</li>
        <li>横条以所选时段内的最大单日流量为基准。没有速度样本或结果时显示 —。未运行期间不补记。</li>
      </ul>
    </details>
  </footer>
}

export function Metrics() {
  const [range, setRange] = useState(7)
  const load = useCallback(async () => {
    const report: MetricsReport = await Call.ByName('main.TaskService.DownloadMetrics', range)
    if (!report || !Array.isArray(report.days) || !report.total) throw new Error('下载统计不可用')
    return { range, report }
  }, [range])
  const { data, loading, error, refresh } = useResource(load)
  // Do not show a previous window's totals while the new request is pending.
  const report = data?.range === range ? data.report : undefined
  useEffect(() => {
    if (loading || error) return
    const timer = window.setInterval(() => {
      if (!document.hidden) void refresh()
    }, 5000)
    return () => window.clearInterval(timer)
  }, [loading, error, refresh])

  return <div className="metrics-desk">
    <header>
      <div role="group" aria-label="统计范围" className="metrics-ranges">
        {[7, 30, 90].map(days => <button type="button" key={days} aria-pressed={days === range}
          onClick={() => setRange(days)}>{`近 ${days} 天`}</button>)}
      </div>
      {report && <span className="metrics-period">
        <CalendarDays size={14} aria-hidden />{report.from} – {report.to}
      </span>}
      <IconButton label="刷新统计" disabled={loading} onClick={refresh}>
        <RefreshCw size={15} className={loading && !report ? 'animate-spin' : ''} />
      </IconButton>
    </header>
    {error && <Failure message="无法读取下载统计，请重试。" retry={refresh} />}
    {!report && !error && <Loading />}
    {report && <>
      {report.saveFailed && <p role="alert" className="metrics-warning">
        <CircleAlert size={16} aria-hidden />统计未能写入磁盘，正在重试。退出可能丢失最近的记录。
      </p>}
      <Totals {...report} />
      <Notes started={report.started} />
      {report.days.length ? <Ledger {...report} /> : <div className="metrics-empty">
        <CalendarDays size={32} strokeWidth={1.4} aria-hidden />
        <h2>这段时间没有下载记录</h2>
        <p>已有进度不会计入新流量。开始或继续下载后，统计将自动更新。</p>
      </div>}
      <p className="metrics-asof">{`更新于 ${report.updated}`}</p>
    </>}
  </div>
}
