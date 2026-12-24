import { useState } from 'react'
import { Call } from '@wailsio/runtime'
import { ArrowRightLeft, LoaderCircle } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { formatBytes, errorText } from '@/lib/utils'
import { useTaskStore } from '@/stores/tasks'
import type { Task } from '@/types/task'

interface Check { revision: number; results: { status: string; size?: number }[] }
const call = <T,>(method: string, ...args: unknown[]) => Call.ByName(`main.TaskService.${method}`, ...args) as Promise<T>

export function MirrorSuggestions({ task, useAddress }: { task: Task; useAddress: (url: string) => void }) {
  const [check, setCheck] = useState<Check>()
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState('')
  const [adopting, setAdopting] = useState('')
  async function inspect() {
    setBusy(true); setFailure(''); setCheck(undefined)
    try { setCheck(await call<Check>('CheckTaskMirrors', task.id)) }
    catch (error) { setFailure(errorText(error)) }
    finally { setBusy(false) }
  }
  async function adopt(url: string) {
    setAdopting(url); setFailure('')
    try {
      const current = useTaskStore.getState().tasks[task.id]
      if (!current || current.revision !== check?.revision) throw new Error('任务已改变，请重新检查镜像。')
      await call('ValidateTaskMirror', task.id, url, check.revision)
      const latest = useTaskStore.getState().tasks[task.id]
      if (!latest || latest.revision !== check.revision) throw new Error('任务已改变，请重新检查镜像。')
      useAddress(url)
    } catch (error) { setFailure(errorText(error)) }
    finally { setAdopting('') }
  }
  const suggestions = check?.results.flatMap((result, index) => {
    const url = task.mirrors?.[index]
    return url && result.status === 'available' && result.size !== undefined && task.total >= 0 &&
      result.size === task.total && url !== task.url ? [{ ...result, url }] : []
  }) ?? []
  if (!task.mirrors?.length || task.total < 0) return null
  return <details className="mt-4 border-t border-border pt-3 text-xs text-secondary">
    <summary className="cursor-pointer font-medium text-brand">替代源建议</summary>
    <p className="my-2 leading-5">只检查此任务已配置的镜像。仅列出响应长度与任务文件完全相同的地址；长度相同仍不代表内容一致。</p>
    <Button size="sm" variant="outline" disabled={busy || !!adopting} onClick={() => void inspect()}>
      {busy ? <LoaderCircle size={14} className="animate-spin" /> : <ArrowRightLeft size={14} />}{busy ? '检查中…' : '检查已配置镜像'}
    </Button>
    {check && <div className="mt-2 space-y-2" role="status">
      {suggestions.length ? suggestions.map(result => <div key={result.url} className="flex items-center gap-2">
        <span className="min-w-0 flex-1 truncate" title={result.url}>{result.url}<span className="ml-2 text-muted">{formatBytes(result.size!)}</span></span>
        <Button size="sm" variant="outline" disabled={!!adopting} onClick={() => void adopt(result.url)}>{adopting === result.url ? '校验中…' : '填入更新地址'}</Button>
      </div>) : <p>没有发现长度匹配且可访问的已配置镜像。未知长度或长度不匹配的来源不会推荐。</p>}
    </div>}
    {failure && <p role="alert" className="mt-2 text-danger">{failure}</p>}
  </details>
}
