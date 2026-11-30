import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from '@tanstack/react-router'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { AdminSidebar } from './AdminSidebar'

afterEach(cleanup)

function renderSidebar(isPlatformAdmin: boolean) {
  const rootRoute = createRootRoute({ component: Outlet })
  const page = () => <AdminSidebar isPlatformAdmin={isPlatformAdmin} />
  const router = createRouter({
    routeTree: rootRoute.addChildren([
      createRoute({ getParentRoute: () => rootRoute, path: '/admin', component: () => null }),
      createRoute({ getParentRoute: () => rootRoute, path: '/admin/events', component: page }),
      createRoute({ getParentRoute: () => rootRoute, path: '/admin/users', component: () => null }),
      createRoute({ getParentRoute: () => rootRoute, path: '/admin/audit', component: () => null }),
    ]),
    history: createMemoryHistory({ initialEntries: ['/admin/events'] }),
    scrollRestoration: false,
  })
  return render(<RouterProvider router={router} />)
}

describe('AdminSidebar', () => {
  it('shows all platform entries to platform admins', async () => {
    renderSidebar(true)
    for (const label of ['概览', '赛事', '用户', '审计']) {
      expect(await screen.findByRole('link', { name: label })).toBeInTheDocument()
    }
  })

  it('shows only events to event staff', async () => {
    renderSidebar(false)
    expect(await screen.findByRole('link', { name: '赛事' })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: '用户' })).toBeNull()
    expect(screen.queryByRole('link', { name: '审计' })).toBeNull()
  })
})
