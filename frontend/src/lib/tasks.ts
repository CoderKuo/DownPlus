import type { Issue, Policy, Status, Task } from '@/types/task'

export const taskFilters = {
  all: '全部任务', downloading: '正在下载', queued: '等待下载', paused: '已暂停',
  needs_action: '待处理', failed: '下载失败', completed: '已完成', seeding: '正在做种', cancelled: '已取消',
}
export const categories = {
  video: '视频', audio: '音频', image: '图片', document: '文档', archive: '压缩包', other: '其他',
}
export type Category = keyof typeof categories
export const filters = { ...taskFilters, ...categories, trash: '回收站' }
export type Filter = keyof typeof filters

const extensions = new Map<string, Category>()
function register(category: Category, list: string) {
  for (const extension of list.split(' ')) extensions.set(extension, category)
}
register('video', 'mp4 mov mkv avi webm mpg mpeg m4v wmv flv ts m2ts rmvb 3gp')
register('audio', 'mp3 wav ogg flac m4a aac wma opus aiff ape alac')
register('image', 'jpg jpeg png webp svg gif bmp tiff tif heic avif ico psd')
register('document', 'pdf doc docx txt md rtf xls xlsx csv ppt pptx epub mobi odt ods odp')
register('archive', 'zip 7z tar gz rar bz2 xz tgz zst tbz2 txz cab')

export function categoryOf(name: string): Category {
  const point = name.lastIndexOf('.')
  return point > 0 ? extensions.get(name.slice(point + 1).toLowerCase()) ?? 'other' : 'other'
}

