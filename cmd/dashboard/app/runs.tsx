import {
  ArrowRight,
  Check,
  ChevronRight,
  CircleDashed,
  CircleX,
  Database,
  HardDrive,
  LoaderCircle,
  Search,
} from 'lucide-react'
import { Run, route, duration, elapsed, paths, stamp } from './model'
import { Dialog, Select, cn, button } from './ui'

const states = {
  Succeeded: [Check, 'text-emerald-800 bg-emerald-50 ring-emerald-600/15'],
  Running: [LoaderCircle, 'text-blue-800 bg-blue-50 ring-blue-600/15'],
  Failed: [CircleX, 'text-red-800 bg-red-50 ring-red-600/15'],
  Pending: [CircleDashed, 'bg-zinc-50 ring-zinc-600/15 text-zinc-600'],
} as const

function Status({ run }: { run: Run }) {
  const [Icon, color] = states[run.Phase]
  return (
    <span
      className={cn(
        'inline-flex items-center gap-1.5 rounded-md px-2 py-1 text-[13px] font-medium ring-1 ring-inset',
        color,
      )}
    >
      <Icon size={13} strokeWidth={2.2} />
      {run.Phase}
    </span>
  )
}

export function Details({ run, close }: { run: Run; close: () => void }) {
  const p = route(run)
  const fields = [
    ['Transfer', p.kind],
    ['Source', p.source + ' / ' + p.from],
    ['Destination', p.target + ' / ' + p.to],
    ['Created', stamp(run.Created)],
    ['Started', run.Started && stamp(run.Started)],
    ['Finished', run.Finished && stamp(run.Finished)],
    ['Duration', elapsed(duration(run))],
    ...(!run.Snapshot
      ? [
          ['Mode', run.Online ? 'Online' : 'Paused writes'],
          ['Reader', run.Reader || 'wire'],
          ['Workers', run.Workers],
          ['Partitions', run.Partitions],
          ['Rows per batch', run.BatchRows],
        ]
      : []),
    ['Columns', run.Mappings.join(', ')],
    ['Job', run.Job],
    ['Worker job', run.WorkerJob],
  ]
  return (
    <Dialog title={run.Name} close={close} drawer>
      <Status run={run} />
      {run.Message && <p className="mt-4 break-words text-muted">{run.Message}</p>}
      <dl className="my-5 divide-y divide-line border-y border-line">
        {fields.map(([k, v]) =>
          v ? (
            <div key={k} className="grid grid-cols-[115px_1fr] gap-2 py-3">
              <dt className="text-muted">{k}</dt>
              <dd className="break-words [overflow-wrap:anywhere]">{v}</dd>
            </div>
          ) : null,
        )}
      </dl>
      <h3 className="font-semibold">Pod attempts</h3>
      <p className="my-2 text-muted">
        {run.Active} active · {run.Succeeded} succeeded · {run.Failed} failed
      </p>
      {run.Conditions.map((c) => (
        <p key={c} className="my-2 break-all font-mono text-[13px] text-muted">
          {c}
        </p>
      ))}
    </Dialog>
  )
}

