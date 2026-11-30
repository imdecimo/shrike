import { expect, test } from '@playwright/test'

test('health endpoint responds', async ({ request }) => {
  const res = await request.get('http://127.0.0.1:18080/healthz')
  expect(res.status()).toBe(200)
  await expect(res.json()).resolves.toEqual({ status: 'ok' })
})

test('setup page is reachable', async ({ page }) => {
  await page.goto('/setup')
  await expect(page.getByText('初始化平台')).toBeVisible()
})
