const sizes = { sm: 'h-7 w-7 text-xs', md: 'h-10 w-10 text-sm', lg: 'h-16 w-16 text-lg' }

export function Avatar({ username, avatarUrl, size = 'md' }: {
  username: string
  avatarUrl?: string | null
  size?: keyof typeof sizes
}) {
  if (avatarUrl) {
    return <img src={avatarUrl} alt={`${username} 的头像`} className={`${sizes[size]} shrink-0 rounded-full border border-white/10 object-cover`} />
  }
  const colors = ['bg-cyan-500/20 text-cyan-200', 'bg-emerald-500/20 text-emerald-200', 'bg-amber-500/20 text-amber-200', 'bg-rose-500/20 text-rose-200']
  let hash = 0
  for (const ch of username) hash = (hash * 31 + ch.charCodeAt(0)) >>> 0
  return <span className={`${sizes[size]} ${colors[hash % colors.length]} inline-flex shrink-0 items-center justify-center rounded-full border border-white/10 font-medium uppercase`}>{username.slice(0, 1).toUpperCase()}</span>
}
