import { useId, useLayoutEffect, useRef, useState, type AriaAttributes, type KeyboardEvent, type ReactNode } from 'react'
import { Check, ChevronDown } from 'lucide-react'
import { notifyInput, Popup, revealOption, usePopup } from './popup'

interface Option<T> { value: T; label: string; disabled?: boolean }
interface SelectProps<T> extends Pick<AriaAttributes, 'aria-label' | 'aria-describedby' | 'aria-invalid'> {
  value: T
  options: readonly Option<T>[]
  onValueChange: (value: T) => void
  id?: string
  name?: string
  disabled?: boolean
  placeholder?: string
  className?: string
  icon?: ReactNode
  variant?: 'field' | 'compact' | 'embedded'
}

// DOM focus stays on the button. Moving the active descendant never commits a
// network request (e.g. changing connections) until the user chooses a row.
export function Select<T extends string | number>({ value, options, onValueChange, id, name, disabled,
  placeholder, className = '', icon, variant = 'field', ...aria }: SelectProps<T>) {
  const popup = usePopup()
  const triggerId = useId()
  const [cursor, setCursor] = useState<T>()
  const search = useRef({ text: '', at: 0 })
  const selected = options.find(o => o.value === value)
  const first = options.find(o => !o.disabled)
  const current = selected && !selected.disabled ? selected : first
  const active = options.find(o => o.value === cursor && !o.disabled) ?? current
  const index = options.findIndex(o => o === active)
  const optionId = (i: number) => `${popup.id}-${i}`
  const { open, target, panel } = popup
  useLayoutEffect(() => {
    if (open) revealOption(panel.current?.children[index] as HTMLElement | undefined)
  }, [open, index, panel])

  function show(node: HTMLButtonElement, option = current) {
    search.current.text = ''
    setCursor(option?.value)
    node.focus({ preventScroll: true })
    popup.show(node)
  }
  function choose(option: Option<T> | undefined) {
    if (!option || option.disabled || target?.matches(':disabled')) return
    popup.close()
    if (option.value !== value) {
      onValueChange(option.value)
      notifyInput(target)
    }
  }
  function keys(event: KeyboardEvent<HTMLButtonElement>) {
    if (event.nativeEvent.isComposing || event.ctrlKey || event.metaKey) return
    const { key, currentTarget } = event
    if (key === 'Tab') {
      if (open) popup.close(false)
      return
    }
    if (key === 'Enter' || key === ' ') {
      event.preventDefault()
      if (!event.repeat) open ? choose(active) : show(currentTarget)
      return
    }
    let next: Option<T> | undefined
    if (key === 'ArrowDown' || key === 'ArrowUp') {
      const step = key === 'ArrowDown' ? 1 : -1
      if (!open) next = current
      else for (let i = index + step; options[i]; i += step) {
        if (!options[i]!.disabled) { next = options[i]; break }
      }
    } else if (key === 'Home') next = first
    else if (key === 'End') next = [...options].reverse().find(o => !o.disabled)
    else if (key.length === 1 && !event.altKey) {
      const now = performance.now()
      const prefix = open && now - search.current.at < 650 ? search.current.text : ''
      const letter = key.toLocaleLowerCase()
      const text = prefix === letter ? letter : prefix + letter
      const start = index + (text.length === 1 ? 1 : 0)
      for (let i = 0; i < options.length; i++) {
        const option = options[(start + i) % options.length]!
        if (!option.disabled && option.label.toLocaleLowerCase().startsWith(text)) { next = option; break }
      }
      if (!open && next) show(currentTarget, next)
      search.current = { at: now, text }
    } else return
    event.preventDefault()
    if (next && !open && key.length !== 1) show(currentTarget, next)
    else if (next) setCursor(next.value)
  }

  return <>
    <button id={id ?? triggerId} type="button" role="combobox" {...aria} disabled={disabled || !first}
      className={`select-trigger ${className}`} data-variant={variant} data-open={open} value={value}
      aria-expanded={open} aria-haspopup="listbox" aria-controls={open ? popup.id : undefined}
      aria-activedescendant={open && active ? optionId(index) : undefined}
      onKeyDown={keys} onClick={e => open ? popup.close() : show(e.currentTarget)}>
      {icon}<span className="select-caption" title={selected?.label}>{selected?.label ?? placeholder}</span>
      <ChevronDown aria-hidden size={14} className="select-caret" />
    </button>
    {name && <input type="hidden" name={name} disabled={disabled} value={value} />}
    {target && <Popup popup={popup} kind="select" role="listbox" aria-labelledby={id ?? triggerId}
      onMouseDown={e => e.preventDefault()}>
      {options.map((option, i) => <div key={option.value} id={optionId(i)} role="option"
        aria-selected={option === selected} aria-disabled={option.disabled} data-active={i === index}
        onClick={() => choose(option)}>
        <span>{option.label}</span>{option === selected && <Check size={15} aria-hidden />}
      </div>)}
    </Popup>}
  </>
}
