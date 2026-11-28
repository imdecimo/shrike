import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'

function Select({ className, ...props }: ComponentProps<'select'>) {
  return (
    <select
      data-slot="select"
      className={cn(
        'flex h-9 w-full min-w-0 rounded-lg border border-white/15 bg-white/5 px-3 py-1 text-sm text-slate-100 shadow-sm transition-colors outline-none',
        'focus-visible:border-cyan-400/60 focus-visible:ring-3 focus-visible:ring-cyan-400/20',
        'disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50',
        'aria-invalid:border-red-400 aria-invalid:ring-3 aria-invalid:ring-red-400/20',
        '[&>option]:bg-slate-900 [&>option]:text-slate-100',
        className,
      )}
      {...props}
    />
  )
}

export { Select }
