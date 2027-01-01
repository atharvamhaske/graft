const steps = [...document.querySelectorAll('[data-step]')]
const transport = document.querySelector('#transport')
const previousPhase = document.querySelector('#previous')
const nextPhase = document.querySelector('#next')
const train = document.querySelector('#train')
const reduced = matchMedia('(prefers-reduced-motion: reduce)')
let index = steps.findIndex(
  (step) => step.getAttribute('aria-pressed') === 'true',
)
let timer
let paused = false

function selectPhase(next) {
  index = next
  previousPhase.disabled = index === 0
  nextPhase.disabled = index === steps.length - 1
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

function inspectPhase(i) {
  paused = i < steps.length - 1
  playback(false)
  selectPhase(i)
}

previousPhase.addEventListener('click', () => inspectPhase(index - 1))
nextPhase.addEventListener('click', () => inspectPhase(index + 1))
steps.forEach((step, i) => {
  step.addEventListener('click', () => inspectPhase(i))
  step.addEventListener('keydown', (event) => {
    const target = {
      ArrowLeft: i - 1, ArrowUp: i - 1, ArrowRight: i + 1, ArrowDown: i + 1,
      Home: 0, End: steps.length - 1,
    }[event.key]
    if (target === undefined) return
    event.preventDefault()
    if (steps[target]) {
      steps[target].focus()
      inspectPhase(target)
    }
  })
})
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
const runPath = '/evidence/7a74gb7zcgpimnax'
const zipSHA =
  'd4dd761d1629c65fb8765f63a97ec6af7e8a313c5e89659baabc0edb2f8389ba'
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
  .then((r) => {
    timingChart(r.events)
    practice(r.events.find((e) => e.phase === 'fault'))
  })
  .catch(() => {
    byId('timing-note').textContent = 'Run timings unavailable.'
    byId('challenge').textContent = 'Recorded evidence unavailable.'
  })
inspectRows().catch(() => {
  byId('row-status').textContent =
    'Unable to verify the row file. Hashes hidden.'
})
// Only decode this pinned Go archive after its full SHA-256 matches.
// It has eight deflated entries, a standard central directory and no comment.
async function verifySignedRows(bytes) {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
  const u16 = (i) => view.getUint16(i, true)
  const u32 = (i) => view.getUint32(i, true)
  const end = bytes.length - 22
  if (u32(end) !== 0x06054b50 || u16(end + 10) !== 8) throw Error()
  let cursor = u32(end + 16)
  const files = new Map()
  const text = new TextDecoder()
  for (let i = 0; i < 8; i++) {
    if (u32(cursor) !== 0x02014b50 || u16(cursor + 10) !== 8) throw Error()
    const offset = u32(cursor + 42)
    const start = offset + 30 + u16(offset + 26) + u16(offset + 28)
    const name = text.decode(
      bytes.subarray(cursor + 46, cursor + 46 + u16(cursor + 28)),
    )
    const compressed = bytes.subarray(start, start + u32(cursor + 20))
    const stream = new Blob([compressed])
      .stream()
      .pipeThrough(new DecompressionStream('deflate-raw'))
    files.set(name, new Uint8Array(await new Response(stream).arrayBuffer()))
    cursor += 46 + u16(cursor + 28) + u16(cursor + 30) + u16(cursor + 32)
  }
  const pem = text.decode(files.get('public.pem')).split('-----')[2].trim()
  const der = Uint8Array.from(atob(pem), (c) => c.charCodeAt(0))
  const key = await crypto.subtle.importKey('spki', der, 'Ed25519', false, [
    'verify',
  ])
  const manifest = files.get('SHA256SUMS')
  if (
    !(await crypto.subtle.verify(
      'Ed25519',
      key,
      files.get('signature.bin'),
      manifest,
    ))
  )
    throw Error()
  let expected = ''
  for (const name of [
    'report.json',
    'diff.json',
    'rows.csv',
    'rollback.sql',
    'flow.svg',
  ]) {
    expected += (await sha256(files.get(name))) + '  ' + name + '\n'
  }
  if (expected !== text.decode(manifest)) throw Error()
  const rows = text.decode(files.get('rows.csv')).trim().split('\n').slice(1)
  const hashBytes = new Uint8Array(32 * rows.length)
  rows.forEach((row, i) => {
    const [id, digest] = row.split(',')
    if (id !== String(i) || digest.length !== 64) throw Error()
    for (let j = 0; j < 32; j++)
      hashBytes[32 * i + j] = parseInt(digest.slice(2 * j, 2 * j + 2), 16)
  })
  const last = JSON.parse(text.decode(files.get('report.json'))).events.at(-1)
  if (
    !last.published ||
    last.rows !== 1000 ||
    last.rows !== rows.length ||
    last.digest !== (await sha256(hashBytes))
  )
    throw Error()
}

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
    result.textContent =
      'ZIP matches the recorded SHA-256. Checking the signature…'
    try {
      await verifySignedRows(original)
      result.textContent =
        'ZIP matches the recorded SHA-256. Ed25519 signature, 5 files and 1,000 row hashes verified.'
    } catch {
      result.textContent =
        'ZIP matches the recorded SHA-256. Signature or row verification unavailable. Use the manual checks.'
    }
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

const terminal = byId('local').querySelector('code')
const commands = Array.from(terminal.children, (line) => line.textContent)
const setup = document.querySelectorAll('[data-local]')
function selectCommand(n) {
  setup.forEach((button, i) =>
    button.setAttribute('aria-pressed', String(i === n)),
  )
  byId('show-all').hidden = n === -1
  byId('command-title').textContent =
    n === -1 ? 'Full setup' : 'Step ' + (n + 1) + ' of 3'
  terminal.textContent = n === -1 ? commands.join('\n') : commands[n]
  terminal.parentElement.scrollLeft = 0
  terminal.dispatchEvent(new Event('change'))
}
setup.forEach((button, i) =>
  button.addEventListener('click', () => selectCommand(i)),
)
byId('show-all').addEventListener('click', () => selectCommand(-1))

function practice(fault) {
  const cases = document.querySelectorAll('[data-case]')
  const feedback = byId('feedback')
  let selection = 0
  async function choose(name) {
    const instance = ++selection
    cases.forEach((b) =>
      b.setAttribute('aria-pressed', String(b.dataset.case === name)),
    )
    const prompt = byId('challenge')
    const answers = byId('answers')
    answers.replaceChildren()
    feedback.textContent = byId('question').textContent = ''
    function option(label, message, correct) {
      const button = document.createElement('button')
      button.className = 'action bg-white shadow-lift hover:bg-zinc-50'
      button.textContent = label
      button.onclick = () => {
        feedback.classList.toggle('text-emerald-700', correct)
        feedback.classList.toggle('text-rose-700', !correct)
        feedback.textContent = (correct ? 'Correct. ' : 'Try again. ') + message
      }
      answers.append(button)
    }
    if (name === 'row') {
      const { order, source_qty, staged_qty } = fault.diff
      prompt.textContent = `Order #${order} · Source qty ${source_qty} → Staged qty ${staged_qty}`
      byId('question').textContent =
        'The row count matches. What should Pilot do?'
      option(
        'Publish the table',
        'A matching count can hide a changed quantity.',
        false,
      )
      option(
        'Restore and retry',
        'Pilot blocked publication, restored the fork and retried without the faulty trigger.',
        true,
      )
      return
    }
    prompt.textContent = 'Checking a copy of the audit…'
    try {
      const bytes = new Uint8Array(
        await (await download(byId('zip').href)).arrayBuffer(),
      )
      if ((await sha256(bytes)) !== zipSHA) throw Error()
      bytes[0] ^= 1
      const changed = await sha256(bytes)
      if (instance !== selection || changed === zipSHA) return
      prompt.textContent = `SHA-256 · Original ${zipSHA.slice(0, 8)}… → Test copy ${changed.slice(0, 8)}…`
      byId('question').textContent =
        'One byte changed in memory. Can you trust this copy?'
      option(
        'Discard and recheck',
        'Download a fresh copy. Check its checksum and signature before using it.',
        true,
      )
      option(
        'Trust the file name',
        'File names can stay the same when the contents change.',
        false,
      )
    } catch {
      if (instance === selection)
        prompt.textContent =
          'Could not verify the original ZIP. Reselect this exercise to retry.'
    }
  }
  cases.forEach(
    (button) => (button.onclick = () => choose(button.dataset.case)),
  )
  choose('row')
}
