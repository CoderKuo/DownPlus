import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { setLocale } from '@/i18n'
import { useView } from '@/stores/view'
import { Appearance } from './Appearance'
import { applyAppearance, defaults, readAppearance, saveAppearance, setCompact, useAppearance } from './appearance-store'
import { readPreference } from './preferences'

const key = 'downplus.appearance.v1'
const custom = { accent: '#098d86', radius: 14, background: 'sage' as const, compact: true }
const style = new Map<string, string>()
const saved = new Map<string, string>()

beforeEach(() => {
  style.clear()
  saved.clear()
  vi.stubGlobal('localStorage', { getItem: (key: string) => saved.get(key), setItem: (key: string, data: string) => saved.set(key, data) })
  vi.stubGlobal('document', { documentElement: { dataset: { theme: 'dark' }, style: { setProperty: (k: string, v: string) => style.set(k, v) } } })
  useAppearance.setState(defaults, true)
})

afterEach(() => {
  setLocale('zh-CN')
  vi.unstubAllGlobals()
})

it('外观只信任受控背景、六位十六进制颜色、布尔密度和范围内的整数圆角', () => {
  for (const raw of [null, undefined, true, [], '', { background: 'url(https://example.org)', accent: 'url(x)', radius: '16', compact: 1 },
    { background: 'linear-gradient(red, black)', accent: '#111111; background: red', radius: -1 }, { radius: 17 }, { radius: 6.5 }]) {
    expect(readAppearance(raw)).toEqual(defaults)
  }
  expect(readAppearance({ ...custom, accent: '#098D86', other: 'url(x)' })).toEqual(custom)
  expect(readAppearance({ ...custom, radius: 0 }).radius).toBe(0)
})

it('预览不会写入偏好，退出恢复已保存外观，不影响浅深色开关或任务布局', () => {
  applyAppearance(custom)
  expect(document.documentElement.dataset).toMatchObject({ theme: 'dark', accent: custom.accent, density: 'compact', surface: 'sage' })
  expect(style.get('--personal-radius')).toBe('14px')
  expect(saved.size).toBe(0)
  expect(useAppearance.getState()).toEqual(defaults)
  applyAppearance()
  expect(document.documentElement.dataset).toMatchObject({ theme: 'dark', accent: defaults.accent, density: 'standard', surface: 'classic' })
  expect(style.get('--personal-radius')).toBe('6px')
  expect(saveAppearance(custom)).toBe(true)
  expect(readAppearance(readPreference(key))).toEqual(custom)
  applyAppearance(defaults)
  applyAppearance()
  expect(document.documentElement.dataset.surface).toBe('sage')
  setCompact(false)
  expect(readAppearance(readPreference(key))).toEqual({ ...custom, compact: false })
  expect([...saved.keys()]).toEqual([key])
  saveAppearance(defaults)
  expect(readAppearance(readPreference(key))).toEqual(defaults)
  expect(document.documentElement.dataset.theme).toBe('dark')
})

it('对极端自定义颜色修正对比度，存储失败明确提示且会话中仍生效', () => {
  vi.stubGlobal('localStorage', { setItem() { throw new Error('blocked') } })
  expect(saveAppearance({ ...custom, accent: '#ffffff' })).toBe(false)
  expect(style.get('--personal-light')).not.toBe('rgb(255 255 255)')
  expect(style.get('--personal-dark')).toBe('rgb(255 255 255)')
  expect(useView.getState().notice?.error).toBe(true)
  expect(useAppearance.getState()).toEqual({ ...custom, accent: '#ffffff' })
  applyAppearance({ ...custom, accent: '#000000' })
  expect(style.get('--personal-dark')).not.toBe('rgb(0 0 0)')
  expect(style.get('--personal-light')).toBe('rgb(0 0 0)')
})

it('英文渲染包含准确的控件名称，切换语言不改变预设值', () => {
  const render = () => renderToStaticMarkup(createElement(Appearance))
  expect(render()).toContain('外观与布局')
  setLocale('en-US')
  expect(render()).toContain('aria-label="Custom accent color"')
  expect(render()).toContain('data-surface="mist"')
  expect(render()).not.toMatch(/\p{Script=Han}/u)
})
