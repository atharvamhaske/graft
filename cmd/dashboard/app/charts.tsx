import { useState } from 'react'
import { Area, AreaChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { Run, route, paths, duration, elapsed, stamp } from './model'
import { Select } from './ui'

export function Charts({ runs, filter }: { runs: Run[]; filter: (kind: string) => void }) {
  const [metric, setMetric] = useState('Duration')
  const times = metric === 'Duration'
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
    fill: ['#202024', '#888890', '#d1d1d6'][i],
  }))
  let offset = 0
  return (
    <div className="grid grid-cols-1 gap-4 xl:grid-cols-[minmax(0,1.9fr)_minmax(315px,1fr)]">
      <section className="min-w-0 rounded-xl border border-line px-5 pb-4 pt-4">
        <div className="flex items-center justify-between gap-2">
          <h2 className="text-[15px] font-semibold tracking-tight">Run history</h2>
          <Select label="Chart metric" items={['Duration', 'Pods']} value={metric} set={setMetric} />
        </div>
        <p className="mb-4 text-xs text-muted">
          {times ? 'Job duration by migration' : 'Pod count by migration'} · Oldest first
        </p>
        <div className="h-[185px] text-[11px] tabular-nums text-muted">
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
                    <path d="M0 0V5" stroke="#b8b8bf" strokeWidth="1.3" />
                  </pattern>
                </defs>
                <CartesianGrid vertical={false} strokeDasharray="3 4" stroke="#e4e4e7" />
                <XAxis
                  dataKey="name"
                  axisLine={false}
                  tickLine={false}
                  tickMargin={9}
                  minTickGap={22}
                  tick={{ fill: '#71717a' }}
                />
                <YAxis
                  width={43}
                  axisLine={false}
                  tickLine={false}
                  tickMargin={8}
                  allowDecimals={false}
                  tickFormatter={(n) => (times ? elapsed(n) : String(n))}
                  tick={{ fill: '#71717a' }}
                />
                <Tooltip
                  cursor={{ stroke: '#aaa', strokeDasharray: '4 4' }}
                  content={({ active, payload }) => {
                    const point = payload?.[0]?.payload
                    return active && point ? (
                      <div className="rounded-lg border border-line bg-white px-3 py-2 text-xs shadow-md">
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
                  stroke="#212124"
                  strokeWidth={2}
                  fill="url(#lines)"
                  fillOpacity={1}
                  isAnimationActive={false}
                  dot={{ r: 3, fill: '#fff', strokeWidth: 1.7 }}
                  activeDot={{ r: 5, fill: '#18181b', stroke: '#fff', strokeWidth: 2 }}
                />
              </AreaChart>
            </ResponsiveContainer>
          )}
        </div>
      </section>
      <section className="min-w-0 rounded-xl border border-line px-5 pb-5 pt-5">
        <h2 className="text-[15px] font-semibold tracking-tight">Transfer paths</h2>
        <p className="mt-1 text-xs text-muted">Migrations by type</p>
        <div className="flex min-h-[186px] max-w-[410px] mx-auto flex-wrap items-center justify-around gap-4 pt-3">
          <div className="relative w-[min(150px,43%)] min-w-[120px]">
            <svg viewBox="0 0 120 120" className="w-full -rotate-90" aria-hidden>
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
                      strokeWidth="13"
                      stroke={s.fill}
                      strokeDashoffset={-start}
                      strokeDasharray={width === 100 ? '100 0' : Math.max(0.1, width - 0.7) + ' 100'}
                    />
                  )
                )
              })}
            </svg>
            <div className="absolute inset-0 flex flex-col items-center justify-center">
              <strong className="text-[28px] font-semibold tracking-tighter">{runs.length}</strong>
              <span className="text-xs text-muted">Total</span>
            </div>
          </div>
          <div className="min-w-32 flex-1 space-y-1">
            {series.map((s) => (
              <button
                key={s.name}
                onClick={() => filter(s.name)}
                className="flex w-full items-center gap-2 rounded-md px-1.5 py-2 text-xs hover:bg-canvas"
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
