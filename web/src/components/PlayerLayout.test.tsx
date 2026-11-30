import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from '@tanstack/react-router'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { PlayerLayout } from './PlayerLayout'

afterEach(cleanup)

function renderPlayer(initial = '/') {
  const rootRoute = createRootRoute({ component: PlayerLayout })
  const page = (label: string) => () => <p>{label}</p>
  const router = createRouter({
    routeTree: rootRoute.addChildren([
      createRoute({ getParentRoute: () => rootRoute, path: '/', component: page('比赛页') }),
      createRoute({ getParentRoute: () => rootRoute, path: '/play', component: page('比赛页') }),
      createRoute({ getParentRoute: () => rootRoute, path: '/play/team', component: page('队伍页') }),
      createRoute({ getParentRoute: () => rootRoute, path: '/play/scoreboard', component: page('榜单页') }),
    ]),
    history: createMemoryHistory({ initialEntries: [initial] }),
    scrollRestoration: false,
  })
  return render(<RouterProvider router={router} />)
}

describe('PlayerLayout', () => {
  it('shows only player entries', async () => {
    renderPlayer()
    for (const label of ['比赛', '我的队伍', '实时榜单']) {
      expect(await screen.findByRole('link', { name: label })).toBeInTheDocument()
    }
    expect(screen.getByRole('link', { name: '比赛' })).toHaveAttribute('href', '/play')
    expect(screen.getByRole('link', { name: '我的队伍' })).toHaveAttribute('href', '/play/team')
    expect(screen.getByRole('link', { name: '实时榜单' })).toHaveAttribute('href', '/play/scoreboard')
    expect(screen.queryByRole('link', { name: '用户' })).toBeNull()
    expect(screen.queryByRole('link', { name: '管理' })).toBeNull()
  })

  it('keeps the player navigation on nested pages', async () => {
    renderPlayer('/play/team')
    expect(await screen.findByText('队伍页')).toBeInTheDocument()
    for (const label of ['比赛', '我的队伍', '实时榜单']) {
      expect(screen.getByRole('link', { name: label })).toBeInTheDocument()
    }
  })
})
