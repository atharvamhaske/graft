function syncView() {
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
    const focus = document.activeElement.id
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
document.addEventListener('click', async e => {
  const button = e.target.closest('button')
  if (!button) return
  try {
    switch (button.id) {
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
