import { useEffect, useState } from 'react'
import { create } from 'zustand'
import { setView } from '@/stores/view'
import { readPreference, writePreference } from './preferences'
import { calendar, maxFolders, readFolders, validFolder, type Period, type SmartFolder } from './smart'

const key = 'downplus.smart-folders.v1'
export const useSmart = create(() => ({ folders: readFolders(readPreference(key)), current: '', period: '' as Period }))

export function selectView(current: string, period: Period, folders = useSmart.getState().folders) {
  const previous = useSmart.getState()
  if (previous.current === current && previous.period === period && previous.folders === folders) return
  setView({ selected: new Set(), anchor: null, detail: null, menu: null })
  useSmart.setState({ folders, current, period })
  if (folders !== previous.folders) writePreference(key, folders)
}

export function saveFolder(draft: SmartFolder) {
  const { folders } = useSmart.getState()
  if (!validFolder(draft, folders)) return false
  const item = { ...draft, name: draft.name.trim(), keyword: draft.keyword.trim(), note: draft.note.trim() }
  if (item.id) {
    if (!folders.some(folder => folder.id === item.id)) return false
    selectView(item.id, '', folders.map(folder => folder.id === item.id ? item : folder))
  } else {
    if (folders.length >= maxFolders) return false
    item.id = Array.from(crypto.getRandomValues(new Uint32Array(3))).join('-')
    selectView(item.id, '', [...folders, item])
  }
  return true
}

export function useCalendarDay(active: boolean) {
  const [today, setToday] = useState(() => calendar(new Date()).today[0])
  useEffect(() => {
    if (!active) return
    let timer: number
    function refresh() {
      window.clearTimeout(timer)
      const [day, tomorrow] = calendar(new Date()).today
      setToday(day)
      timer = window.setTimeout(refresh, Math.max(1, tomorrow - Date.now()))
    }
    refresh()
    window.addEventListener('focus', refresh)
    return () => { window.clearTimeout(timer); window.removeEventListener('focus', refresh) }
  }, [active])
  return today
}
