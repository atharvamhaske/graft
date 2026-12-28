for (const block of document.querySelectorAll('pre[data-label]')) {
  const code = block.querySelector('code')
  const bar = document.createElement('div')
  bar.className = 'code-bar'
  const title = document.createElement('span')
  title.textContent = block.dataset.label
  const language = document.createElement('small')
  language.textContent = block.dataset.language || 'Shell'
  const button = document.createElement('button')
  button.type = 'button'
  button.setAttribute('aria-live', 'polite')
  button.innerHTML = `<svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round" stroke-linecap="round">
    <g><rect x="8" y="8" width="13" height="13" rx="2"/><path d="M4 16Q2 16 2 14V5Q2 2 5 2H14Q16 2 16 4"/></g>
    <path d="m4 12 5 5L20 6"/>
  </svg><span>Copy</span>`
  const label = button.querySelector('span')
  bar.append(title, language, button)
  block.before(bar)

  let reset
  function show(message) {
    clearTimeout(reset)
    label.textContent = message
    button.classList.toggle('copied', message === 'Copied')
    if (message !== 'Copy') reset = setTimeout(() => show('Copy'), 1800)
  }
  code.addEventListener('change', () => show('Copy'))
  button.addEventListener('click', async () => {
    const text = code.textContent
    try {
      await navigator.clipboard.writeText(text)
      if (code.textContent === text) show('Copied')
    } catch {
      if (code.textContent !== text) return
      window.getSelection().selectAllChildren(code)
      show('Selected')
    }
  })
}
