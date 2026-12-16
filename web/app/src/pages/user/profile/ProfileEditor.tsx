import { useRef, useState } from 'react'
import { Camera, Check, Pencil, X } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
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

type Props = { profile: UserProfileResponse; onSaved: () => void }

const icon = 'grid size-7 shrink-0 cursor-pointer place-items-center rounded-full text-muted-foreground transition-colors hover:bg-primary/10 hover:text-primary disabled:opacity-50'

export function ProfileName({ profile, onSaved }: Props) {
  const [draft, setDraft] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  if (draft === null) return (
    <>
      <span className='truncate text-xl font-semibold tracking-tight'>{profile.username || '-'}</span>
      <button type='button' className={icon} title='修改用户名' aria-label='修改用户名' onClick={() => setDraft(profile.username ?? '')}>
        <Pencil size={14} />
      </button>
    </>
  )

  async function save(username: string) {
    if (busy || !username) return
    if (username === profile.username) return setDraft(null)
    setBusy(true)
    try {
      await userApi.updateProfile({ username })
      setDraft(null)
      onSaved()
      toast.success('用户名已修改，下次请使用新用户名或绑定邮箱登录')
    } catch (e) {
      toast.error(e instanceof Error ? e.message : '修改失败，请重试')
    } finally {
      setBusy(false)
    }
  }

  return (
    <form className='flex min-w-0 items-center gap-0.5' onSubmit={e => {
      e.preventDefault()
      void save(draft.trim())
    }}>
      <Input autoFocus aria-label='用户名' value={draft} disabled={busy}
        className='h-7 w-44 min-w-0 px-2 font-semibold'
        onFocus={e => e.target.select()} onChange={e => setDraft(e.target.value)}
        onKeyDown={e => {
          if (e.nativeEvent.isComposing) return
          if (e.key === 'Escape') setDraft(null)
        }} />
      <button className={icon} title='保存用户名' aria-label='保存用户名' disabled={busy || !draft.trim()}><Check className='text-primary' size={17} /></button>
      <button type='button' className={icon} title='取消修改' aria-label='取消修改' disabled={busy} onClick={() => setDraft(null)}><X size={16} /></button>
    </form>
  )
}

export function ProfileAvatar({ profile, onSaved }: Props) {
  const picker = useRef<HTMLInputElement>(null)
  const [preview, setPreview] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const initial = Array.from(profile.username || profile.email || '?')[0].toUpperCase()

  async function choose(file: File) {
    setBusy(true)
    try {
      setPreview(await crop(file))
    } catch (e) {
      toast.error(e instanceof DOMException ? '无法读取图片，请重新选择' : (e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  async function save(avatar: string) {
    setBusy(true)
    try {
      await userApi.updateProfile({ avatar })
      setPreview(null)
      onSaved()
      toast.success('头像已更新')
    } catch (e) {
      toast.error(e instanceof Error ? e.message : '保存失败，请重试')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className='group relative size-14 shrink-0'>
      <input hidden ref={picker} type='file' accept='image/png,image/jpeg,image/webp' onChange={e => {
        const file = e.target.files?.[0]
        e.target.value = ''
        if (file) void choose(file)
      }} />
      <button type='button' title='更换头像' aria-label='更换头像' disabled={busy} onClick={() => picker.current?.click()}
        className='relative grid size-full cursor-pointer place-items-center overflow-hidden rounded-md bg-foreground text-xl font-semibold text-background'>
        {profile.avatar ? <img className='size-full' alt='' src={profile.avatar} /> : initial}
        <span className='absolute inset-0 grid place-items-center bg-black/50 text-white opacity-0 transition-opacity hover:opacity-100 group-focus-within:opacity-100'><Camera size={19} /></span>
      </button>
      {profile.avatar && (
        <button type='button' title='恢复默认头像' aria-label='恢复默认头像' disabled={busy} onClick={() => setPreview('')}
          className='absolute -top-2 -right-2 grid size-5 cursor-pointer place-items-center rounded-full bg-background shadow-sm md:opacity-0 md:group-hover:opacity-100 md:group-focus-within:opacity-100 pointer-coarse:opacity-100'>
          <X size={13} />
        </button>
      )}
      <Dialog open={preview !== null} onOpenChange={open => { if (!open && !busy) setPreview(null) }}>
        <DialogContent className='sm:max-w-xs'>
          <DialogHeader>
            <DialogTitle>{preview ? '更换头像' : '恢复默认头像'}</DialogTitle>
            <DialogDescription>{preview ? '请确认裁剪后的头像。' : '将使用用户名首字符作为头像。'}</DialogDescription>
          </DialogHeader>
          <div className='mx-auto grid size-28 place-items-center overflow-hidden rounded-md bg-foreground text-3xl text-background'>
            {preview ? <img src={preview} alt='头像预览' /> : initial}
          </div>
          <DialogFooter>
            <Button variant='outline' disabled={busy} onClick={() => setPreview(null)}>取消</Button>
            <Button disabled={busy} onClick={() => void save(preview ?? '')}>确认</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  )
}
