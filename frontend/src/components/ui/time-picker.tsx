import { useEffect, useId, useLayoutEffect, useRef, useState, type KeyboardEvent } from 'react'
import { CalendarClock, CalendarDays, ChevronLeft, ChevronRight, Clock3 } from 'lucide-react'
import { useLocale } from '@/i18n'
import { localDate, localMinute, monthGrid, shiftDate, two, validDate, validDateTime, validTime } from '@/lib/local-time'
import { notifyInput, Popup, revealOption, usePopup } from './popup'

type Kind = 'time' | 'date' | 'datetime'
interface PickerProps {
  id?: string
  label: string
  value: string
  onChange: (value: string) => void
  disabled?: boolean
  className?: string
}
interface DateTimeProps extends PickerProps { min?: string | (() => string) }

function Calendar({ day, minimum, choose }: { day: string; minimum: string; choose: (day: string) => void }) {
  const locale = useLocale()
  const weekStart = locale === 'zh-CN' ? 1 : 0
  const [cursor, setCursor] = useState(day)
  const grid = useRef<HTMLDivElement>(null)
  const moving = useRef(false)
  const current = cursor < minimum ? minimum : cursor
  const cells = monthGrid(current, weekStart)
  const today = localDate(new Date())
  const month = new Intl.DateTimeFormat(locale, { year: 'numeric', month: 'long' }).format(new Date(`${current}T12:00`))
  const weekday = new Intl.DateTimeFormat(locale, { weekday: locale === 'en-US' ? 'short' : 'narrow' })
  const previous = shiftDate(current, 0, -1), next = shiftDate(current, 0, 1)
  useLayoutEffect(() => {
    if (moving.current) grid.current?.querySelector<HTMLElement>('[tabindex="0"]')?.focus()
    moving.current = false
  }, [current])
  function navigate(event: KeyboardEvent) {
    const col = cells.indexOf(current) % 7
    const steps: Record<string, number> = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7, Home: -col, End: 6 - col }
    const offset = steps[event.key]
    const target = offset !== undefined ? shiftDate(current, offset)
      : event.key === 'PageUp' ? previous : event.key === 'PageDown' ? next : ''
    if (!target) return
    event.preventDefault()
    const destination = target < minimum ? minimum : target
    moving.current = destination !== current
    setCursor(destination)
  }
  function select(date: string) {
    setCursor(date)
    choose(date)
  }
  return <div className="picker-calendar">
    <div className="picker-month">
      <button type="button" aria-label="上个月" disabled={previous === current || previous.slice(0, 7) < minimum.slice(0, 7)}
        onClick={() => setCursor(previous)}><ChevronLeft size={16} /></button>
      <strong aria-live="polite">{month}</strong>
      <button type="button" aria-label="下个月" disabled={next === current} onClick={() => setCursor(next)}><ChevronRight size={16} /></button>
    </div>
    <div role="grid" aria-label="日历" onKeyDown={navigate} ref={grid}>
      <div role="row">{Array.from({ length: 7 }, (_, i) => <span role="columnheader" key={i}>
        {weekday.format(new Date(2023, 0, 1 + weekStart + i))}
      </span>)}</div>
      {Array.from({ length: 6 }, (_, row) => <div role="row" key={row}>
        {cells.slice(row * 7, row * 7 + 7).map((date, i) => date ? <button key={date} type="button" role="gridcell"
          aria-label={date} aria-selected={date === day} aria-current={date === today ? 'date' : undefined}
          data-adjacent={date.slice(0, 7) !== current.slice(0, 7)} tabIndex={date === current ? 0 : -1}
          disabled={date < minimum} onClick={() => select(date)}>{Number(date.slice(8))}</button> : <span key={i} role="gridcell" />)}
      </div>)}
    </div>
    <button type="button" className="picker-today" disabled={today < minimum} onClick={() => select(today)}>今天</button>
  </div>
}

interface ColumnProps {
  label: string
  count: number
  value: string
  enabled: (unit: string) => boolean
  onChoose: (unit: string) => void
}

function TimeColumn({ label, count, value, enabled, onChoose }: ColumnProps) {
  const list = useRef<HTMLDivElement>(null)
  const units = Array.from({ length: count }, (_, n) => two(n))
  const [cursor, setCursor] = useState(value)
  const active = enabled(cursor) ? cursor : value
  useLayoutEffect(() => setCursor(value), [value])
  useLayoutEffect(() => {
    const option = list.current?.querySelector<HTMLElement>('[tabindex="0"]')
    if (list.current?.contains(document.activeElement)) option?.focus({ preventScroll: true })
    revealOption(option)
  }, [active])
  function navigate(event: KeyboardEvent) {
    const { key } = event
    if (key === 'ArrowLeft' || key === 'ArrowRight') {
      event.preventDefault()
      const column = list.current?.parentElement
      const other = key === 'ArrowLeft' ? column?.previousElementSibling : column?.nextElementSibling
      other?.querySelector<HTMLElement>('[tabindex="0"]')?.focus()
      return
    }
    const valid = units.filter(enabled)
    const index = valid.indexOf(active)
    const next = key === 'ArrowUp' ? index - 1 : key === 'ArrowDown' ? index + 1
      : key === 'Home' ? 0 : key === 'End' ? valid.length - 1 : undefined
    if (next === undefined) return
    event.preventDefault()
    if (valid[next]) setCursor(valid[next])
  }
  return <div className="picker-column">
    <span>{label}</span>
    <div role="listbox" aria-label={label} ref={list} onKeyDown={navigate}>
      {units.map(unit => <button key={unit} type="button" role="option" disabled={!enabled(unit)}
        aria-selected={unit === value} tabIndex={unit === active ? 0 : -1}
        onClick={() => { setCursor(unit); onChoose(unit) }}>{unit}</button>)}
    </div>
  </div>
}

