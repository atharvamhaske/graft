'use client'

import { useEffect, useState } from 'react'
import {
  ArrowUpRight,
  BookOpen,
  Boxes,
  CheckCheck,
  ChevronRight,
  Database,
  PackageOpen,
  Archive,
  History,
  Layers,
  Activity,
  Menu,
  PanelLeft,
  Play,
  RefreshCw,
  Timer,
  X,
  type LucideIcon,
} from 'lucide-react'
import { Charts } from './charts'
import { Overview, Run, duration, elapsed } from './model'
import { Details, Runs } from './runs'
import { Dialog, Select, button, cn } from './ui'

const views = [
  ['Overview', Layers],
  ['Migrations', PackageOpen],
  ['Snapshots', Archive],
  ['Retries', History],
] as const
type View = (typeof views)[number][0]
const docs = 'https://github.com/atharvamhaske/graft'

function Metrics({ runs }: { runs: Run[] }) {
  const times = runs
    .map(duration)
    .filter((t): t is number => t !== null)
    .sort((a, b) => a - b)
  const mid = Math.floor(times.length / 2)
  const median = times.length ? (times[mid] + times[(times.length - 1) >> 1]) / 2 : null
  const stats: [string, number | string, LucideIcon][] = [
    ['Total migrations', runs.length, Boxes],
    ['Running', runs.filter((r) => r.Phase === 'Running').length, Activity],
    ['Succeeded', runs.filter((r) => r.Phase === 'Succeeded').length, CheckCheck],
    ['Median duration', elapsed(median), Timer],
  ]
  return (
    <div className="grid grid-cols-2 gap-3 lg:grid-cols-4 lg:gap-3">
      {stats.map(([label, value, Icon]) => (
        <div key={label} className="rounded-xl bg-canvas px-3 py-4 sm:px-5 lg:px-4 xl:px-5">
          <p className="flex items-center gap-2 text-sm font-medium text-muted max-[380px]:min-h-10">
            <Icon className="shrink-0 max-[380px]:hidden" size={17} strokeWidth={1.7} />
            {label}
          </p>
          <p className="mt-2 text-[32px] font-semibold leading-9 tracking-[-.04em] tabular-nums">{value}</p>
        </div>
      ))}
    </div>
  )
}

