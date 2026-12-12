import { expect, test } from '@playwright/test'

test('user transfers require whole hundredths and never round up the balance', async ({ page }) => {
  const sent: number[] = []
  const errors: string[] = []
  page.on('pageerror', e => errors.push(e.message))
  await page.addInitScript(() => localStorage.setItem('token', 'mock-user-token'))
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/api/user/credits/transfer') sent.push(route.request().postDataJSON().credits)
    const responses: Record<string, unknown> = {
      '/api/public/settings': { settings: { site_name: 'MidCode' } },
      '/api/user/profile': { id: 1, username: 'sender', email: 'sender@example.test' },
      '/api/user/balance': { balance_credits: 1_239_999 },
      '/api/user/credits/transfer-balance': { credits: 1_239_999 },
    }
    return route.fulfill({ json: responses[path] ?? {} })
  })
  await page.goto('/profile')
  await expect(page.getByText('可转赠积分：1.23。', { exact: false })).toBeVisible()
  await page.locator('#gift-recipient').fill('2')
  const amount = page.locator('#gift-amount')
  const review = page.getByRole('button', { name: '转赠积分', exact: true })
  for (const value of ['0', '0.009', '0.011', '1.230', '1e-2', '-1']) {
    await amount.fill(value)
    await review.click()
    await expect(page.getByText(/每次最少转赠 0.01/)).toBeVisible()
    await expect(page.getByRole('alertdialog')).toHaveCount(0)
  }
  await amount.fill('1.24')
  await review.click()
  await expect(page.getByText('可转赠积分不足')).toBeVisible()
  await amount.fill('1.23')
  await review.click()
  await expect(page.getByRole('alertdialog')).toContainText('转赠 1.23 积分')
  await page.getByText('返回修改').click()
  expect(sent).toEqual([])
  await amount.fill('0.01')
  await review.click()
  await expect(page.getByRole('alertdialog')).toContainText('转赠 0.01 积分')
  await page.getByRole('button', { name: '确认转赠' }).click()
  await expect(amount).toHaveValue('')
  await expect(page.getByText(/转赠 0\.00 积分/)).toHaveCount(0)
  await expect(page.getByRole('alertdialog')).toHaveCount(0)
  expect(sent).toEqual([10_000])
  expect(errors).toEqual([])
})
