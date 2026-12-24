import * as Dialog from '@radix-ui/react-dialog'
import { useEffect, useRef, useState } from 'react'
import { ArrowDown, ArrowUp, Bell, CircleAlert, CircleCheck, Command, File, Keyboard, Pin, Search, SlidersHorizontal, X } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { tools } from '@/features/centers/Toolbox'
import { t, useLocale } from '@/i18n'
import { filters, statusNames, type Filter } from '@/lib/tasks'
import { useTaskStore } from '@/stores/tasks'
import { allTasks, newTask, setView } from '@/stores/view'
import { actions, defaults, go, pages, preferences, replaceLog, reveal, savePreferences, shortcut, showPanel, useDesktop, validChord, type NavKey } from './desktop'
import { caption } from './Workspace'

function Commands() {
  const [query, setQuery] = useState('')
  const [cursor, setCursor] = useState(0)
  const list = useRef<HTMLDivElement>(null)
  const { keys, tabs } = useDesktop(state => state.prefs)
  const needle = query.trim().toLowerCase()
  const match = (value: string) => value.toLowerCase().includes(needle)
  const options = [
    { label: t('新建任务'), hint: keys.create, run: newTask },
    { label: t('全局限速'), hint: '', run: () => setView({ modal: { kind: 'SetGlobalSpeedLimit' } }) },
    { label: t('自定义侧栏'), hint: '', run: () => showPanel('navigation') },
    { label: t('自定义快捷键'), hint: '', run: () => showPanel('keys') },
    { label: t('通知中心'), hint: keys.activity, run: () => showPanel('activity') },
    { label: tabs ? t('关闭多标签页') : t('开启多标签页'), hint: keys.tabs, run: () => savePreferences({ tabs: !tabs }) },
    ...pages.map(page => ({ label: caption(page), hint: page === 'settings' ? keys.settings : '', run: () => go(page) })),
    ...tools.map(({ label }, i) => ({ label, hint: t('工具箱'), run: () => go('toolbox', i) })),
    ...Object.entries(filters).map(([filter, label]) => ({ label, hint: t('下载管理'), run: () => { allTasks(); setView({ filter: filter as Filter }) } })),
  ].filter(option => match(option.label))
  const start = options.length
  const { ids, tasks } = useTaskStore.getState()
  for (const id of ids) {
    const task = tasks[id]!
    if (!task.trashed && match(task.name)) options.push({ label: task.name, hint: statusNames[task.status], run: () => reveal(id) })
    if (options.length >= start + 30) break
  }
  const active = Math.min(cursor, options.length - 1)
  useEffect(() => { list.current?.children[active]?.scrollIntoView({ block: 'nearest' }) }, [active, query])
  function run(index: number) {
    if (!options[index]) return
    showPanel(null)
    options[index].run()
  }
  return <>
    <div className="desk-query"><Search size={17} />
      <input autoFocus role="combobox" aria-label="搜索命令和任务" placeholder="搜索命令和任务" aria-expanded aria-controls="desk-options"
        aria-activedescendant={active >= 0 ? `desk-option-${active}` : undefined} value={query}
        onChange={e => { setQuery(e.target.value); setCursor(0) }} onKeyDown={e => {
          if (e.nativeEvent.isComposing || !options.length) return
          if (e.key === 'Enter') { e.preventDefault(); run(active) }
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
            e.preventDefault()
            setCursor((active + (e.key === 'ArrowDown' ? 1 : -1) + options.length) % options.length)
          }
        }} />
      <kbd>Esc</kbd>
    </div>
    <div className="desk-options" ref={list} role="listbox" id="desk-options">
      {options.map(({ label, hint }, i) => <button key={i} type="button" role="option" id={`desk-option-${i}`} tabIndex={-1}
        aria-selected={i === active} onClick={() => run(i)} onPointerMove={() => setCursor(i)}>
        {i >= start ? <File size={15} /> : <Command size={14} />}<span className="truncate">{label}</span><kbd>{hint}</kbd>
      </button>)}
      {!options.length && <p>没有匹配的命令或任务</p>}
    </div>
  </>
}

function Navigation() {
  const { order, hidden, pinned } = useDesktop(state => state.prefs)
  const toggle = (items: NavKey[], key: NavKey) => items.includes(key) ? items.filter(item => item !== key) : [...items, key]
  function move(i: number, step: number) {
    const updated = order.slice()
    updated.splice(i + step, 0, ...updated.splice(i, 1))
    savePreferences({ order: updated })
  }
  return <>
    <div className="desk-options">
      {order.map((key, i) => <div key={key} className="desk-row">
        <label><input type="checkbox" checked={!hidden.includes(key)} disabled={key === 'all'} onChange={() => savePreferences({ hidden: toggle(hidden, key) })} />{caption(key)}</label>
        <IconButton size="xs" label={t('固定 {0}', caption(key))} aria-pressed={pinned.includes(key)} disabled={hidden.includes(key)}
          onClick={() => savePreferences({ pinned: toggle(pinned, key) })}><Pin size={14} /></IconButton>
        <IconButton size="xs" label={t('上移 {0}', caption(key))} disabled={!i} onClick={() => move(i, -1)}><ArrowUp size={14} /></IconButton>
        <IconButton size="xs" label={t('下移 {0}', caption(key))} disabled={i === order.length - 1} onClick={() => move(i, 1)}><ArrowDown size={14} /></IconButton>
      </div>)}
    </div>
    <div className="desk-bottom"><Button size="sm" variant="ghost" onClick={() => savePreferences({ order: preferences(null).order, hidden: [], pinned: [] })}>恢复默认侧栏</Button></div>
  </>
}

