import { useState } from 'react'
import { Area, AreaChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { Run, route, paths, duration, elapsed, stamp } from './model'
import { cn } from './ui'

export function Charts({ runs, filter }: { runs: Run[]; filter: (kind: string) => void }) {
  const [metric, setMetric] = useState('Duration')
  const [highlight, setHighlight] = useState<string | null>(null)
  const times = metric === 'Duration'
  const ink = times ? '#4f46e5' : '#0e7490'
  const rows = runs
    .slice()
    .reverse()
    .map((run) => ({
      name: run.Name,
      date: stamp(run.Created),
      value: times ? duration(run) : run.Active + run.Succeeded + run.Failed,
    }))
    .filter((row) => row.value !== null)
  const series = paths.map((name, i) => ({
    name,
    count: runs.filter((r) => route(r).kind === name).length,
    fill: ['#4f46e5', '#0891b2', '#10b981'][i],
  }))
  const selected = series.find((s) => s.name === highlight)
  let offset = 0
  return (
    <div className="grid grid-cols-1 gap-3 xl:grid-cols-[minmax(0,1.9fr)_minmax(315px,1fr)]">
      <section className="min-w-0 rounded-xl bg-canvas px-5 pb-4 pt-4">
        <div className="flex items-center justify-between gap-2 flex-wrap">
          <h2 className="text-[17px] font-semibold tracking-tight">Run history</h2>
          <div
            role="group"
            aria-label="Chart metric"
            className="relative isolate grid grid-cols-2 rounded-lg bg-zinc-200/70 p-1 text-sm font-medium"
          >
            <span
              aria-hidden
              className={cn(
                'absolute inset-y-1 left-1 -z-10 w-[calc(50%-4px)] rounded-md bg-white shadow-sm ring-1 ring-black/5 motion-safe:transition-transform motion-safe:duration-200 motion-safe:ease-snap',
                !times && 'translate-x-full',
              )}
            />
            {['Duration', 'Pods'].map((item) => (
              <button
                key={item}
                aria-pressed={metric === item}
                className="rounded-md px-2.5 py-1.5 text-muted hover:text-ink aria-pressed:text-accent"
                onClick={() => setMetric(item)}
              >
                {item}
              </button>
            ))}
          </div>
        </div>
        <p className="mb-4 text-[13px] text-muted">
          {times ? 'Job duration by migration' : 'Pod count by migration'} · Oldest first
        </p>
        <div key={metric} className="motion-safe:animate-reveal h-[190px] text-xs tabular-nums text-muted">
          {!rows.length ? (
            <p className="grid h-full place-items-center">No recorded {times ? 'durations' : 'pods'}</p>
          ) : (
            <ResponsiveContainer width="100%" height="100%">
              <AreaChart data={rows} margin={{ top: 8, right: 14, left: 0, bottom: 0 }}>
                <defs>
                  <pattern
                    id="lines"
                    width="5"
                    height="5"
                    patternUnits="userSpaceOnUse"
                    patternTransform="rotate(-38)"
                  >
                    <path d="M0 0V5" stroke={ink} strokeOpacity={0.27} strokeWidth="1.6" />
                  </pattern>
                </defs>
                <CartesianGrid vertical={false} strokeDasharray="3 4" stroke="#dadade" />
                <XAxis
                  dataKey="name"
                  axisLine={false}
                  tickLine={false}
                  tickMargin={9}
                  minTickGap={22}
                  tick={{ fill: '#57575f' }}
                />
                <YAxis
                  width={times ? 72 : 40}
                  axisLine={false}
                  tickLine={false}
                  tickMargin={8}
                  allowDecimals={false}
                  tickFormatter={(n) => (times ? elapsed(n) : String(n))}
                  tick={{ fill: '#57575f' }}
                />
                <Tooltip
                  cursor={{ stroke: ink, strokeDasharray: '4 4' }}
                  content={({ active, payload }) => {
                    const point = payload?.[0]?.payload
                    return active && point ? (
                      <div className="rounded-lg border border-line bg-white px-3 py-2 text-[13px] shadow-md">
                        <div>{point.date}</div>
                        <div className="mt-1 font-medium text-ink">
                          {point.name} · {times ? elapsed(point.value) : point.value + ' pods'}
                        </div>
                      </div>
                    ) : null
                  }}
                />
                <Area
                  dataKey="value"
                  type="monotone"
                  stroke={ink}
                  strokeWidth={2.5}
                  fill="url(#lines)"
                  fillOpacity={1}
                  isAnimationActive={false}
                  dot={{ r: 3, fill: '#fff', strokeWidth: 1.7 }}
                  activeDot={{ r: 5, fill: ink, stroke: '#fff', strokeWidth: 2 }}
                />
              </AreaChart>
            </ResponsiveContainer>
          )}
        </div>
      </section>
      <section className="min-w-0 rounded-xl bg-canvas px-5 pb-5 pt-5">
        <h2 className="text-[17px] font-semibold tracking-tight">Transfer paths</h2>
        <p className="mt-1 text-[13px] text-muted">Migrations by type</p>
        <div className="flex min-h-[186px] max-w-[410px] mx-auto flex-wrap items-center justify-around gap-4 pt-3">
          <div className="relative w-[min(150px,43%)] min-w-[120px]">
            <svg viewBox="0 0 120 120" className="w-full -rotate-90 motion-safe:animate-dial" aria-hidden>
              {series.map((s) => {
                const width = runs.length ? (100 * s.count) / runs.length : 0
                const start = offset
                offset += width
                return (
                  width > 0 && (
                    <circle
                      key={s.name}
                      cx="60"
                      cy="60"
                      r="51"
                      pathLength="100"
                      fill="none"
                      strokeWidth={highlight === s.name ? 16 : 12}
                      opacity={highlight && highlight !== s.name ? 0.35 : 1}
                      className="motion-safe:transition-[stroke-width,opacity] motion-safe:duration-150 motion-safe:ease-snap"
                      stroke={s.fill}
                      strokeDashoffset={-start}
                      strokeDasharray={width === 100 ? '100 0' : Math.max(0.1, width - 0.7) + ' 100'}
                    />
                  )
                )
              })}
            </svg>
            <div className="absolute inset-0 flex flex-col items-center justify-center">
              <strong className="text-[28px] font-semibold tracking-tighter">
                {selected?.count ?? runs.length}
              </strong>
              <span className="text-[13px] text-muted">{highlight ?? 'Total'}</span>
            </div>
          </div>
          <div className="min-w-36 flex-1 space-y-1">
            {series.map((s) => (
              <button
                key={s.name}
                onMouseEnter={() => setHighlight(s.name)}
                onMouseLeave={() => setHighlight(null)}
                onFocus={() => setHighlight(s.name)}
                onBlur={() => setHighlight(null)}
                onClick={() => filter(s.name)}
                className="flex w-full items-center gap-2 rounded-md px-1.5 py-2 text-sm hover:bg-white focus-visible:bg-zinc-100 motion-safe:transition-colors"
              >
                <svg width="10" height="10" aria-hidden>
                  <rect width="10" height="10" rx="3" fill={s.fill} />
                </svg>
                {s.name}
                <span className="ml-auto font-semibold tabular-nums">{s.count}</span>
              </button>
            ))}
          </div>
        </div>
      </section>
    </div>
  )
}
