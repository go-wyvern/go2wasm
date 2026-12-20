import { draw } from './sky.js'

const $ = selector => document.querySelector(selector)
const canvas = $('#arcade canvas')
const ctx = canvas.getContext('2d')
ctx.scale(2, 2)
const choices = document.querySelectorAll('[data-game]')
const cn = document.documentElement.lang === 'zh-CN'
const words = cn ? {
  ready: '开始游戏', paused: '继续', over: '再来一局', failed: '重试',
  loading: '正在加载模块…', end: '本局结束', error: '模块加载或运行失败', lives: '剩余生命',
  gather: ['收集星星，漏掉三颗就结束。', '放置星星、检测碰撞，并随得分提高速度。'],
  weave: ['飞过风门的空隙，撞到三次就结束。', '移动风门、判断是否通过，并逐渐缩小空隙。'],
} : {
  ready: 'Play', paused: 'Resume', over: 'Play again', failed: 'Retry',
  loading: 'Loading modules…', end: 'Round over', error: 'Module failed to load or run', lives: 'Lives',
  gather: ['Catch the stars. Miss three and the round ends.', 'Places stars, checks collisions and speeds up as you score.'],
  weave: ['Fly through the gaps. Three hits end the round.', 'Moves gates, checks your position and narrows the gaps as you score.'],
}

let host, guest, game, state
let tick, previousTime, elapsed, pulse, animation
let pointer, target
const keys = new Set()

// Keep compiled modules cached. Exactly one host instance owns the score
// and memory across both games. Only first-party modules can be attached.
const modules = new Map()
async function load(name) {
  if (!modules.has(name)) {
    const url = $('#arcade').dataset.modules + name + '.wasm'
    const response = await fetch(url)
    if (!response.ok) throw new Error(name + ' HTTP ' + response.status)
    const bytes = await response.arrayBuffer()
    modules.set(name, { code: await WebAssembly.compile(bytes), size: bytes.byteLength, url })
  }
  const mod = modules.get(name)
  const role = name === 'flight' ? '#host' : '#guest'
  $(role + '-size').textContent = mod.size.toLocaleString() + ' B'
  $(role + '-file').textContent = name + '.wasm'
  $(role + '-file').href = mod.url
  return mod.code
}

async function attach(name) {
  game = name
  transition('loading')
  $('#linked').hidden = true
  for (const button of choices) button.setAttribute('aria-pressed', button.dataset.game === name)
  $('#mission').textContent = words[name][0]
  $('#rules').textContent = words[name][1]
  try {
    if (!host) host = new WebAssembly.Instance(await load('flight')).exports
    const code = await load(name)
    guest?.__go2wasm_close()
    guest = new WebAssembly.Instance(code, { host }).exports
    if (!host.memory || guest.memory !== host.memory || !host.__indirect_function_table ||
        guest.__indirect_function_table !== host.__indirect_function_table) {
      throw new Error('Expected the host memory and table')
    }
    $('#linked').hidden = false
    reset('ready')
  } catch (error) {
    fail(error)
  }
}

function transition(next) {
  cancelAnimationFrame(animation)
  state = next
  pointer = null
  keys.clear()
  $('#state').textContent = ({ loading: words.loading, over: words.end, failed: words.error })[state] || ''
  $('#fly').hidden = state === 'playing' || state === 'loading'
  $('#fly').textContent = words[state] || ''
  $('#pause').hidden = state !== 'playing'
  $('#reset').disabled = !guest || state === 'loading'
  for (const button of choices) button.disabled = state === 'loading'
  if (state === 'playing') {
    previousTime = performance.now()
    elapsed = 0
    canvas.focus({ preventScroll: true })
    animation = requestAnimationFrame(frame)
  }
}

function fail(error) {
  // A trap can leave the shared runtime in an inconsistent state.
  console.error(error)
  host = guest = null
  $('#linked').hidden = true
  transition('failed')
}

function reset(next) {
  guest.Start()
  tick = 0
  pulse = 0
  paint()
  transition(next)
}

function toggle() {
  if (state === 'loading') return
  if (state === 'failed') return attach(game)
  if (state === 'over') return restart()
  transition(state === 'playing' ? 'paused' : 'playing')
}

function restart() {
  try {
    reset('playing')
  } catch (error) {
    fail(error)
  }
}

function paint() {
  const lives = host.Lives()
  const points = host.Score()
  if ($('#points').textContent !== String(points) || !tick) {
    $('#points').textContent = points
    $('#total').textContent = host.Total()
    pulse = tick ? 20 : 0
  }
  if ($('#lives').textContent !== '♥'.repeat(lives) + '♡'.repeat(3 - lives)) {
    $('#lives').textContent = '♥'.repeat(lives) + '♡'.repeat(3 - lives)
    $('#lives').setAttribute('aria-label', words.lives + ' ' + lives)
    if (tick) pulse = -20
  }
  draw(ctx, host, guest, tick, pulse)
}

// Keep a fixed 60 Hz simulation, including on high refresh rate screens.
// Discard long stalls rather than charging the player for missed input.
function frame(now) {
  if (state !== 'playing') return
  elapsed += Math.min(100, now - previousTime)
  previousTime = now
  const up = keys.has('ArrowUp') || keys.has('KeyW')
  const down = keys.has('ArrowDown') || keys.has('KeyS')
  const command = pointer !== null ? target : up ? 0 : down ? 450 : -1
  try {
    while (elapsed >= 1000 / 60) {
      guest.Step(command)
      elapsed -= 1000 / 60
      tick++
      pulse -= Math.sign(pulse)
      if (host.Lives() === 0) {
        transition('over')
        break
      }
    }
    paint()
    if (state === 'playing') animation = requestAnimationFrame(frame)
  } catch (error) {
    fail(error)
  }
}

for (const button of choices) button.addEventListener('click', () => {
  if (button.dataset.game !== game) attach(button.dataset.game)
})
$('#fly').addEventListener('click', toggle)
$('#pause').addEventListener('click', toggle)
$('#reset').addEventListener('click', restart)

function steer(e) {
  if (e.pointerId !== pointer) return
  const box = canvas.getBoundingClientRect()
  target = Math.max(0, Math.min(450, (e.clientY - box.top) * 450 / box.height))
}
canvas.addEventListener('pointerdown', e => {
  if (!e.isPrimary || e.button !== 0 || !guest || state === 'loading') return
  if (state !== 'playing') toggle()
  pointer = e.pointerId
  canvas.setPointerCapture(pointer)
  steer(e)
})
canvas.addEventListener('pointermove', steer)
canvas.addEventListener('lostpointercapture', () => { pointer = null })
window.addEventListener('keydown', e => {
  if (e.target !== canvas && e.target !== document.body) return
  if (e.code === 'Space' || e.code === 'Enter') {
    e.preventDefault()
    if (!e.repeat) toggle()
  } else if (state === 'playing' && ['ArrowUp', 'ArrowDown', 'KeyW', 'KeyS'].includes(e.code)) {
    e.preventDefault()
    keys.add(e.code)
  }
})
window.addEventListener('keyup', e => keys.delete(e.code))
window.addEventListener('blur', () => { if (state === 'playing') transition('paused') })
document.addEventListener('visibilitychange', () => {
  if (document.hidden && state === 'playing') transition('paused')
})
attach('gather')
