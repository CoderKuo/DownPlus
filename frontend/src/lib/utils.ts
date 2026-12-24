import { clsx, type ClassValue } from 'clsx'
import { twMerge } from 'tailwind-merge'

export const cn = (...classes: ClassValue[]) => twMerge(clsx(classes))

export function errorText(error: unknown) {
  if (error instanceof Error && error.message) return error.message
  if (typeof error === 'string' && error.trim()) return error
  return '操作失败，请稍后重试。'
}

export function formatBytes(bytes: number): string {
  if (bytes < 0) return '未知大小'
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  let unit = 0
  while (bytes >= 1024 && unit < units.length - 1) {
    bytes /= 1024
    unit++
  }
  return `${Number(bytes.toFixed(unit ? 1 : 0))} ${units[unit]}`
}

export function sourceHost(url: string) {
  try {
    return new URL(url).host
  } catch {
    return ''
  }
}

export function parseDownloadURL(value: string) {
  // URL 构造器会自动修复多余斜杠和空用户名，但这些地址后端无法接受。
  if (!/^https?:\/\/[^/?#@]+(?:[/?#]|$)/i.test(value) || /[\s\\\x00-\x1f\x7f]/.test(value)) return null
  if (/^[^?]*%(?![\da-f]{2})|^[^#]*#.*%(?![\da-f]{2})/i.test(value)) return null
  try {
    const url = new URL(value)
    return url.hostname && !url.username && !url.password ? url : null
  } catch {
    return null
  }
}

export function validateURL(value: string) {
  return parseDownloadURL(value) ? '' : '请输入不含账号和密码的 HTTP 或 HTTPS 下载地址。'
}

export function suggestedName(url: string) {
  try {
    const name = decodeURIComponent(new URL(url).pathname.split('/').pop() ?? '')
    return /[<>:"/\\|?*]/.test(name) ? '' : name
  } catch {
    return ''
  }
}

export function validateHashes(sha256: string, sha512: string) {
  if (sha256 && !/^[a-f0-9]{64}$/i.test(sha256)) return 'SHA-256 应为 64 位十六进制字符。'
  if (sha512 && !/^[a-f0-9]{128}$/i.test(sha512)) return 'SHA-512 应为 128 位十六进制字符。'
  return ''
}
