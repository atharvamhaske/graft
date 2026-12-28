const command = document.querySelector('#command')
const hint = document.querySelector('#hint')
const copy = document.querySelector('#copy')
const buttons = document.querySelectorAll('#cli [aria-pressed]')
const examples = [
  [command.textContent, hint.textContent],
  ['graft --stage-s3 shop orders s3://my-bucket/shop/orders/run-001', 'Set FERRETDB_URI, AWS credentials and region. Pause writes until staging finishes.'],
  ['graft --restore-s3 s3://my-bucket/shop/orders/run-001 orders_snapshot customer:text qty:bigint paid:boolean', 'Set DATABASE_URL, AWS credentials and region. Use a completed snapshot and a new table name.'],
]
let reset
buttons.forEach((button, index) => button.addEventListener('click', () => {
  buttons.forEach(item => item.setAttribute('aria-pressed', String(item === button)))
  command.textContent = examples[index][0]
  hint.textContent = examples[index][1]
  copy.textContent = 'Copy'
}))
copy.addEventListener('click', async () => {
  const text = command.textContent
  try {
    await navigator.clipboard.writeText(text)
    if (command.textContent !== text) return
    copy.textContent = 'Copied'
  } catch {
    window.getSelection().selectAllChildren(command)
    copy.textContent = 'Selected'
  }
  clearTimeout(reset)
  reset = setTimeout(() => { copy.textContent = 'Copy' }, 1800)
})
