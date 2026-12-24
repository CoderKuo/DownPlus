import { useState } from 'react'
import { Archive, ChevronRight, FileCode2, FolderTree, PackagePlus, Puzzle, Rss, ShieldCheck, Trash2 } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { centers, type Plugin } from '@/services/centers'
import { Confirm, Empty, Switch, Toolbar, useCollection } from './shared'

const types = new Map([
  ['resolver', '资源解析'], ['processor', '下载后处理'], ['subscription', '订阅'],
  ['notification', '通知'], ['storage', '存储'], ['automation', '自动化'], ['theme', '主题'],
])
const grants = [
  ['storage', '插件存储'], ['refresh', '刷新下载地址'], ['task', '提交任务'],
  ['ui', '界面交互'], ['settings', '插件设置'],
] as const

function Permissions({ plugin }: { plugin: Plugin }) {
  const network = plugin.permissions.network ?? []
  const allowed = grants.filter(([key]) => plugin.permissions[key]).map(([, label]) => label)
  return <dl className="center-data">
    <dt>插件 ID</dt><dd>{plugin.id}</dd>
    <dt>网络访问</dt><dd>{network.join('、') || '无'}</dd>
    <dt>其他权限</dt><dd>{allowed.join('、') || '无'}</dd>
  </dl>
}

type Decision = { plugin: Plugin; action: 'enable' | 'remove' }

export function Plugins() {
  const { items, ready, busy, change, refreshButton, status } = useCollection(centers.Plugins)
  const [decision, setDecision] = useState<Decision>()
  const remove = decision?.action === 'remove'
  return <>
    <Toolbar title="插件中心" count={ready ? items.length : undefined}>
      {refreshButton}
      <Button size="sm" disabled={busy} onClick={() => void change(centers.InstallPlugin)}>
        <PackagePlus size={16} />安装或更新插件
      </Button>
    </Toolbar>
    {status}
    <div className="center-scroll">
      <div className="center-advice"><ShieldCheck size={16} />请选择受信任的 .dpp 插件包。启用前请核对插件权限。</div>
      {ready && !items.length && <Empty Icon={Puzzle} title="尚未安装插件">从本地安装插件，扩展下载与文件处理能力。</Empty>}
      {items.length > 0 && <>
        <div className="center-caption">已安装<span>已启用 {items.filter(plugin => plugin.enabled).length} 个</span></div>
        <ul>{items.map(plugin => {
          const Icon = plugin.type === 'resolver' ? FileCode2 : plugin.type === 'processor' ? FolderTree
            : plugin.type === 'subscription' ? Rss : plugin.type === 'storage' ? Archive : Puzzle
          return <li className="center-item plugin-item" key={plugin.id}>
            <div className="file-icon"><Icon size={19} /></div>
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2">
                <h2>{plugin.name}</h2><span className="text-xs text-muted">v{plugin.version}</span>
                <span className="center-badge">{types.get(plugin.type) || plugin.type}</span>
                {plugin.builtin && <span className="center-badge builtin">内置</span>}
              </div>
              {plugin.description && <p className="plugin-description">{plugin.description}</p>}
              <details>
                <summary><ChevronRight size={14} />查看权限</summary>
                <Permissions plugin={plugin} />
              </details>
            </div>
            <div className="center-actions">
              {!plugin.builtin && <IconButton label={`卸载 ${plugin.name}`} disabled={busy}
                onClick={() => setDecision({ plugin, action: 'remove' })}><Trash2 size={15} /></IconButton>}
              <span className="text-xs text-muted">{plugin.enabled ? '已启用' : '已停用'}</span>
              <Switch label={`启用 ${plugin.name}`} checked={plugin.enabled} disabled={busy}
                onChange={enabled => enabled ? setDecision({ plugin, action: 'enable' })
                  : void change(() => centers.EnablePlugin(plugin.id, false))} />
            </div>
          </li>
        })}</ul>
      </>}
    </div>
    {decision && <Confirm title={remove ? '卸载插件' : '启用插件'} danger={remove}
      description={remove ? '卸载后将无法继续使用此插件。' : '请核对以下访问权限。仅在信任该插件时授权。'}
      submit={remove ? '确认卸载' : '允许并启用'} onCancel={() => setDecision(undefined)}
      onConfirm={() => {
        setDecision(undefined)
        void change(() => remove ? centers.UninstallPlugin(decision.plugin.id) : centers.EnablePlugin(decision.plugin.id, true))
      }}>
      <b>{decision.plugin.name} · v{decision.plugin.version}</b>
      <Permissions plugin={decision.plugin} />
    </Confirm>}
  </>
}
