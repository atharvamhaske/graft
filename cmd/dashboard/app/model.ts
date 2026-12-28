export interface Run {
  UID: string
  Name: string
  Phase: 'Pending' | 'Running' | 'Succeeded' | 'Failed'
  Created: string
  Started: string
  Finished: string
  Database: string
  Collection: string
  Table: string
  Online: boolean
  Reader: string
  Workers: number
  WorkerPods: number
  BatchRows: number
  Partitions: number
  Job: string
  WorkerJob: string
  Message: string
  Conditions: string[]
  Mappings: string[]
  Active: number
  Succeeded: number
  Failed: number
  Snapshot: { Action: 'stage' | 'restore'; Name: string } | null
}

export interface Overview {
  Context: string
  Namespace: string
  Migrations: Run[]
  Error: string
}

export const paths = ['Direct copy', 'S3 stage', 'S3 restore'] as const

export function route(run: Run) {
  const stage = run.Snapshot?.Action === 'stage'
  const restore = run.Snapshot?.Action === 'restore'
  return {
    source: restore ? 'S3' : 'FerretDB',
    from: restore ? run.Snapshot!.Name : run.Database + '.' + run.Collection,
    target: stage ? 'S3' : 'PostgreSQL',
    to: stage ? run.Snapshot!.Name : run.Table,
    kind: stage ? paths[1] : restore ? paths[2] : paths[0],
  }
}

export function duration(run: Run) {
  if (!run.Started || !run.Finished) return null
  const seconds = (Date.parse(run.Finished) - Date.parse(run.Started)) / 1000
  return Number.isFinite(seconds) && seconds >= 0 ? seconds : null
}

export function elapsed(seconds: number | null) {
  if (seconds === null) return '—'
  const s = Math.round(seconds)
  if (s < 60) return s + 's'
  if (s < 3600) return Math.floor(s / 60) + 'm ' + (s % 60) + 's'
  return Math.floor(s / 3600) + 'h ' + Math.floor((s % 3600) / 60) + 'm'
}

export function stamp(value: string) {
  return new Date(value).toLocaleString('en-US', {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  })
}
