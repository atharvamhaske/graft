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
const verify = document.querySelector('#verify')
const result = document.querySelector('#check-result')
verify.addEventListener('click', async () => {
  verify.disabled = true
  result.textContent = 'Checking the downloaded bytes…'
  try {
    const response = await fetch(document.querySelector('#zip').href, {
      cache: 'no-store',
    })
    if (!response.ok) throw Error()
    const hash = await crypto.subtle.digest(
      'SHA-256',
      await response.arrayBuffer(),
    )
    const hex = Array.from(new Uint8Array(hash), (n) =>
      n.toString(16).padStart(2, '0'),
    ).join('')
    result.textContent =
      hex === '468418d7e3ca04911823133b0c73641a23e322203d452fb5f9793fba1b871c50'
        ? 'ZIP matches the recorded SHA-256. ' + hex
        : 'Checksum mismatch. Discard this download.'
  } catch {
    result.textContent = 'Unable to verify the download. Try again over HTTPS.'
  } finally {
    verify.disabled = false
  }
})
