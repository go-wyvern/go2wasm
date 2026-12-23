const $ = id => document.getElementById(id)
const zh = document.documentElement.lang === 'zh-CN'
const t = (en, cn) => zh ? cn : en
const genres = {
  all: t('All','全部'),
  arcade: t('Arcade','街机'),
  puzzle: t('Puzzles','益智'),
  platform: t('Platformers','平台跳跃'),
  action: t('Action','动作'),
  sports: t('Sports & racing','运动竞速'),
  creative: t('Sandbox','模拟创作')
}

// Editorial choices only. The published player catalog decides which games exist.
const groups = {
  arcade: [419979618,660416660,720243438,510460438,257,355959735,101488138,939292384,802123159,734029562],
  puzzle: [751225734,382035329,766263554,405198495,527174167,1115168891,464239537,833444730,860211589,205995624,471782939],
  platform: [1249422784,376411458,814038650,211393717,493120398,26831455,716748426,196338878,329220332,1052759656,617415544],
  action: [1113579491,1049220990,1094335519,18756724,826557177,896264643,976295365,1094936140,1069291610,909137127,1056850833],
  sports: [750895434,715491086,70814570,103746364,575280087],
  creative: [30746682,891470179,512092081,866853951,28741666,122887581]
}
const features = [
  ['1113579491', t('Choose your plants and defend the garden, one lane at a time.', '收集阳光，布置植物，守住花园。')],
  ['419979618', t('Take flight through the honeycomb as a tiny bee.', '化身小蜜蜂，穿过层层蜂巢。')],
  ['1249422784', t('Find a way through a dream of shifting platforms.', '在时间耗尽前，跳过梦境中的重重平台。')],
  ['720243438', t('Launch the ball and keep it in play for a high score.', '发射弹球，用挡板接住它，挑战更高分数。')],
  ['891470179', t('Shape the terrain of a floating island.', '动手改造地形，打造自己的浮空岛。')]
]

function element(tag, className, text) {
  const el = document.createElement(tag)
  if (className) el.className = className
  if (text != null) el.textContent = text
  return el
}

function link(game, className) {
  const a = element('a',className)
  a.href = '?game='+game.id
  a.title = game.title
  return a
}

function cover(game, eager=false) {
  const img = element('img')
  img.loading = eager ? 'eager' : 'lazy'
  img.alt = ''
  img.width = 628
  img.height = 471
  img.onerror = () => {
    img.onerror = null
    img.src = new URL('./stack.svg',import.meta.url)
    img.className = 'placeholder'
  }
  img.src = new URL('./covers/'+game.id+'.jpg',import.meta.url)
  return img
}

function spotlight(games) {
  const items = features.filter(([id])=>games.has(id))
  if (!items.length) items.push([games.keys().next().value,''])
  let index = 0
  function show(n) {
    index = (n+items.length)%items.length
    const [id, description] = items[index]
    const game = games.get(id)
    const hero = link(game,'hero-link')
    const info = element('div','feature-info')
    const play = element('span','btn primary',t('Play game','开始试玩'))
    info.append(element('small','pick-label',t('Featured','本期精选')),element('h2','',game.title),
      element('p','',description),play)
    hero.append(cover(game,true),info)
    $('feature').replaceChildren(hero)
    for (const [i,button] of [...$('picks').children].entries()) {
      button.setAttribute('aria-pressed',i===index)
    }
  }
  items.forEach(([id],i)=>{
    const button = element('button')
    button.setAttribute('aria-label',games.get(id).title)
    button.onclick = ()=>show(i)
    $('picks').append(button)
  })
  $('prev-pick').onclick = ()=>show(index-1)
  $('next-pick').onclick = ()=>show(index+1)
  show(0)
}

