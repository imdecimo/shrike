import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'

function Textarea({ className, ...props }: ComponentProps<'textarea'>) {
  return (
    <textarea
      data-slot="textarea"
      className={cn(
        'flex min-h-20 w-full min-w-0 rounded-lg border border-white/15 bg-white/5 px-3 py-2 text-sm text-slate-100 shadow-sm transition-colors outline-none',
        'placeholder:text-slate-500 selection:bg-cyan-500/30',
        'focus-visible:border-cyan-400/60 focus-visible:ring-3 focus-visible:ring-cyan-400/20',
        'disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50',
        'aria-invalid:border-red-400 aria-invalid:ring-3 aria-invalid:ring-red-400/20',
        className,
      )}
      {...props}
    />
  )
}

export { Textarea }