function Picker({ kind, value, label, id, onChange, min = '', disabled, className = '' }: DateTimeProps & { kind: Kind }) {
  const uid = useId()
  const inputId = id ?? uid
  const popup = usePopup()
  const { open, panel, target } = popup
  const fromKeyboard = useRef(false)
  const [, tick] = useState(0)
  // Refresh a live lower bound even when a scheduling dialog stays open.
  useEffect(() => {
    if (!open || typeof min !== 'function') return
    const timer = window.setTimeout(() => tick(n => n + 1), 60000 - Date.now() % 60000 + 10)
    return () => window.clearTimeout(timer)
  })
  useLayoutEffect(() => {
    if (open && fromKeyboard.current) panel.current?.querySelector<HTMLElement>('[tabindex="0"]')?.focus()
  }, [open, panel])
  const minimum = typeof min === 'function' ? min() : min
  const valid = kind === 'time' ? validTime(value) : kind === 'date' ? validDate(value) : validDateTime(value) && value >= minimum
  const Icon = kind === 'time' ? Clock3 : kind === 'date' ? CalendarDays : CalendarClock
  const fallback = minimum || localMinute(new Date())
  const day = valid && kind !== 'time' ? value.slice(0, 10) : fallback.slice(0, 10)
  const time = valid && kind !== 'date' ? value.slice(-5) : fallback.slice(-5)
  const hour = time.slice(0, 2), minute = time.slice(-2)
  const floor = day === minimum.slice(0, 10) ? minimum.slice(11) : ''
  const buttonLabel = kind === 'time' ? '选择时间' : kind === 'date' ? '选择日期' : '选择日期和时间'
  const placeholder = kind === 'time' ? 'HH:mm' : kind === 'date' ? 'YYYY-MM-DD' : 'YYYY-MM-DDTHH:mm'
  function commit(date: string, clock: string, finish: boolean) {
    if (target?.matches(':disabled')) return
    const choice = kind === 'time' ? clock : kind === 'date' ? date : `${date}T${clock}`
    const lower = typeof min === 'function' ? min() : min
    if (choice < lower || (kind === 'datetime' && !validDateTime(choice))) return
    if (choice !== value) { onChange(choice); notifyInput(target) }
    if (finish) popup.close()
  }
  function show(node: HTMLElement, keyboard: boolean) {
    fromKeyboard.current = keyboard
    if (open && keyboard) panel.current?.querySelector<HTMLElement>('[tabindex="0"]')?.focus()
    else popup.show(node)
  }
  function tab(event: KeyboardEvent) {
    if (event.key !== 'Tab') return
    const stops = panel.current?.querySelectorAll('button:enabled:not([tabindex="-1"])')
    if (stops && event.target === stops[event.shiftKey ? 0 : stops.length - 1]) popup.close()
  }
  return <div className={`field ${className}`}>
    <label id={`${inputId}-label`} htmlFor={inputId}>{label}</label>
    <div className="picker-input" data-popup-anchor="" data-open={open}>
      <input id={inputId} type="text" role="combobox" aria-haspopup="dialog" aria-expanded={open} aria-controls={open ? popup.id : undefined}
        aria-invalid={!!value && !valid} autoComplete="off" spellCheck={false} placeholder={placeholder} value={value} disabled={disabled}
        onClick={e => show(e.currentTarget, false)} onChange={e => { if (open) popup.close(false); onChange(e.target.value) }}
        onKeyDown={e => {
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); show(e.currentTarget, true) }
          if (e.key === 'Tab' && open) popup.close(false)
        }} />
      <button type="button" aria-label={buttonLabel} aria-describedby={`${inputId}-label`} aria-haspopup="dialog"
        aria-expanded={open} aria-controls={open ? popup.id : undefined} disabled={disabled}
        onClick={e => open ? popup.close() : show(e.currentTarget, e.detail === 0)}><Icon size={16} /></button>
    </div>
    {target && <Popup popup={popup} kind={kind} role="dialog" aria-label={buttonLabel} onKeyDown={tab}>
      <div className="picker-layout">
        {kind !== 'time' && <Calendar day={day} minimum={minimum.slice(0, 10)} choose={date => {
          const minTime = date === minimum.slice(0, 10) ? minimum.slice(11) : ''
          const clock = time < minTime ? minTime : time
          commit(date, kind === 'datetime' && !validDateTime(`${date}T${clock}`) ? localMinute(new Date(`${date}T${clock}`)).slice(11) : clock, kind === 'date')
        }} />}
        {kind !== 'date' && <div className="picker-clock">
          <div className="picker-columns">
            <TimeColumn label="小时" value={hour} count={24} enabled={h => h >= floor.slice(0, 2) &&
              (kind === 'time' || validDateTime(`${day}T${h}:59`))}
              onChoose={h => commit(day, `${h}:${minute}` < floor ? floor : `${h}:${minute}`, false)} />
            <TimeColumn label="分钟" value={minute} count={60} enabled={m => `${hour}:${m}` >= floor &&
              (kind === 'time' || validDateTime(`${day}T${hour}:${m}`))}
              onChoose={m => commit(day, `${hour}:${m}`, true)} />
          </div>
          <button type="button" className="picker-done" onClick={() => commit(day, time, true)}>{time}<span>确定</span></button>
        </div>}
      </div>
    </Popup>}
  </div>
}

export const TimePicker = (props: PickerProps) => <Picker kind="time" {...props} />
export const DatePicker = (props: PickerProps) => <Picker kind="date" {...props} />
export const DateTimePicker = (props: DateTimeProps) => <Picker kind="datetime" {...props} />
