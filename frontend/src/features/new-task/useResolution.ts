import { useEffect, useRef, useState } from 'react'
import { parseSource } from '@/lib/links'
import { errorText } from '@/lib/utils'
import { resolver, type Resolution } from '@/services/resolve'

export function useResolution() {
  const revision = useRef(0)
  const active = useRef<ReturnType<typeof resolver.Resolve> | null>(null)
  useEffect(() => () => {
    revision.current++
    void active.current?.cancel?.()
    active.current = null
  }, [])
  const [result, setResult] = useState<Resolution>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [confirmed, setConfirmed] = useState(false)
  const [formatIndex, setFormatIndex] = useState(0)

  // 插件与磁力解析可能较慢。允许继续编辑，不把旧请求结果应用到新地址。
  function reset() {
    revision.current++
    void active.current?.cancel?.()
    active.current = null
    setBusy(false)
    setResult(undefined)
    setError('')
    setConfirmed(false)
    setFormatIndex(0)
  }

  async function inspect(raw: string) {
    reset()
    const id = revision.current
    setBusy(true)
    try {
      const request = resolver.Resolve(raw)
      active.current = request
      const data = await request
      if (id !== revision.current) return
      const source = parseSource(raw)
      if (!data || (source?.kind === 'links' && data.kind !== 'links')) throw new Error('没有可用的解析结果。')
      if ((source?.local || data.kind === 'bt') && !data.torrent?.files?.length) throw new Error('未能读取种子文件列表。')
      if (data.kind === 'links' && !data.inputs?.length) throw new Error('没有可用的文件地址。')
      if ((data.kind === 'media' || data.kind === 'plugin') && !data.formats?.length) throw new Error('没有可用的资源格式。')
      setResult(data)
    } catch (error) {
      if (id === revision.current) setError(errorText(error))
    } finally {
      if (id === revision.current) {
        active.current = null
        setBusy(false)
      }
    }
  }

  return { result, formatIndex, setFormatIndex, error, busy, confirmed, setConfirmed, reset, inspect }
}
