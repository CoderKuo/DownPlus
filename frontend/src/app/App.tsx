import { BackupSchedule } from '@/features/porting/Backup'
import { FolderSyncSchedule } from '@/features/porting/FolderSync'
import { useEffect, useRef, useState } from 'react'
import { Events } from '@wailsio/runtime'
import { CircleAlert } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Sidebar } from '@/components/layout/Sidebar'
import { StatusBar, Notice } from '@/components/layout/StatusBar'
import { TitleBar } from '@/components/layout/TitleBar'
import { TaskList } from '@/features/downloads/TaskList'
import { TaskMenu } from '@/features/downloads/TaskMenu'
import { SpeedLimitDialog } from '@/features/downloads/SpeedLimitDialog'
import { NewTask } from '@/features/new-task/NewTask'
import { ConfirmTask } from '@/features/task-detail/ConfirmTask'
import { TaskDetail } from '@/features/task-detail/TaskDetail'
import { desktop } from '@/services/desktop'
import { connectTasks, useTaskStore } from '@/stores/tasks'
import { setView, useView } from '@/stores/view'
import { Workspace } from './Workspace'
import { DesktopPanels } from './DesktopPanels'
import { trackActivity } from './desktop'
import './desktop.css'
import { connectDesktop } from '@/services/shell'
import { BatchRename } from '@/features/naming/BatchRename'
import { AftercareNotice } from '@/features/aftercare/Aftercare'

function ModalHost() {
  const modal = useView(state => state.modal)
  const task = useTaskStore(state => modal && 'id' in modal && state.tasks[modal.id])
  if (!modal) return null
  if (modal.kind === 'Create') return <NewTask key={modal.initial} initial={modal.initial} />
  if (modal.kind === 'SetGlobalSpeedLimit') return <SpeedLimitDialog />
  if (modal.kind === 'BatchRename') return <BatchRename ids={modal.ids} />
  if (!('id' in modal) || !task) return null
  if (modal.kind === 'SetSpeedLimit') return <SpeedLimitDialog task={task} />
  return <ConfirmTask task={task} kind={modal.kind} />
}

export function App() {
  const [collapsed, setCollapsed] = useState(false)
  const sync = useRef<ReturnType<typeof connectTasks> | null>(null)
  const error = useTaskStore(state => state.syncError)
  const detail = useView(state => state.detail)
  const page = useView(state => state.page)
  useEffect(() => connectDesktop(), [])
  useEffect(trackActivity, [])

  useEffect(() => {
    const unsubscribe = useTaskStore.subscribe(({ tasks, ids }, prev) => {
      if (prev.ids === ids) return
      const { detail, menu, modal } = useView.getState()
      if (detail && !tasks[detail]) setView({ detail: null })
      if (menu && !tasks[menu.id]) setView({ menu: null })
      if (modal && 'id' in modal && !tasks[modal.id]) setView({ modal: null })
    })
    const connection = connectTasks(desktop)
    sync.current = connection
    function onVisibilityChange() {
      if (!document.hidden) void connection.refresh()
    }
    const stopResync = Events.On('desktop:resync', () => { void connection.refresh() })
    document.addEventListener('visibilitychange', onVisibilityChange)
    return () => {
      unsubscribe()
      stopResync()
      connection.stop()
      document.removeEventListener('visibilitychange', onVisibilityChange)
    }
  }, [])

  return <div className="shell" data-file-drop-target data-collapsed={collapsed}>
    <TitleBar collapsed={collapsed} onToggle={() => setCollapsed(!collapsed)} />
    <Sidebar collapsed={collapsed} />
    <main className="flex min-h-0 min-w-0 flex-col">
      {error && <div className="sync-error flex items-center gap-2" role="alert">
        <CircleAlert size={16} className="shrink-0" />{error}
        <Button className="ml-auto" variant="outline" size="sm" onClick={() => void sync.current?.refresh()}>重新同步</Button>
      </div>}
      <Workspace><div className="relative flex min-h-0 flex-1">
        <TaskList />
        {detail && <TaskDetail key={detail} id={detail} />}
      </div></Workspace>
    </main>
    <StatusBar />
    {page === 'tasks' && <TaskMenu />}
    <ModalHost />
    <DesktopPanels />
    <BackupSchedule />
    <FolderSyncSchedule />
    <Notice />
    <AftercareNotice />
  </div>
}
