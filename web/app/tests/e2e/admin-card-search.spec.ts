import { expect, test } from '@playwright/test'

for (const width of [1600, 390]) {
  test(`card search, time range, pagination and reset at ${width}px`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 900 })
    const errors: string[] = []
    page.on('pageerror', e => errors.push(e.message))
    page.on('console', m => { if (['error', 'warning'].includes(m.type())) errors.push(m.text()) })
    await page.addInitScript(() => localStorage.setItem('admin_token', 'test-admin'))
    const queries: { url: URL; code: string }[] = []
    await page.route(url => url.pathname.startsWith('/api/'), async route => {
      const req = route.request()
      const url = new URL(req.url())
      let json: unknown = {}
      if (url.pathname === '/api/admin/me') json = { permissions: ['cards:read'] }
      if (url.pathname === '/api/public/settings') json = { settings: { site_name: 'MID CODE' } }
      if (url.pathname === '/api/admin/cards/search') {
        const { code } = req.postDataJSON()
        queries.push({ url, code })
        const suffix = code ? url.searchParams.get('page') : 'ALL'
        json = { total: 51, cards: [{
          id: 1, code: 'DEMO-ABCD-' + suffix, status: 'used', credits: 1000000,
          created_at: '2026-12-02T01:00:00Z', used_at: '2026-12-03T02:00:00Z',
        }] }
      }
      await route.fulfill({ json })
    })
    await page.goto('/admin/cards')
    await page.getByRole('tab', { name: '卡密列表' }).click()
    await expect(page.getByText('DEMO-ABCD-ALL')).toBeVisible()
    await page.locator('#card-status').click()
    await page.getByRole('option', { name: '已使用' }).click()
    await page.locator('#card-time').click()
    await page.getByRole('option', { name: '使用时间' }).click()
    await page.getByLabel('开始时间').fill('2026-12-01T00:00')
    await page.getByLabel('结束时间').fill('2026-12-04T23:59:59')
    const input = page.locator('#card-code')
    await input.fill(' abcd ')
    await input.press('Enter')
    await expect(page.getByText('DEMO-ABCD-1')).toBeVisible()
    await expect(page).toHaveURL(/\/admin\/cards$/)
    await expect(page).toHaveTitle(/.+/)
    await expect(page.locator('vite-error-overlay')).toHaveCount(0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
    await page.evaluate(() => window.scrollTo(0, 0))
    await page.screenshot({ path: info.outputPath('filtered.png'), animations: 'disabled' })
    await page.getByRole('button', { name: '下一页' }).click()
    await expect(page.getByText('DEMO-ABCD-2')).toBeVisible()
    const { url, code } = queries.at(-1)!
    expect(code).toBe('abcd')
    expect(url.href).not.toContain(code)
    expect(Object.fromEntries(url.searchParams)).toMatchObject({
      time_field: 'used_at', status: 'used', page: '2', start_at: expect.any(String), end_at: expect.any(String),
    })
    await page.getByRole('button', { name: '重置', exact: true }).click()
    await expect(page.getByText('DEMO-ABCD-ALL')).toBeVisible()
    await expect(input).toHaveValue('')
    await expect(page.getByLabel('开始时间')).toHaveValue('')
    expect(queries.at(-1)!.url.searchParams.get('page')).toBe('1')
    expect(errors).toEqual([])
  })
}
