const command = document.querySelector('#command')
const hint = document.querySelector('#hint')
const buttons = document.querySelectorAll('#cli [aria-pressed]')
const examples = [
  [command.textContent, hint.textContent],
  ['graft --stage-s3 shop orders s3://my-bucket/shop/orders/run-001', 'Set FERRETDB_URI, AWS credentials and region. Pause writes until staging finishes.'],
  ['graft --restore-s3 s3://my-bucket/shop/orders/run-001 orders_snapshot customer:text qty:bigint paid:boolean', 'Set DATABASE_URL, AWS credentials and region. Use a completed snapshot and a new table name.'],
]
buttons.forEach((button, index) => button.addEventListener('click', () => {
  buttons.forEach(item => item.setAttribute('aria-pressed', String(item === button)))
  command.textContent = examples[index][0]
  hint.textContent = examples[index][1]
  command.dispatchEvent(new Event('change'))
}))

const verdict = document.querySelector('.verdict')
const toggle = verdict.querySelector('button')
const originalQty = Number(document.querySelector('#source-qty').textContent)
toggle.hidden = false
toggle.addEventListener('click', () => {
  const mismatch = verdict.closest('.scene').toggleAttribute('data-mismatch')
  const quantity = mismatch ? originalQty + 1 : originalQty
  document.querySelector('#row-qty').textContent = quantity
  document.querySelector('#copied-qty').textContent = quantity
  verdict.querySelector('output').textContent = mismatch ? '× Publish blocked' : '✓ Values match'
  toggle.textContent = mismatch ? 'Reset example' : 'Change qty'
})
