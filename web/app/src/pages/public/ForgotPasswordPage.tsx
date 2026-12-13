import type { FormEvent } from 'react'
import { useEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'

import { AuthField, AuthPanel } from '@/components/shared/AuthPanel'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { getApiErrorMessage } from '@/lib/api/http'
import { authApi } from '@/lib/api/public'

export function ForgotPasswordPage() {
  const [email, setEmail] = useState('')
  const emailInput = useRef<HTMLInputElement>(null)
  const [code, setCode] = useState('')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [pending, setPending] = useState<'send' | 'reset' | null>(null)
  const [done, setDone] = useState(false)
  const [cooldown, setCooldown] = useState(0)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')

  useEffect(() => {
    if (!cooldown) return
    const timer = window.setTimeout(() => setCooldown(cooldown - 1), 1000)
    return () => window.clearTimeout(timer)
  }, [cooldown])

  async function sendCode() {
    if (pending || cooldown || !emailInput.current?.reportValidity()) return
    setPending('send')
    setMessage('')
    setError('')

    try {
      await authApi.forgotPassword(email)
      setCooldown(60)
      setCode('')
      setMessage('如果该邮箱已绑定账号，你将收到 6 位验证码，有效期为 5 分钟。')
    } catch (err) {
      setError(getApiErrorMessage(err))
    } finally {
      setPending(null)
    }
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending) return
    setMessage('')
    setError('')
    if (password !== confirm) {
      setError('两次输入的密码不一致')
      return
    }
    if (new TextEncoder().encode(password).length > 72) {
      setError('密码过长，请缩短至 72 字节以内')
      return
    }
    setPending('reset')
    try {
      await authApi.resetPassword({ email, code, password })
      setPassword('')
      setConfirm('')
      setCode('')
      setCooldown(0)
      setDone(true)
    } catch (err) {
      setError(getApiErrorMessage(err))
    } finally {
      setPending(null)
    }
  }

  return (
    <AuthPanel
      title={done ? '密码已重置' : '找回密码'}
      description={done ? '请使用新密码登录。' : '使用账号绑定邮箱接收验证码，设置新密码。'}
      footer={
        <Link className='font-medium text-brand underline-offset-4 hover:underline' to='/login'>
          返回登录
        </Link>
      }
    >
      {!done && (
        <form className='flex flex-col gap-5' onSubmit={handleSubmit}>
          <AuthField label='邮箱' htmlFor='forgot-password-email'>
            <Input
              id='forgot-password-email'
              type='email'
              value={email}
              ref={emailInput}
              required
              disabled={!!pending}
              onChange={(event) => {
                setEmail(event.target.value)
                setCode('')
                setMessage('')
                setError('')
              }}
              placeholder='请输入账号绑定邮箱'
              autoComplete='email'
            />
          </AuthField>
          <AuthField label='邮箱验证码' htmlFor='forgot-code'>
            <div className='flex gap-2'>
              <Input id='forgot-code' inputMode='numeric' autoComplete='one-time-code'
                required pattern='[0-9]{6}' maxLength={6} placeholder='6 位数字'
                disabled={!!pending} value={code} onChange={(event) => setCode(event.target.value)} />
              <Button type='button' variant='outline' onClick={sendCode} disabled={!!pending || cooldown > 0}>
                {pending === 'send' ? '发送中...' : cooldown ? `${cooldown}s 后重发` : '发送验证码'}
              </Button>
            </div>
          </AuthField>
          {message ? (
            <Alert>
              <AlertDescription>{message}</AlertDescription>
            </Alert>
          ) : null}
          <AuthField label='新密码' htmlFor='forgot-password'>
            <Input id='forgot-password' type='password' autoComplete='new-password' required
              minLength={8} placeholder='至少 8 个字符' disabled={!!pending}
              value={password} onChange={(event) => setPassword(event.target.value)} />
          </AuthField>
          <AuthField label='确认新密码' htmlFor='forgot-confirm'>
            <Input id='forgot-confirm' type='password' autoComplete='new-password' required
              placeholder='再次输入新密码' disabled={!!pending}
              value={confirm} onChange={(event) => setConfirm(event.target.value)} />
          </AuthField>
          {error ? (
            <Alert variant='destructive'>
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          ) : null}
          <Button className='w-full' size='lg' type='submit' disabled={!!pending}>
            {pending === 'reset' ? '重置中...' : '重置密码'}
          </Button>
        </form>
      )}
    </AuthPanel>
  )
}
