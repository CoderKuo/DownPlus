import { useLayoutEffect, useState } from 'react'
import { Check, ChevronRight, FileArchive, FileAudio, FileText, Palette, Pipette, RotateCcw, Rows2, Rows3 } from 'lucide-react'
import { AppMark } from '@/components/ui/AppMark'
import { Button } from '@/components/ui/button'
import { useSelectionMark } from '@/components/ui/selection-mark'
import { notify } from '@/stores/view'
import { accents, applyAppearance, defaults, saveAppearance, surfaces, useAppearance, type AppearanceSettings } from './appearance-store'

const examples = [
  { Icon: FileArchive, name: 'Field-recordings.zip', progress: 68 },
  { Icon: FileAudio, name: 'Low tide.flac', progress: 42 },
  { Icon: FileText, name: 'Travel notes.pdf', progress: 100 },
]

function Preview({ compact }: { compact: boolean }) {
  return <figure className="appearance-preview" data-compact={compact} aria-label="任务列表预览">
    <figcaption className="flex items-center justify-between">
      <span>实时预览</span><span>{compact ? '40 px' : '64 px'}</span>
    </figcaption>
    <div className="appearance-proof" aria-hidden="true">
      <div className="appearance-proof-bar"><AppMark size={18} /><b>Down+</b><i /><i /><i /></div>
      <div className="appearance-proof-list">
        <div className="appearance-proof-heading"><span>全部任务</span><ChevronRight size={14} /><b>新建任务</b></div>
        {examples.map(({ Icon, name, progress }) => <div key={name} className="appearance-example">
          <span><Icon size={17} /></span>
          <div className="min-w-0"><strong className="block truncate">{name}</strong>
            {!compact && <div><i style={{ width: `${progress}%` }} /></div>}
          </div>
          <small>{progress}%</small>
        </div>)}
      </div>
    </div>
  </figure>
}

function same(a: AppearanceSettings, b: AppearanceSettings) {
  return a.accent === b.accent && a.background === b.background && a.radius === b.radius && a.compact === b.compact
}

export function Appearance() {
  const saved = useAppearance()
  const [draft, setDraft] = useState(saved)
  const mark = useSelectionMark('plate')
  const changed = !same(draft, saved)
  useLayoutEffect(() => { applyAppearance(draft) }, [draft])
  useLayoutEffect(() => () => applyAppearance(), [])

  return <div className="appearance-panel">
    <header>
      <h2 className="flex items-center gap-2"><Palette size={16} />外观与布局</h2>
      <p>调整时可实时预览。离开此页将放弃未保存的修改。</p>
    </header>
    <div className="appearance-workbench">
      <div className="appearance-options">
        <fieldset>
          <legend>主题色</legend>
          <div className="personal-swatches">
            {accents.map((tone, index) => <button key={tone} type="button" style={{ background: tone }}
              aria-label={['湖蓝', '孔雀绿', '苔绿', '赤陶', '覆盆子', '鸢尾紫'][index]}
              title={tone} aria-pressed={draft.accent === tone} onClick={() => setDraft({ ...draft, accent: tone })}>
              {draft.accent === tone && <Check size={15} />}
            </button>)}
            <label className="appearance-custom" title="自定义主题色">
              <Pipette size={14} />{draft.accent.toUpperCase()}
              <input type="color" aria-label="自定义主题色" value={draft.accent}
                onChange={e => setDraft({ ...draft, accent: e.target.value })} />
            </label>
          </div>
        </fieldset>
        <fieldset>
          <legend>背景</legend>
          <div className="appearance-surfaces">
            {surfaces.map((surface, index) => <button key={surface} type="button" data-surface={surface}
              aria-pressed={draft.background === surface} onClick={() => setDraft({ ...draft, background: surface })}>
              <span>{draft.background === surface && <Check size={13} />}</span>
              {['原色', '薄雾', '亚麻', '青瓷'][index]}
            </button>)}
          </div>
        </fieldset>
        <label className="appearance-radius">
          <span>圆角</span>
          <input aria-label="圆角" type="range" min={0} max={16} step={1} value={draft.radius}
            onChange={e => setDraft({ ...draft, radius: e.target.valueAsNumber })} />
          <small>{draft.radius} px</small>
        </label>
        <fieldset>
          <legend>列表密度</legend>
          <div className="segmented">
            <button type="button" aria-pressed={!draft.compact} onClick={() => setDraft({ ...draft, compact: false })}>
              {mark(!draft.compact)}<Rows2 size={15} />标准视图
            </button>
            <button type="button" aria-pressed={draft.compact} onClick={() => setDraft({ ...draft, compact: true })}>
              {mark(draft.compact)}<Rows3 size={15} />紧凑视图
            </button>
          </div>
        </fieldset>
      </div>
      <Preview compact={draft.compact} />
    </div>
    <footer className="flex items-center gap-2">
      <Button className="mr-auto" size="sm" variant="ghost" disabled={!changed && same(saved, defaults)} onClick={() => {
        setDraft(defaults)
        if (saveAppearance(defaults)) notify('已恢复默认外观。')
      }}><RotateCcw size={14} />恢复默认</Button>
      <Button variant="outline" disabled={!changed} onClick={() => setDraft(saved)}>放弃更改</Button>
      <Button disabled={!changed} onClick={() => { if (saveAppearance(draft)) notify('外观已保存。') }}>保存外观</Button>
    </footer>
  </div>
}
