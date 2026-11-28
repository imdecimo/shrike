import { Link, Outlet } from '@tanstack/react-router'
import { Toaster } from '@/components/ui/sonner'

export function Root() {
  return (
    <div className="min-h-full">
      <header className="border-b border-white/10 px-6 py-4">
        <Link to="/admin" className="text-lg font-semibold tracking-wide text-cyan-300">
          AWD Arena
        </Link>
      </header>
      <main className="mx-auto w-full max-w-6xl p-6">
        <Outlet />
      </main>
      <Toaster theme="dark" />
    </div>
  )
}
