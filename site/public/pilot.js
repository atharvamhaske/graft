const steps = [...document.querySelectorAll('[data-step]')]
const transport = document.querySelector('#transport')
const train = document.querySelector('#train')
const reduced = matchMedia('(prefers-reduced-motion: reduce)')
let index = steps.findIndex(
  (step) => step.getAttribute('aria-pressed') === 'true',
)
let timer
let paused = false

function selectPhase(next) {
  index = next
  steps.forEach((step, i) => {
    const active = i === index
    step.setAttribute('aria-pressed', String(active))
    const panel = document.getElementById(step.getAttribute('aria-controls'))
    panel.hidden = !active
    if (active && !reduced.matches) {
      panel.animate(
        [
          { opacity: 0, transform: 'translateY(4px)' },
          { opacity: 1, transform: 'none' },
        ],
        { duration: 180, easing: 'ease-out' },
      )
    }
  })
  train.style.transform = `translateX(calc(-50% + ${(index - 2) * 5}cqw))`
}

function playback(playing) {
  clearTimeout(timer)
  timer = null
  transport.querySelector('span').textContent = playing
    ? 'Pause'
    : paused
      ? 'Resume'
      : 'Replay'
  transport
    .querySelector('path')
    .setAttribute('d', playing ? 'M2 1h3v10H2zM7 1h3v10H7z' : 'M2 1v10l9-5z')
  if (playing)
    timer = setTimeout(() => {
      selectPhase(index + 1)
      playback(index < steps.length - 1)
    }, 3000)
}

steps.forEach((step, i) =>
  step.addEventListener('click', () => {
    paused = false
    playback(false)
    selectPhase(i)
  }),
)
transport.addEventListener('click', () => {
  if (!timer && !paused) selectPhase(0)
  paused = Boolean(timer)
  playback(!paused)
})
document.querySelector('#play').addEventListener('click', () => {
  paused = false
  selectPhase(0)
  playback(true)
  document.querySelector('#run').scrollIntoView()
  transport.focus({ preventScroll: true })
})

const byId = (id) => document.getElementById(id)
const runPath = '/evidence/87f475ebd41a'
const zipSHA =
  '468418d7e3ca04911823133b0c73641a23e322203d452fb5f9793fba1b871c50'
