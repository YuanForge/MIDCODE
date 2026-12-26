import { useState } from 'react'
import { PauseIcon, PlayIcon } from 'lucide-react'
import { toast } from 'sonner'

import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { getApiErrorMessage } from '@/lib/api/http'
import { userApi, type ApiKeyRecord } from '@/lib/api/user'

export function KeyStatusButton({ item, onSaved }: { item: ApiKeyRecord; onSaved: () => void }) {
  const [open, setOpen] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const id = item.id
  if (!id || (!item.is_active && !item.paused_by_user)) return null

  const resume = item.is_active === false
  const action = resume ? '启用' : '停用'
  const Icon = resume ? PlayIcon : PauseIcon
  const name = item.name || '未命名'

  async function save() {
    if (!id || saving) return
    setSaving(true)
    setError('')
    try {
      await userApi.setApiKeyStatus(id, resume)
      setOpen(false)
      toast.success(`已${action}「${name}」`)
      onSaved()
    } catch (err) {
      setError(getApiErrorMessage(err))
    } finally {
      setSaving(false)
    }
  }

  return (
    <AlertDialog open={open} onOpenChange={(next) => {
      if (!saving) {
        setError('')
        setOpen(next)
      }
    }}>
      <AlertDialogTrigger asChild>
        <Button variant='ghost' size='sm' className={resume ? 'text-primary' : 'text-muted-foreground'} aria-label={`${action}密钥 ${name}`}>
          <Icon data-icon='inline-start' />
          {action}
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{action} API 密钥？</AlertDialogTitle>
          <AlertDialogDescription className='break-words'>
            {resume
              ? `启用「${name}」后，持有原密钥的应用可以再次发起请求，原有分组、限额和到期时间不变。`
              : `停用将在 5 秒内生效，此后「${name}」将无法发起新请求。分组、限额和用量记录都会保留，之后可重新启用。`}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {error ? <p role='alert' className='text-sm text-destructive'>{error}</p> : null}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={saving}>取消</AlertDialogCancel>
          <Button disabled={saving} onClick={save}>{saving ? '处理中…' : `确认${action}`}</Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
