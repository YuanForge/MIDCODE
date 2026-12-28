import type { ReactNode } from 'react'
import { lazy, Suspense, useEffect, useLayoutEffect, useSyncExternalStore } from 'react'
import { RouterProvider } from 'react-router-dom'
import { Toaster } from 'sonner'

import { router } from '@/app/router'
import { SiteLoadingScreen } from '@/components/shared/SiteLoadingScreen'
import { SessionGate } from '@/components/shared/SessionGate'
import { TooltipProvider } from '@/components/ui/tooltip'
import { SiteSettingsProvider, useSiteSettings } from '@/hooks/use-site-settings'
import { finishCaptcha, getCaptchaRequest, subscribeCaptcha } from '@/lib/auth/captcha'
import {
  getMaintenanceTriggered,
  isMaintenancePath,
  subscribeMaintenanceMode,
  triggerMaintenanceRedirect,
} from '@/lib/maintenance'
import { ServiceMaintenancePage } from '@/pages/public/ServiceMaintenancePage'

const CaptchaDialog = lazy(() => import('@/components/shared/CaptchaDialog').then(m => ({ default: m.CaptchaDialog })))

function CaptchaHost() {
  const request = useSyncExternalStore(subscribeCaptcha, getCaptchaRequest, () => null)
  useEffect(() => {
    let path = router.state.location.pathname
    return router.subscribe(state => {
      if (state.location.pathname !== path) {
        path = state.location.pathname
        finishCaptcha()
      }
    })
  }, [])
  return request ? <Suspense fallback={<div role="status" className="fixed inset-0 flex items-center justify-center bg-background/90">正在加载安全验证…</div>}><CaptchaDialog /></Suspense> : null
}

function SiteSettingsGate({ children }: { children: ReactNode }) {
  const { status, recheck } = useSiteSettings()
  const maintenanceTriggered = useSyncExternalStore(
    subscribeMaintenanceMode,
    getMaintenanceTriggered,
    () => false,
  )
  const onMaintenanceUrl = typeof window !== 'undefined' && isMaintenancePath(window.location.pathname)

  useLayoutEffect(() => {
    if (status === 'error') {
      triggerMaintenanceRedirect()
    }
  }, [status])

  async function handleRecovered(targetPath: string) {
    await router.navigate(targetPath, { replace: true })
  }

  if (status === 'error' || maintenanceTriggered) {
    return <ServiceMaintenancePage onRecheck={recheck} onRecovered={handleRecovered} />
  }
  if (status === 'loading') {
    if (onMaintenanceUrl) return <ServiceMaintenancePage onRecheck={recheck} onRecovered={handleRecovered} />
    return <SiteLoadingScreen />
  }
  return children
}

export function App() {
  return (
    <SiteSettingsProvider>
      <TooltipProvider delayDuration={250}>
        <SiteSettingsGate>
          <SessionGate><RouterProvider router={router} /></SessionGate>
        </SiteSettingsGate>
        <CaptchaHost />
        <Toaster position="top-right" richColors closeButton />
      </TooltipProvider>
    </SiteSettingsProvider>
  )
}
