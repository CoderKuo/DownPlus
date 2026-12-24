import { fileURLToPath, URL } from 'node:url'
import react from '@vitejs/plugin-react'
import tailwind from '@tailwindcss/vite'
import { defineConfig } from 'vitest/config'
import { localePlugin } from './src/i18n/transform'

export default defineConfig({
  plugins: [localePlugin(), react(), tailwind()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  // Keep each browser run on a single module graph, even when a file is saved during a test.
  server: process.env.DOWNPLUS_E2E === '1' ? { hmr: false, watch: null } : undefined,
  build: { target: 'es2022' },
  test: { include: ['src/**/*.test.ts'] },
})
