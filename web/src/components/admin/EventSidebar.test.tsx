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
import { EventSidebar } from './EventSidebar'

afterEach(cleanup)

const entries = ['overview', 'targets', 'teams', 'staff', 'ops', 'audit', 'export', 'settings']

function renderSidebar(eventId = 7) {
  const rootRoute = createRootRoute({ component: Outlet })
  const layoutRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/admin/events/$eventId',
    component: Outlet,
  })
  const router = createRouter({
    routeTree: rootRoute.addChildren([
      layoutRoute.addChildren(
        entries.map((entry) =>
          createRoute({
            getParentRoute: () => layoutRoute,
            path: `/${entry}`,
            component: () => <EventSidebar eventId={eventId} />,
          }),
        ),
      ),
    ]),
    history: createMemoryHistory({ initialEntries: ['/admin/events/7/overview'] }),
    scrollRestoration: false,
  })
  return render(<RouterProvider router={router} />)
}

describe('EventSidebar', () => {
  it('renders every event workspace entry', async () => {
    renderSidebar()
    expect(await screen.findByRole('link', { name: '概览' })).toBeInTheDocument()
    for (const label of ['概览', '题目·靶机', '参赛队伍', 'Staff', '运维台', '审计', '导出', '设置']) {
      expect(screen.getByRole('link', { name: label })).toBeInTheDocument()
    }
  })

  it('points every entry at the current event', async () => {
    renderSidebar()
    await screen.findByRole('link', { name: '概览' })
    const labels: [string, string][] = [
      ['overview', '概览'],
      ['targets', '题目·靶机'],
      ['teams', '参赛队伍'],
      ['staff', 'Staff'],
      ['ops', '运维台'],
      ['audit', '审计'],
      ['export', '导出'],
      ['settings', '设置'],
    ]
    for (const [entry, label] of labels) {
      expect(screen.getByRole('link', { name: label })).toHaveAttribute(
        'href',
        `/admin/events/7/${entry}`,
      )
    }
  })
})
