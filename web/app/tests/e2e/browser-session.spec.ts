import { expect, test } from '@playwright/test'

for (const width of [375, 1280]) {
  test(`browser session, agreement and password migration (${width})`, async ({ page, context }) => {
    await page.setViewportSize({ width, height: 844 })
    const errors: string[] = []
    page.on('pageerror', error => errors.push(error.message))
    let logins = 0
    let refreshes = 0
    let accepted = false
    let offline = false
    let revoked = false
    const id = '1'.repeat(64)
    await context.route(url => url.pathname.startsWith('/api/'), async route => {
      const req = route.request()
      const path = new URL(req.url()).pathname
      const agreement = { version: 'test-v1', content: '## 服务条款\n\n请阅读本协议。'.repeat(35), url: '' }
      const challenge = { code: 'AGREEMENT_REQUIRED', agreement, session_id: id }
      if (path === '/api/public/settings') return route.fulfill({ json: { settings: { site_name: 'MIDCODE', user_agreement_content: agreement.content } } })
      if (path === '/api/auth/login') {
        logins++
        expect(req.postDataJSON()).toMatchObject({ browser: true, username: 'sample' })
        expect(req.postDataJSON()).not.toHaveProperty('keep_login')
        expect(req.headers()['x-midcode-session']).toBe('1')
        return route.fulfill({ status: 428, json: challenge })
      }
      if (path === '/api/auth/refresh') {
        refreshes++
        expect(req.postDataJSON().session_id).toBe(id)
        if (offline) return route.fulfill({ status: 503, json: {} })
        if (revoked) return route.fulfill({ status: 401, json: {} })
        if (req.postDataJSON().accept_version === agreement.version) accepted = true
        if (!accepted) return route.fulfill({ status: 428, json: challenge })
        return route.fulfill({ json: { session_id: id, token: 'short-lived', expires_in: 1800 } })
      }
      if (path === '/api/user/profile') {
        expect(req.headers().authorization).toBe('Bearer short-lived')
        return route.fulfill({ json: { id: 22, username: 'sample', role: 'user' } })
      }
      if (path === '/api/user/logout-all') {
        expect(req.headers().authorization).toBe('Bearer short-lived')
        revoked = true
        return route.fulfill({ status: 204 })
      }
      if (path === '/api/auth/logout') return route.fulfill({ status: 204 })
      return route.fulfill({ json: {} })
    })
    await page.addInitScript(() => {
      if (!sessionStorage.getItem('seed')) {
        localStorage.setItem('fanapi:user-login:remembered', JSON.stringify({ username: 'sample', password: 'old-secret' }))
        sessionStorage.setItem('seed', '1')
      }
    })
    await page.goto('/login')
    await expect(page.locator('#user-login-username')).toHaveValue('sample')
    await expect(page.locator('#user-login-password')).toHaveValue('')
    await expect(page.locator('#user-login-keep')).toHaveCount(0)
    await expect(page.getByText(/保持登录 30 天/)).toBeVisible()
    await expect(page.locator('#user-login-agreement')).toHaveCount(0)
    expect(await page.evaluate(() => JSON.stringify(localStorage))).not.toContain('old-secret')
    await page.locator('#user-login-password').fill('new-secret')
    await page.getByRole('button', { name: '登录', exact: true }).click()
    await expect(page.getByRole('dialog')).toBeVisible()
    await page.getByRole('button', { name: '同意并继续' }).click()
    await expect(page).toHaveURL(/\/dashboard$/)
    await page.goto('/profile')
    await expect(page.getByText('退出所有设备', { exact: true })).toBeVisible()
    expect(await page.evaluate(() => JSON.stringify(localStorage))).not.toMatch(/secret|short-lived/)
    offline = true
    await page.reload()
    await expect(page.getByText('暂时无法恢复登录，请检查网络后重试。')).toBeVisible()
    offline = false
    await page.getByRole('button', { name: '重试' }).click()
    await expect(page.getByText('退出所有设备', { exact: true })).toBeVisible()
    const second = await context.newPage()
    await second.goto('/profile')
    await expect(second.getByText('退出所有设备', { exact: true })).toBeVisible()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    page.once('dialog', dialog => dialog.accept())
    await page.getByRole('button', { name: '退出所有设备' }).click()
    await expect(page).toHaveURL(/\/login$/)
    await expect(second).toHaveURL(/\/login$/)
    expect(logins).toBe(1)
    expect(refreshes).toBeGreaterThanOrEqual(4)
    expect(revoked).toBe(true)
    expect(errors).toEqual([])
  })
}

test('a new browser starts a session without remembering the username', async ({ page }) => {
  await page.route(url => url.pathname.startsWith('/api/'), route => route.fulfill({ json: {} }))
  await page.route('**/api/auth/login', route => route.fulfill({
    json: { session_id: '2'.repeat(64), token: 'short-lived', expires_in: 1800 },
  }))
  await page.goto('/login')
  await expect(page.locator('#user-login-remember')).not.toBeChecked()
  await page.locator('#user-login-username').fill('sample')
  await page.locator('#user-login-password').fill('sample-password')
  const login = page.waitForRequest('**/api/auth/login')
  await page.getByRole('button', { name: '登录', exact: true }).click()
  expect((await login).postDataJSON()).toEqual({ browser: true, username: 'sample', password: 'sample-password' })
  await expect(page).toHaveURL(/\/dashboard$/)
  expect(await page.evaluate(() => localStorage.getItem('fanapi:user-login:username'))).toBeNull()
  expect(await page.evaluate(() => localStorage.getItem('fanapi:browser-session'))).toBe('2'.repeat(64))
})
