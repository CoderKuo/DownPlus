import { expect, type Locator, type Page } from '@playwright/test'
import type { Progress, Snapshot, Task } from '../src/types/task'

export async function openOptions(trigger: Locator) {
  await trigger.click()
  await expect(trigger).toHaveAttribute('aria-expanded', 'true')
  const list = trigger.page().getByRole('listbox')
  await expect(list).toHaveAttribute('id', (await trigger.getAttribute('aria-controls'))!)
  return list.getByRole('option')
}

export async function choose(trigger: Locator, name: string | RegExp) {
  await openOptions(trigger)
  await trigger.page().getByRole('option', { name, exact: typeof name === 'string' }).click()
  await expect(trigger).toHaveAttribute('aria-expanded', 'false')
}

export const base: Task = {
  id: 't1', name: 'notes.pdf', directory: 'C:\\Downloads', url: 'https://example.org/notes.pdf',
  status: 'paused', issue: '', error: '', policy: 'smart', createdAt: 1700000000000, revision: 1,
  speed: 0, total: 10485760, downloaded: 5242880, sha256: '', sha512: '', expectedSHA256: '', expectedSHA512: '',
}

// 仅 Playwright 拦截开发服务器中的运行时模块。生产代码始终走真实 Wails。
export async function openApp(page: Page, tasks: Task[] = [], errors: Record<string, string> = {}, globalSpeedLimit = 0) {
  const calls: [string, ...unknown[]][] = []
  const snapshot: Snapshot = { tasks, sequence: 1, directory: base.directory, globalSpeedLimit }
  let savedSettings: unknown
  await page.exposeFunction('invoke', (method: string, ...args: unknown[]) => {
    calls.push([method, ...args])
    if (errors[method]) throw new Error(errors[method])
    if (method === 'List') return snapshot
    if (method === 'QueueGroups') return []
    if (method === 'CreateQueueGroup') return { id: 'group-1', name: args[0], members: [] }
    if (method === 'PickDirectory') return 'D:\\资料'
    if (method === 'SaveSettings') { savedSettings = args[0]; return }
    if (method === 'Settings') return savedSettings ?? { directory: base.directory, concurrency: 5, locale: 'zh-CN', tray: false, autoStart: false, clipboard: false, autoCategory: false, associations: false, notifications: false, seedRatio: 0, uploadLimit: 0 }
    if (method === 'Details') return { blocks: [], events: [] }
  })
  await page.route(/\/@wailsio\/runtime\/dist\/index\.js|\/@wailsio_runtime\.js/, route => route.fulfill({
    contentType: 'text/javascript',
    body: `
      export const Call = { ByName(method, ...args) {
        if (!method.startsWith('main.TaskService.')) throw new Error('未知服务')
        return window.invoke(method.slice('main.TaskService.'.length), ...args)
      } }
      export const Window = {
        Minimise: () => window.invoke('Minimise'), ToggleMaximise: () => window.invoke('ToggleMaximise'), Close: () => window.invoke('Close')
      }
      export const Events = { On(name, listener) {
        if (!['task:progress', 'desktop:input', 'desktop:resync', 'settings:changed', 'plugin:updated'].includes(name)) throw new Error('未知事件')
        const handler = e => listener({ data: e.detail })
        window.addEventListener(name, handler)
        return () => window.removeEventListener(name, handler)
      } }
    `,
  }))
  await page.goto('/')
  await page.getByText(`共 ${tasks.filter(task => !task.trashed).length} 个任务`, { exact: true }).waitFor({ timeout: 8000 })
  const emit = (progress: Progress) => page.evaluate(detail => {
    window.dispatchEvent(new CustomEvent('task:progress', { detail }))
  }, progress)
  return { calls, snapshot, emit }
}

// Record real Web Animations at creation: a busy runner may miss the whole
// 150 ms transition between a Playwright click and the next assertion.
export function watchMotion(page: Page, selector: string) {
  return page.evaluateHandle(selector => {
    const samples: { start: string; duration: number }[] = []
    const animate = Element.prototype.animate
    Element.prototype.animate = function (frames, options) {
      const animation = animate.call(this, frames, options)
      if (this.matches(selector)) {
        const effect = animation.effect as KeyframeEffect
        samples.push({ start: String(effect.getKeyframes()[0]?.transform), duration: Number(effect.getTiming().duration) })
      }
      return animation
    }
    return samples
  }, selector)
}
