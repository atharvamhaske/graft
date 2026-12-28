const steps = document.querySelectorAll('[data-step]')
for (const step of steps) {
  step.addEventListener('click', () => {
    if (step.getAttribute('aria-pressed') === 'true') return
    for (const button of steps) {
      button.setAttribute('aria-pressed', String(button === step))
      const panel = document.getElementById(button.getAttribute('aria-controls'))
      panel.hidden = button !== step
      if (!panel.hidden && matchMedia('(prefers-reduced-motion: no-preference)').matches) {
        panel.animate([{ opacity: 0, transform: 'translateY(4px)' }, { opacity: 1, transform: 'none' }], { duration: 180, easing: 'ease-out' })
      }
    }
  })
}
const verify = document.querySelector('#verify')
const result = document.querySelector('#check-result')
verify.addEventListener('click', async () => {
  verify.disabled = true
  result.textContent = 'Checking the downloaded bytes…'
  try {
    const response = await fetch(document.querySelector('#zip').href, {cache: 'no-store'})
    if (!response.ok) throw Error()
    const hash = await crypto.subtle.digest('SHA-256', await response.arrayBuffer())
    const hex = Array.from(new Uint8Array(hash), n => n.toString(16).padStart(2, '0')).join('')
    result.textContent = hex === '468418d7e3ca04911823133b0c73641a23e322203d452fb5f9793fba1b871c50'
      ? 'ZIP matches the recorded SHA-256. ' + hex
      : 'Checksum mismatch. Discard this download.'
  } catch {
    result.textContent = 'Unable to verify the download. Try again over HTTPS.'
  } finally {
    verify.disabled = false
  }
})
