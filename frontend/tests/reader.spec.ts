import { expect, test, type Page } from '@playwright/test'
import { base, openApp } from './fixture'

async function readerApp(page: Page, files: Record<string, unknown>) {
  const tasks = Object.keys(files).map(name => ({ ...base, name, id: name, status: 'completed' as const, downloaded: 100, total: 100 }))
  const app = await openApp(page, tasks)
  await page.evaluate(payloads => {
    const bridge = window as unknown as { invoke(method: string, ...args: unknown[]): Promise<unknown> }
    const invoke = bridge.invoke
    bridge.invoke = async (method, ...args) => {
      const response = await invoke(method, ...args)
      if (method === 'ReadTaskPreview') return payloads[String(args[0])]
      return response
    }
  }, files)
  return {
    ...app,
    select: (name: string) => page.getByRole('button', { name: `查看详情：${name}` }).click(),
    region: page.getByRole('region', { name: '本地预览' }),
  }
}

test('只在点击后按任务读取，文本和目录不解析标记、不打开文件', async ({ page }) => {
  const text = '<img src="https://example.invalid/image" onerror="alert(1)">'
  const { region, calls, select } = await readerApp(page, {
    'log.txt': { kind: 'text', text, truncated: true },
    'backup.zip': { kind: 'archive', count: 2, entries: [
      { name: 'notes', size: 0, dir: true }, { name: 'notes/hello.txt', size: 1024, dir: false },
    ] },
  })
  await select('log.txt')
  expect(calls.some(([method]) => method === 'ReadTaskPreview')).toBe(false)
  await region.getByRole('button', { name: '预览文本' }).click()
  await expect(region.locator('pre')).toHaveText(text)
  await expect(region.locator('img,script,iframe')).toHaveCount(0)
  await expect(region).toContainText('仅显示前 128 KiB')
  await region.getByRole('button', { name: '自动换行' }).click()
  await expect(region.getByRole('button', { name: '自动换行' })).toHaveAttribute('aria-pressed', 'false')
  await select('backup.zip')
  await expect(region.locator('pre')).toHaveCount(0)
  await region.getByRole('button', { name: '查看压缩包目录' }).click()
  await expect(region.getByRole('listitem')).toHaveCount(2)
  await expect(region).toContainText('notes/hello.txt')
  await expect(region).toContainText('1 KB')
  await region.getByRole('button', { name: '关闭预览' }).click()
  await expect(region.getByRole('list')).toHaveCount(0)
  expect(calls.filter(([method]) => method === 'ReadTaskPreview')).toEqual([
    ['ReadTaskPreview', 'log.txt', false], ['ReadTaskPreview', 'backup.zip', false],
  ])
  expect(calls.some(([method]) => method === 'OpenFile')).toBe(false)
})

test('图片和音频只使用临时本地数据，关闭后回收，不接受外部地址', async ({ page }) => {
  const wav = Buffer.alloc(1644)
  wav.write('RIFF'); wav.writeUInt32LE(wav.length - 8, 4); wav.write('WAVEfmt ', 8)
  wav.writeUInt32LE(16, 16); wav.writeUInt16LE(1, 20); wav.writeUInt16LE(1, 22)
  wav.writeUInt32LE(8000, 24); wav.writeUInt32LE(16000, 28); wav.writeUInt16LE(2, 32)
  wav.writeUInt16LE(16, 34); wav.write('data', 36); wav.writeUInt32LE(wav.length - 44, 40)
  const { region, select } = await readerApp(page, {
    'cover.png': { kind: 'image', mime: 'image/png', data: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=' },
    'sound.wav': { kind: 'audio', mime: 'audio/wav', data: wav.toString('base64') },
    'fake.jpg': { kind: 'image', mime: 'image/jpeg', data: 'https://example.invalid/image.jpg' },
  })
  await select('cover.png')
  await region.getByRole('button', { name: '预览图片' }).click()
  await expect(region.locator('img')).toHaveAttribute('src', /^blob:/)
  await expect(region).toContainText('1 × 1')
  await region.getByRole('button', { name: '原始尺寸' }).click()
  await expect(region.getByRole('button', { name: '适应宽度' })).toBeVisible()
  await select('sound.wav')
  await region.getByRole('button', { name: '预览音频' }).click()
  const audio = region.locator('audio')
  await expect(audio).toHaveAttribute('src', /^blob:/)
  await expect(audio).toHaveJSProperty('controls', true)
  await expect(audio).toHaveJSProperty('autoplay', false)
  const url = await audio.getAttribute('src')
  await region.getByRole('button', { name: '关闭预览' }).click()
  await expect(audio).toHaveCount(0)
  expect(await page.evaluate(src => fetch(src!).then(() => false, () => true), url)).toBe(true)
  await select('fake.jpg')
  await region.getByRole('button', { name: '预览图片' }).click()
  await expect(region.getByRole('alert')).toContainText('文件已更改')
  await expect(region.locator('img')).toHaveCount(0)
})

// Small two-page document using only vector rectangles. No font, network or
// host PDF plugin is required for either the fixture or the actual reader.
function pdfData() {
  const stream = '0 0 1 rg 0 0 100 120 re f'
  const objects = [
    '<< /Type /Catalog /Pages 2 0 R >>',
    '<< /Type /Pages /Count 2 /Kids [3 0 R 4 0 R] >>',
    ...[1, 2].map(() => '<< /Type /Page /Parent 2 0 R /Resources << >> /MediaBox [0 0 100 120] /Contents 5 0 R >>'),
    `<< /Length ${stream.length} >>\nstream\n${stream}\nendstream`,
  ]
  let file = '%PDF-1.4\n'
  const offsets = objects.map((obj, index) => {
    const start = file.length
    file += `${index + 1} 0 obj\n${obj}\nendobj\n`
    return `${String(start).padStart(10, '0')} 00000 n \n`
  })
  const start = file.length
  file += `xref\n0 6\n0000000000 65535 f \n${offsets.join('')}trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n${start}\n%%EOF\n`
  return Buffer.from(file).toString('base64')
}

test('PDF 使用本地画布逐页预览，不加载文档脚本或浏览器插件', async ({ page }) => {
  const { select, region } = await readerApp(page, { 'book.pdf': { kind: 'pdf', mime: 'application/pdf', data: pdfData() } })
  await select('book.pdf')
  await region.getByRole('button', { name: '预览 PDF' }).click()
  const canvas = region.locator('canvas')
  await expect(canvas).toBeVisible({ timeout: 15000 })
  await expect(region.locator('iframe,object,embed,script')).toHaveCount(0)
  await expect(canvas).toHaveAttribute('aria-label', 'PDF 第 1 页')
  expect(await canvas.evaluate(node => Array.from((node as HTMLCanvasElement).getContext('2d')!.getImageData(2, 2, 1, 1).data))).toEqual([0, 0, 255, 255])
  await region.getByRole('button', { name: '下一页' }).click()
  await expect(canvas).toHaveAttribute('aria-label', 'PDF 第 2 页')
  await expect(canvas).toBeVisible()
  await expect(region.getByRole('button', { name: '下一页' })).toBeDisabled()
  await region.getByRole('button', { name: '关闭预览' }).click()
  await expect(canvas).toHaveCount(0)
})