async function rankings(games, player, commit) {
  const entries = [...games.values()]
  const fps = new Map()
  function show(speed) {
    $('rank-fps').setAttribute('aria-pressed',speed)
    $('rank-size').setAttribute('aria-pressed',!speed)
    const sorted = speed ? entries.filter(g=>fps.has(g.id)).sort((a,b)=>fps.get(b.id)-fps.get(a.id)) :
      [...entries].sort((a,b)=>a.wasmBytes-b.wasmBytes)
    $('chart').replaceChildren(...sorted.slice(0,5).map((game,i)=>{
      const item = element('li')
      const row = link(game,'rank-row')
      const value = speed ? fps.get(game.id).toFixed(2)+' FPS' : (game.wasmBytes/1024).toFixed(1)+' KiB'
      row.append(element('b','',String(i+1)),cover(game),element('span','',game.title),element('strong','',value))
      item.append(row)
      return item
    }))
    $('chart-note').textContent = speed ? t('GitHub Runner · Median FPS, 3 runs','GitHub Runner · 三轮帧率中位数') :
      t('Smallest game.wasm files, excluding the host','按 game.wasm 从小到大排名，不含宿主')
  }
  $('rank-size').onclick = ()=>show(false)
  $('rank-fps').onclick = ()=>show(true)
  show(false)
  // Never mix different deployments. Size rankings also work without a report.
  try {
    const res = await fetch(new URL('../api/games.json',player))
    if (!res.ok) return
    const report = await res.json()
    if (report.go2wasm!==commit) return
    for (const game of report.games) {
      const sample = game.runtime?.go2wasm
      if (sample?.status==='ok' && Number.isFinite(sample.fps)) fps.set(game.id,sample.fps)
    }
    $('rank-fps').disabled = fps.size!==games.size
  } catch { /* The optional benchmark endpoint may be updating. */ }
}

function library(games) {
  const query = new URLSearchParams(location.search)
  let genre = Object.hasOwn(genres,query.get('genre')) ? query.get('genre') : 'all'
  $('find').value = query.get('q') || ''
  // Start with a few different genres, then follow the published catalog order.
  const picks = ['419979618','751225734','1094335519','891470179','715491086','1049220990','720243438','976295365','1249422784','1113579491']
  const order = new Set([...picks.filter(id=>games.has(id)), ...games.keys()])
  const nodes = [...order].map(id=>{
    const game = games.get(id)
    const card = link(game,'game-card')
    const caption = element('div','caption')
    caption.append(element('h3','',game.title),element('small','',genres[game.genre]+' · #'+game.id))
    card.append(cover(game),caption)
    return {game,card}
  })
  $('cards').replaceChildren(...nodes.map(item=>item.card))
  function update() {
    const search = $('find').value.trim().toLowerCase()
    let count = 0
    for (const {game,card} of nodes) {
      card.hidden = (genre!=='all' && game.genre!==genre) || !game.search.includes(search)
      if (!card.hidden) count++
    }
    $('count').textContent = count===games.size ? count : count+' / '+games.size
    $('no-games').hidden = count!==0
    for (const button of $('genres').children) button.setAttribute('aria-pressed',button.value===genre)
    if (search) query.set('q',$('find').value)
    else query.delete('q')
    if (genre!=='all') query.set('genre',genre)
    else query.delete('genre')
    const suffix = query.size ? '?'+query : ''
    history.replaceState(null,'',location.pathname+suffix)
    document.querySelector('a.language').search = suffix
  }
  for (const [value,title] of Object.entries(genres)) {
    const button = element('button','',title)
    button.value = value
    button.onclick = ()=>{ genre = value; update() }
    $('genres').append(button)
  }
  $('find').oninput = update
  $('clear-search').onclick = ()=>{ genre = 'all'; $('find').value = ''; update(); $('find').focus() }
  update()
}

export async function gallery(player) {
  const [response,{gameNames}] = await Promise.all([
    fetch(new URL('catalog.json',player)),
    import(new URL('../game-names.js',player))
  ])
  if (!response.ok) throw Error('catalog.json HTTP '+response.status)
  const catalog = await response.json()
  const games = new Map()
  for (const entry of catalog.games) {
    const {id,wasmBytes} = entry
    if (!/^\d{1,16}$/.test(id)) continue
    const names = gameNames[id] || [id,id]
    const title = zh && id==='1113579491' ? '植物大战僵尸' : names[zh ? 1 : 0]
    const genre = Object.keys(groups).find(key=>groups[key].includes(Number(id))) || 'arcade'
    games.set(id,{id,wasmBytes,title,genre,search:[...names,title,id].join(' ').toLowerCase()})
  }
  if (!games.size) throw Error('Empty catalog')
  spotlight(games)
  rankings(games,player,catalog.commit)
  library(games)
  $('catalog-status').hidden = true
  $('catalog').hidden = false
}
