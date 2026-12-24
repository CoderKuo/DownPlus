import { useMemo, useState } from 'react'
import { ChevronRight, File, Folder } from 'lucide-react'
import { Select } from '@/components/ui/select'
import { formatBytes } from '@/lib/utils'
import type { TorrentFile } from '@/types/task'

type FolderNode = {
  folders: Map<string, FolderNode>
  files: TorrentFile[]
  descendants: TorrentFile[]
}
function folder(): FolderNode {
  return { folders: new Map(), files: [], descendants: [] }
}

function fileTree(files: TorrentFile[]) {
  const root = folder()
  for (const file of files) {
    let node = root
    node.descendants.push(file)
    // 限制树深度，特别深的子目录仍作为相对路径显示。
    for (const part of file.path.split(/[\\/]/).slice(0, -1).slice(0, 12)) {
      if (!node.folders.has(part)) node.folders.set(part, folder())
      node = node.folders.get(part)!
      node.descendants.push(file)
    }
    node.files.push(file)
  }
  return root
}

export type Priorities = Record<number, number>
export const filePriority = (file: TorrentFile, priorities: Priorities) => priorities[file.index] ?? (file.priority || 2)

export function torrentSelection(files: TorrentFile[], priorities: Priorities) {
  const selectedFiles: number[] = []
  const filePriorities: Priorities = {}
  for (const file of files) {
    const priority = filePriority(file, priorities)
    if (!priority) continue
    selectedFiles.push(file.index)
    if (priority !== 2) filePriorities[file.index] = priority
  }
  if (!selectedFiles.length) throw new Error('请至少选择一个种子文件。')
  return { selectedFiles, filePriorities }
}

interface SelectionProps {
  priorities: Priorities
  onChange: (value: Priorities) => void
}

function ToggleFiles({ files, priorities, onChange, label }: SelectionProps & { files: TorrentFile[]; label: string }) {
  const selected = files.reduce((count, file) => count + Number(filePriority(file, priorities) > 0), 0)
  return <input type="checkbox" aria-label={label} checked={selected === files.length}
    ref={node => { if (node) node.indeterminate = !!selected && selected < files.length }}
    onChange={event => {
      const next = { ...priorities }
      for (const file of files) next[file.index] = event.target.checked ? filePriority(file, priorities) || 2 : 0
      onChange(next)
    }} />
}

function Branch({ node, depth, ...selection }: SelectionProps & { node: FolderNode; depth: number }) {
  const [limit, setLimit] = useState(60)
  const [collapsed, setCollapsed] = useState(() => new Set<string>(
    node.descendants.length > 120 && node.folders.size > 1 ? node.folders.keys() : []))
  const { priorities, onChange } = selection
  const total = node.files.length + node.folders.size
  return <ul>
    {Array.from(node.folders).slice(0, limit).map(([name, folder]) => {
      const open = !collapsed.has(name)
      return <li key={`folder:${name}`}>
        <div className="torrent-entry">
          <ToggleFiles files={folder.descendants} label={`选择目录 ${name}`} {...selection} />
          <button type="button" className="flex min-w-0 flex-1 items-center gap-1.5" aria-expanded={open}
            onClick={() => {
              const next = new Set(collapsed)
              if (open) next.add(name)
              else next.delete(name)
              setCollapsed(next)
            }}>
            <ChevronRight size={13} className={open ? 'rotate-90' : ''} /><Folder size={15} className="text-brand" />
            <span className="truncate" title={name}>{name}</span>
            <span className="ml-auto text-muted">{folder.descendants.length} 项</span>
          </button>
        </div>
        {open && <Branch node={folder} depth={depth + 1} {...selection} />}
      </li>
    })}
    {node.files.slice(0, Math.max(0, limit - node.folders.size)).map(file => {
      const priority = filePriority(file, priorities)
      return <li className="torrent-entry" key={file.index}>
        <label className="flex min-w-0 flex-1 items-center gap-2">
          <ToggleFiles label={`下载 ${file.path}`} files={[file]} {...selection} />
          <File size={14} className="text-muted" />
          <span className="truncate" title={file.path}>{file.path.split(/[\\/]/).slice(depth).join('/')}</span>
        </label>
        <span className="text-muted tabular-nums">{formatBytes(file.size)}</span>
        <Select aria-label={`文件优先级 ${file.path}`} value={priority || 2} disabled={!priority}
          onValueChange={next => onChange({ ...priorities, [file.index]: next })}
          options={[{ value: 3, label: '高' }, { value: 2, label: '普通' }, { value: 1, label: '低' }]} />
      </li>
    })}
    {total > limit && <li><button type="button" className="p-1 text-brand" onClick={() => setLimit(limit + 60)}>显示更多（余 {total - limit} 项）</button></li>}
  </ul>
}

export function TorrentFiles({ files, ...selection }: SelectionProps & { files: TorrentFile[] }) {
  const tree = useMemo(() => fileTree(files), [files])
  const selected = files.filter(file => filePriority(file, selection.priorities))
  return <fieldset className="torrent-files">
    <legend className="sr-only">种子文件</legend>
    <div className="torrent-entry">
      <label className="flex items-center gap-2"><ToggleFiles files={files} label="全选种子文件" {...selection} />全选</label>
      <span className="ml-auto text-muted tabular-nums" aria-live="polite">已选 {selected.length} / {files.length} · {formatBytes(selected.reduce((sum, file) => sum + file.size, 0))}</span>
    </div>
    <div className="torrent-scroll"><Branch node={tree} depth={0} {...selection} /></div>
  </fieldset>
}
