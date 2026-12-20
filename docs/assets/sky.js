// Canvas is a view of the Go simulation. Every target, the pilot's height
// and the gate opening are read from the linked instances after each tick.
const tau = 2 * Math.PI
function oval(c, x, y, rx, ry, color) {
  c.beginPath()
  c.ellipse(x, y, rx, ry, 0, 0, tau)
  c.fillStyle = color
  c.fill()
}

function shape(c, path, fill, stroke, width = 2) {
  const p = new Path2D(path)
  c.fillStyle = fill
  c.fill(p)
  if (stroke) {
    c.strokeStyle = stroke
    c.lineWidth = width
    c.stroke(p)
  }
}

function scenery(c, dusk, tick) {
  const sky = c.createLinearGradient(0, 0, 0, 410)
  sky.addColorStop(0, dusk ? '#3f388d' : '#317cec')
  sky.addColorStop(.55, dusk ? '#cc80bc' : '#83d7ff')
  sky.addColorStop(1, dusk ? '#ffcc91' : '#fff6c8')
  c.fillStyle = sky
  c.fillRect(0, 0, 800, 450)
  const sun = dusk ? 580 : 655
  for (const r of [115, 80, 59]) oval(c, sun, 92, r, r, '#ffefa329')
  oval(c, sun, 92, 44, 44, dusk ? '#ffe4b5' : '#fffbd5')
  if (dusk) {
    for (let i = 1; i < 72; i++) {
      const r = .7 + .6 * Math.sin(tick/30 + i)
      oval(c, (i * 137) % 800, (i * 61) % 231, r, r, '#fffbd5')
    }
  }
  // Layers scroll at different speeds. Each repeats beyond the viewport.
  for (const [x, y, size] of [[186,93,.7], [458,196,.5], [713,121,.9], [870,243,1.2], [39,263,.8]]) {
    c.save()
    c.translate((x + 1200 - tick*.23*size % 1200) % 1200 - 112, y)
    c.scale(size, size)
    shape(c, 'M0 0Q9 -13 42 -13Q42 -33 73 -23C87 -66 144 -55 147 -27Q174 -38 185 -10L246 0Z', dusk ? '#ffe6df77' : '#ffffffaa')
    shape(c, 'M45 8H211L135 13Z', '#ffffff73')
    c.restore()
  }
  c.save()
  c.translate(-(tick*.35 % 900), 0)
  for (let i = 0; i < 2; i++) {
    const light = dusk ? '#a06ba5' : '#67b6df'
    const dark = dusk ? '#795e9e' : '#4394d2'
    shape(c, 'M0 318L108 259L187 326L330 214L456 329L522 272L590 318L742 204L845 287L900 318V450H0Z', light)
    shape(c, 'M108 259L165 330L54 334ZM330 214L289 331L167 341ZM522 272L493 392L403 394ZM742 204L713 273L744 270L660 365H531Z', dark)
    shape(c, 'M255 273L330 214L392 271L341 249L317 264L312 250ZM669 259L742 204L800 251L748 231L716 252L714 239Z', dusk ? '#f7c2db' : '#e0f6fd')
    c.translate(900, 0)
  }
  c.restore()
  const colors = dusk ? ['#635692','#433c76','#2b2659'] : ['#3b91b9','#216a93','#184267']
  colors.forEach((color, i) => {
    c.save()
    c.translate(-(tick*(.6+i*.57) % 920), 319+i*47)
    for (let repeat = 0; repeat < 2; repeat++) {
      c.save()
      if (i === 1) { c.translate(920, 0); c.scale(-1, 1) }
      shape(c, 'M0 0Q90 -33 230 20T515 17T782 5Q852 18 920 0V170H0Z', color)
      if (i > 0) {
        for (let j = 1; j < 33; j++) {
          const x = j * 28
          const foot = 35
          const h = (26 + Math.sin(j*4.36)*15)*i
          c.beginPath()
          c.moveTo(x, foot - h)
          c.lineTo(x+11*i, foot+7)
          c.lineTo(x-11*i, foot+7)
          c.fill()
        }
      }
      c.restore()
      c.translate(920, 0)
    }
    c.restore()
  })
}

