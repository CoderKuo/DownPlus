import { Link2, SearchX } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { allTasks, newTask } from '@/stores/view'

function DownloadIllustration() {
  return <svg width="170" height="126" viewBox="0 0 170 126" fill="none" aria-hidden="true" className="illustration">
    <defs>
      <linearGradient id="page" x2="0" y2="1"><stop stopColor="var(--background)" /><stop offset="1" stopColor="var(--selected)" /></linearGradient>
      <linearGradient id="tray" x2="0" y2="1"><stop stopColor="var(--selected)" /><stop offset="1" stopColor="var(--illustration)" /></linearGradient>
    </defs>
    <ellipse cx="85" cy="108" rx="60" ry="5" fill="var(--selected)" />
    <g stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
      <path d="M28 51h8m-4-4v8m94-27h10m-5-5v10m7 42h6m-3-3v6" />
      <circle cx="42" cy="89" r="2.5" /><circle cx="110" cy="13" r="2" />
      <path d="m42 77 10-20q2-4 7-4h52q5 0 7 4l10 20v12H42Z" fill="var(--illustration)" />
      <rect x="46" y="30" width="55" height="65" rx="7" transform="rotate(-14 46 30)" fill="url(#tray)" />
      <path d="M57 26q0-7 7-7h30l20 19v51H57Z" fill="url(#page)" />
      <path d="M94 19v13c0 4 2 6 6 6h14" fill="var(--selected)" />
      <path d="M85 38v27m-10-10 10 10 10-10" stroke="var(--brand)" strokeWidth="4.5" />
      <path d="M42 78q0-3 3-3h22c5 0 4 10 11 10h14c7 0 6-10 11-10h22q3 0 3 3v18q0 9-9 9H51q-9 0-9-9Z" fill="url(#tray)" />
      <path d="M77 95h16" stroke="var(--brand)" strokeWidth="2.5" />
    </g>
  </svg>
}

export function EmptyState({ filtered, searching }: { filtered: boolean; searching: boolean }) {
  return <div className="empty-state flex flex-1 flex-col items-center justify-center text-center">
    {searching ? <SearchX size={45} className="mb-3 text-muted" strokeWidth={1.35} /> : <DownloadIllustration />}
    <h2>{searching ? '未找到匹配的任务' : filtered ? '此分类下暂无任务' : '还没有下载任务'}</h2>
    <p>{searching ? '试试其他文件名或下载地址。' : filtered ? '你可以在全部任务中查看其他下载。' : '添加下载链接或导入种子，开始第一次下载。'}</p>
    {filtered || searching ? <Button variant="outline" onClick={allTasks}>查看全部任务</Button> :
      <Button variant="outline" className="text-brand" onClick={newTask}><Link2 size={16} />添加下载链接</Button>}
  </div>
}
