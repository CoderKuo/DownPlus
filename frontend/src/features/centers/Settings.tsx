import { ShortcutSettings } from '@/app/DesktopPanels'
import { useRef, useState, type ReactNode } from 'react'
import { AppWindow, ArrowUpRight, Check, Download, FolderOpen, Info, Keyboard, LoaderCircle,
  Network, RefreshCw, Settings2, type LucideIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { useSelectionMark } from '@/components/ui/selection-mark'
import { SpeedLimitField } from '@/components/ui/SpeedLimitField'
import { parseSpeedLimit, speedDraft, speedError } from '@/lib/speed'
import { errorText } from '@/lib/utils'
import { centers, type Locale, type Settings, type Update } from '@/services/centers'
import { localeOptions, t } from '@/i18n'
import { notify, setView } from '@/stores/view'
import { Confirm, Failure, Loading, Switch, Toolbar, useResource } from './shared'

import { version } from '../../../package.json'
const sections = ['常规', '下载与网络', 'BT 设置', '系统集成', '快捷键', '高级与关于']
const integrations = [
  ['tray', '系统托盘', '关闭窗口后驻留后台，继续下载。'],
  ['autoStart', '开机启动', '登录系统后自动运行 DownPlus。'],
  ['notifications', '系统通知', '允许 DownPlus 发送下载状态通知。'],
  ['clipboard', '剪贴板识别', '读取剪贴板中的下载链接，在创建任务前由你确认。'],
  ['associations', '文件与协议关联', '为 .torrent 文件、Magnet 和 downplus:// 链接注册打开方式。'],
] as const

function Group({ Icon, title, children }: { Icon: LucideIcon; title: string; children: ReactNode }) {
  return <section className="setting-group" aria-label={title}>
    <h2><Icon size={16} />{title}</h2>
    {children}
  </section>
}

function Row({ name, hint, children }: { name: string; hint?: ReactNode; children?: ReactNode }) {
  return <div className="setting-row">
    <div className="min-w-0"><h3>{name}</h3>{hint && <p>{hint}</p>}</div>
    {children}
  </div>
}

function About() {
  const [update, setUpdate] = useState<Update>()
  const [busy, setBusy] = useState(false)
  const [confirm, setConfirm] = useState(false)
  const [error, setError] = useState('')
  const [status, setStatus] = useState('')
  async function check(install?: Update) {
    setConfirm(false)
    setBusy(true)
    setError('')
    setStatus('')
    try {
      setUpdate(undefined)
      if (install) {
        await centers.InstallUpdate(install.version)
        setStatus('更新已提交，请按安装提示完成操作。')
      } else {
        const release = await centers.CheckUpdate()
        if (!release?.version || release.version === version) setStatus('没有可用更新。')
        else setUpdate(release)
      }
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  return <>
    <Row name="关于 DownPlus" hint={`当前版本 ${version}`}>
      <Button variant="outline" size="sm" disabled={busy} onClick={() => void check()}>
        <RefreshCw size={14} className={busy ? 'animate-spin' : ''} />检查更新
      </Button>
    </Row>
    <Failure message={error} />
    {status && <p role="status" className="setting-status">{status}</p>}
    {update && <Row name={`发现新版本 ${update.version}`} hint={update.notes}>
      <Button size="sm" disabled={busy} onClick={() => setConfirm(true)}><Download size={15} />安装更新</Button>
    </Row>}
    {confirm && update && <Confirm title="安装更新" description="将下载并安装此版本，可能需要退出应用。请先保存工作。"
      submit="确认安装" onCancel={() => setConfirm(false)} onConfirm={() => void check(update)}>
      <b>DownPlus {update.version}</b><p>{update.notes}</p>
    </Confirm>}
  </>
}

function SettingsEditor({ initial }: { initial: Settings }) {
  const [saved, setSaved] = useState(initial)
  const [draft, setDraft] = useState(initial)
  const [speed, setSpeed] = useState(() => speedDraft(initial.uploadLimit))
  const [ratio, setRatio] = useState(String(initial.seedRatio))
  const [section, setSection] = useState(0)
  const mark = useSelectionMark('line')
  const scroll = useRef<HTMLDivElement>(null)
  const jumpPosition = useRef<number | null>(null)
  const [pending, setPending] = useState<'directory' | 'save'>()
  const [error, setError] = useState('')
  const [consent, setConsent] = useState(false)
  const changed = integrations.filter(([key]) => draft[key] !== saved[key])
  const limit = parseSpeedLimit(speed)
  const invalidRatio = !/^(?:\d+(?:\.\d*)?|\.\d+)$/.test(ratio.trim()) || Number(ratio) > 10000
  const invalid = !draft.directory.trim() ? '请选择默认下载目录。' : limit === null ? speedError :
    invalidRatio ? '做种分享率应为 0 至 10000 之间的数字。' : ''
  const dirty = !!invalid || (Object.keys(draft) as (keyof Settings)[]).some(key => saved[key] !== draft[key])
    || limit !== saved.uploadLimit || Number(ratio) !== saved.seedRatio

  function reset(value: Settings) {
    setDraft(value)
    setRatio(String(value.seedRatio))
    setSpeed(speedDraft(value.uploadLimit))
    setError('')
  }
  async function pickDirectory() {
    setPending('directory')
    setError('')
    try {
      const directory = await centers.PickDirectory()
      if (directory) setDraft({ ...draft, directory })
    } catch (e) {
      setError(errorText(e))
    } finally {
      setPending(undefined)
    }
  }
  async function save() {
    if (pending || invalid || limit === null || !dirty) return
    if (changed.length && !consent) { setConsent(true); return }
    setConsent(false)
    setPending('save')
    setError('')
    const settings = { ...draft, directory: draft.directory.trim(), uploadLimit: limit, seedRatio: Number(ratio) }
    try {
      await centers.SaveSettings(settings)
      setSaved(settings)
      reset(settings)
      window.dispatchEvent(new CustomEvent('downplus:locale', { detail: settings.locale }))
      notify('设置已保存')
    } catch (e) {
      setError(errorText(e))
    } finally {
      setPending(undefined)
    }
  }
  function jump(index: number) {
    const area = scroll.current
    if (!area) return
    const target = area.querySelectorAll<HTMLElement>('.setting-group')[index]
    if (target) {
      setSection(index)
      area.scrollTop = target.offsetTop - 8
      jumpPosition.current = area.scrollTop
    }
  }
  function syncSection() {
    const area = scroll.current
    if (!area || area.scrollTop === jumpPosition.current) return
    jumpPosition.current = null
    const blocks = Array.from(area.querySelectorAll<HTMLElement>('.setting-group'))
    const atEnd = area.scrollTop + area.clientHeight >= area.scrollHeight - 1
    setSection(atEnd ? sections.length - 1 : Math.max(0, blocks.filter(block => block.offsetTop <= area.scrollTop + 12).length - 1))
  }
  return <>
    <Toolbar title="设置">
      {dirty && <Button size="sm" variant="ghost" disabled={!!pending} onClick={() => reset(saved)}>放弃更改</Button>}
      <Button size="sm" disabled={!!pending || !dirty || !!invalid} onClick={() => void save()}>
        {pending === 'save' ? <LoaderCircle size={15} className="animate-spin" /> : <Check size={16} />}保存设置
      </Button>
    </Toolbar>
    <nav className="setting-nav" aria-label="设置分区">
      {sections.map((label, i) => <button key={label} type="button" aria-current={i === section ? 'location' : undefined}
        onClick={() => jump(i)}>{label}{mark(i === section)}</button>)}
    </nav>
    <Failure message={invalid || error} />
    <div className="center-scroll settings-scroll" ref={scroll} onScroll={syncSection}>
      <fieldset disabled={!!pending} className="setting-body" onInput={() => setError('')}>
        <Group Icon={Settings2} title="常规设置">
          <Row name="界面语言" hint="保存后应用语言更改。">
            <div className="field"><Select<Locale> aria-label="界面语言" value={draft.locale}
              onValueChange={locale => setDraft({ ...draft, locale })}
              options={localeOptions.map(option => option.value === 'zh-CN' ? { ...option, label: t('简体中文') } : option)} /></div>
          </Row>
          <Row name="外观设置" hint="在侧栏底部切换浅色、深色或跟随系统。" />
        </Group>
        <Group Icon={Download} title="下载与网络">
          <div className="setting-path flex items-end gap-2">
            <label className="field min-w-0 flex-1">默认下载目录
              <input value={draft.directory} spellCheck={false} aria-invalid={!draft.directory.trim()}
                onChange={e => setDraft({ ...draft, directory: e.target.value })} />
            </label>
            <Button size="sm" variant="outline" onClick={() => void pickDirectory()}><FolderOpen size={15} />选择目录</Button>
          </div>
          <Row name="最大并发任务数" hint="同时进行的下载任务数量，范围 1–16。">
            <div className="field"><Select aria-label="最大并发任务数" value={draft.concurrency}
              onValueChange={concurrency => setDraft({ ...draft, concurrency })}
              options={Array.from({ length: 16 }, (_, i) => ({ value: i + 1, label: String(i + 1) }))} /></div>
          </Row>
          <Row name="自动分类" hint="根据文件类型自动整理新下载。">
            <Switch label="自动分类" checked={draft.autoCategory} onChange={autoCategory => setDraft({ ...draft, autoCategory })} />
          </Row>
          <Row name="网络设置" hint="HTTP(S) 优先使用环境变量中的代理，Windows 还会读取系统手动代理。单个任务可在新建时设置连接数和限速。">
            <Button variant="outline" size="sm" onClick={() => setView({ modal: { kind: 'SetGlobalSpeedLimit' } })}>调整全局限速</Button>
          </Row>
        </Group>
        <Group Icon={Network} title="BT 设置">
          <div className="setting-bt">
            <SpeedLimitField value={speed} label="上传限速" onChange={setSpeed} />
            <div className="field">
              <label htmlFor="seed-ratio">做种分享率</label>
              <input id="seed-ratio" inputMode="decimal" autoComplete="off" value={ratio} aria-invalid={invalidRatio}
                aria-describedby="ratio-hint" onChange={e => setRatio(e.target.value)} />
              <p id="ratio-hint" className="text-xs font-normal text-muted">仅在任务启用做种时生效，0 表示手动停止。</p>
            </div>
          </div>
        </Group>
        <Group Icon={AppWindow} title="系统集成与通知">
          {integrations.map(([key, label, hint]) => <Row key={key} name={label} hint={hint}>
            <Switch label={label} disabled={draft.portable && (key === 'autoStart' || key === 'associations')} checked={draft[key]} onChange={value => setDraft({ ...draft, [key]: value })} />
          </Row>)}
          <Row name="浏览器集成" hint={<>使用 <code>downplus-daemon -browser-token-file 文件路径</code> 启动本机服务。安装「DownPlus · 选择下载」扩展后，右键发送单个链接，或在网页空白处右键筛选本页下载链接。确认时只用浏览器专用令牌，不用管理令牌。</>} />
        </Group>
        <Group Icon={Keyboard} title="快捷键">
          <ShortcutSettings />
          <Row name="全选当前列表"><kbd>Ctrl + A</kbd></Row>
          <Row name="清空搜索或关闭面板"><kbd>Esc</kbd></Row>
        </Group>
        <Group Icon={Info} title="高级设置与关于">
          <Row name="插件管理" hint={dirty ? '请先保存或放弃更改，再前往插件中心。' : '安装、更新或停用插件，查看插件权限。'}>
            <Button variant="outline" size="sm" disabled={dirty} onClick={() => setView({ page: 'plugins' })}>
              打开插件中心<ArrowUpRight size={14} />
            </Button>
          </Row>
          <Row name="命令行工具（CLI）" hint={<>先启动本机服务 <code>downplus-daemon</code>，再使用 <code>downplus-cli list</code> 查看服务任务。运行 <code>downplus-cli -help</code> 获取完整用法。</>} />
          <Row name="便携模式" hint={saved.portable ? '配置、数据库和插件位于程序旁。退出后可整体搬迁，升级时保留数据目录。' : '从可写目录使用 --portable 参数启动，独立保存配置、数据库和插件。'}>
            <span>{saved.portable ? '已启用' : '未启用'}</span>
          </Row>
          {!saved.portable && <About />}
        </Group>
      </fieldset>
    </div>
    {consent && <Confirm title="确认系统更改" description="以下设置会更改桌面集成或系统权限。请核对后再保存。"
      submit="同意并保存" onCancel={() => setConsent(false)} onConfirm={() => void save()}>
      {changed.map(([key, label]) => <div className="flex justify-between gap-2" key={key}>
        <span>{label}</span><b>{draft[key] ? '开启' : '关闭'}</b>
      </div>)}
    </Confirm>}
  </>
}

export function SettingsPage() {
  const { data, error, loading, refresh } = useResource(centers.Settings)
  if (data) return <SettingsEditor initial={data} />
  return <>
    <Toolbar title="设置" />
    {loading ? <Loading /> : <Failure message={error || '无法读取设置。'} retry={refresh} />}
  </>
}
