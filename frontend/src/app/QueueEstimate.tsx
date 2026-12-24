import { useEffect, useState } from 'react'
import { Timer } from 'lucide-react'
import { useTaskStore } from '@/stores/tasks'
import { t, useLocale } from '@/i18n'
import { formatBytes } from '@/lib/utils'
import { estimate } from './desktop'

export function QueueEstimate() {
  const locale = useLocale()
  const summary = useTaskStore(state => state.summary)
  const limit = useTaskStore(state => state.globalSpeedLimit)
  const sampling = summary.speed > 0
  const [samples, setSamples] = useState<number[]>([])
  useEffect(() => {
    setSamples([])
    if (!sampling) return
    const timer = window.setInterval(() => {
      const speed = useTaskStore.getState().summary.speed
      setSamples(previous => [...previous.slice(-29), speed])
    }, 1000)
    return () => clearInterval(timer)
  }, [sampling])
  if (!summary.pending) return null
  const seconds = estimate(summary.remaining, summary.unknown, sampling ? [...samples, summary.speed] : [], limit)
  const finish = seconds ? new Date(Date.now() + seconds * 1000) : null
  const text = finish ? new Intl.DateTimeFormat(locale, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
    ...(finish.toDateString() !== new Date().toDateString() && { month: 'numeric', day: 'numeric' }) }).format(finish) : '—'
  const reason = summary.unknown ? t('部分任务大小未知') : !seconds ? t('等待有效速度') : t('按近 30 秒速度估算，不含暂停、定时任务及校验耗时。')
  return <span className="queue-estimate" title={`${t('等待和下载中')} · ${summary.pending} · ${formatBytes(summary.remaining)}\n${reason}`}>
    <Timer size={13} /><span>预计完成</span>{text}
  </span>
}
