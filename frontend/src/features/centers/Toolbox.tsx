import { lazy, Suspense, useEffect, useState } from 'react'
import { CalendarDays, ChartNoAxesCombined, CheckCheck, Files, Smartphone, FileBox, FolderSync, MonitorSmartphone, MonitorUp, Network, Palette, Share2, Workflow } from 'lucide-react'
import { useSelectionMark } from '@/components/ui/selection-mark'
import { Automation } from '@/features/automation/Automation'
import { Aftercare } from '@/features/aftercare/Aftercare'
import { Porting } from '@/features/porting/Porting'
import { TorrentMaker } from '@/features/torrent-maker/TorrentMaker'
import { Metrics } from '@/features/metrics/Metrics'
import { Appearance } from '@/features/personal/Appearance'
import { Handoff } from '@/features/handoff/Handoff'
import { Fleet } from '@/features/fleet/Fleet'
import { Toolbar } from './shared'
import { setView, useView } from '@/stores/view'

// Only the selected tool is mounted. Navigation itself never enables a listener
// or contacts a share service.
const Sharing = lazy(() => import('@/features/sharing/Sharing').then(module => ({ default: module.Sharing })))
const Planning = lazy(() => import('@/features/planning/Planning').then(module => ({ default: module.Planning })))
const FileCare = lazy(() => import('@/features/filecare/FileCare').then(module => ({ default: module.FileCare })))
const DeviceLink = lazy(() => import('@/features/devicelink/DeviceLink').then(module => ({ default: module.DeviceLink })))
const Workspace = lazy(() => import('@/features/lan/Workspace').then(module => ({ default: module.Workspace })))

export const tools = [
  { label: '下载统计', icon: ChartNoAxesCombined, page: Metrics },
  { label: '自动化规则', icon: Workflow, page: Automation },
  { label: '完成后操作', icon: CheckCheck, page: Aftercare },
  { label: '监控与迁移', icon: FolderSync, page: Porting },
  { label: '下载计划', icon: CalendarDays, page: Planning },
  { label: '文件维护', icon: Files, page: FileCare },
  { label: '制作种子', icon: FileBox, page: TorrentMaker },
  { label: '手机快传', icon: MonitorSmartphone, page: Handoff },
  { label: '电脑互传', icon: MonitorUp, page: Workspace },
  { label: '手机互联', icon: Smartphone, page: DeviceLink },
  { label: '多设备任务', icon: Network, page: Fleet },
  { label: '外观与布局', icon: Palette, page: Appearance },
  { label: '分享中心', icon: Share2, page: Sharing },
]

export function Toolbox() {
  const target = useView(state => state.toolRequest)
  const [current, select] = useState(target?.index ?? 0)
  useEffect(() => {
    if (target) {
      select(target.index)
      setView({ toolRequest: undefined })
    }
  }, [target])
  const request = useView(state => state.shareRequest)
  useEffect(() => {
    if (request?.length) select(tools.length - 1)
  }, [request])
  const mark = useSelectionMark('line')
  const { page: Page, label } = tools[current]!
  return <>
    <Toolbar title="工具箱" />
    <nav className="setting-nav tool-nav" aria-label="工具选择">
      {tools.map(({ label, icon: Icon }, i) => <button type="button" key={i}
        onClick={() => select(i)} aria-current={current === i ? 'page' : undefined}>
        <Icon aria-hidden size={15} />{label}{mark(current === i)}
      </button>)}
    </nav>
    <section className="center-scroll tool-scroll" key={current} aria-label={label}><Suspense fallback={<div className="center-loading" role="status">正在加载…</div>}><Page /></Suspense></section>
  </>
}
