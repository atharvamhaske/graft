const sample = document.querySelector('#sample')
const choices = sample.querySelectorAll('button')
const records = [
  ['orders', { _id: 42, customer: 'Ada', qty: 3, paid: true }],
  ['products', { _id: 17, sku: 'KB-01', stock: 26, price: 89.5 }],
  ['users', { _id: 8, name: 'Lin', city: 'Pune', active: true }],
]

function preview(index) {
  const [collection, record] = records[index]
  choices.forEach((choice, i) => choice.setAttribute('aria-pressed', String(i === index)))
  sample.querySelector('[data-from]').textContent = 'shop.' + collection
  sample.querySelector('[data-to]').textContent = collection + '_import'
  const fields = Object.entries(record)
  const doc = sample.querySelector('pre')
  const [headers, row] = sample.querySelectorAll('tr')
  doc.replaceChildren('{')
  headers.replaceChildren()
  row.replaceChildren()
  fields.forEach(([key, value], i) => {
    const span = document.createElement('span')
    span.textContent = JSON.stringify(value)
    doc.append('\n  "' + key + '": ', span, i < fields.length - 1 ? ',' : '')
    if (!i) return
    const heading = document.createElement('th')
    heading.textContent = key
    headers.append(heading)
    row.insertCell().textContent = String(value)
  })
  doc.append('\n}')
}
choices.forEach((choice, index) => choice.addEventListener('click', () => preview(index)))
