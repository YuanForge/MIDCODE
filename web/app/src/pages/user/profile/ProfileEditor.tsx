import { useRef, useState } from 'react'
import { Pencil } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from '@/components/ui/dialog'
import { userApi, type UserProfileResponse } from '@/lib/api/user'

async function crop(file: File) {
  if (!['image/jpeg', 'image/png', 'image/webp'].includes(file.type) || file.size > 5 * 1024 * 1024) {
    throw new Error('请选择 5 MB 以内的 JPG、PNG 或 WebP 图片')
  }
  const picture = await createImageBitmap(file)
  try {
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = 256
    const ctx = canvas.getContext('2d')!
    ctx.fillStyle = '#fff'
    ctx.fillRect(0, 0, 256, 256)
    const size = Math.min(picture.width, picture.height)
    ctx.drawImage(picture, (picture.width - size) / 2, (picture.height - size) / 2, size, size, 0, 0, 256, 256)
    return canvas.toDataURL('image/jpeg', 0.9)
  } finally {
    picture.close()
  }
}

export function ProfileEditor({ profile, onSaved }: { profile: UserProfileResponse; onSaved: () => void }) {
  const picker = useRef<HTMLInputElement>(null)
  const [open, setOpen] = useState(false)
  const [name, setName] = useState('')
  const [avatar, setAvatar] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const renamed = name.trim() !== (profile.username ?? '')
  const changed = avatar !== (profile.avatar ?? '')

  async function choose(file: File) {
    setBusy(true)
    setError('')
    try {
      setAvatar(await crop(file))
    } catch (e) {
      setError(e instanceof DOMException ? '无法读取图片，请重新选择' : (e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  async function save() {
    if (busy || (!renamed && !changed)) return
    setBusy(true)
    setError('')
    try {
      await userApi.updateProfile({
        username: renamed ? name.trim() : undefined,
        avatar: changed ? avatar : undefined,
      })
      setOpen(false)
      onSaved()
      toast.success('个人资料已更新')
    } catch (e) {
      setError(e instanceof Error ? e.message : '保存失败，请重试')
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={next => {
      if (busy) return
      setName(profile.username ?? '')
      setAvatar(profile.avatar ?? '')
      setError('')
      setOpen(next)
    }}>
      <DialogTrigger asChild>
        <Button size='sm' variant='ghost' className='h-7 text-primary'><Pencil className='size-3.5' />编辑资料</Button>
      </DialogTrigger>
      <DialogContent className='sm:max-w-md'>
        <DialogHeader>
          <DialogTitle>编辑个人资料</DialogTitle>
          <DialogDescription>修改用户名后，下次登录请使用新用户名或已绑定的邮箱。</DialogDescription>
        </DialogHeader>
        <div className='flex items-center gap-4'>
          <div className='grid size-16 shrink-0 place-items-center overflow-hidden rounded-md bg-foreground text-xl font-semibold text-background'>
            {avatar ? <img src={avatar} alt='头像预览' /> : (name.trim()[0] || profile.email?.[0] || '?').toUpperCase()}
          </div>
          <div>
            <input hidden ref={picker} type='file' accept='image/png,image/jpeg,image/webp' onChange={e => {
              const file = e.target.files?.[0]
              e.target.value = ''
              if (file) void choose(file)
            }} />
            <Button variant='outline' size='sm' disabled={busy} onClick={() => picker.current?.click()}>更换头像</Button>
            {avatar && <Button variant='ghost' size='sm' disabled={busy} onClick={() => setAvatar('')}>恢复默认</Button>}
            <p className='mt-2 text-xs text-muted-foreground'>JPG、PNG 或 WebP，最大 5 MB，居中裁剪</p>
          </div>
        </div>
        <label className='grid gap-2 text-sm'>用户名
          <Input value={name} disabled={busy} onChange={e => setName(e.target.value)} />
          <span className='text-xs text-muted-foreground'>3–32 位，支持汉字、字母、数字、点、下划线和短横线</span>
        </label>
        {error && <p role='alert' className='text-sm text-destructive'>{error}</p>}
        <DialogFooter>
          <Button variant='outline' disabled={busy} onClick={() => setOpen(false)}>取消</Button>
          <Button disabled={busy || (!renamed && !changed)} onClick={save}>保存修改</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
