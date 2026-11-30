import { useQuery } from '@tanstack/react-query'
import { Outlet, useParams } from '@tanstack/react-router'
import { Button } from '@/components/ui/button'
import { ApiError } from '@/lib/api'
import { useEventRole } from '@/lib/eventRole'
import { eventsApi } from '@/lib/events'
import { EventProvider, type EventContextValue } from './EventContext'
import { EventBackLink, EventHeader } from './EventHeader'
import { EventSidebar } from './EventSidebar'

function EventNotFound() {
  return (
    <section className="space-y-4">
      <EventBackLink />
      <h1 className="text-2xl font-semibold">赛事不存在</h1>
      <p className="text-sm text-slate-400">该赛事可能已被删除，或链接地址有误。</p>
    </section>
  )
}

function EventAccessError({
  error,
  onRetry,
  retrying,
}: {
  error: unknown
  onRetry: () => void
  retrying: boolean
}) {
  if (error instanceof ApiError && error.status === 404) {
    return <EventNotFound />
  }
  if (error instanceof ApiError && error.status === 403) {
    return (
      <section className="space-y-4">
        <EventBackLink />
        <h1 className="text-2xl font-semibold">无权访问</h1>
        <p className="text-sm text-red-400">
          没有权限管理该赛事，请确认当前账号是平台管理员或该赛事的 Staff。
        </p>
      </section>
    )
  }
  return (
    <section className="space-y-4">
      <EventBackLink />
      <h1 className="text-2xl font-semibold">赛事工作区</h1>
      <div className="rounded-xl border border-red-400/20 bg-red-400/5 p-4">
        <p className="text-sm text-red-400">
          {error instanceof ApiError ? error.message : '赛事加载失败，请稍后重试。'}
        </p>
      </div>
      <Button variant="outline" onClick={onRetry} disabled={retrying}>
        重试
      </Button>
    </section>
  )
}

export function EventLayout() {
  const { eventId } = useParams({ from: '/admin/events/$eventId' })
  const id = Number(eventId)
  const validId = Number.isInteger(id) && id > 0
  const eventQuery = useQuery({
    queryKey: ['event', id],
    queryFn: () => eventsApi.get(id),
    enabled: validId,
    retry: false,
  })
  const { role, isLoading: roleLoading } = useEventRole(id)

  if (!validId) return <EventNotFound />
  if (eventQuery.isLoading) {
    return <p className="p-6 text-sm text-slate-400">正在加载赛事…</p>
  }
  if (eventQuery.isError) {
    return (
      <div className="p-6">
        <EventAccessError
          error={eventQuery.error}
          onRetry={() => void eventQuery.refetch()}
          retrying={eventQuery.isFetching}
        />
      </div>
    )
  }

  const event = eventQuery.data
  if (!event) return <EventNotFound />

  const canManageEvent = role === 'platform_admin' || role === 'admin'
  const canManageStaff = role === 'platform_admin' && !roleLoading
  const value: EventContextValue = {
    event,
    role,
    roleLoading,
    canWrite: canManageEvent && !roleLoading,
    canManageEvent,
    canManageStaff,
  }

  return (
    <EventProvider value={value}>
      <div className="space-y-4 p-6">
        <EventHeader />
        <div className="flex min-h-[60vh]">
          <EventSidebar eventId={event.id} />
          <div className="min-w-0 flex-1 p-6">
            <Outlet />
          </div>
        </div>
      </div>
    </EventProvider>
  )
}