export function Runs({
  runs,
  query,
  setQuery,
  phase,
  setPhase,
  kind,
  setKind,
  open,
  clear,
  title,
}: {
  runs: Run[]
  query: string
  setQuery: (x: string) => void
  phase: string
  setPhase: (x: string) => void
  kind: string
  setKind: (x: string) => void
  open: (x: string) => void
  clear: () => void
  title: string
}) {
  const filtered = runs.filter((r) => {
    const p = route(r)
    return (
      (phase === 'All statuses' || r.Phase === phase) &&
      (kind === 'All paths' || p.kind === kind) &&
      [r.Name, p.from, p.to, r.Job, r.WorkerJob, p.source, p.target]
        .join(' ')
        .toLowerCase()
        .includes(query.trim().toLowerCase())
    )
  })
  return (
    <section className="pt-3">
      <div className="mb-3.5 flex flex-wrap items-center gap-2">
        <h2 className="mr-auto max-sm:w-full text-[17px] font-semibold tracking-tight">
          {title}
          <span className="ml-2 inline-block rounded-md bg-zinc-100 px-1.5 py-0.5 text-[13px] font-medium tabular-nums text-muted">
            {filtered.length}
          </span>
        </h2>
        <label className="relative max-sm:order-last max-sm:w-full">
          <Search className="absolute left-2.5 top-2.5 text-muted" size={15} />
          <input
            id="search"
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search migrations"
            aria-label="Search migrations"
            className="h-9 w-full rounded-lg border border-line pl-8 pr-8 text-base shadow-control placeholder:text-muted sm:w-56 sm:text-sm"
          />
          {!query && (
            <kbd className="pointer-events-none absolute right-2 top-2 hidden rounded border border-line px-1.5 font-sans text-xs text-muted sm:block">
              /
            </kbd>
          )}
        </label>
        <Select label="Transfer path" value={kind} set={setKind} items={['All paths', ...paths]} />
        <Select
          label="Status"
          value={phase}
          set={setPhase}
          items={['All statuses', ...Object.keys(states)]}
        />
      </div>
      <div className="overflow-hidden rounded-xl border border-line">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead className="bg-canvas text-[13px] text-muted">
              <tr>
                {['Migration', 'Source → Destination', 'Status', 'Duration', 'Created', ''].map((s, i) => (
                  <th
                    key={s}
                    className={cn(
                      'px-2.5 sm:px-4 py-2.5 font-medium',
                      i === 1 && 'hidden xl:table-cell',
                      i === 4 && 'hidden sm:table-cell',
                      i === 3 && 'max-[360px]:hidden',
                      i === 5 && 'w-8 pl-0',
                    )}
                  >
                    {s}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {filtered.map((run) => {
                const p = route(run)
                const Icon = run.Snapshot ? HardDrive : Database
                return (
                  <tr
                    key={run.Name}
                    className="group relative cursor-pointer border-t border-line transition-colors duration-150 hover:bg-zinc-50 motion-reduce:transition-none"
                    onClick={() => open(run.Name)}
                  >
                    <td className="min-w-24 max-w-[200px] px-2.5 sm:px-4 py-3 sm:min-w-[150px] font-medium">
                      <button
                        className="flex w-full items-center gap-2.5 text-left"
                        onClick={(e) => {
                          e.stopPropagation()
                          open(run.Name)
                        }}
                      >
                        <span className="grid size-7 shrink-0 place-items-center rounded-lg bg-canvas text-zinc-600 max-sm:hidden">
                          <Icon size={14} />
                        </span>
                        <span className="break-words [overflow-wrap:anywhere]">{run.Name}</span>
                      </button>
                    </td>
                    <td className="hidden px-4 xl:table-cell">
                      <div className="flex items-center gap-2 font-mono text-[13px] tracking-[-.03em] text-zinc-600">
                        <span
                          className="max-w-36 min-[1380px]:max-w-44 truncate"
                          title={p.source + ' / ' + p.from}
                        >
                          {p.from}
                        </span>
                        <ArrowRight size={13} className="shrink-0 text-zinc-400" />
                        <span
                          className="max-w-36 min-[1380px]:max-w-44 truncate"
                          title={p.target + ' / ' + p.to}
                        >
                          {p.to}
                        </span>
                      </div>
                    </td>
                    <td className="px-2 sm:px-4">
                      <Status run={run} />
                    </td>
                    <td className="whitespace-nowrap px-2 sm:px-4 tabular-nums max-[360px]:hidden">
                      {elapsed(duration(run))}
                    </td>
                    <td className="hidden whitespace-nowrap px-2 sm:px-4 tabular-nums text-muted sm:table-cell">
                      {stamp(run.Created)}
                    </td>
                    <td className="pr-3 text-zinc-400 group-hover:text-ink">
                      <ChevronRight
                        size={16}
                        className="motion-safe:transition-transform motion-safe:group-hover:translate-x-0.5 motion-safe:group-focus-within:translate-x-0.5"
                      />
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
        {!filtered.length && (
          <div className="flex flex-col items-center gap-3 border-t border-line py-10 text-muted">
            {runs.length ? 'No matching migrations' : 'No runs in this view'}
            <button className={button({ size: 'sm' })} onClick={clear}>
              Show all migrations
            </button>
          </div>
        )}
      </div>
    </section>
  )
}
