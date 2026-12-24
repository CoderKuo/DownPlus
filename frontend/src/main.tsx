import { StrictMode, useLayoutEffect } from 'react'
import { createRoot } from 'react-dom/client'
import { App } from '@/app/App'
import { t, useLocale } from '@/i18n'
import { CompactRoot } from '@/features/compact/CompactRoot'
import { applyAppearance } from '@/features/personal/appearance-store'
import '@/styles/app.css'
import '@/i18n/en-US.css'

function Desktop() {
  const locale = useLocale()
  useLayoutEffect(() => {
    document.documentElement.lang = locale
    document.title = t('Down+ 下载管理器')
  }, [locale])
  // Keep the component identity and all unsaved edits across language changes.
  return <CompactRoot><App /></CompactRoot>
}

applyAppearance()
createRoot(document.getElementById('root')!).render(<StrictMode><Desktop /></StrictMode>)
