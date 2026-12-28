import { clsx, type ClassValue } from 'clsx'
import { twMerge } from 'tailwind-merge'
import { cva } from 'class-variance-authority'
import { ChevronDown, X } from 'lucide-react'
import { useEffect, useRef } from 'react'

export const cn = (...values: ClassValue[]) => twMerge(clsx(values))
export const button = cva(
  'inline-flex shrink-0 items-center justify-center gap-2 rounded-lg text-sm font-medium transition-[background-color,transform,box-shadow] duration-150 ease-snap enabled:active:scale-[.97] motion-reduce:transition-none motion-reduce:enabled:active:scale-100 focus-visible:outline-offset-2 disabled:cursor-not-allowed disabled:opacity-50',
  {
    variants: {
      tone: {
        solid:
          'group bg-accent bg-gradient-to-b from-white/10 to-transparent text-white border border-indigo-700 shadow-primary enabled:hover:bg-indigo-700 enabled:active:shadow-none motion-safe:enabled:hover:-translate-y-px motion-safe:enabled:active:translate-y-0 focus-visible:ring-2 focus-visible:ring-accent focus-visible:ring-offset-2',
        border: 'border border-line bg-white shadow-control hover:bg-zinc-100',
        ghost: 'hover:bg-zinc-100 text-muted hover:text-ink',
      },
      size: { sm: 'h-9 px-3 text-sm', base: 'h-10 px-4', icon: 'size-9' },
    },
    defaultVariants: { tone: 'border', size: 'base' },
  },
)

export function Select({
  label,
  value,
  set,
  items,
  joined = false,
}: {
  label: string
  value: string
  set: (v: string) => void
  items: string[]
  joined?: boolean
}) {
  return (
    <label className="relative inline-flex min-w-0">
      <select
        aria-label={label}
        value={value}
        onChange={(e) => set(e.target.value)}
        className={cn(
          button({ size: 'sm' }),
          'picker max-w-full cursor-pointer appearance-none pr-7 enabled:active:scale-100',
          joined && 'w-[68px] rounded-l-none tabular-nums',
        )}
      >
        {items.map((x) => (
          <option key={x} value={x}>{x}</option>
        ))}
      </select>
      <ChevronDown size={13} aria-hidden className="pointer-events-none absolute right-2 top-3 text-muted" />
    </label>
  )
}

export function Dialog({
  title,
  close,
  children,
  drawer = false,
}: {
  title: string
  close: () => void
  children: React.ReactNode
  drawer?: boolean
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const leaving = useRef(false)
  const resting = { opacity: 1, transform: 'none' }
  const hidden = drawer
    ? { opacity: 0, transform: 'translateX(32px)' }
    : { opacity: 0, transform: 'translateY(6px) scale(.97)' }
  function dismiss() {
    if (leaving.current) return
    if (!ref.current || window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
      close()
      return
    }
    leaving.current = true
    const motion = ref.current.animate([resting, hidden], {
      duration: 130,
      easing: 'ease-in',
      fill: 'forwards',
    })
    motion.onfinish = close
  }
  useEffect(() => {
    const el = ref.current!
    el.showModal()
    if (!window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
      el.animate([hidden, resting], { duration: drawer ? 230 : 180, easing: 'cubic-bezier(.2,.8,.2,1)' })
    }
    return () => el.close()
  }, [])
  return (
    <dialog
      ref={ref}
      aria-label={title}
      onCancel={(e) => {
        e.preventDefault()
        dismiss()
      }}
      onClick={(e) => {
        if (e.target === e.currentTarget) dismiss()
      }}
      className={cn(
        'w-[min(440px,94vw)] overflow-y-auto rounded-2xl bg-white text-ink shadow-xl backdrop:bg-black/25',
        drawer && 'm-0 ml-auto h-dvh max-h-none w-[min(480px,100vw)] max-w-full rounded-none',
      )}
    >
      <div className="p-6">
        <div className="mb-4 flex items-center justify-between gap-2">
          <h2 className="truncate text-lg font-semibold tracking-tight">{title}</h2>
          <button aria-label="Close" className={button({ tone: 'ghost', size: 'icon' })} onClick={dismiss}>
            <X size={18} />
          </button>
        </div>
        {children}
      </div>
    </dialog>
  )
}
