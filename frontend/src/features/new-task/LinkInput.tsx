import { useRef, useState } from 'react'
import { FileUp, FilePlus2, ScanSearch, LoaderCircle } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { linkError, maxLinks, readLinksFile, type parseLinks } from '@/lib/links'
import { errorText } from '@/lib/utils'
import { LinkCheck } from './LinkCheck'

interface LinkProps {
  links: ReturnType<typeof parseLinks>
  onChange: (text: string) => void
  importing: boolean
  onImporting: (busy: boolean) => void
  onTorrent: () => void
  onResolve: () => void
  resolving: boolean
  resolved: boolean
}

export function LinkInput({ links, onChange, importing, onImporting, onTorrent, onResolve, resolving, resolved }: LinkProps) {
  const fileInput = useRef<HTMLInputElement>(null)
  const [error, setError] = useState('')
  const { text, urls, duplicates, overflowLine } = links
  const invalid = text.trim() ? linkError(links) : ''
  async function importFile(file: File) {
    onImporting(true)
    setError('')
    try {
      const contents = await readLinksFile(file)
      onChange(text && !text.endsWith('\n') ? `${text}\n${contents}` : text + contents)
    } catch (error) {
      setError(errorText(error))
    } finally {
      onImporting(false)
    }
  }
  return <div className="field">
    <div className="flex items-center justify-between">
      <label htmlFor="download-links">下载地址</label>
      <div className="flex items-center gap-2">
        <Button variant="ghost" size="sm" className="import-links" disabled={importing || !!text.trim()}
          title={text.trim() ? '请清空下载地址后单独导入种子' : '选择本地 .torrent 文件'} onClick={() => { setError(''); onTorrent() }}>
          <FilePlus2 size={14} />导入种子
        </Button>
        <Button variant="ghost" size="sm" className="import-links" disabled={importing} title="追加 UTF-8 文本中的链接，最大 256 KiB"
          onClick={() => fileInput.current?.click()}><FileUp size={14} />导入 TXT</Button>
        <Button variant="ghost" size="sm" className="import-links inspect-link" disabled={importing || resolving || urls.length !== 1 || !!invalid}
          title="解析单个地址，检查文件大小和可选资源" onClick={onResolve}>
          {resolving ? <LoaderCircle size={14} className="animate-spin" /> : <ScanSearch size={14} />}
          {resolving ? '解析中…' : resolved ? '重新解析' : '解析链接'}
        </Button>
      </div>
      <input hidden type="file" ref={fileInput} accept=".txt,text/plain" aria-label="选择 TXT 文件"
        onChange={event => {
          const file = event.target.files?.[0]
          event.target.value = ''
          if (file) void importFile(file)
        }} />
    </div>
    <textarea id="download-links" autoFocus rows={3} wrap="off" spellCheck={false} autoComplete="off" readOnly={importing}
      placeholder="粘贴 HTTP(S)、FTP(S)、SFTP、磁力链接或种子哈希等" value={text} aria-describedby="link-summary" aria-invalid={!!invalid}
      onChange={event => { setError(''); onChange(event.target.value) }}
      onKeyDown={event => {
        if (event.key === 'Enter' && (event.ctrlKey || event.metaKey) && !event.nativeEvent.isComposing) {
          event.preventDefault()
          event.currentTarget.form?.requestSubmit()
        }
      }} />
    <div id="link-summary" className="link-summary" aria-live="polite">
      <div className="flex items-center justify-between">
        <span>{urls.length === 1 && <span className="protocol">{links.sources[0]?.label}</span>}每行一个链接，最多 {maxLinks} 个</span>
        <span>{duplicates > 0 && `已去重 ${duplicates} 个 · `}<b data-overflow={!!overflowLine}>有效 {urls.length} 个</b></span>
      </div>
      {invalid && <p className="mt-1 text-danger">{invalid.split('。')[0]}。</p>}
      {error && <p className="mt-1 text-danger" role="alert">{error}</p>}
    </div>
    {urls.length > 0 && <LinkCheck links={urls} />}
  </div>
}