export function ShortcutSettings() {
  const keys = useDesktop(state => state.prefs.keys)
  return <>
    <div className="setting-row"><h3>新建任务</h3><kbd>{keys.create}</kbd></div>
    <div className="setting-row"><h3>搜索任务</h3><kbd>{keys.search}</kbd></div>
    <div className="setting-row"><h3>命令面板</h3><Button size="sm" variant="outline" onClick={() => showPanel('keys')}>自定义快捷键</Button></div>
  </>
}

function Keys() {
  const keys = useDesktop(state => state.prefs.keys)
  const [error, setError] = useState('')
  const labels = { command: t('命令面板'), create: t('新建任务'), search: t('搜索任务'), settings: t('设置'), activity: t('通知中心'), tabs: t('多标签页'), sidebar: t('折叠侧栏') }
  return <>
    <div className="desk-options">
      <p>选中快捷键后按 Ctrl 加字母或数字，可同时按 Shift。更改立即生效。</p>
      {actions.map(key => <div className="desk-row" key={key}><span>{labels[key]}</span>
        <button className="desk-key" type="button" aria-label={labels[key]} onKeyDown={e => {
          if (['Control', 'Meta', 'Shift', 'Tab', 'Escape'].includes(e.key)) return
          e.preventDefault()
          e.stopPropagation()
          const chord = shortcut(e)
          if (!validChord(chord)) { setError('组合无效或已被系统保留。'); return }
          if (actions.some(action => action !== key && keys[action] === chord)) { setError('该快捷键已被其他操作使用。'); return }
          setError('')
          savePreferences({ keys: { ...keys, [key]: chord } })
        }}><kbd>{keys[key]}</kbd></button>
      </div>)}
    </div>
    <div className="desk-bottom">{error && <span role="alert" className="text-danger">{error}</span>}<Button size="sm" variant="ghost" onClick={() => { savePreferences({ keys: defaults }); setError('') }}>恢复默认快捷键</Button></div>
  </>
}

function Notifications() {
  const log = useDesktop(state => state.log)
  const locale = useLocale()
  const fmt = new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'short' })
  return <>
    <div className="desk-options">
      {log.map((entry, i) => {
        const task = useTaskStore.getState().tasks[entry.id]
        const Icon = entry.status === 'completed' ? CircleCheck : CircleAlert
        return <button key={`${entry.at}-${i}`} type="button" data-unread={!entry.read} disabled={!task} onClick={() => {
          replaceLog(log.map(item => item === entry ? { ...entry, read: true } : item))
          showPanel(null)
          reveal(entry.id)
        }}><Icon size={16} className={entry.status === 'completed' ? 'text-brand' : 'text-danger'} />
          <span>{statusNames[entry.status]}</span><span className="truncate">{task?.name}</span><time>{fmt.format(entry.at)}</time></button>
      })}
      {!log.length && <p>暂无通知。下载完成、失败或需要处理时，会在这里保留最近 100 条记录。</p>}
    </div>
    {!!log.length && <div className="desk-bottom"><Button size="sm" variant="ghost" onClick={() => replaceLog([])}>清空通知</Button>
      <Button size="sm" variant="outline" onClick={() => replaceLog(log.map(item => ({ ...item, read: true })))}>全部标为已读</Button></div>}
  </>
}

export function DesktopPanels() {
  const panel = useDesktop(state => state.panel)
  if (!panel) return null
  const [title, Icon, Content] = {
    command: [t('命令面板'), Command, Commands], activity: [t('通知中心'), Bell, Notifications],
    navigation: [t('自定义侧栏'), SlidersHorizontal, Navigation], keys: [t('自定义快捷键'), Keyboard, Keys],
  }[panel] as [string, typeof Bell, typeof Commands]
  return <Dialog.Root key={panel} open onOpenChange={open => { if (!open) showPanel(null) }}>
    <Dialog.Portal><Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="dialog desk-panel" aria-describedby={undefined} onOpenAutoFocus={e => {
        if (panel === 'command') { e.preventDefault(); document.querySelector<HTMLInputElement>('.desk-query input')?.focus() }
      }}>
        <div className="dialog-header flex items-center gap-2"><Icon size={17} className="text-brand" /><Dialog.Title>{title}</Dialog.Title>
          <IconButton className="ml-auto" label="关闭面板" onClick={() => showPanel(null)}><X size={16} /></IconButton></div>
        <Content />
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>
}
