// The release runner, its Workers and its modules stay together on the
// benchmark site. Keep the enclosing demo URL shareable across languages.
const frame = document.getElementById('spx-player')
const status = document.getElementById('player-status')
const direct = status.querySelector('a')
const benchmark = document.getElementById('benchmark')
const language = document.querySelector('a.language')
const page = new URL(location.href)
const player = new URL(direct.href)
const validID = id => /^\d{1,16}$/.test(id)
const id = page.searchParams.get('game')
if (validID(id)) player.searchParams.set('game',id)
if (page.searchParams.get('mode') === 'source') player.searchParams.set('mode','source')
direct.href = player.href
player.searchParams.set('embed','1')

window.addEventListener('message', event => {
  if (event.origin !== player.origin || event.source !== frame.contentWindow) return
  const data = event.data
  if (data?.type !== 'spx-player' || !validID(data.game)) return
  if (Number.isInteger(data.height) && data.height > 0 && data.height < 4096) {
    frame.style.height = data.height+'px'
  }
  status.hidden = true
  page.searchParams.set('game',data.game)
  if (data.live) page.searchParams.set('mode','source')
  else page.searchParams.delete('mode')
  if (page.href !== location.href) history.replaceState(null,'',page)
  language.search = page.search
  const target = new URL(benchmark.href)
  target.searchParams.set('game',data.game)
  if (/^[0-9a-f]{40}$/.test(data.commit)) target.searchParams.set('to',data.commit)
  else target.searchParams.delete('to')
  target.searchParams.set('build','total')
  target.hash = 'game-history'
  benchmark.href = target.href
  document.title = 'Favorite #'+data.game+' · go2wasm'
})
frame.src = player.href
