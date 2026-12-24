import { LockKeyhole } from 'lucide-react'
import { SpeedUnitSelect } from '@/components/ui/SpeedLimitField'
import { parseSpeedLimit, speedDraft, speedError } from '@/lib/speed'
import type { Source } from '@/lib/links'

export const emptyLogin = { username: '', password: '', hostKey: '' }
export const defaultSharing = { seed: false, ratio: '0', upload: speedDraft() }

export const isRemote = (source?: Source) => source?.kind === 'ftp' || source?.kind === 'ftps' || source?.kind === 'sftp'

export function loginOptions(kind: Source['kind'], login: typeof emptyLogin) {
  const username = login.username.trim()
  const hostKey = kind === 'sftp' ? login.hostKey.trim() : ''
  if (!username && (kind === 'sftp' || login.password)) throw new Error('请填写登录用户名。')
  if (hostKey && !/^SHA256:[a-zA-Z0-9+/]{43}=?$/.test(hostKey)) throw new Error('主机指纹应为 OpenSSH SHA256: 格式。')
  return { ...(username && { username }), ...(hostKey && { hostKey: hostKey.replace(/=$/, '') }) }
}

export function sharingOptions({ seed, ratio, upload }: typeof defaultSharing) {
  const uploadLimit = parseSpeedLimit(upload)
  if (uploadLimit === null) throw new Error(`上传${speedError}`)
  if (seed && (!/^\d+(?:\.\d+)?$/.test(ratio) || Number(ratio) > 10000)) throw new Error('目标分享率应为 0 到 10000 之间的数。')
  return { ...(seed && { seed, seedRatio: Number(ratio) }), ...(uploadLimit && { uploadLimit }) }
}

export function RemoteLogin({ source, login, onChange }: {
  source: Source; login: typeof emptyLogin; onChange: (next: typeof emptyLogin) => void
}) {
  const ssh = source.kind === 'sftp'
  return <fieldset className="remote-login">
    <legend className="sr-only">{source.label} 登录</legend>
    <div className="grid grid-cols-2 gap-3">
      <label className="field">用户名
        <input value={login.username} autoComplete="off" maxLength={256} spellCheck={false}
          placeholder={ssh ? '登录账号' : '留空使用匿名登录'} onChange={event => onChange({ ...login, username: event.target.value, password: '' })} />
      </label>
      <label className="field">密码（可选）
        <input type="password" value={login.password} autoComplete="new-password" placeholder="留空不更改已存密码"
          onChange={event => onChange({ ...login, password: event.target.value })} />
      </label>
    </div>
    <p className="mt-2 flex items-center gap-1.5 text-xs text-muted"><LockKeyhole size={13} />填写密码后，提交时会将其保存到系统凭据库。</p>
    {source.kind === 'ftp' && <p className="mt-1 text-xs text-warning">FTP 不加密传输账号和密码。建议使用 FTPS 或 SFTP。</p>}
    {ssh && <label className="field mt-3">主机指纹（可选）
      <input placeholder="SHA256:…，留空时严格校验 known_hosts" spellCheck={false} value={login.hostKey}
        onChange={event => onChange({ ...login, hostKey: event.target.value })} />
    </label>}
  </fieldset>
}

export function SharingOptions({ value, onChange }: {
  value: typeof defaultSharing; onChange: (next: typeof defaultSharing) => void
}) {
  return <div className="grid grid-cols-2 gap-3">
    <div className="field">
      <label className="choice-line"><input type="checkbox" checked={value.seed}
        onChange={event => onChange({ ...value, seed: event.target.checked })} />下载完成后做种</label>
      {value.seed ? <>
        <input inputMode="decimal" aria-label="目标分享率" value={value.ratio} onChange={event => onChange({ ...value, ratio: event.target.value })} />
        <p className="text-xs font-normal text-muted">目标分享率，0 跟随全局设置</p>
      </> : <p className="text-xs font-normal leading-5 text-muted">下载过程中可能向其他用户上传数据。</p>}
    </div>
    <div className="field">
      <label htmlFor="upload-limit">上传限速</label>
      <div className="speed-field flex">
        <input id="upload-limit" inputMode="decimal" autoComplete="off" value={value.upload.amount}
          aria-describedby="upload-hint" aria-invalid={parseSpeedLimit(value.upload) === null}
          onFocus={event => event.currentTarget.select()}
          onChange={event => onChange({ ...value, upload: { ...value.upload, amount: event.target.value } })} />
        <SpeedUnitSelect label="上传限速单位" value={value.upload.unit}
          onChange={unit => onChange({ ...value, upload: { ...value.upload, unit } })} />
      </div>
      <p id="upload-hint" className="text-xs font-normal text-muted">0 跟随全局设置，最高 10 GiB/s</p>
    </div>
  </div>
}
