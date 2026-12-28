let showShare = false
let selectedPhase = ''
function renderTiming() {
  const bars = [...document.querySelectorAll('#bars button')]
  if (!bars.length) return
  const total = bars.reduce((sum, bar) => sum + Number(bar.dataset.ms), 0)
  const units = document.querySelector('#units')
  units.textContent = showShare ? 'Show time' : 'Show share'
  units.setAttribute('aria-pressed', String(showShare))
  const selected = bars.find(bar => bar.dataset.name === selectedPhase) ||
    bars.reduce((a,b) => Number(a.dataset.ms) >= Number(b.dataset.ms) ? a : b)
  for (const bar of bars) {
    const ms = Number(bar.dataset.ms)
    const fraction = total ? ms / total : 0
    bar.querySelector('progress').value = fraction
    const time = (ms / 1000).toFixed(3) + ' s'
    const share = (fraction * 100).toFixed(1) + '%'
    bar.querySelector('span').textContent = showShare ? share : time
    bar.setAttribute('aria-pressed', String(bar === selected))
    if (bar === selected) {
      document.querySelector('#timing-detail').textContent =
        (total / 1000).toFixed(3) + ' s measured · ' + bar.dataset.name + ' took ' + time + ' (' + share + ')'
    }
  }
}
function syncView() {
  renderTiming()
  const proof = location.hash === '#evidence'
  document.querySelector('#proof')?.setAttribute('aria-pressed', String(proof))
  document.querySelector('#overview')?.setAttribute('aria-pressed', String(!proof))
}
window.addEventListener('hashchange', syncView)
syncView()
const find = selector => document.querySelector(selector)
const notice = message => { find('#notice').textContent = message }
let fetching = false
async function refresh() {
  if (fetching || document.hidden || find('select:focus')) return
  fetching = true
  try {
    const response = await fetch(location.href)
    if (!response.ok) throw Error()
    const next = new DOMParser().parseFromString(await response.text(), 'text/html').querySelector('main')
    const current = find('main')
    if (current.dataset.version === next.dataset.version) return
    if (current.dataset.run === next.dataset.run) {
      for (const item of current.querySelectorAll('details')) {
        const replacement = next.querySelector('#' + CSS.escape(item.id))
        if (replacement) replacement.open = item.open
      }
    }
    const audit = current.querySelector('#audit')
    if (audit && current.dataset.run === next.dataset.run &&
        audit.querySelector('#expected-zip').textContent === next.querySelector('#expected-zip')?.textContent) {
      next.querySelector('#audit').replaceWith(audit)
    }
    const focus = document.activeElement.id
    if (current.dataset.run !== next.dataset.run) selectedPhase = ''
    current.replaceWith(next)
    syncView()
    if (focus) document.getElementById(focus)?.focus({preventScroll:true})
    notice('')
  } catch {
    notice('Refresh failed. Showing the last available report.')
  } finally {
    fetching = false
  }
}
document.addEventListener('change', e => {
  if (e.target.id === 'history') location.assign(e.target.value ? '/?run=' + encodeURIComponent(e.target.value) : '/')
})
async function checkArchive(button) {
  const panel = button.closest('#audit')
  const verify = panel.querySelector('#verify-zip')
  const alter = panel.querySelector('#alter-zip')
  const result = panel.querySelector('output')
  const expected = panel.querySelector('#expected-zip').textContent
  const changed = button === alter
  verify.disabled = alter.disabled = true
  result.className = ''
  result.textContent = 'Checking ZIP…'
  try {
    const response = await fetch(panel.querySelector('a').href)
    if (!response.ok) throw Error()
    const bytes = new Uint8Array(await response.arrayBuffer())
    const digest = async () => {
      const hash = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes))
      return Array.from(hash, b => b.toString(16).padStart(2, '0')).join('')
    }
    if (!bytes.length || await digest() !== expected) {
      result.className = 'failed'
      result.textContent = 'Original ZIP failed the SHA-256 check.'
      return
    }
    if (!changed) {
      result.className = 'verified'
      result.textContent = 'ZIP SHA-256 matches the run report.'
      alter.disabled = false
      return
    }
    bytes[Math.floor(bytes.length / 2)] ^= 1
    const actual = await digest()
    if (actual === expected) throw Error()
    result.className = 'fault'
    result.textContent = 'Changed copy rejected. Original ZIP still matches.'
    const code = document.createElement('code')
    code.textContent = actual
    result.append(code)
  } catch {
    result.className = 'failed'
    result.textContent = 'Could not check the ZIP. Use HTTPS or localhost and retry.'
  } finally {
    verify.disabled = false
  }
}
document.addEventListener('click', async e => {
  const button = e.target.closest('button')
  if (!button) return
  try {
    if (button.closest('#bars')) {
      selectedPhase = button.dataset.name
      renderTiming()
      const detail = document.getElementById(button.getAttribute('aria-controls'))
      detail.open = true
      detail.scrollIntoView({block:'nearest'})
      return
    }
    switch (button.id) {
      case 'units':
        showShare = !showShare
        renderTiming()
        break
      case 'verify-zip':
      case 'alter-zip':
        await checkArchive(button)
        break
      case 'overview':
      case 'proof':
        history.replaceState(null, '', location.pathname + location.search + (button.id === 'proof' ? '#evidence' : ''))
        syncView()
        break
      case 'run': {
        button.disabled = true
        const result = await fetch('/api/local', {method:'POST', headers:{'X-Pilot-Action':'local'}})
        if (!result.ok) throw Error()
        if (location.search) location.assign('/')
        else await refresh()
        break
      }
      case 'check': {
        const result = await fetch('/api/env-check')
        if (!result.ok) throw Error()
        const data = await result.json()
        find('#env').textContent = data.matches + ' credential-like names in the dashboard process at ' + new Date().toLocaleTimeString()
        break
      }
      case 'copy':
        await navigator.clipboard.writeText(find('#digest').textContent)
        button.textContent = 'Copied'
        setTimeout(() => {button.textContent = 'Copy SHA-256'}, 1600)
        break
      case 'pause':
        button.setAttribute('aria-pressed', String(button.getAttribute('aria-pressed') !== 'true'))
        button.textContent = button.getAttribute('aria-pressed') === 'true' ? 'Resume updates' : 'Pause updates'
        if (button.getAttribute('aria-pressed') === 'false') await refresh()
        break
    }
  } catch {
    button.disabled = false
    notice('Action failed. Please retry.')
  }
})
setInterval(() => {
  if (find('#pause').getAttribute('aria-pressed') === 'false') refresh()
}, 1800)
