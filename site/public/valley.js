// Paint the valley once per size. Only the train moves during playback.
const valley = document.querySelector('#valley')
function paintValley() {
  const w = (valley.width = Math.max(210, Math.round(valley.clientWidth / 2)))
  const h = (valley.height = Math.round(valley.clientHeight / 2))
  const ctx = valley.getContext('2d')
  let seed = 42
  const random = () => (seed = (seed * 16807) % 2147483647) / 2147483647
  function box(x, y, width, height, color) {
    ctx.fillStyle = color
    ctx.fillRect(
      Math.floor(x),
      Math.floor(y),
      Math.ceil(width),
      Math.ceil(height),
    )
  }
  const sky = ctx.createLinearGradient(0, 0, 0, h)
  sky.addColorStop(0, '#ffffff')
  sky.addColorStop(0.65, '#eef0ff')
  sky.addColorStop(1, '#b5bcff')
  box(0, 0, w, h, sky)
  function cloud(x, y, size) {
    for (let i = 0; i < size; i++) {
      const rise =
        1 +
        Math.floor(
          ((1 + Math.sin(i * 0.29) + 2 * Math.sin((Math.PI * i) / size)) *
            size) /
            25,
        )
      box(x + i, y - rise, 1, rise, '#fff')
    }
    box(x - 4, y, size + 7, 1, '#fff')
    box(x + 5, y + 3, size * 0.4, 1, '#fff')
  }
  for (let i = 0; i < 19; i++)
    cloud(random() * w, (0.42 + random() * 0.26) * h, 15 + random() * 54)
  for (const [x, y] of [
    [0.13, 0.33],
    [0.17, 0.29],
    [0.19, 0.36],
    [0.83, 0.25],
    [0.87, 0.21],
  ]) {
    for (let i = 0; i < 7; i++)
      box(
        w * x + i,
        h * (y + (w < 450 ? 0.15 : 0)) + [0, 0, 1, 2, 1, 0, 0][i],
        1,
        1,
        '#8e96db',
      )
  }
  function pine(x, y, size, color) {
    box(x, y - size, 1, size + 2, color)
    for (let i = 2; i < size * 0.9; i++) {
      const r = Math.floor(i * 0.24 * (0.55 + random() * 0.65))
      box(x - r, y - size + i, 2 * r + 1, 1, color)
    }
  }
  const rail = h - 39
  function ridge(base, height, color, trees, snow = false) {
    let noise = 0
    for (let x = 0; x < w; x++) {
      const edge = Math.abs((2 * x) / w - 1)
      noise = noise * 0.89 + random() * 2 - 1
      const rock = Math.sin(x * 0.072 + base) * 3 + Math.sin(x * 0.19) + noise
      const top = Math.floor(base - height * edge ** 1.8 + rock)
      box(x, top, 1, h, color)
      if (snow && edge > 0.55) {
        const depth = Math.max(
          0,
          (edge - 0.55) * 30 + rock * 1.6 + Math.sin(x * 0.6) * 3,
        )
        box(x, top, 1, depth, '#e7eaff')
      }
      if (trees && random() < 0.45) pine(x, top, 3 + random() * trees, color)
    }
  }
  ridge(rail - 16, h * 0.47, '#c8ccff', 0, true)
  ridge(rail - 7, h * 0.35, '#a2acfa', 5)
  ridge(rail + 7, h * 0.3, '#7986ed', 11)
  box(0, rail + 14, w, 27, '#b4c2ff')
  for (let i = 0; i < w / 2; i++)
    box(random() * w, rail + 15 + random() * 24, random() * 12, 1, '#e5eaff')
  const stone = '#343781'
  for (let x = (w % 24) / 2 - 24; x < w; x += 24) {
    for (let i = 0; i < 24; i++) {
      const r = Math.abs(i - 12)
      const size = r > 9 ? 40 : Math.round(14 - Math.sqrt(100 - r * r))
      box(x + i, rail + 1, 1, size, stone)
      if (r === 10) box(x + i, rail + 12, 1, 23, '#565dc2')
    }
    box(x - 3, rail + 12, 7, 2, '#262861')
  }
  box(0, rail, w, 1, '#20234c')
  for (let x = 0; x < w; x += 4) box(x, rail - 2, 1, 2, stone)
  box(0, rail - 2, w, 1, stone)
  ridge(rail + 28, h * 0.41, '#454fc1', 16)
  ridge(rail + 46, h * 0.43, '#262c81', 21)
  for (let i = 0; i < 22; i++) {
    const edge = random() * 0.16
    pine(
      w * (i % 2 ? edge : 1 - edge),
      h + 3,
      (0.21 + random() * 0.36) * h,
      '#191d5a',
    )
  }
}
new ResizeObserver(paintValley).observe(valley)
