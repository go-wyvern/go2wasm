// The release runner, its Workers and its modules stay together on the
// benchmark site. Keep the enclosing demo URL shareable across languages.
const frame = document.getElementById('spx-player')
const status = document.getElementById('player-status')
const direct = status.querySelector('a')
const language = document.querySelector('a.language')
const page = new URL(location.href)
const player = new URL(direct.href)
const validID = id => /^\d{1,16}$/.test(id)
const id = page.searchParams.get('game')
if (validID(id)) {
  document.getElementById('arcade').hidden = true
  document.getElementById('spx').hidden = false
  openGame(id)
} else {
  import('./gallery.js').then(({gallery}) => gallery(player)).catch(error => {
    const message = document.getElementById('catalog-status')
    message.hidden = false
    message.textContent = document.documentElement.lang === 'zh-CN' ? '游戏目录加载失败。' : 'Could not load the catalog. '
    message.append(direct)
    console.error(error)
  })
}

const miniProgramOpen = document.getElementById('mini-program-open')
const miniProgramDialog = document.getElementById('mini-program-dialog')
const miniProgramVideo = document.getElementById('mini-program-video')
if (miniProgramOpen && miniProgramDialog && miniProgramVideo) {
  miniProgramOpen.addEventListener('click', () => miniProgramDialog.showModal())
  miniProgramDialog.addEventListener('close', () => {
    miniProgramVideo.pause()
    miniProgramVideo.currentTime = 0
  })
}

function openGame(id) {
  player.searchParams.set('game',id)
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
    document.title = 'Favorite #'+data.game+' · go2wasm'
  })
  frame.src = player.href
}
