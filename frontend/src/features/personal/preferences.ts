import { notify } from '@/stores/view'

type Key = 'downplus.desktop.v1' | 'downplus.activity.v1' | 'downplus.organizer.v1' | 'downplus.appearance.v1' | 'downplus.smart-folders.v1'

export function readPreference(key: Key): unknown {
  try { return JSON.parse(localStorage.getItem(key) ?? 'null') } catch { return null }
}

export function writePreference(key: Key, value: unknown) {
  try {
    localStorage.setItem(key, JSON.stringify(value))
    return true
  } catch {
    notify('无法保存本机偏好，此次修改仅在本次运行中有效。', true)
    return false
  }
}
