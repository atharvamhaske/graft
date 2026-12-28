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
  const step = w < 600 ? 3 : 4
  const clamp = value => Math.min(1, Math.max(0, value))
  const ridge = (x, shift) =>
    Math.sin(x * 31 + shift) * 0.033 + Math.sin(x * 68 + shift) * 0.014 +
    Math.sin(x * 121 - shift) * 0.007 + Math.sin(x * 250) * 0.004

  for (let i = 0; i * step < w; i++) {
    const x = (i * step + step / 2) / w
    const edge = Math.min(x, 1 - x)
    const horizon = (w < 600 ? 0.65 : 0.49) + Math.min(0.45, edge * 1.22)
    const far = horizon + ridge(x + offset / 55, 4) + 0.047 * Math.sin(x * 16)
    const middle = horizon + 0.12 + ridge(x + offset / 38, 9) - 0.046 * Math.sin(x * 23)
    const near = horizon + 0.24 + ridge(x + offset / 25, 1) + 0.07 * Math.cos(x * 17)
    for (let j = 0; j * step < h; j++) {
      const y = j * step / h
      const thresholdAtPixel = (threshold[(i % 4) + 4 * (j % 4)] + 0.5) / 16
      const sky = 0.24 * clamp(1 - edge * 3.6) * clamp(1 - y * 2.5)
      let tone = sky
      if (y > far) tone = 0.22 + 0.13 * clamp(1 - (y - far) * 9)
      if (y > middle) tone = 0.42 + 0.22 * clamp(1 - (y - middle) * 8)
      if (y > near) tone = 0.68 + 0.26 * clamp((y - near) * 7)
      tone *= clamp(1.55 - edge * 3.6 + Math.max(0, y - 0.8) * 3)
      tone *= clamp((1 - y) * 11)
      if (tone < thresholdAtPixel) continue
      ctx.globalAlpha = 0.14 + tone * 0.78
      const size = tone > 0.63 ? step : step - 1
      ctx.fillRect(i * step, j * step, size, size)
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
