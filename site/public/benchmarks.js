const direct = [
  ['1 worker', 'Sequential', 10653, 2.816, 13.51],
  ['1 worker', 'Pipelined', 11076, 2.709, 14.05],
  ['2 workers', 'Pipelined', 11467, 2.616, 14.55],
  ['4 workers', 'Pipelined', 12005, 2.499, 15.23],
  ['8 workers', 'Pipelined', 11843, 2.533, 15.02],
]
const tests = [
  {
    title: 'Direct copy',
    info: '30,000 documents · 38.06 MB of BSON',
    rows: direct,
    note: 'Four workers finished fastest. With eight, the database had more work in flight but throughput fell slightly.',
  },
  {
    title: 'S3 restore',
    info: '96,000 documents · 13 chunks · Local SeaweedFS',
    rows: [
      ['1 download', 'Local', 81356, 1.18, 79.2],
      ['4 downloads', 'Local', 88073, 1.09, 127.7],
    ],
    note: 'Four concurrent downloads saved 90 ms. Peak memory rose from 79.2 to 127.7 MiB.',
  },
  {
    title: 'S3 + latency',
    info: '96,000 documents · 150 ms added per chunk request',
    rows: [
      ['1 download', 'Delayed', 21968, 4.37, 61.9],
      ['4 downloads', 'Delayed', 55814, 1.72, 100.4],
    ],
    note: 'Parallel downloads overlapped network waits. The delay was simulated locally, so these figures do not measure AWS performance.',
  },
]
const form = document.querySelector('#results')
const table = form.querySelector('tbody')
const metric = form.querySelector('select')
const tabs = form.querySelectorAll('button')
let active = 0
function render() {
  const test = tests[active]
  const index = metric.selectedIndex + 2
  const lower = index === 3 || (index === 4 && active !== 0)
  const unit = ['docs/s', 's', active ? 'MiB' : 'MB/s'][index - 2]
  const digits = index === 2 ? 0 : index === 3 && !active ? 3 : index === 4 && active ? 1 : 2
  const format = new Intl.NumberFormat('en-US', {
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  })
  const rows = [...test.rows].sort((a, b) => (a[index] - b[index]) * (lower ? 1 : -1))
  const max = Math.max(...rows.map((r) => r[index]))
  const baseline = test.rows[0]
  metric.options[2].text = active ? 'Peak memory' : 'Bandwidth'
  form.querySelector('[data-unit]').textContent = unit
  form.querySelector('[data-info]').textContent = test.info
  form.querySelector('[data-direction]').textContent = lower ? 'Lower is better' : 'Higher is better'
  form.querySelector('[data-note]').textContent = test.note
  form.querySelector('[data-winner]').textContent = rows[0][0]
  form.querySelector('[data-value]').textContent = format.format(rows[0][index])
  tabs.forEach((tab, i) => tab.setAttribute('aria-pressed', String(i === active)))
  table.replaceChildren()
  rows.forEach((row, i) => {
    const fragment = document.querySelector('#result').content.cloneNode(true)
    const value = row[index]
    const delta = (value / baseline[index] - 1) * 100
    fragment.querySelector('[data-rank]').textContent = '0' + (i + 1)
    fragment.querySelector('[data-name]').textContent = row[0]
    fragment.querySelector('[data-mode]').textContent = row[1]
    fragment.querySelector('[data-bar]').setAttribute('width', (value / max) * 100 + '%')
    fragment.querySelector('[data-bar]').setAttribute('fill', i === 0 ? 'url(#best)' : 'url(#dots)')
    fragment.querySelector('[data-score]').textContent = format.format(value)
    fragment.querySelector('[data-delta]').textContent =
      row === baseline ? 'Base' : (delta > 0 ? '+' : '') + delta.toFixed(1) + '%'
    table.append(fragment)
  })
}
tabs.forEach((tab, i) =>
  tab.addEventListener('click', () => {
    active = i
    metric.selectedIndex = 0
    render()
  }),
)
metric.addEventListener('change', render)
render()
