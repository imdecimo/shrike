import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from '@tanstack/react-router'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { LoginPage } from './LoginPage'

afterEach(cleanup)

function renderLoginPage() {
  const rootRoute = createRootRoute({ component: LoginPage })
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ['/'] }),
    scrollRestoration: false,
  })
  const queryClient = new QueryClient()

  return render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
}

describe('LoginPage', () => {
  it('links to the first-run setup page', async () => {
    renderLoginPage()

    const link = await screen.findByRole('link', { name: '首次部署？前往初始化' })
    expect(link).toHaveAttribute('href', '/setup')
  })
})
