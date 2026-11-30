import { expect, test } from '@playwright/test'

test('health endpoint responds', async ({ request }) => {
  const res = await request.get('http://127.0.0.1:18080/healthz')
  expect(res.status()).toBe(200)
  await expect(res.json()).resolves.toEqual({ status: 'ok' })
})

test('setup or login page is reachable', async ({ page, request }) => {
  const status = await request.get('http://127.0.0.1:18080/api/setup/status')
  const body = (await status.json()) as { needs_setup: boolean }
  await page.goto(body.needs_setup ? '/setup' : '/login')
  await expect(page.getByLabel('用户名')).toBeVisible()
})
