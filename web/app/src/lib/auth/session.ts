import axios from 'axios'
import { notifyAuthChange } from './events'
import { clearRoleToken, getRoleToken, setRoleToken, setUserAccess } from './storage'

const marker = 'fanapi:browser-session'
const oldLogin = 'fanapi:user-login:remembered'
const savedName = 'fanapi:user-login:username'
export const sessionHeaders = { 'X-Midcode-Session': '1' }
const auth = axios.create({ baseURL: '/api/auth', timeout: 15000, headers: sessionHeaders })

export type SessionResult = { token: string; session_id?: string; expires_in?: number }
type Agreement = { version: string; content: string; url: string }
type Pending = { agreement: Agreement; session_id: string }
let pending: Pending | null = null
let validUntil = 0
let inFlight: Promise<void> | undefined
let timer: number | undefined
const backOffice = /^\/(admin|reseller|vendor)(\/|$)/.test(window.location.pathname)
let active = backOffice ? null : localStorage.getItem(marker)
let ready = !active
let failed = false
const listeners = new Set<() => void>()
const publish = () => listeners.forEach(fn => fn())
export const subscribeSession = (fn: () => void) => { listeners.add(fn); return () => { listeners.delete(fn) } }
export const sessionState = () => pending ?? (failed ? 'failed' : ready ? 'ready' : 'loading')

// Drop the old plaintext payload even for users who never visit /login.
function migrateLogin() {
  const legacy = localStorage.getItem(oldLogin)
  localStorage.removeItem(oldLogin)
  if (!legacy) return
  try {
    const name = JSON.parse(legacy)?.username
    if (typeof name === 'string' && name) localStorage.setItem(savedName, name)
  } catch { /* malformed legacy data has already been removed */ }
}
migrateLogin()

export const rememberedName = () => localStorage.getItem(savedName) ?? ''
export function rememberName(name: string) {
  if (name) localStorage.setItem(savedName, name)
  else localStorage.removeItem(savedName)
}

window.addEventListener('storage', event => {
  if (!backOffice && (event.key === marker || event.key === null) && localStorage.getItem(marker) !== active) {
    // Discard queries, forms and pending requests belonging to the old account.
    window.location.reload()
  }
})

function clearSession() {
  window.clearTimeout(timer)
  clearRoleToken('user')
  if (active && localStorage.getItem(marker) === active) localStorage.removeItem(marker)
  active = null
  pending = null
  ready = true
  failed = false
  notifyAuthChange()
  publish()
}

export function finishLogin(result: SessionResult) {
  if (!result.token) throw new Error('登录未完成，请重试')
  if (!result.session_id) {
    // Older servers and non-user roles keep their existing login contract.
    setRoleToken('user', result.token)
    return
  }
  active = result.session_id
  localStorage.setItem(marker, active)
  setUserAccess(result.token)
  validUntil = Date.now() + (result.expires_in ?? 1800) * 1000
  window.clearTimeout(timer)
  const lifetime = validUntil - Date.now()
  timer = window.setTimeout(resumeSession, lifetime > 60000 ? lifetime - 30000 : lifetime + 1000)
  ready = true
  failed = false
  pending = null
  notifyAuthChange()
  publish()
}

export function showAgreement(error: unknown) {
  if (!axios.isAxiosError(error) || error.response?.data?.code !== 'AGREEMENT_REQUIRED') return false
  const data = error.response.data as Pending
  pending = { agreement: data.agreement, session_id: data.session_id }
  publish()
  return true
}

async function rotate(id: string, version?: string) {
  if (active && localStorage.getItem(marker) !== id) throw new Error('当前账号已切换，请刷新')
  for (let attempt = 0; attempt < 2; attempt++) {
    try {
      const { data } = await auth.post<SessionResult>('/refresh', { session_id: id, accept_version: version })
      if (data.session_id !== id || (active !== id && pending?.session_id !== id)) throw new Error('登录状态已变更')
      finishLogin(data)
      return
    } catch (error) {
      if (axios.isAxiosError(error) && error.response?.status === 409 && !attempt) {
        await new Promise(resolve => window.setTimeout(resolve, 250))
        continue
      }
      if (showAgreement(error)) throw new Error('请先阅读并确认用户协议')
      if (axios.isAxiosError(error) && error.response?.status === 401) {
        const wasSignedIn = ready && !!active
        clearSession()
        if (wasSignedIn) window.location.replace('/login')
        throw new Error('登录已过期，请重新登录')
      }
      throw error
    }
  }
}

function renew(id: string, version?: string) {
  if (!inFlight) {
    const run = () => rotate(id, version)
    const task = navigator.locks ? navigator.locks.request('midcode-session', run) : run()
    inFlight = task.finally(() => { inFlight = undefined })
  }
  return inFlight
}

export async function acceptAgreement() {
  if (!pending) return
  await renew(pending.session_id, pending.agreement.version)
}

export async function resumeSession() {
  if (!active || pending) return
  failed = false
  publish()
  try {
    await renew(active)
  } catch {
    if (active && !pending) {
      if (!ready) failed = true
      else timer = window.setTimeout(resumeSession, 30000)
      publish()
    }
  }
}

export async function freshUserToken() {
  if (pending) throw new Error('请先确认用户协议')
  if (active && Date.now() + 15000 >= validUntil) await renew(active)
  return getRoleToken('user')
}

export function invalidateSession(sent: unknown) {
  if (sent !== 'Bearer ' + getRoleToken('user')) return false
  clearSession()
  return true
}

export async function logoutUser() {
  await inFlight?.catch(() => {})
  if (active || pending) await auth.post('/logout')
  clearSession()
}

document.addEventListener('visibilitychange', () => {
  if (!document.hidden && active && Date.now() + 30000 >= validUntil) void resumeSession()
})
