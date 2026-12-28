// Ordered dithering gives the two ridges their woven edge without an image download.
const field = document.querySelector('#field')
const ctx = field.getContext('2d')
const threshold = [0, 8, 2, 10, 12, 4, 14, 6, 3, 11, 1, 9, 15, 7, 13, 5]
const motion = matchMedia('(prefers-reduced-motion: no-preference) and (pointer: fine)')
let offset = 0
let goal = 0
let frame = 0

function draw() {
  frame = 0
  offset += (goal - offset) * 0.15
  const w = field.clientWidth
  const h = field.clientHeight
  const scale = Math.min(devicePixelRatio, 2)
  if (field.width !== Math.round(w * scale) || field.height !== Math.round(h * scale)) {
    field.width = Math.round(w * scale)
    field.height = Math.round(h * scale)
  }
  ctx.setTransform(scale, 0, 0, scale, 0, 0)
  ctx.clearRect(0, 0, w, h)
  ctx.fillStyle = getComputedStyle(field).color
  const step = w < 600 ? 4 : 5
  const bell = (x) => Math.exp(-x * x)
  for (let i = 0; i * step < w; i++) {
    const x = (i * step + step / 2) / w
    const side = Math.abs(2 * x - 1)
    const ridge = 0.79 - 0.24 * Math.cos(10 * x + 0.7 + offset) - 0.12 * side
    const crest = 0.85 - 0.22 * Math.sin(12 * x + 0.85 - offset)
    for (let j = 0; j * step < h; j++) {
      const y = j * step / h
      const edge = Math.min(1, Math.max(0, (side - 0.37) * 1.7))
      const mask = Math.max(0, Math.min(1, (y - 0.73) * 6 + edge, (1 - y) * 13))
      const wave = 0.84 * bell((y - ridge) / 0.115) + 0.52 * bell((y - crest) / 0.085)
      const density = Math.min(1, wave * mask + 0.25 * side ** 3 * bell((y - 0.04) / 0.24))
      const d = threshold[(i % 4) + 4 * (j % 4)]
      if (density * 16 < d + 0.45) continue
      ctx.globalAlpha = 0.16 + density * 0.58
      const size = density > 0.6 ? 3 : 2
      ctx.fillRect(i * step + 1, j * step + 1, size, size)
    }
  }
  if (Math.abs(goal - offset) > 0.002) frame = requestAnimationFrame(draw)
}

function move(value) {
  goal = value
  if (!frame) frame = requestAnimationFrame(draw)
}

new ResizeObserver(() => move(0)).observe(field)
field.parentElement.addEventListener('pointermove', e => {
  if (motion.matches) move((e.clientX / innerWidth - 0.5) * 0.44)
})
field.parentElement.addEventListener('pointerleave', () => move(0))