export function protocolOf(task: Task) {
  if (task.bt || /^(magnet|torrent):/i.test(task.url)) return 'bt'
  if (/^https?:/i.test(task.url)) {
    return /\.(mpd|m3u8)$/i.test(task.url.split(/[?#]/, 1)[0]!) ? 'media' : 'http'
  }
  return 'file'
}

export const priorityName = (value = 0) => value > 0 ? '高' : value < 0 ? '低' : '普通'

export const statusNames: Record<Status, string> = {
  queued: '排队中', connecting: '连接中', downloading: '下载中', verifying: '校验中', pausing: '暂停中',
  paused: '已暂停', failed: '下载失败', needs_action: '待处理', retry_wait: '等待重试', completed: '已完成',
  seeding: '做种中', processing: '处理中', scheduled: '定时等待', cancelled: '已取消',
}

export const routeNames = { direct: '直连', system: 'Windows 系统代理', environment: '环境变量代理' } as const
export const policies = {
  smart: { name: '智能', description: '自动判断能否安全续传。无法确认时，由你决定是否继续。' },
  strict: { name: '严格', description: '仅在能确认文件一致时续传，不允许冒险继续。' },
  relaxed: { name: '宽松', description: '放宽续传条件，可能增加文件损坏的风险。建议填写校验值。' },
} satisfies Record<Policy, { name: string; description: string }>

export const reasons: Record<Issue, string> = {
  '': '',
  conflict: '文件内容冲突，新地址的资源与原文件不一致。请更换地址或重新下载。',
  uncertain: '无法确认远端文件与已有数据一致。建议先重新校验或更换下载地址。',
  range: '服务器不支持从当前进度续传。请更换下载地址或重新下载。',
  auth: '下载地址已失效或需要授权。请更新为可用的地址。',
  missing: '找不到本地临时文件。请重新定位原临时文件。',
  digest: '文件校验未通过。请确认下载来源与预期校验值。',
  proxy: '请检查代理设置后重试。',
  certificate: '无法验证服务器证书。',
  network: '网络连接异常，请检查连接。',
  io: '无法读写本地文件，请检查目录和可用空间。',
  torrent: '种子或文件选择无效。',
  media: '请检查媒体清单或本机媒体工具。',
  ffmpeg: '请检查媒体清单或本机媒体工具。',
  expired: '媒体地址已失效。',
  protected: '不支持受保护的媒体。',
}

export function groupFor(status: Status): Exclude<keyof typeof taskFilters, 'all'> {
  if (status === 'connecting' || status === 'verifying' || status === 'pausing' || status === 'processing') return 'downloading'
  if (status === 'retry_wait' || status === 'scheduled') return 'queued'
  return status
}

export function progressOf(task: Task) {
  if (task.status === 'completed' || task.status === 'seeding') return 100
  if (task.total < 0) return null
  if (!task.total) return 0
  return Math.min(100, Math.floor(task.downloaded * 1000 / task.total) / 10)
}

export function remaining(task: Task) {
  if (task.status !== 'downloading' || task.speed <= 0 || task.total < 0) return '—'
  const seconds = Math.ceil(Math.max(0, task.total - task.downloaded) / task.speed)
  if (seconds < 60) return `${seconds} 秒`
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes} 分 ${seconds % 60} 秒`
  return `${Math.floor(minutes / 60)} 小时 ${minutes % 60} 分`
}

export type TaskAction = 'Pause' | 'Resume' | 'Retry' | 'OpenFolder' | 'Relocate' | 'Recheck'
  | 'Keep' | 'UpdateURL' | 'SetPolicy' | 'TryResume' | 'Restart' | 'Remove'
  | 'Cancel' | 'Rename' | 'SetPriority' | 'Schedule' | 'Trash' | 'Restore' | 'RemoveWithFile'
  | 'OpenFile' | 'CopyURL' | 'SetSpeedLimit'
  | 'FinishSeeding'

// 行按钮、简版菜单与详情的常用操作；额外管理操作见 menuActionsFor。
export function actionsFor(task: Task): TaskAction[] {
  const { status, issue, policy } = task
  if (task.trashed) return ['Restore', 'Remove']
  if (status === 'completed') return ['OpenFolder', 'Restart', 'Remove']
  if (status === 'pausing') return ['OpenFolder']
  if (status === 'seeding' && task.seed && protocolOf(task) === 'bt') return ['Pause', 'FinishSeeding', 'OpenFolder']
  if (status === 'scheduled') return ['Resume', 'Pause', 'OpenFolder']
  if (status === 'cancelled') return ['Resume', 'OpenFolder', 'Restart', 'Remove']
  if (status !== 'paused' && status !== 'failed' && status !== 'needs_action') return ['Pause', 'OpenFolder']

  const actions: TaskAction[] = []
  const blocked = issue && !['network', 'proxy', 'certificate', 'io'].includes(issue)
  if (!blocked && status === 'paused') actions.push('Resume')
  if (!blocked && status === 'failed') actions.push('Retry')
  if (status === 'needs_action' && protocolOf(task) !== 'http' && !['digest', 'conflict', 'protected', 'range', 'uncertain'].includes(issue)) actions.push('Retry')
  if (protocolOf(task) === 'http') {
    if (issue === 'missing') actions.push('Relocate')
    actions.push('UpdateURL', 'Recheck')
    if (issue !== 'missing') actions.push('Relocate')
    if (status === 'needs_action' && issue === 'uncertain' && policy !== 'strict') actions.push('TryResume')
    actions.push('SetPolicy')
  }
  if (status === 'needs_action' || blocked) actions.push('Keep')
  actions.push('OpenFolder', 'Restart', 'Remove')
  return actions
}

// 右键、批量操作和提交确认共用状态约束。后端仍负责最终判定。
export function menuActionsFor(task: Task): TaskAction[] {
  const actions = actionsFor(task)
  const { status } = task
  const bt = protocolOf(task) === 'bt'
  if (task.trashed) {
    if (!bt) actions.push('RemoveWithFile')
    return actions
  }
  const stopped = actions.includes('Remove')
  const menu = actions.filter(action => action !== 'Restart' && action !== 'Remove') as TaskAction[]
  if (!bt && status === 'completed') menu.unshift('OpenFile')
  menu.push('CopyURL')
  if (stopped && !bt) menu.push('Rename')
  if (status !== 'pausing' && status !== 'completed') {
    menu.push('SetPriority', 'SetSpeedLimit')
    if (stopped || groupFor(status) === 'queued') menu.push('Schedule')
    if (status !== 'cancelled') menu.push('Cancel')
  }
  if (stopped) {
    menu.push('Restart', 'Trash', 'Remove')
    if (!bt) menu.push('RemoveWithFile')
  }
  return menu
}