export default function Page() {
  const [data, setData] = useState<Overview>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(true)
  const [updated, setUpdated] = useState('')
  const [interval, setIntervalValue] = useState('30s')
  const [refresh, setRefresh] = useState(0)
  const [view, setView] = useState<View>('Overview')
  const [mobile, setMobile] = useState(false)
  const [collapsed, setCollapsed] = useState(false)
  const [selected, setSelected] = useState('')
  const [launch, setLaunch] = useState(false)
  const [notice, setNotice] = useState('')
  const [query, setQuery] = useState('')
  const [phase, setPhase] = useState('All statuses')
  const [kind, setKind] = useState('All paths')
  useEffect(() => {
    if (new URLSearchParams(location.search).has('applied')) {
      setNotice('Sample applied. Existing runs keep their results.')
      history.replaceState(null, '', '/')
    }
    const key = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setMobile(false)
      if (
        e.key === '/' &&
        !document.querySelector('dialog[open]') &&
        !(e.target instanceof HTMLInputElement)
      ) {
        e.preventDefault()
        document.getElementById('search')?.focus()
      }
    }
    window.addEventListener('keydown', key)
    return () => window.removeEventListener('keydown', key)
  }, [])
  useEffect(() => {
    const ctl = new AbortController()
    let timer: number
    async function load() {
      setBusy(true)
      try {
        const response = await fetch('/api/overview', { signal: ctl.signal, cache: 'no-store' })
        if (!response.ok) throw Error('Could not reach the Go server.')
        const result: Overview = await response.json()
        if (result.Error) throw Error(result.Error)
        setData(result)
        setUpdated(new Date().toLocaleTimeString([], { hour12: false }))
        setError('')
      } catch (e) {
        if (!ctl.signal.aborted) setError(e instanceof Error ? e.message : 'Refresh failed')
      } finally {
        if (!ctl.signal.aborted) {
          setBusy(false)
          if (interval !== 'Off') timer = window.setTimeout(load, parseInt(interval) * 1000)
        }
      }
    }
    load()
    return () => {
      ctl.abort()
      clearTimeout(timer)
    }
  }, [interval, refresh])

  const runs = [...(data?.Migrations ?? [])].sort((a, b) => b.Created.localeCompare(a.Created))
  const details = runs.find((r) => r.Name === selected)
  const visible = runs.filter((r) =>
    view === 'Snapshots' ? !!r.Snapshot : view === 'Retries' ? r.Failed > 0 : true,
  )
  const navigate = (target: View) => {
    setView(target)
    setMobile(false)
    setQuery('')
    setPhase('All statuses')
    setKind('All paths')
    window.scrollTo(0, 0)
  }
  const descriptions = {
    Overview: 'Migration overview',
    Migrations: 'All migrations',
    Snapshots: 'S3 snapshots',
    Retries: 'Runs with failed pods',
  }
  const sidebar = (
    <div className="flex min-h-full flex-col bg-rail">
      <div className="flex h-20 items-center justify-between px-5">
        <img width="108" height="33" src="/logo.svg" alt="Graft" />
        <button
          aria-label="Close navigation"
          className={cn(button({ tone: 'ghost', size: 'icon' }), 'lg:hidden')}
          onClick={() => setMobile(false)}
        >
          <X size={17} />
        </button>
      </div>
      <nav className="px-3">
        <p className="mb-2 px-2.5 text-[13px] font-medium text-muted">Workspace</p>
        <div className="relative isolate">
          <div
            aria-hidden
            className="absolute inset-x-0 top-0 -z-10 h-10 rounded-lg bg-white shadow-control ring-1 ring-inset ring-line motion-safe:transition-transform motion-safe:duration-200 motion-safe:ease-snap"
            style={{ transform: `translateY(${views.findIndex(([name]) => name === view) * 44}px)` }}
          />
          {views.map(([label, Icon]) => (
            <button
              key={label}
              onClick={() => navigate(label)}
              aria-current={view === label ? 'page' : undefined}
              className={cn(
                'mb-1 flex h-10 w-full items-center gap-3 rounded-lg px-2.5 font-medium transition-colors duration-150 motion-reduce:transition-none',
                view === label ? 'text-ink [&>svg]:text-accent' : 'text-zinc-600 hover:bg-white/60',
              )}
            >
              <Icon size={19} strokeWidth={1.65} />
              {label}
              {label === 'Retries' && runs.some((r) => r.Failed > 0) && (
                <span className="ml-auto rounded border border-line bg-white px-1.5 text-[13px] tabular-nums">
                  {runs.filter((r) => r.Failed > 0).length}
                </span>
              )}
            </button>
          ))}
        </div>
      </nav>
      <div className="mt-5 px-3">
        <p className="mb-2 px-2.5 text-[13px] font-medium text-muted">Resources</p>
        {(
          [
            ['Documentation', BookOpen, docs + '#readme'],
            ['Operator guide', Boxes, docs + '/tree/main/operator'],
            ['Benchmarks', Timer, docs + '/blob/main/docs/benchmarks.md'],
          ] as const
        ).map(([label, Icon, url]) => (
          <a
            key={label}
            href={url}
            target="_blank"
            rel="noreferrer"
            className="flex h-9 items-center gap-3 rounded-lg px-2.5 text-zinc-600 hover:bg-white/60"
          >
            <Icon size={19} strokeWidth={1.65} />
            {label}
            <ArrowUpRight size={13} className="ml-auto text-zinc-400" />
          </a>
        ))}
      </div>
      <div className="mt-auto px-5 py-5">
        {' '}
        <p className="flex items-center gap-2 border-t border-line pt-4 text-[13px] text-muted">
          <span
            className={cn(
              'size-2 rounded-full',
              error ? 'bg-red-600' : data ? 'bg-emerald-600' : 'bg-zinc-400',
            )}
          />
          {error ? 'Refresh failed' : data ? 'Cluster connected' : 'Connecting…'}
        </p>
      </div>
    </div>
  )
  return (
    <div className="min-h-screen bg-rail lg:py-2 lg:pr-2">
      {mobile && (
        <button
          aria-label="Dismiss navigation"
          onClick={() => setMobile(false)}
          className="fixed inset-0 z-30 bg-black/25 lg:hidden"
        />
      )}
      <aside
        className={cn(
          'fixed inset-y-0 left-0 z-40 w-[230px] overflow-auto bg-rail',
          mobile ? 'max-lg:translate-x-0' : 'max-lg:-translate-x-full max-lg:invisible',
          collapsed ? 'lg:-translate-x-full lg:invisible' : 'lg:translate-x-0',
          'motion-safe:transition-[transform,visibility] motion-safe:duration-200 motion-safe:ease-snap',
        )}
      >
        {sidebar}
      </aside>
      <div
        className={cn(
          'min-h-screen lg:min-h-[calc(100vh-16px)] bg-white lg:rounded-2xl motion-safe:transition-[margin] motion-safe:duration-200 motion-safe:ease-snap',
          collapsed ? 'lg:ml-2' : 'lg:ml-[230px]',
        )}
      >
        <header className="flex h-[60px] items-center gap-3 px-4 sm:px-7 lg:px-8">
          <button
            aria-label="Toggle navigation"
            onClick={() =>
              window.matchMedia('(min-width:1024px)').matches ? setCollapsed(!collapsed) : setMobile(!mobile)
            }
            className={cn(button({ tone: 'ghost', size: 'icon' }), '-ml-2')}
          >
            <Menu className="lg:hidden" size={17} />
            <PanelLeft className="hidden lg:block" size={16} />
          </button>
          <span className="hidden h-4 w-px bg-line sm:block" />
          <img width="20" height="20" src="/graft.svg" alt="Graft" className="lg:hidden" />
          <span className="hidden text-muted lg:inline">Workspace</span>
          <ChevronRight className="hidden text-zinc-400 lg:block" size={14} />
          <span className="font-medium">{view}</span>
          <div className="ml-auto flex items-center">
            <span className="mr-3 hidden text-[13px] tabular-nums text-muted sm:inline" aria-live="polite">
              {busy ? 'Updating…' : updated && 'Updated ' + updated}
            </span>
            <button
              className={cn(
                button({ size: 'icon' }),
                'rounded-r-none border-r-0 enabled:active:scale-100',
              )}
              title="Refresh status"
              aria-label="Refresh status"
              disabled={busy}
              onClick={() => setRefresh((x) => x + 1)}
            >
              <RefreshCw size={16} className={cn(busy && 'motion-safe:animate-spin')} />
            </button>
            <Select
              joined
              label="Automatic refresh"
              items={['Off', '10s', '30s', '60s']}
              value={interval}
              set={setIntervalValue}
            />
          </div>
        </header>
        <main
          key={view}
          className="motion-safe:animate-enter mx-auto max-w-[1600px] space-y-5 px-4 pb-6 pt-3 sm:px-7 lg:px-8"
        >
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="min-w-0 max-w-full">
              <h1 className="text-[24px] sm:text-[28px] font-semibold leading-tight tracking-[-.04em]">
                {descriptions[view]}
              </h1>
              {data && (
                <p className="mt-1.5 text-sm text-muted break-words">
                  Cluster <span className="font-medium text-ink">{data.Context}</span>{' '}
                  <span className="mx-1 text-zinc-400">/</span> Namespace{' '}
                  <span className="font-medium text-ink">{data.Namespace}</span>
                </p>
              )}
            </div>
            <button className={button({ tone: 'solid' })} onClick={() => setLaunch(true)}>
              <Play
                className="motion-safe:transition-transform motion-safe:duration-150 motion-safe:group-hover:translate-x-0.5"
                size={15}
                fill="currentColor"
              />
              Run sample
            </button>
          </div>
          {notice && (
            <p
              role="status"
              className="flex items-center justify-between rounded-lg border border-indigo-200 bg-indigo-50 p-3 text-indigo-950 motion-safe:animate-enter"
            >
              {notice}
              <button aria-label="Dismiss" onClick={() => setNotice('')}>
                <X size={16} />
              </button>
            </p>
          )}
          {error && (
            <p role="alert" className="rounded-lg border border-red-200 bg-red-50 p-3 text-red-900">
              {error} {data && 'Showing the last successful refresh.'}
            </p>
          )}
          {!data && !error && (
            <p role="status" className="py-14 text-center text-muted">
              Reading migrations from Kubernetes…
            </p>
          )}
          {data && (
            <div className="space-y-3">
              {view === 'Overview' && (
                <>
                  <Metrics runs={runs} />
                  <Charts
                    runs={runs}
                    filter={(p) => {
                      navigate('Migrations')
                      setKind(p)
                    }}
                  />
                </>
              )}
              {view === 'Snapshots' && (
                <p className="text-sm text-muted">
                  Open a successful S3 stage to restore it into a new PostgreSQL table.
                </p>
              )}
              <Runs
                title={view === 'Overview' ? 'Recent migrations' : 'Runs'}
                runs={visible}
                {...{ query, setQuery, phase, setPhase, kind, setKind }}
                open={setSelected}
                clear={() => navigate('Migrations')}
              />
            </div>
          )}
        </main>
      </div>
      {details && (
        <Details
          run={details}
          allowRestore={!error}
          onRestored={(table) => {
            setSelected('')
            navigate('Snapshots')
            setNotice('Restore requested for ' + table + '. Follow its progress below.')
            setRefresh((x) => x + 1)
          }}
          close={() => setSelected('')}
        />
      )}
      {launch && (
        <Dialog title="Run a sample" close={() => setLaunch(false)}>
          <p className="mb-4 text-muted">
            Use the seeded Tilt cluster. Applying a completed sample keeps its existing tables.
          </p>
          <p className="mb-3 break-words font-mono text-[13px]">
            {data?.Context} / {data?.Namespace}
          </p>
          <form action="/launch" method="post" className="grid gap-2">
            {(
              [
                ['orders', 'Shop orders', '4 rows'],
                ['jsonplaceholder', 'Users and todos', '210 rows'],
              ] as const
            ).map(([value, label, rows]) => (
              <button
                disabled={!data || !!error}
                className="group flex items-center gap-3 rounded-xl border border-line p-4 text-left hover:bg-canvas disabled:opacity-50 motion-safe:transition-[background-color,transform] motion-safe:active:scale-[.98]"
                key={value}
                name="sample"
                value={value}
              >
                <Database size={16} />
                {label}
                <span className="ml-auto text-[13px] text-muted">{rows}</span>
                <ChevronRight
                  size={14}
                  className="motion-safe:transition-transform motion-safe:group-hover:translate-x-0.5"
                />
              </button>
            ))}
          </form>
        </Dialog>
      )}
    </div>
  )
}
