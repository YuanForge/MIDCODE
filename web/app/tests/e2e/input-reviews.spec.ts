import { expect, test } from '@playwright/test'

for (const width of [1440, 390]) {
  test('hourly review and restricted detail ' + width, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 940 })
    const errors: string[] = []
    page.on('pageerror', err => errors.push(err.message))
    await page.addInitScript(() => localStorage.setItem('admin_token', 'fixture'))
    let details = 0
    const queries: URL[] = []
    const now = Date.now()
    const runs = Array.from({ length: 12 }, (_, i) => ({
      slot: 100 - i, scanned: 420 - i * 19, flagged: i === 0 ? 3 : i % 4, flagged_users: 2, failed: false,
      categories: { reverse: 2, bypass: 1 }, checked_at: new Date(now - i * 3600000).toISOString(),
    }))
    await page.route(url => url.pathname.startsWith('/api/'), async route => {
      const url = new URL(route.request().url())
      let json: unknown = {}
      if (url.pathname === '/api/admin/me') json = { permissions: ['*'] }
      if (url.pathname === '/api/public/settings') json = { settings: { site_name: 'MIDCODE' } }
      if (url.pathname === '/api/admin/input-reviews') {
        queries.push(url)
        json = { runs, summary: { total: 516, pending: 96, flagged: 3, users: 2 }, total: 516,
          next: new Date(now + 3600000).toISOString(),
          items: Array.from({ length: 4 }, (_, i) => ({
            corr_id: 'a5311202-1111-1111-1111-12345678900' + i, user_id: 42 + i, part: 0,
            username: ['示例用户', '演示账号', '示例用户三', '示例用户四'][i], created_at: new Date(now - i * 80000).toISOString(),
            status: ['flagged', 'pending', 'clear', 'flagged'][i], codes: [['reverse'], null, [], ['bypass']][i],
            truncated: i === 3, slot: 100,
          })) }
      }
      if (url.pathname.startsWith('/api/admin/input-reviews/')) {
        details++
        json = { text: '<b>合成输入</b>', expires: new Date(now + 3600000).toISOString() }
      }
      await route.fulfill({ json })
    })
    await page.goto('/admin/input-reviews')
    await expect(page.getByRole('heading', {name: '每小时检测报告'})).toBeVisible()
    expect(details).toBe(0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
    await page.screenshot({path:info.outputPath('review.png'),animations:'disabled'})
    await page.getByRole('button', {name:'查看本批记录'}).click()
    await expect.poll(() => queries.at(-1)?.searchParams.get('slot')).toBe('100')
    await page.getByLabel('用户 ID').fill('42')
    await page.getByRole('button', { name: '查询', exact: true }).click()
    await expect.poll(() => queries.at(-1)?.searchParams.get('user_id')).toBe('42')
    await page.getByLabel('风险类别').selectOption('reverse')
    await expect.poll(() => queries.at(-1)?.searchParams.get('category')).toBe('reverse')
    await page.getByRole('button', {name:'查看输入'}).first().click()
    await expect(page.getByText('<b>合成输入</b>')).toBeVisible()
    expect(details).toBe(1)
    await page.keyboard.press('Escape')
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await page.getByRole('button', { name: '重置' }).click()
    await expect.poll(() => queries.at(-1)?.searchParams.get('slot')).toBe('0')
    expect(errors).toEqual([])
  })
}
