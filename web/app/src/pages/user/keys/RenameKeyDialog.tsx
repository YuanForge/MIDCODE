import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

export function RenameKeyDialog({ open, name, error, saving, onChange, onClose, onSave }: {
  open: boolean
  name: string
  error: string
  saving: boolean
  onChange: (value: string) => void
  onClose: () => void
  onSave: () => void
}) {
  return (
    <Dialog open={open} onOpenChange={(next) => !next && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>修改 API 密钥名称</DialogTitle>
          <DialogDescription>只修改展示名称，不会更换密钥或影响已有调用。</DialogDescription>
        </DialogHeader>
        <label className='flex flex-col gap-2 text-sm font-medium' htmlFor='rename-api-key'>
          密钥名称
          <Input id='rename-api-key' value={name} maxLength={64} disabled={saving} onChange={(event) => onChange(event.target.value)} autoFocus />
        </label>
        {error ? <p className='text-sm text-destructive'>{error}</p> : null}
        <DialogFooter>
          <Button variant='outline' onClick={onClose} disabled={saving}>取消</Button>
          <Button onClick={onSave} disabled={saving || !name.trim()}>{saving ? '保存中…' : '保存'}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
