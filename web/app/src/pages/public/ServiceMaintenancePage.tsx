import { useEffect, useRef, useState } from 'react'
import { CheckIcon, CopyIcon, RefreshCwIcon, ServerCrashIcon, UsersIcon } from 'lucide-react'

import { Button } from '@/components/ui/button'
import { publicApi } from '@/lib/api/public'
import {
  clearMaintenanceTriggered,
  getMaintenanceReturnPath,
  MAINTENANCE_QQ_GROUP,
} from '@/lib/maintenance'
import { getRuntimeString } from '@/lib/runtime-env'
import { cn } from '@/lib/utils'

type CopyState = 'idle' | 'copied' | 'failed'

function legacyCopy(text: string): boolean {
  const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  const field = document.createElement('textarea')
  field.value = text
  field.setAttribute('readonly', '')
  field.style.cssText = 'position:fixed;inset-block-start:0;opacity:0'
  document.body.append(field)
  field.select()
  try {
    return document.execCommand('copy')
  } finally {
    field.remove()
    previousFocus?.focus({ preventScroll: true })
  }
}

function formatCheckTime(date: Date): string {
  return date.toLocaleTimeString('zh-CN', {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  })
}

export function ServiceMaintenancePage({
  onRecheck,
  onRecovered,
}: {
  onRecheck?: () => Promise<boolean>
  onRecovered?: (targetPath: string) => Promise<void> | void
}) {
  const siteName = getRuntimeString('site_name', 'MidCode')
  const [checking, setChecking] = useState(false)
  const [checkNotice, setCheckNotice] = useState('')
  const [copyState, setCopyState] = useState<CopyState>('idle')
  const [copyAnnouncement, setCopyAnnouncement] = useState('')
  const copyTimerRef = useRef<number | null>(null)
  const lastCopyMessageRef = useRef('')

  useEffect(() => {
    document.title = `服务维护中 · ${siteName}`
  }, [siteName])

  useEffect(() => () => {
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current)
    }
  }, [])

  function announceCopy(ok: boolean) {
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current)
    }
    let message = ok ? `已复制 QQ 群号 ${MAINTENANCE_QQ_GROUP}` : '复制失败，请手动选中群号复制'
    if (message === lastCopyMessageRef.current) {
      message += '\u00A0'
    }
    lastCopyMessageRef.current = message

    setCopyState(ok ? 'copied' : 'failed')
    setCopyAnnouncement('')
    requestAnimationFrame(() => {
      setCopyAnnouncement(message)
    })

    copyTimerRef.current = window.setTimeout(() => {
      setCopyState('idle')
      setCopyAnnouncement('')
      copyTimerRef.current = null
    }, 2400)
  }

  async function handleCopyGroup() {
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(MAINTENANCE_QQ_GROUP)
      } else if (!legacyCopy(MAINTENANCE_QQ_GROUP)) {
        throw new Error('copy failed')
      }
      announceCopy(true)
    } catch {
      if (legacyCopy(MAINTENANCE_QQ_GROUP)) {
        announceCopy(true)
      } else {
        announceCopy(false)
      }
    }
  }

  async function handleRecheck() {
    if (checking) return
    setChecking(true)
    setCheckNotice('')
    const targetPath = getMaintenanceReturnPath(window.location.search)

    try {
      const recovered = onRecheck
        ? await onRecheck()
        : await publicApi.getSettings().then(() => true).catch(() => false)

      if (recovered) {
        if (window.location.pathname + window.location.search + window.location.hash !== targetPath) {
          window.history.replaceState(null, '', targetPath)
        }
        if (onRecovered) {
          await onRecovered(targetPath)
        } else {
          window.location.replace(targetPath)
          return
        }
        clearMaintenanceTriggered()
        return
      }
      setCheckNotice(`${formatCheckTime(new Date())} 检测：服务暂未恢复，请稍后重试或前往 QQ 群 ${MAINTENANCE_QQ_GROUP} 查看最新通知。`)
    } finally {
      setChecking(false)
    }
  }

  return (
    <main className="flex min-h-svh items-center justify-center bg-background px-4 py-10 text-foreground sm:px-6">
      <div className="w-full max-w-md rounded-xl border border-border bg-card p-6 sm:p-8">
        <div className="flex items-center justify-between gap-3 border-b border-border pb-4">
          <div className="flex items-center gap-2.5">
            <img
              src="/midcode-icon.png"
              alt=""
              width={24}
              height={24}
              className="size-6 rounded-md object-contain"
              onError={(event) => { event.currentTarget.hidden = true }}
            />
            <span className="text-sm font-semibold tracking-tight text-foreground">{siteName}</span>
          </div>
          <span className="inline-flex items-center gap-1.5 rounded-full border border-warning/30 bg-warning/10 px-2.5 py-0.5 text-xs font-medium text-warning">
            <ServerCrashIcon className="size-3.5" aria-hidden="true" />
            服务维护中
          </span>
        </div>

        <div className="mt-6" role="alert">
          <h1
            id="maintenance-heading"
            className="text-xl leading-7 font-semibold tracking-tight text-foreground"
          >
            服务暂时不可用
          </h1>
          <p className="mt-2.5 text-sm leading-6 text-muted-foreground">
            当前数据库服务器连接异常，我们正在紧急排查和恢复中。最新恢复进展及临时公告将第一时间在官方 QQ 群同步，请进群关注。
          </p>
        </div>

        <div className="mt-6 rounded-xl border border-border bg-muted/60 p-4">
          <div className="flex items-center gap-2 text-xs font-medium text-muted-foreground">
            <UsersIcon className="size-3.5 text-primary" aria-hidden="true" />
            <span>官方通知 QQ 群</span>
          </div>

          <div className="mt-3 flex flex-wrap items-center justify-between gap-3">
            <p
              id="maintenance-qq-group"
              className="font-mono text-2xl leading-none font-bold tracking-wider text-foreground tabular-nums select-all"
            >
              {MAINTENANCE_QQ_GROUP}
            </p>

            <Button
              type="button"
              variant="outline"
              onClick={() => void handleCopyGroup()}
              data-copied={copyState === 'copied' ? '' : undefined}
              data-failed={copyState === 'failed' ? '' : undefined}
              className={cn(
                'min-h-10 min-w-[104px] px-4 text-sm font-medium',
                copyState === 'copied' && 'border-success/40 text-success',
              )}
            >
              {copyState === 'copied' ? (
                <CheckIcon className="size-4" aria-hidden="true" />
              ) : (
                <CopyIcon className="size-4" aria-hidden="true" />
              )}
              <span>{copyState === 'copied' ? '已复制' : '复制群号'}</span>
            </Button>
          </div>

          <p className="mt-3 text-xs leading-5 text-muted-foreground">
            打开 QQ 搜索群号 <span className="font-mono font-medium text-foreground">{MAINTENANCE_QQ_GROUP}</span> 加入交流群，服务恢复后将在群内第一时间通知。
          </p>

          <p
            role="status"
            aria-live="polite"
            className={cn(
              'mt-2 min-h-4 text-xs transition-opacity duration-150',
              copyAnnouncement ? 'opacity-100' : 'opacity-0',
              copyState === 'failed' ? 'text-destructive' : 'text-success',
            )}
          >
            {copyAnnouncement}
          </p>
        </div>

        <div className="mt-6 flex flex-col gap-3">
          <Button
            type="button"
            onClick={() => void handleRecheck()}
            disabled={checking}
            className="h-10 w-full text-sm font-medium"
          >
            <RefreshCwIcon
              className={cn('size-4', checking && 'animate-spin')}
              aria-hidden="true"
            />
            <span>{checking ? '正在检测服务状态…' : '重新检测并进入'}</span>
          </Button>

          <p
            role="status"
            aria-live="polite"
            className={cn(
              'min-h-5 text-center text-xs leading-5 text-muted-foreground',
              !checkNotice && 'sr-only',
            )}
          >
            {checkNotice}
          </p>
        </div>
      </div>
    </main>
  )
}
