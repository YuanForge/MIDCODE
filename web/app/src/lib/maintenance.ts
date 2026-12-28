import axios from 'axios'

export const MAINTENANCE_PATH = '/maintenance'
export const MAINTENANCE_QQ_GROUP = '767281836'

const OUTAGE_HTTP_STATUSES = new Set([500, 502, 503, 504])
const HEALTHY_PROBE_COOLDOWN_MS = 5000

let maintenanceTriggered = false
let inFlightProbe: Promise<void> | null = null
let lastHealthyProbeAt = 0
const listeners = new Set<() => void>()

function emit() {
  for (const listener of listeners) listener()
}

export function isMaintenancePath(pathname: string) {
  return pathname === MAINTENANCE_PATH || pathname === '/maintenance.html'
}

export function sanitizeReturnPath(from: string | null | undefined): string {
  if (!from) return '/'
  const trimmed = from.trim()
  if (!trimmed.startsWith('/') || trimmed.startsWith('//')) return '/'
  const [pathOnly] = trimmed.split(/[?#]/)
  if (isMaintenancePath(pathOnly)) return '/'
  return trimmed
}

export function getMaintenanceReturnPath(search = typeof window !== 'undefined' ? window.location.search : ''): string {
  const params = new URLSearchParams(search)
  return sanitizeReturnPath(params.get('from'))
}

export function buildMaintenanceUrl(currentPath?: string): string {
  const safeFrom = sanitizeReturnPath(currentPath)
  if (safeFrom === '/') return MAINTENANCE_PATH
  return `${MAINTENANCE_PATH}?from=${encodeURIComponent(safeFrom)}`
}

export function subscribeMaintenanceMode(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function getMaintenanceTriggered() {
  return maintenanceTriggered
}

export function triggerMaintenanceRedirect(fromPath?: string) {
  if (typeof window !== 'undefined' && !isMaintenancePath(window.location.pathname)) {
    const current = fromPath ?? `${window.location.pathname}${window.location.search}${window.location.hash}`
    const target = buildMaintenanceUrl(current)
    window.history.replaceState(null, '', target)
  }
  if (!maintenanceTriggered) {
    maintenanceTriggered = true
    emit()
  }
}

export function clearMaintenanceTriggered() {
  if (maintenanceTriggered) {
    maintenanceTriggered = false
    emit()
  }
}

export function resetMaintenanceStateForTests() {
  maintenanceTriggered = false
  inFlightProbe = null
  lastHealthyProbeAt = 0
}

function isServiceUnavailablePayload(data: unknown): boolean {
  return Boolean(
    data
    && typeof data === 'object'
    && (data as { code?: unknown }).code === 'SERVICE_UNAVAILABLE',
  )
}

export function isPossibleServiceOutageError(error: unknown): boolean {
  if (!axios.isAxiosError(error)) return false
  if (error.code === 'ERR_CANCELED') return false
  if (!error.response) return true
  if (isServiceUnavailablePayload(error.response.data)) return true
  return OUTAGE_HTTP_STATUSES.has(error.response.status)
}

export function probeAndRedirectIfServiceDown(error: unknown) {
  if (typeof window === 'undefined') return
  if (isMaintenancePath(window.location.pathname) || maintenanceTriggered) return
  if (!axios.isAxiosError(error)) return
  if (error.code === 'ERR_CANCELED') return

  const reqUrl = String(error.config?.url || '')
  if (reqUrl.includes('/public/settings')) return

  if (isServiceUnavailablePayload(error.response?.data)) {
    triggerMaintenanceRedirect()
    return
  }

  if (!isPossibleServiceOutageError(error)) return
  if (inFlightProbe) return
  if (Date.now() - lastHealthyProbeAt < HEALTHY_PROBE_COOLDOWN_MS) return

  inFlightProbe = fetch('/api/public/settings', {
    method: 'GET',
    cache: 'no-store',
    headers: { Accept: 'application/json' },
  })
    .then((response) => {
      if (response.ok) {
        lastHealthyProbeAt = Date.now()
        return
      }
      if (response.status >= 500) {
        triggerMaintenanceRedirect()
      }
    })
    .catch(() => {
      triggerMaintenanceRedirect()
    })
    .finally(() => {
      inFlightProbe = null
    })
}
