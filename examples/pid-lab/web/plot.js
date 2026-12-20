import { createClient } from '/_moe/client.mjs'

const svg = document.querySelector('svg')
const sliders = [...document.querySelectorAll('[type=range]')]
const presets = document.querySelectorAll('[data-gains]')
const disturb = document.querySelector('#disturb')

const keys = ['kp', 'ki', 'kd']
function parameters() {
  return { ...Object.fromEntries(sliders.map((s, i) => [keys[i], s.valueAsNumber])), disturb: disturb.checked }
}
const state = createClient().sharedState(parameters(), () => {
  sliders.forEach((s, i) => {
    if (Number.isFinite(state[keys[i]])) s.valueAsNumber = state[keys[i]]
  })
  disturb.checked = state.disturb === true
  plot()
})
function adjust() {
  Object.assign(state, parameters())
  plot()
}

// y'' + 0.8y' + y = u + d. Differentiate the measurement, not the step.
function plot() {
  const gains = sliders.map((s) => {
    s.previousElementSibling.value = s.valueAsNumber.toFixed(2)
    return s.valueAsNumber
  })
  for (const b of presets) b.setAttribute('aria-pressed', String(b.dataset.gains === gains.join(',')))
  const [p, i, d] = gains
  let y = 0,
    velocity = 0,
    integral = 0
  const data = [0],
    dt = 0.005
  for (let n = 0; n < 3000; n++) {
    const error = 1 - y
    integral += error * dt
    const load = disturb.checked && n >= 1600 ? -0.5 : 0
    velocity += (p * error + i * integral - d * velocity + load - 0.8 * velocity - y) * dt
    y += velocity * dt
    if (n % 5 === 4) data.push(y)
  }
  document.querySelector('#result').textContent = `峰值 ${Math.max(...data).toFixed(2)} · 终值 ${y.toFixed(2)}`
  const w = svg.clientWidth,
    h = svg.clientHeight
  if (w < 90 || h < 70) return
  const lo = Math.floor(Math.min(...data)),
    hi = Math.max(1.5, Math.ceil(Math.max(...data) * 2) / 2)
  const X = (t) => 42 + ((w - 62) * t) / 15,
    Y = (v) => 10 + ((h - 38) * (hi - v)) / (hi - lo)
  const ticks = Math.min(5, Math.max(2, Math.floor(h / 58)))
  svg.replaceChildren()
  function draw(tag, attrs, label = '') {
    const el = document.createElementNS('http://www.w3.org/2000/svg', tag)
    for (const [key, value] of Object.entries(attrs)) el.setAttribute(key, String(value))
    el.textContent = label
    svg.append(el)
  }
  for (let j = 0; j <= ticks; j++) {
    const value = lo + ((hi - lo) * j) / ticks,
      pos = Y(value)
    draw('path', { stroke: 'var(--line)', d: `M42 ${pos}H${w - 20}` })
    draw('text', { x: 35, y: pos + 4, fill: 'currentColor', 'text-anchor': 'end' }, value.toFixed(1))
  }
  for (let t = 0; t <= 15; t += w < 420 ? 5 : 3)
    draw('text', { x: X(t), y: h - 6, fill: 'currentColor', 'text-anchor': 'middle' }, `${t}s`)
  const points = data.map((v, j) => `${X(j / 40)},${Y(v)}`).join(' ')
  draw('path', { stroke: 'var(--ok)', 'stroke-dasharray': '6 4', d: `M42 ${Y(1)}H${w - 20}` })
  draw('polyline', { points, fill: 'none', stroke: 'var(--brand-strong)', 'stroke-width': 2.5 })
}
for (const b of presets)
  b.onclick = () => {
    const values = b.dataset.gains.split(',')
    sliders.forEach((s, j) => {
      s.value = values[j]
    })
    adjust()
  }
document.addEventListener('input', adjust)
new ResizeObserver(plot).observe(svg)
plot()
