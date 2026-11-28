import { useQuery } from '@tanstack/react-query'
import { useMe } from './auth'
import { staffApi } from './staff'

export type EventRole = 'platform_admin' | 'admin' | 'referee' | 'none'

export type EventRoleState = {
  role: EventRole
  isLoading: boolean
}

// 解析当前账号在单个赛事中的角色：平台管理员优先，其余取 event_staff 记录。
// 读不到 staff 列表（403 / 网络错误）时按无权限处理，避免高估权限。
export function useEventRole(eventId: number): EventRoleState {
  const meQuery = useMe()
  const me = meQuery.data
  const isPlatformAdmin = me?.user.role === 'platform_admin'
  const canReadStaff =
    meQuery.isSuccess && me !== null && !isPlatformAdmin && eventId > 0

  const staffQuery = useQuery({
    queryKey: ['staff', eventId],
    queryFn: () => staffApi.list(eventId),
    retry: false,
    enabled: canReadStaff,
  })

  if (isPlatformAdmin) {
    return { role: 'platform_admin', isLoading: false }
  }
  if (!canReadStaff) {
    return { role: 'none', isLoading: meQuery.isPending }
  }
  if (!staffQuery.isSuccess) {
    return { role: 'none', isLoading: staffQuery.isPending }
  }
  const member = me
    ? staffQuery.data.staff.find((item) => item.user_id === me.user.id)
    : undefined
  return { role: member?.role ?? 'none', isLoading: false }
}