function airplane(c, tick) {
  // Streamers, tail fin, windscreen, fuselage, wing and propeller.
  for (let i = 0; i < 3; i++) {
    const n = Math.sin(tick/8 + i)*5
    c.beginPath()
    c.moveTo(-34, 0)
    c.bezierCurveTo(-55, i*4, -85, n-12+i*10, -124+i*11, n-10+i*10)
    c.strokeStyle = '#ffffff94'
    c.lineWidth = 2
    c.stroke()
  }
  const ink = '#243359'
  shape(c, 'M-11 -4L-30 -24Q-29 -27 -19 -27L11 -4Z', '#dc3951', ink)
  shape(c, 'M-39 3L-48 -21Q-47 -25 -36 -23L-25 -7Z', '#f34a47', ink)
  shape(c, 'M-15 -5C-9 -28 18 -24 21 -7Z', '#49d1f4', ink)
  shape(c, 'M-8 -13Q-6 -20 6 -18L2 -14Z', '#e6fbff')
  shape(c, 'M-42 -5Q-16 -11 14 -11Q30 -12 33 1Q31 14 11 14Q-12 14 -42 3Z', '#ff5b43', ink)
  shape(c, 'M-40 -3Q-6 4 29 0L27 6Q-4 9 -40 -1Z', '#fff4cd')
  shape(c, 'M-4 2L-26 24Q-26 28 -10 27L16 4Z', '#ffd961', ink)
  shape(c, 'M-19 19L-5 21L-10 25L-25 25Z', '#f85d42')
  oval(c, 33, 1, 6, 23, '#fff8')
  oval(c, 33, 1, 2, 4+18*Math.abs(Math.cos(tick*.42)), ink)
  oval(c, 34, 1, 5, 5, '#ffda53')
}

function star(c, tick) {
  c.rotate(.13*Math.sin(tick/10))
  oval(c, 0, 0, 27, 27, '#fff59844')
  shape(c, 'M0 -21L6 -7L21 -5L10 5L14 19L0 12L-14 19L-10 5L-21 -5L-6 -7Z', '#ffc028', '#fff9d2', 3)
  shape(c, 'M0 -17L5 -5L-8 5L-17 -4L-5 -5Z', '#ffe772')
  shape(c, 'M-18 -25L-16 -19L-10 -17L-16 -15L-18 -9L-20 -15L-26 -17L-20 -19Z', '#fff')
}

function gate(c, radius) {
  // The tips mark the top and bottom of the moving opening.
  for (const side of [-1, 1]) {
    c.save()
    c.scale(1, side)
    c.translate(0, radius)
    shape(c, 'M0 0L17 27V450H-17V27Z', '#404266', '#272954', 3)
    shape(c, 'M0 0L-17 27V450H0Z', '#6c76b1')
    shape(c, 'M0 0L21 30L0 44L-21 30Z', '#6df4ef', '#fcffff', 2)
    shape(c, 'M0 5V39L-17 29Z', '#23c5d2')
    shape(c, 'M-17 48L0 60L17 48V57L0 69L-17 57Z', '#94e4ff')
    c.restore()
  }
  shape(c, 'M-10 -13L5 0L-10 13H-1L15 0L-1 -13Z', '#eaffffb0')
}

export function draw(c, host, guest, tick, pulse) {
  c.lineJoin = 'round'
  scenery(c, !!guest.Radius, tick)
  for (let i = 0; i < guest.Count(); i++) {
    c.save()
    c.translate(guest.X(i), guest.Y(i))
    if (guest.Radius) gate(c, guest.Radius())
    else star(c, tick+i*17)
    c.restore()
  }
  c.save()
  c.translate(150, host.Height())
  c.rotate(host.Speed()*.04)
  airplane(c, tick)
  c.restore()
  if (pulse < 0) {
    c.strokeStyle = 'rgba(255,80,72,' + (-pulse/30) + ')'
    c.lineWidth = 28
    c.strokeRect(0,0,800,450)
  } else if (pulse > 0) {
    c.font = 'bold 26px system-ui'
    c.fillStyle = '#fffdd6'
    c.fillText('+1', 188, Math.max(35, host.Height()-60+pulse*2))
  }
}
