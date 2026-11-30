import { expect, test } from '@playwright/test'
import { BASE, login, seedReadyEvent, setupAdmin, transition } from './api'

test('create, run, submit, score and export', async ({ page, browser, playwright }) => {
  const adminCtx = await playwright.request.newContext({ baseURL: BASE })
  await setupAdmin(adminCtx)
  const admin = await login(adminCtx, 'root', 'e2e-password-123')
  const { eventID, credentials } = await seedReadyEvent(adminCtx, admin.csrf)
  await transition(adminCtx, admin.csrf, eventID, 'start')

  const redCtx = await playwright.request.newContext({ baseURL: BASE })
  const redPassword = credentials.get('red-captain')
  expect(redPassword).toBeTruthy()
  await login(redCtx, 'red-captain', redPassword!)
  // 回合启动/Flag 轮换是异步 job：等 Red 的靶机就绪并能看到自己的 Flag。
  await expect
    .poll(
      async () => {
        const res = await redCtx.get(`${BASE}/api/me/gameboxes`)
        const body = (await res.json()) as { gameboxes: Array<{ flag?: string }> }
        return body.gameboxes.some((box) => Boolean(box.flag))
      },
      { timeout: 30_000 },
    )
    .toBe(true)
  const boxesRes = await redCtx.get(`${BASE}/api/me/gameboxes`)
  const boxes = (await boxesRes.json()) as { gameboxes: Array<{ flag?: string }> }
  const redFlag = boxes.gameboxes.find((box) => box.flag)?.flag
  expect(redFlag).toBeTruthy()

  // Blue 在真实页面登录并提交 Red 的 Flag。
  // 注意：LoginPage 登录成功后固定 navigate 到 /admin（web/src/pages/LoginPage.tsx:28），
  // 对非管理员也如此；因此这里等 /admin，再显式进入 /play。
  await page.goto('/login')
  await page.getByLabel('用户名').fill('blue-captain')
  await page.getByLabel('密码').fill(credentials.get('blue-captain')!)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await page.waitForURL('**/admin')
  await page.goto('/play')
  await expect(page.getByText('web', { exact: true }).first()).toBeVisible()
  await page.getByLabel('提交 Flag').fill(redFlag!)
  // 页面上还有「批量提交」按钮，名字匹配默认是子串匹配，这里必须精确匹配。
  await page.getByRole('button', { name: '提交', exact: true }).click()
  await expect(page.getByText(/得分 \+50/)).toBeVisible({ timeout: 15_000 })

  // 实时榜单出现 Blue 及其攻击得分。快照列出所有已批准队伍（0 分也在列），
  // 所以这里断言该行的攻击分，才能证明提交确实进入了实时积分。
  await page.goto('/play/scoreboard')
  const blueRow = page.getByRole('row').filter({ hasText: 'Blue' })
  await expect(blueRow).toBeVisible({ timeout: 15_000 })
  await expect(blueRow).toContainText('+50')

  // 管理端导出成绩。
  // browser.newContext() 不会继承 config 的 baseURL（playwright 1.65.1 只在
  // page/context fixture 里注入），这里显式传入。
  const adminBrowserCtx = await browser.newContext({ baseURL: BASE })
  const adminPage = await adminBrowserCtx.newPage()
  await adminPage.goto('/login')
  await adminPage.getByLabel('用户名').fill('root')
  await adminPage.getByLabel('密码').fill('e2e-password-123')
  await adminPage.getByRole('button', { name: '登录', exact: true }).click()
  await adminPage.waitForURL('**/admin')
  await adminPage.goto(`/admin/events/${eventID}`)
  const downloadPromise = adminPage.waitForEvent('download')
  await adminPage.getByRole('button', { name: '导出成绩' }).click()
  const download = await downloadPromise
  expect(download.suggestedFilename()).toBe(`scores-${eventID}.csv`)
  await adminBrowserCtx.close()

  // 结束赛事。
  await transition(adminCtx, admin.csrf, eventID, 'finish')
  const eventRes = await adminCtx.get(`${BASE}/api/admin/events/${eventID}`)
  expect((await eventRes.json()).status).toBe('finished')
  await adminCtx.dispose()
  await redCtx.dispose()
})
