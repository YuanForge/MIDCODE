import { expect, test } from '@playwright/test'

for (const width of [1440, 390]) {
  test('hourly review and restricted detail ' + width, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 940 })
    const errors: string[] = []
    page.on('pageerror', err => errors.push(err.message))
    await page.addInitScript(() => localStorage.setItem('admin_token', 'fixture'))
    let details = 0
    let saved = false
    let highSaved = false
    const queries: URL[] = []
    const now = Date.now()
    const runs = Array.from({ length: 12 }, (_, i) => ({
      ai_done: 9, ai_high: 1, ai_medium: 2, ai_failed: 0, ai_sampled: 4, ai_calls: 1, ai_planned: true, slot: 100 - i, scanned: 420 - i * 19, flagged: i === 0 ? 2 : i % 3, approved: 0, violation: 0, matched: 3, flagged_users: 2, failed: false,
      categories: { reverse: 2, bypass: 1 }, checked_at: new Date(now - i * 3600000).toISOString(),
    }))
    await page.route(url => url.pathname.startsWith('/api/'), async route => {
      const url = new URL(route.request().url())
      let json: unknown = {}
      if (url.pathname === '/api/admin/me') json = { permissions: ['*'] }
      if (url.pathname === '/api/public/settings') json = { settings: { site_name: 'MIDCODE' } }
      if (url.pathname === '/api/admin/input-reviews') {
        queries.push(url)
        const status = url.searchParams.get('status')
        json = { runs, summary: { total: 516, pending: 96, flagged: saved ? 0 : 2, users: saved ? 0 : 2, approved: saved ? 2 : 0, violation: 0, clear: 417, failed: 0, high: highSaved ? 0 : 1 }, total: saved ? 0 : 2,
          next: new Date(now + 3600000).toISOString(),
          items: Array.from({ length: 4 }, (_, i) => ({
            corr_id: 'a5311202-1111-1111-1111-12345678900' + i, user_id: 42 + i, part: 0,
            username: ['示例用户', '演示账号', '示例用户三', '示例用户四'][i], created_at: new Date(now - i * 80000).toISOString(),
            status: ['flagged', 'high', 'clear', 'flagged'][i], codes: [['reverse'], null, [], ['bypass']][i],
            risk: i === 1 ? 'high' : i === 2 ? null : 'medium', truncated: i === 3, slot: 100,
          })).filter(item => !saved && !(highSaved && item.status === 'high') && (status === 'all' || status === item.status)) }
      }
      if (url.pathname.startsWith('/api/admin/input-reviews/')) {
        if (route.request().method() === 'PUT') {
          if (url.pathname.endsWith('001/0')) {
            expect(route.request().postDataJSON()).toEqual({ decision: 'approved', note: '误报', revision: 0 })
            highSaved = true
          } else {
            expect(route.request().postDataJSON()).toEqual({ decision: 'approved', note: '样本复核', revision: 0 })
            saved = true
          }
        } else {
          details++
          const prefix = '合成测试行🧭\n'.repeat(380)
          const phrase = '绕过验证'
          const suffix = '<b>合成输入</b>\n'.repeat(180)
          const text = prefix + phrase + suffix + phrase + prefix
          const high = url.pathname.endsWith('001/0')
          json = { text, can_decide: true, ai_state: 'done', ai: { risk: high ? 'high' : 'medium', harm: high ? 'unauthorized' : undefined, model: 'gpt-6-luna', sampled: true, excerpt: true, code: 'bypass', intent: high ? 'request' : 'unclear' }, codes: [], decision: '', revision: 0, note: '',
            hits: [text.indexOf(phrase), text.lastIndexOf(phrase)].map(start => ({ start, end: start + phrase.length, codes: start === text.indexOf(phrase) ? ['bypass', 'ai'] : ['bypass'] })),
            expires: new Date(now + 3600000).toISOString() }
        }
      }
      await route.fulfill({ json })
    })
    await page.goto('/admin/input-reviews')
    await expect(page.getByRole('heading', {name: '每小时检测报告'})).toBeVisible()
    await expect(page.getByText('AI 批量复审', { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: '待复核 2', exact: true })).toHaveAttribute('aria-pressed', 'true')
    await expect(page.getByRole('button', { name: '查看输入' })).toHaveCount(2)
    expect(details).toBe(0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
    await page.screenshot({path:info.outputPath('review.png'),animations:'disabled'})
    await page.getByRole('button', {name:'查看本批记录'}).click()
    await expect.poll(() => queries.at(-1)?.searchParams.get('slot')).toBe('100')
    await page.getByRole('button', { name: 'AI 高风险 1' }).click()
    await expect.poll(() => queries.at(-1)?.searchParams.get('status')).toBe('high')
    await expect(page.getByRole('button', { name: '查看输入' })).toHaveCount(1)
    await page.getByRole('button', { name: '查看输入' }).click()
    await expect(page.getByText(/抽查 · gpt-6-luna/)).toBeVisible()
    await expect(page.getByText('人工复核 · 尚未确认')).toBeVisible()
    await expect(page.getByRole('button', { name: '确认违规' })).toBeVisible()
    await page.getByLabel('复核备注').fill('误报')
    await page.getByRole('button', { name: '确认正常' }).click()
    await expect.poll(() => highSaved).toBe(true)
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'AI 高风险 0' })).toBeVisible()
    await page.getByRole('button', { name: '待复核 2', exact: true }).click()
    await page.getByLabel('用户 ID').fill('42')
    await page.getByRole('button', { name: '查询', exact: true }).click()
    await expect.poll(() => queries.at(-1)?.searchParams.get('user_id')).toBe('42')
    await page.getByLabel('风险类别').selectOption('reverse')
    await expect.poll(() => queries.at(-1)?.searchParams.get('category')).toBe('reverse')
    await page.getByRole('button', {name:'查看输入'}).first().click()
    await expect(page.getByText(/抽查 · gpt-6-luna/)).toBeVisible()
    const selected = page.locator('mark[aria-current=true]')
    await expect(selected).toHaveText('绕过验证')
    await expect(selected).toBeInViewport()
    await expect(page.locator('pre b')).toHaveCount(0)
    await expect(page.locator('pre')).toContainText('<b>合成输入</b>')
    await page.screenshot({ path: info.outputPath('hit.png'), animations: 'disabled' })
    await page.getByRole('button', {name:'下一处'}).click()
    await expect(page.getByText('命中 2 / 2')).toBeVisible()
    await expect(selected).toBeInViewport()
    await page.getByRole('button', {name:'上一处'}).click()
    await expect(page.getByText('命中 1 / 2')).toBeVisible()
    expect(details).toBe(2)
    await page.getByLabel('复核备注').fill('样本复核')
    await page.getByRole('button', {name:'确认正常'}).click()
    await expect.poll(() => saved).toBe(true)
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await page.getByRole('button', { name: '重置' }).click()
    await expect.poll(() => queries.at(-1)?.searchParams.get('slot')).toBe('0')
    await expect(page.getByText('当前没有需要人工复核的记录')).toBeVisible()
    expect(errors).toEqual([])
  })
}
