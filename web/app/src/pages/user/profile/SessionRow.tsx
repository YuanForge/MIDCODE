import { useState } from 'react'
import { SettingRow } from '@/components/shared/SettingRow'
import { Button } from '@/components/ui/button'
import { createHttpClient, getApiErrorMessage } from '@/lib/api/http'
import { logoutUser, sessionHeaders } from '@/lib/auth/session'

const http = createHttpClient('user')

export function SessionRow() {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  async function signOutEverywhere() {
    if (!window.confirm('所有设备都将退出登录，包括当前设备。确定继续吗？')) return
    setBusy(true)
    setError('')
    try {
      await http.post('/user/logout-all', {}, { headers: sessionHeaders })
      await logoutUser().catch(() => {})
      window.location.replace('/login')
    } catch (err) {
      setError(getApiErrorMessage(err))
      setBusy(false)
    }
  }
  return (
    <SettingRow title='登录设备' description='退出所有设备后，需要重新输入账号和密码。API Key 仍可正常使用。'>
      <Button disabled={busy} variant='outline' onClick={() => void signOutEverywhere()}>退出所有设备</Button>
      {error && <p role='alert' className='text-destructive'>{error}</p>}
    </SettingRow>
  )
}
