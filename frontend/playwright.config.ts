import { chromium, defineConfig } from '@playwright/test'
import { existsSync } from 'node:fs'

const port = 17486
const baseURL = `http://127.0.0.1:${port}`

export default defineConfig({
  testDir: './tests',
  outputDir: './tests/.results',
  reporter: 'list',
  use: {
    baseURL,
    viewport: { width: 1180, height: 760 },
    locale: 'zh-CN',
    colorScheme: 'light',
    contextOptions: { reducedMotion: 'reduce' },
    // 已有完整 Chromium 时无需额外安装 headless shell。
    launchOptions: { executablePath: existsSync(chromium.executablePath()) ? chromium.executablePath() : undefined },
  },
  webServer: {
    command: `pnpm dev --port ${port} --strictPort`,
    env: { DOWNPLUS_E2E: '1' },
    port,
    reuseExistingServer: false,
    timeout: 30000,
  },
})
