import { useState } from 'react'
import { ArchiveRestore, ArrowRight, Check, Clock3, Database, ExternalLink, History } from 'lucide-react'
import { Run } from './model'
import { button, cn, Select } from './ui'

function source(r: Run) {
  return r.Database + '.' + r.Collection
}

function utc(r: Run) {
  return new Date(r.Finished).toISOString().slice(0, 19).replace('T', ' ') + ' UTC'
}

export function Recovery({
  runs,
  stale,
  review,
  inspect,
}: {
  runs: Run[]
  stale: boolean
  review: (run: Run) => void
  inspect: (name: string) => void
}) {
  const [until, setUntil] = useState('')
  const [invalidTime, setInvalidTime] = useState(false)
  const [picked, setPicked] = useState('')
  const stages = runs
    .filter(
      (r) =>
        r.Snapshot?.Action === 'stage' && r.Phase === 'Succeeded' && Number.isFinite(Date.parse(r.Finished)),
    )
    .sort((a, b) => Date.parse(b.Finished) - Date.parse(a.Finished))
  const sources = Array.from(new Set(stages.map(source))).sort()
  const [collection, setCollection] = useState(sources[0])
  const current = collection || sources[0]
  const points = stages.filter((r) => source(r) === current)
  const cutoff = until ? Date.parse(until + 'Z') : Infinity
  const matches = invalidTime ? [] : points.filter((r) => Date.parse(r.Finished) <= cutoff)
  const point = picked ? matches.find((r) => r.UID === picked) : matches[0]
  const restores = runs.filter(
    (r) => r.Snapshot?.Action === 'restore' && r.Snapshot.Name === point?.Snapshot?.Name,
  )
  return (
    <div className="grid items-start gap-4 xl:grid-cols-[minmax(0,1.45fr)_minmax(320px,1fr)]">
      <section className="min-w-0 rounded-xl border border-line bg-paper shadow-control">
        <div className="space-y-4 p-5">
          <div>
            <h2 className="text-base font-semibold tracking-tight">Snapshot history</h2>
            <p className="mt-1 text-sm text-muted">Choose an S3 snapshot by its completion time.</p>
          </div>
          {sources.length > 0 && (
            <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,255px)]">
              <div className="grid min-w-0 gap-1.5 [&_select]:w-full [&_select]:truncate text-[13px] font-medium">
                Source collection
                <Select
                  label="Source collection"
                  items={Array.from(new Set([current, ...sources]))}
                  value={current}
                  set={(v) => {
                    setCollection(v)
                    setPicked('')
                  }}
                />
              </div>
              <label className="grid min-w-0 gap-1.5 text-[13px] font-medium">
                Completed by (UTC)
                <input
                  type="datetime-local"
                  step="1"
                  value={until}
                  aria-invalid={invalidTime}
                  onInput={(e) => setInvalidTime(!e.currentTarget.validity.valid)}
                  onChange={(e) => {
                    setUntil(e.target.value)
                    setPicked('')
                  }}
                  className="h-9 w-full min-w-0 max-w-full rounded-lg border border-line px-2 text-sm tabular-nums shadow-control focus:ring-2 focus:ring-indigo-100"
                />
              </label>
            </div>
          )}
        </div>
        <div className="flex items-center justify-between border-y border-line bg-canvas px-5 py-2 text-[13px] text-muted">
          {invalidTime ? (
            <span role="alert">Enter a complete UTC date and time.</span>
          ) : (
            <span>
              {matches.length} matching {matches.length === 1 ? 'snapshot' : 'snapshots'}
            </span>
          )}
          {(until || invalidTime) && (
            <button
              className="font-medium text-accent hover:underline"
              onClick={() => {
                setInvalidTime(false)
                setUntil('')
                setPicked('')
              }}
            >
              Clear cutoff
            </button>
          )}
        </div>
        <div className="max-h-[420px] overflow-y-auto p-2">
          {matches.map((r, i) => (
            <button
              key={r.UID}
              aria-pressed={point?.UID === r.UID}
              onClick={() => setPicked(r.UID)}
              className={cn(
                'flex w-full items-center gap-3 rounded-lg border p-3 text-left motion-safe:transition-colors motion-safe:duration-150',
                point?.UID === r.UID
                  ? 'border-indigo-200 bg-indigo-50/70'
                  : 'border-transparent hover:bg-canvas',
              )}
            >
              <span
                className={cn(
                  'grid size-5 shrink-0 place-items-center rounded-full border',
                  point?.UID === r.UID ? 'border-accent bg-accent text-white' : 'border-zinc-300 bg-white',
                )}
              >
                {point?.UID === r.UID && <Check size={13} />}
              </span>
              <span className="min-w-0">
                <span className="block break-all font-medium">{r.Snapshot?.Name}</span>
                <span className="mt-1 block text-[13px] tabular-nums text-muted">{utc(r)}</span>
              </span>
              {i === 0 && (
                <span className="ml-auto hidden text-xs font-medium text-accent sm:block">Latest match</span>
              )}
            </button>
          ))}
          {!matches.length && (
            <p className="px-4 py-10 text-center text-sm text-muted">
              {!sources.length
                ? 'No completed S3 stages with a recorded finish time.'
                : 'No snapshot matches this cutoff. Try a later time.'}
            </p>
          )}
        </div>
      </section>
      <section className="min-w-0 rounded-xl border border-line bg-paper p-5 shadow-control">
        <h2 className="flex items-center gap-2 text-base font-semibold tracking-tight">
          <ArchiveRestore size={18} className="text-accent" />
          Restore to PostgreSQL
        </h2>
        {point ? (
          <div key={point.UID} className="motion-safe:animate-enter">
            <div className="my-4 space-y-3 rounded-lg bg-canvas p-4 text-sm">
              <p className="break-all font-medium">{point.Snapshot?.Name}</p>
              <p className="flex items-center gap-2 text-muted">
                <Clock3 size={15} />
                {utc(point)}
              </p>
              <p className="flex items-center gap-2 text-muted">
                <Database size={15} />
                New table in public
              </p>
            </div>
            <button
              className={cn(button({ tone: 'solid' }), 'w-full')}
              disabled={stale}
              onClick={() => review(point)}
            >
              Review restore <ArrowRight size={16} />
            </button>
            <button
              className={cn(button({ tone: 'ghost', size: 'sm' }), 'mt-2 w-full')}
              onClick={() => inspect(point.Name)}
            >
              Inspect stage <ExternalLink size={14} />
            </button>
            {restores.length > 0 && (
              <div className="mt-4 border-t border-line pt-4">
                <h3 className="mb-2 flex items-center gap-2 text-sm font-medium">
                  <History size={16} />
                  Restore history
                </h3>
                {restores.map((r) => (
                  <button
                    key={r.UID}
                    className="flex w-full items-center justify-between gap-2 py-2 text-left text-sm hover:text-accent"
                    onClick={() => inspect(r.Name)}
                  >
                    <span className="break-all">{r.Table}</span>
                    <span className="text-muted">{r.Phase}</span>
                  </button>
                ))}
              </div>
            )}
          </div>
        ) : (
          <p role="status" className="mt-4 text-sm text-muted">
            Select a completed snapshot to continue.
          </p>
        )}
        <p className="mt-4 border-t border-line pt-4 text-[13px] leading-5 text-muted">
          Restores use the snapshot contents. Changes after capture are excluded. Exact-time recovery requires
          a PostgreSQL base backup and archived WAL.
        </p>
      </section>
    </div>
  )
}