async function sha256(bytes) {
  const digest = await crypto.subtle.digest('SHA-256', bytes)
  return Array.from(new Uint8Array(digest), (n) =>
    n.toString(16).padStart(2, '0'),
  ).join('')
}
async function download(path) {
  const response = await fetch(path, { cache: 'no-store' })
  if (!response.ok) throw Error('Missing evidence')
  return response
}
function timingChart(events) {
  const total = events.reduce((sum, e) => sum + e.elapsed_ms, 0)
  const peak = Math.max(...events.map((e) => e.elapsed_ms))
  const units = document.querySelectorAll('[data-unit]')
  let selected = events.findIndex((e) => e.phase === 'restore')
  const bars = events.map((event, i) => {
    const button = document.createElement('button')
    button.className =
      'group grid w-full grid-cols-[5.25rem_1fr_4.2rem] items-center gap-2 rounded-lg px-1 py-3 text-left text-sm capitalize hover:bg-zinc-50 aria-pressed:text-accent'
    button.innerHTML =
      '<span></span><svg width="100%" height="12" aria-hidden="true"><rect width="100%" height="12" rx="4" fill="#f1f1f5"/><rect height="12" rx="4" class="fill-indigo-300 group-aria-pressed:fill-accent"/></svg><span class="text-right font-mono text-xs normal-case"></span>'
    button.firstChild.textContent = event.phase
    button
      .querySelector('rect:last-child')
      .setAttribute('width', (event.elapsed_ms / peak) * 100 + '%')
    button.addEventListener('click', () => {
      selected = i
      render()
    })
    byId('timings').append(button)
    return button
  })
  function render() {
    const share = units[1].getAttribute('aria-pressed') === 'true'
    bars.forEach((bar, i) => {
      bar.setAttribute('aria-pressed', String(i === selected))
      const ms = events[i].elapsed_ms
      bar.lastChild.textContent = share
        ? ((100 * ms) / total).toFixed(1) + '%'
        : (ms / 1000).toFixed(3) + ' s'
    })
    const event = events[selected]
    byId('phase-stat').textContent =
      event.phase[0].toUpperCase() +
      event.phase.slice(1) +
      ' took ' +
      (event.elapsed_ms / 1000).toFixed(3) +
      ' s, or ' +
      ((event.elapsed_ms / total) * 100).toFixed(1) +
      '% of measured time.'
  }
  units.forEach((unit) =>
    unit.addEventListener('click', () => {
      units.forEach((btn) =>
        btn.setAttribute('aria-pressed', String(btn === unit)),
      )
      render()
    }),
  )
  byId('timing-note').textContent =
    (total / 1000).toFixed(3) + ' s across five measured phases'
  render()
}
async function inspectRows() {
  const bytes = await (await download(runPath + '.csv')).arrayBuffer()
  // The signed manifest pins every order ID and its BSON digest.
  if (
    (await sha256(bytes)) !==
    '74514fafc2aafdad1e3348ebc1107ee13024f698848be0211bcc1bfafcd982c8'
  )
    throw Error()
  const rows = new TextDecoder()
    .decode(bytes)
    .trim()
    .split('\n')
    .slice(1)
    .map((row) => row.split(',')[1])
  const order = byId('order')
  const range = byId('order-range')
  const reset = byId('return-order')
  function show(value) {
    if (!Number.isInteger(value) || !rows[value]) {
      byId('row-hash').textContent = 'Enter an order from 0 to 999.'
      return
    }
    order.value = range.value = value
    byId('row-hash').textContent = rows[value]
    reset.textContent =
      value === 42 ? 'Order 42 · quantity 3 → 4 → 3' : 'Return to order 42'
    reset.disabled = value === 42
  }
  for (const control of [order, range]) {
    control.disabled = false
    control.addEventListener('input', () => show(control.valueAsNumber))
  }
  reset.addEventListener('click', () => show(42))
  byId('row-status').textContent = '1,000 hashes · CSV matches signed manifest'
  show(42)
}
download(runPath + '.json')
  .then((r) => r.json())
  .then((r) => timingChart(r.events))
  .catch(() => {
    byId('timing-note').textContent = 'Run timings unavailable.'
  })
inspectRows().catch(() => {
  byId('row-status').textContent =
    'Unable to verify the row file. Hashes hidden.'
})
const verify = byId('verify')
const alter = byId('tamper')
const result = byId('check-result')
let original
verify.addEventListener('click', async () => {
  verify.disabled = alter.disabled = true
  result.textContent = 'Checking the downloaded bytes…'
  try {
    original = new Uint8Array(
      await (await download(byId('zip').href)).arrayBuffer(),
    )
    if ((await sha256(original)) !== zipSHA) {
      result.textContent = 'Checksum mismatch. Discard this download.'
      return
    }
    result.textContent = 'ZIP matches the recorded SHA-256.'
    alter.disabled = false
  } catch {
    result.textContent = 'Unable to verify the download. Try again over HTTPS.'
  } finally {
    verify.disabled = false
  }
})
alter.addEventListener('click', async () => {
  verify.disabled = alter.disabled = true
  try {
    const copy = original.slice()
    copy[Math.floor(copy.length / 2)] ^= 1
    const digest = await sha256(copy)
    result.textContent =
      digest !== zipSHA
        ? 'Mismatch detected. Only the in-memory copy changed.'
        : 'Unexpected match. Verify the ZIP again.'
  } catch {
    result.textContent = 'Unable to hash the test copy.'
  } finally {
    verify.disabled = false
  }
})
