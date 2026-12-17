import { useEffect, useState, useSyncExternalStore, type ReactNode } from 'react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { acceptAgreement, logoutUser, resumeSession, sessionState, subscribeSession } from '@/lib/auth/session'
import { getApiErrorMessage } from '@/lib/api/http'
import { SiteLoadingScreen } from './SiteLoadingScreen'
import { MarkdownDocument } from './MarkdownDocument'

export function SessionGate({ children }: { children: ReactNode }) {
  const state = useSyncExternalStore(subscribeSession, sessionState)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => { void resumeSession() }, [])

  async function respond(accept: boolean) {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      if (accept) await acceptAgreement()
      else {
        await logoutUser()
        window.location.replace('/login')
      }
    } catch (err) {
      setError(getApiErrorMessage(err))
    } finally { setBusy(false) }
  }

  if (state === 'loading') return <SiteLoadingScreen />
  if (state === 'failed') return (
    <main className='flex min-h-dvh flex-col items-center justify-center gap-4'>
      <p role='alert'>暂时无法恢复登录，请检查网络后重试。</p>
      <Button onClick={() => void resumeSession()}>重试</Button>
      <Button variant='ghost' onClick={() => void respond(false)}>退出登录</Button>
      {error && <p role='alert'>{error}</p>}
    </main>
  )
  if (state === 'ready') return children
  const { content, url } = state.agreement
  return (
    <Dialog open>
      <DialogContent showCloseButton={false} className='flex max-h-[90dvh] flex-col sm:max-w-2xl'>
        <DialogHeader>
          <DialogTitle>请确认用户协议</DialogTitle>
          <DialogDescription>仅首次登录或协议更新时需要确认。</DialogDescription>
        </DialogHeader>
        <div key={state.agreement.version} className='min-h-0 overflow-auto rounded-xl border p-4'>
          {content ? <MarkdownDocument content={content} /> : (
            <a href={url} className='text-brand underline' target='_blank' rel='noreferrer'>阅读《用户协议》</a>
          )}
        </div>
        {error && <p role='alert' className='text-destructive'>{error}</p>}
        <div className='flex justify-end gap-2'>
          <Button variant='outline' disabled={busy} onClick={() => void respond(false)}>暂不同意</Button>
          <Button disabled={busy} onClick={() => void respond(true)}>同意并继续</Button>
        </div>
      </DialogContent>
    </Dialog>
  )
}
