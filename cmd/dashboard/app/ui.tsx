import { clsx, type ClassValue } from 'clsx'
import { twMerge } from 'tailwind-merge'
import { cva } from 'class-variance-authority'
import { ChevronDown, X } from 'lucide-react'
import { useEffect, useRef } from 'react'

export const cn = (...values: ClassValue[]) => twMerge(clsx(values))
export const button = cva(
  'inline-flex shrink-0 items-center justify-center gap-2 rounded-lg text-[13px] font-medium tracking-[-.02em] transition-[background-color,transform] duration-150 ease-out active:scale-[.97] motion-reduce:transition-none motion-reduce:active:scale-100 focus-visible:outline-offset-2 disabled:opacity-50',
  {
    variants: {
      tone: {
        solid: 'bg-ink text-white border border-black shadow-control hover:bg-zinc-700',
        border: 'border border-line bg-white shadow-control hover:bg-zinc-50',
        ghost: 'hover:bg-zinc-100 text-muted hover:text-ink',
      },
      size: { sm: 'h-8 px-2.5 text-xs', base: 'h-9 px-3.5', icon: 'size-8' },
    },
    defaultVariants: { tone: 'border', size: 'base' },
  },
)

export function Select({
  label,
  value,
  set,
  items,
}: {
  label: string
  value: string
  set: (v: string) => void
  items: string[]
}) {
  return (
    <label className="relative inline-flex min-w-0">
      <select
        aria-label={label}
        value={value}
        onChange={(e) => set(e.target.value)}
        className={cn(button({ size: 'sm' }), 'max-w-full cursor-pointer appearance-none pr-7')}
      >
        {items.map((x) => (
          <option key={x}>{x}</option>
        ))}
      </select>
      <ChevronDown
        size={13}
        aria-hidden
        className="pointer-events-none absolute right-2 top-2.5 text-muted"
      />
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
  useEffect(() => {
    const el = ref.current!
    el.showModal()
    return () => el.close()
  }, [])
  return (
    <dialog
      ref={ref}
      aria-label={title}
      onCancel={close}
      onClick={(e) => {
        if (e.target === e.currentTarget) close()
      }}
      className={cn(
        'w-[min(440px,94vw)] overflow-y-auto rounded-2xl bg-white text-ink shadow-xl backdrop:bg-black/25',
        drawer && 'm-0 ml-auto h-dvh max-h-none w-[min(480px,100vw)] max-w-full rounded-none',
      )}
    >
      <div className="p-6">
        <div className="mb-4 flex items-center justify-between gap-2">
          <h2 className="truncate text-lg font-semibold tracking-tight">{title}</h2>
          <button aria-label="Close" className={button({ tone: 'ghost', size: 'icon' })} onClick={close}>
            <X size={18} />
          </button>
        </div>
        {children}
      </div>
    </dialog>
  )
}
