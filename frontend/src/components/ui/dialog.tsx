import * as Dialog from '@radix-ui/react-dialog'
import { useState, type FormEvent, type ReactNode } from 'react'
import { CircleAlert, LoaderCircle, X, type LucideIcon } from 'lucide-react'
import { Button, IconButton } from './button'
import { errorText } from '@/lib/utils'
import { setView } from '@/stores/view'

interface DialogProps {
  title: string
  description: string
  Icon: LucideIcon
  children: ReactNode
  submit: string
  disabled?: boolean
  danger?: boolean
  wide?: boolean
  onSubmit: () => Promise<void | false>
}

export function FormDialog({ title, description, Icon, children, submit, disabled, danger, wide, onSubmit }: DialogProps) {
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  function close() { setView({ modal: null }) }
  async function handleSubmit(event: FormEvent) {
    event.preventDefault()
    if (loading || disabled) return
    setLoading(true)
    setError('')
    try {
      if (await onSubmit() !== false) close()
    } catch (error) {
      setError(errorText(error))
    } finally {
      setLoading(false)
    }
  }
  return <Dialog.Root open onOpenChange={open => { if (!open && !loading) close() }}>
    <Dialog.Portal>
      <Dialog.Overlay className="dialog-overlay" />
      <Dialog.Content className="dialog" data-wide={wide} onPointerDownOutside={event => event.preventDefault()}>
        <form onSubmit={handleSubmit} onInput={() => error && setError('')} noValidate>
          <div className="dialog-header flex items-center gap-2.5">
            <Icon size={19} className={danger ? 'text-danger' : 'text-brand'} />
            <Dialog.Title>{title}</Dialog.Title>
            <IconButton label="关闭对话框" className="ml-auto" size="xs" onClick={close} disabled={loading}><X size={17} /></IconButton>
          </div>
          <div className="dialog-body">
            <Dialog.Description className={wide ? 'sr-only' : 'description'}>{description}</Dialog.Description>
            <fieldset disabled={loading}>{children}</fieldset>
          </div>
          {error && <p role="alert" className="form-error flex items-start gap-2"><CircleAlert className="mt-0.5 shrink-0" size={16} />{error}</p>}
          <div className="dialog-footer flex justify-end gap-2.5">
            <Button variant="outline" disabled={loading} onClick={close}>取消</Button>
            <Button type="submit" variant={danger ? 'danger' : 'default'} disabled={loading || disabled}>
              {loading && <LoaderCircle size={15} className="animate-spin" />}{submit}
            </Button>
          </div>
        </form>
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>
}
