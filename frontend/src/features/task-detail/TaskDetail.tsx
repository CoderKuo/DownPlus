import { useState } from 'react'
import { CircleAlert, Gauge, X } from 'lucide-react'
import { formatSpeedLimit } from '@/lib/speed'
import { Button, IconButton } from '@/components/ui/button'
import { actionsFor, groupFor, menuActionsFor, policies, priorityName, protocolOf, reasons, remaining, routeNames, statusNames, type TaskAction } from '@/lib/tasks'
import { DetailTabs, TaskInsights, type Tab } from './TaskInsights'
import { VideoPreview } from '@/features/preview/VideoPreview'
import { FilePreview } from '@/features/preview/FilePreview'
import { ConnectionSetting } from './TransferPanel'
import { formatBytes } from '@/lib/utils'
import { useTaskStore } from '@/stores/tasks'
import { setView, useView } from '@/stores/view'
import { act, actions, taskActionLabel } from '../downloads/actions'
import { FileIcon, RetryCountdown, TaskProgress } from '../downloads/TaskRow'

const minWidth = 314
const maxWidth = 460
const resize = (width: number) => Math.max(minWidth, Math.min(maxWidth, width))
const dateFormat = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'short' })

export function TaskDetail({ id }: { id: string }) {
  const task = useTaskStore(state => state.tasks[id])
  const busy = useView(state => state.batchBusy || state.busy[id])
  const [width, setWidth] = useState(344)
  const [tab, setTab] = useState<Tab>('basic')
  if (!task) return null
  const choices = actionsFor(task)
  const menu = menuActionsFor(task)
  const protocol = protocolOf(task)
  function actionButton(action: TaskAction, primary = false) {
    const { Icon } = actions[action]
    return <Button key={action} size="sm" data-action={action} variant={primary ? 'default' : 'outline'}
      disabled={busy} onClick={() => void act(id, action)}><Icon size={15} />{taskActionLabel(task!, action)}</Button>
  }
  const hashes = [
    ['预期 SHA-256', task.expectedSHA256], ['实际 SHA-256', task.sha256],
    ['预期 SHA-512', task.expectedSHA512], ['实际 SHA-512', task.sha512],
  ]
  return <aside className="detail" aria-label="任务详情" data-group={groupFor(task.status)} style={{ width }}>
    <div className="resize-handle" role="separator" tabIndex={0} aria-label="调整详情宽度" aria-orientation="vertical"
      aria-valuenow={width} aria-valuemin={minWidth} aria-valuemax={maxWidth}
      onKeyDown={event => {
        if (event.key === 'ArrowLeft') setWidth(resize(width + 10))
        if (event.key === 'ArrowRight') setWidth(resize(width - 10))
      }}
      onPointerDown={event => event.currentTarget.setPointerCapture(event.pointerId)}
      onPointerMove={event => {
        if (event.currentTarget.hasPointerCapture(event.pointerId)) setWidth(resize(innerWidth - event.clientX))
      }} />
    <div className="detail-header flex items-center justify-between">
      <h2>任务详情</h2>
      <IconButton label="关闭详情" onClick={() => setView({ detail: null })}><X size={17} /></IconButton>
    </div>
    <DetailTabs task={task} current={tab} change={setTab} />
    <div className="detail-content" key={`${id}:${tab}`} role="tabpanel" id="detail-panel" aria-labelledby={`tab-${tab}`}>
      <div className="flex items-center gap-3"><FileIcon name={task.name} /><h3>{task.name}</h3></div>
      {tab !== 'basic' ? <div className="insight"><TaskInsights task={task} tab={tab} /></div> : <>
      <div className="mb-2 mt-4 flex items-center justify-between text-xs">
        <span className="task-status">{statusNames[task.status]}</span>
        {task.status === 'downloading' && <span>{formatBytes(task.speed)}/s · 剩余 {remaining(task)}</span>}
        {task.status === 'retry_wait' && task.retry && <RetryCountdown retry={task.retry} />}
      </div>
      <TaskProgress task={task} />
      {protocol === 'http' && <VideoPreview task={task} />}
      <FilePreview task={task} />
      {(task.error || task.issue) && <div className="issue" role="status">
        <div className="flex items-start gap-2"><CircleAlert size={16} className="mt-0.5 shrink-0" />
          <div>{task.error || reasons[task.issue]}
            <p>已有进度：{formatBytes(task.downloaded)} / {formatBytes(task.total)}</p>
          </div>
        </div>
      </div>}
      <div className="detail-actions">
        {choices.filter(action => action !== 'Restart' && action !== 'Remove' && action !== 'SetPolicy').map((action, index) => actionButton(action, index === 0))}
      </div>
      {choices.includes('Recheck') && <p className="text-xs leading-5 text-muted">重新校验会检查全部本地分块，再尝试续传。</p>}
      {protocol === 'http' && <ConnectionSetting task={task} />}
      <dl className="detail-info">
        {protocol === 'http' && <div className="transfer-stats">
          <div><dt>分段下载</dt><dd data-segmented={task.segmented}>{task.segmented ? '已启用' : '未启用'}</dd></div>
          <div><dt>活跃请求</dt><dd>{task.connections ?? 0} 个</dd></div>
          <div><dt>最大连接数</dt><dd>{task.maxConnections || '自动'}</dd></div>
        </div>}
        {protocol === 'bt' && <>
          <div className="transfer-stats">
            <div><dt>上传速度</dt><dd>{formatBytes(task.uploadSpeed ?? 0)}/s</dd></div>
            <div><dt>累计上传</dt><dd>{formatBytes(task.uploaded ?? 0)}</dd></div>
            <div><dt>分享率</dt><dd>{task.downloaded ? ((task.uploaded ?? 0) / task.downloaded).toFixed(2) : '—'}</dd></div>
          </div>
          <div><dt>做种设置</dt><dd>{task.seed ? task.seedRatio ? `目标分享率 ${task.seedRatio}` : '已启用' : '未启用'}</dd></div>
          <div><dt>上传限速</dt><dd>{formatSpeedLimit(task.uploadLimit)}</dd></div>
        </>}
        <div className="detail-limit flex items-center justify-between gap-2">
          <div><dt>单任务限速</dt><dd className="tabular-nums">{formatSpeedLimit(task.speedLimit)}</dd></div>
          {menu.includes('SetSpeedLimit') && <Button variant="outline" size="sm" disabled={busy} aria-haspopup="dialog"
            onClick={() => void act(id, 'SetSpeedLimit')}>
            <Gauge size={15} />调整限速
          </Button>}
        </div>
        {protocol === 'http' && <div className="flex items-center justify-between gap-2">
          <div><dt>续传模式</dt><dd>{policies[task.policy]?.name ?? policies.smart.name}</dd></div>
          {choices.includes('SetPolicy') && actionButton('SetPolicy')}
        </div>}
        <div className="flex items-center justify-between gap-2">
          <div><dt>优先级</dt><dd>{priorityName(task.priority)}</dd></div>
          {menu.includes('SetPriority') && actionButton('SetPriority')}
        </div>
        {menu.includes('Schedule') && <div className="flex items-center justify-between gap-2">
          <div><dt>计划时间</dt><dd>{task.startAt ? dateFormat.format(task.startAt) : '未设置'}</dd></div>
          {actionButton('Schedule')}
        </div>}
        {task.route && <div><dt>连接方式</dt><dd>{routeNames[task.route]}</dd></div>}
        {task.retry?.reason && task.status !== 'retry_wait' && <div><dt>上次自动重试（{task.retry.attempt}/{task.retry.limit}）</dt><dd>{task.retry.reason}</dd></div>}
        <div><dt>下载地址</dt><dd>{task.url}</dd></div>
        <div><dt>保存目录</dt><dd>{task.directory}</dd></div>
        <div><dt>创建时间</dt><dd>{dateFormat.format(task.createdAt)}</dd></div>
        {hashes.map(([name, hash]) => hash && <div key={name}><dt>{name}</dt><dd className="hash">{hash}</dd></div>)}
      </dl>
      <div className="detail-actions">
        {menu.filter(action => ['OpenFile', 'CopyURL', 'Rename', 'Cancel', 'Trash', 'RemoveWithFile'].includes(action)).map(action => actionButton(action))}
      </div>
      </>}
    </div>
    {tab === 'basic' && choices.includes('Remove') && <div className="detail-actions detail-footer">
      {choices.includes('Restart') && actionButton('Restart')}{actionButton('Remove')}
    </div>}
  </aside>
}
