import { expect, test } from '@playwright/test'

test('redirects to /maintenance with QQ group 767281836 on 500 settings error and stays on failed recheck', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await page.route('**/api/public/settings', (route) => route.fulfill({
    status: 500,
    contentType: 'application/json',
    body: JSON.stringify({ error: '读取配置失败，请稍后重试' }),
  }))

  await page.goto('/models')

  await expect(page).toHaveURL(/\/maintenance\?from=%2Fmodels$/)
  await expect(page.getByRole('heading', { level: 1, name: '服务暂时不可用' })).toBeVisible()
  await expect(page.locator('#maintenance-qq-group')).toHaveText('767281836')

  const overflow = await page.evaluate(() => ({
    client: document.documentElement.clientWidth,
    scroll: document.documentElement.scrollWidth,
  }))
  expect(overflow.scroll).toBeLessThanOrEqual(overflow.client)

  await page.getByRole('button', { name: '重新检测并进入' }).click()
  await expect(page).toHaveURL(/\/maintenance\?from=%2Fmodels$/)
  await expect(page.getByText(/服务暂未恢复/).first()).toBeVisible()
})

test('copies QQ group 767281836 with live-region feedback and works in dark mode', async ({ page }) => {
  await page.addInitScript(() => {
    window.localStorage.setItem('dark_mode', 'true')
    const copied: string[] = []
    ;(window as unknown as { __copiedTexts?: string[] }).__copiedTexts = copied
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: async (text: string) => {
          copied.push(text)
        },
      },
    })
  })

  await page.route('**/api/public/settings', (route) => route.fulfill({
    status: 503,
    contentType: 'application/json',
    body: JSON.stringify({ code: 'SERVICE_UNAVAILABLE', error: '系统维护中' }),
  }))

  await page.goto('/dashboard')

  await expect(page).toHaveURL(/\/maintenance\?from=%2Fdashboard$/)
  await expect(page.locator('html')).toHaveClass(/dark/)

  const copyButton = page.getByRole('button', { name: '复制群号' })
  await copyButton.click()

  await expect(page.getByRole('button', { name: '已复制' })).toBeEnabled()
  await expect(page.getByRole('status').filter({ hasText: '已复制 QQ 群号 767281836' })).toBeVisible()

  const copied = await page.evaluate(() => (window as unknown as { __copiedTexts?: string[] }).__copiedTexts ?? [])
  expect(copied).toEqual(['767281836'])
})

test('redirects mid-session when backend enters outage, but not on single-endpoint 500 while settings stay healthy', async ({ page }) => {
  let serviceDown = false
  await page.addInitScript(() => {
    window.localStorage.setItem('token', 'mock-user-token')
  })

  await page.route('**/api/public/settings', (route) => {
    if (serviceDown) {
      return route.fulfill({
        status: 503,
        contentType: 'application/json',
        body: JSON.stringify({ code: 'SERVICE_UNAVAILABLE', error: '系统维护中' }),
      })
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ settings: { site_name: 'MidCode' } }),
    })
  })

  await page.route('**/api/user/balance', (route) => {
    if (serviceDown) {
      return route.fulfill({
        status: 503,
        contentType: 'application/json',
        body: JSON.stringify({ code: 'SERVICE_UNAVAILABLE', error: '系统维护中' }),
      })
    }
    return route.fulfill({ status: 500, contentType: 'application/json', body: '{"error":"temporary endpoint error"}' })
  })

  await page.route('**/api/user/stats', (route) => route.fulfill({
    status: 200,
    contentType: 'application/json',
    body: JSON.stringify({ total_consumed: 0, today_consumed: 0 }),
  }))

  await page.route('**/api/user/profile', (route) => route.fulfill({
    status: 200,
    contentType: 'application/json',
    body: JSON.stringify({ user: { id: 1, username: 'demo' } }),
  }))

  await page.route('**/api/v1/llm-logs**', (route) => route.fulfill({
    status: 200,
    contentType: 'application/json',
    body: JSON.stringify({ items: [], total: 0 }),
  }))

  await page.route('**/api/user/apikeys**', (route) => {
    if (serviceDown) {
      return route.fulfill({
        status: 503,
        contentType: 'application/json',
        body: JSON.stringify({ code: 'SERVICE_UNAVAILABLE', error: '系统维护中' }),
      })
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ api_keys: [] }),
    })
  })

  await page.route('**/api/user/model-groups', (route) => route.fulfill({
    status: 200,
    contentType: 'application/json',
    body: JSON.stringify({ groups: [] }),
  }))

  await page.goto('/dashboard', { waitUntil: 'networkidle' })
  // Single-endpoint 500 while /public/settings is healthy should NOT redirect to maintenance.
  await expect(page).toHaveURL(/\/dashboard$/)
  await expect(page.getByText('用户数据看板')).toBeVisible()

  // Simulate database outage mid-session via in-app SPA navigation (no full reload).
  serviceDown = true
  await page.getByRole('link', { name: /API 密钥|令牌/ }).first().click()
  await expect(page).toHaveURL(/\/maintenance\?from=%2Fkeys$/)
  await expect(page.locator('#maintenance-qq-group')).toHaveText('767281836')

  // Simulate recovery and return straight back to /keys.
  serviceDown = false
  await page.getByRole('button', { name: '重新检测并进入' }).click()
  await expect(page).toHaveURL(/\/keys$/)
})

test('serves standalone /maintenance.html fallback with QQ group 767281836', async ({ page }) => {
  await page.goto('/maintenance.html')
  await expect(page.getByRole('heading', { level: 1, name: '服务暂时不可用' })).toBeVisible()
  await expect(page.locator('#qq-group')).toHaveText('767281836')
})
