const root = document.querySelector('#overview')
const runs = [...root.querySelectorAll('[data-run]')]
const units = [...root.querySelectorAll('#overview-body .tabs button')]
const chart = root.querySelector('#phase-chart')
const detail = root.querySelector('#phase-detail')
const status = root.querySelector('#overview-status')
const seconds = (ms) => (ms / 1000).toFixed(3) + ' s'
let selected = 'fault'
let share = false
let events, total
const phase = (name) => events.find((event) => event.phase === name)

function inspect(event) {
  selected = event.phase
  for (const button of chart.children) {
    button.setAttribute(
      'aria-pressed',
      String(button.dataset.phase === selected),
    )
  }
  const { diff, checkpoint, rows } = event
  const [title, summary, facts] = {
    checkpoint: [
      'Save a checkpoint',
      'Pilot paused both databases before Fly saved the template filesystem.',
      ['Template', event.sprite, 'Checkpoint', checkpoint],
    ],
    fork: [
      'Isolate the rehearsal',
      'Fly created a disposable Sprite. Pilot saved a second checkpoint on the fork for recovery.',
      ['Source', 'Template', 'Checkpoint', checkpoint],
    ],
    fault: [
      `Order ${diff?.order} changed`,
      'A trigger changed the quantity. Graft blocked publication even though the row counts matched.',
      [
        'FerretDB',
        `${diff?.source_qty} items`,
        'PostgreSQL',
        `${diff?.staged_qty} items`,
      ],
    ],
    restore: [
      'Restore the fork',
      'Fly restored the checkpoint. Pilot restarted the databases and retried without the trigger.',
      ['Checkpoint', checkpoint, 'Restored in', seconds(event.elapsed_ms)],
    ],
    verify: [
      'Every row matched',
      'Graft verified the fields and original BSON before publishing the table.',
      [
        'Verified',
        rows?.toLocaleString('en-US'),
        'Published',
        event.published ? 'Yes' : 'No',
      ],
    ],
  }[selected]
  root.querySelector('#phase-number').textContent =
    `Step ${events.indexOf(event) + 1} of ${events.length}`
  detail.querySelector('h4').textContent = title
  detail.querySelector('p').textContent = summary
  detail.querySelector('dl').replaceChildren(
    ...[0, 2].map((i) => {
      const pair = document.createElement('div')
      const key = document.createElement('dt')
      const value = document.createElement('dd')
      key.textContent = facts[i]
      value.textContent = facts[i + 1]
      pair.append(key, value)
      return pair
    }),
  )
  detail.dataset.phase = selected
}

function showUnits(asShare) {
  share = asShare
  units.forEach((button, i) =>
    button.setAttribute('aria-pressed', String(i === Number(share))),
  )
  events.forEach(({ elapsed_ms }, i) => {
    chart.children[i].lastElementChild.textContent = share
      ? ((elapsed_ms / total) * 100).toFixed(1) + '%'
      : seconds(elapsed_ms)
  })
}

function display(run, report) {
  events = report.events
  total = events.reduce((sum, event) => sum + event.elapsed_ms, 0)
  root.querySelector('#verified-count').textContent =
    phase('verify').rows.toLocaleString('en-US')
  root.querySelector('#restore-time').textContent = seconds(
    phase('restore').elapsed_ms,
  )
  root.querySelector('#phase-total').textContent = seconds(total)
  root.querySelector('#overview-report').href =
    '/evidence/' + run.dataset.run + '.json'
  root.querySelector('#overview-zip').href =
    '/evidence/' + run.dataset.run + '.zip'
  runs.forEach((button) =>
    button.setAttribute('aria-pressed', String(button === run)),
  )
  const max = Math.max(...events.map((event) => event.elapsed_ms))
  events.forEach((event) => {
    let button = chart.querySelector('[data-phase="' + event.phase + '"]')
    if (!button) {
      button = document.createElement('button')
      button.dataset.phase = event.phase
      button.innerHTML = '<span></span><i aria-hidden="true"></i><span></span>'
      button.firstElementChild.textContent = event.phase
      button.onclick = () => inspect(phase(event.phase))
      chart.append(button)
    }
    button
      .querySelector('i')
      .style.setProperty('--duration', event.elapsed_ms / max)
  })
  showUnits(share)
  inspect(phase(selected))
}

async function load() {
  status.textContent = 'Loading recorded runs…'
  try {
    const reports = await Promise.allSettled(
      runs.map(async (button) => {
        const response = await fetch(
          '/evidence/' + button.dataset.run + '.json',
        )
        if (!response.ok) throw new Error('Missing recording')
        const report = await response.json()
        if (
          report.run_id !== button.dataset.run ||
          report.state !== 'verified'
        ) {
          throw new Error('Unexpected recording')
        }
        return report
      }),
    )
    runs.forEach((button, i) => {
      if (reports[i].status === 'rejected') {
        button.title = 'Recording unavailable'
        return
      }
      button.onclick = () => display(button, reports[i].value)
      button.disabled = false
    })
    units.forEach((button, i) => (button.onclick = () => showUnits(i === 1)))
    const latest = runs.findLastIndex((button) => !button.disabled)
    if (latest < 0) throw new Error('No recordings available')
    display(runs[latest], reports[latest].value)
    status.hidden = true
    root.querySelector('#overview-body').hidden = false
  } catch {
    status.innerHTML =
      'Could not load the recordings. <a class="text-accent" href="/pilot#run">View the replay →</a>'
  }
}
load()
