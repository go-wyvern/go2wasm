// Only catalog IDs can open the hosted player or the optional loopback server.
const $ = id => document.getElementById('spx-'+id)
const text = (id,value) => {document.getElementById(id).textContent = value}
const lang = document.documentElement.lang
const t = (en,zh) => lang === 'zh-CN' ? zh : en
const search = $('search'), list = $('list'), port = $('port')
const normalHelp = $('help').textContent
const gamesPage = $('report').href
const language = document.querySelector('a.language')
const validID = id => /^\d{1,16}$/.test(id)
const measured = n => Number.isFinite(n) && n > 0
const size = n => Number.isSafeInteger(n) && n > 0
const fpsFilter = $('fps-filter')
function rate(run) {
  return run?.status==='ok' && size(run.frames) && measured(run.elapsedMs) && measured(run.fps) ? run.fps : null
}
function formatFPS(n) {
  const rounded = n.toFixed(2)
  return (n < 60 && rounded === '60.00' ? '<60' : rounded) + ' FPS'
}
const target = run => rate(run)==null ? 'missing' : run.fps>=60 ? 'met' : 'below'
const labels = {
  met:t('Met','达标'), below:t('Below','未达标'), missing:t('Unmeasured or failed','未测或失败')
}
let games = new Map(), builds = new Map(), hosts, selected

function setupFilters() {
  fpsFilter.replaceChildren(new Option(t('All average FPS results','全部平均帧率结果'),''))
  for (const name of ['go2wasm','ixgo']) {
    const counts = {met:0,below:0,missing:0}
    for (const game of games.values()) counts[target(game.runtime?.[name])]++
    for (const [goal,count] of Object.entries(counts)) {
      const label = goal === 'missing' ? labels[goal] : goal === 'met' ? '≥ 60 FPS' : '< 60 FPS'
      fpsFilter.add(new Option(`${name} · ${label} (${count})`,name+'-'+goal))
    }
  }
  fpsFilter.disabled = false
}


function updateLanguage() {
  const url = new URL(language.href)
  url.search = location.search
  url.hash = location.hash
  language.href = url.href
}
function showResults(game) {
  const issues = $('issues').querySelector('ul')
  issues.replaceChildren()
  function metric(id,label,result,value,format) {
    if (result?.status === 'ok' && measured(value)) {
      text(id,format(value))
      return
    }
    text(id,'—')
    const item = document.createElement('li')
    const status = result?.status === 'ok' ? t('Incomplete data','数据不完整') :
      result?.status === 'not_run' ? t('Not run','未运行') : result?.status || t('Not measured','未测量')
    item.textContent = [label,status,result?.reason].filter(Boolean).join(' · ')
    issues.append(item)
  }
  function bytes(id,label,result,n) {
    metric(id,label,result,size(n) ? n : null,v=>v.toLocaleString(lang)+' B')
  }
  const timing = builds.get(String(game.id))
  const ms = n => n.toFixed(2)+' ms'
  for (const [engine,key,field] of [['ixgo','ix','ixgo'],['go2wasm','go','wasm']]) {
    const host = hosts?.[engine]
    const build = {status:game[field+'Status'],reason:game[field+'Reason']}
    const run = game.runtime?.[engine]
    bytes(key+'-host',engine+' ispx.wasm',host,host?.bytes)
    const sample = timing ? build : null
    metric(key+'-time',engine+t(' including setup',' 含依赖'),sample,timing?.[field+'TotalMs'],ms)
    metric(key+'-ready',engine+t(' after setup',' 依赖就绪后'),sample,timing?.[field+'Ms'],ms)
    const average = rate(run)
    metric(key+'-fps',engine+t(' average FPS',' 平均帧率'),run,average,formatFPS)
    metric(key+'-p90',engine+t(' P90 FPS',' 瞬时帧率 P90'),run,average == null ? null : run.p90Fps,formatFPS)
    const goal = document.getElementById(key+'-goal')
    goal.dataset.result = target(run)
    goal.textContent = labels[goal.dataset.result]
    if (field === 'wasm') bytes('go-guest','game.wasm',build,game.wasmBytes)
  }
  $('issues').open = false
  $('issues').hidden = !issues.childElementCount
  $('results').hidden = false
}

function select(id) {
  const game = games.get(id)
  if (!game) return
  selected = id
  for (const a of list.children) {
    if (a.dataset.id === id) a.setAttribute('aria-current','true')
    else a.removeAttribute('aria-current')
  }
  $('id').textContent = '#'+id
  $('online').href = '/go2wasm-bench/play/?game='+encodeURIComponent(id)+'&lang='+t('en','zh')
  $('compare').href = $('online').href+'#comparison'
  $('online').setAttribute('aria-label',t('Play online','在线试玩')+' · #'+id)
  $('notice').hidden = true
  $('help').textContent = normalHelp
  $('go2wasm').disabled = $('ixgo').disabled = false
  showResults(game)
  const url = new URL(location.href)
  url.searchParams.set('game',id)
  history.replaceState(null,'',url)
  updateLanguage()
  const report = new URL(gamesPage)
  report.searchParams.set('id',id)
  $('report').href = report.href
  const timeline = new URL(gamesPage)
  timeline.searchParams.set('game',id)
  timeline.hash = 'game-history'
  $('history').href = timeline.href
  $('history').hidden = false
}

function filter() {
  const query = search.value.replace(/\D/g,'').slice(0,16)
  if (query !== search.value) search.value = query
  const [name,goal] = fpsFilter.value.split('-')
  let count = 0
  for (const a of list.children) {
    const game = games.get(a.dataset.id)
    a.hidden = !a.dataset.id.includes(query) || (goal && target(game.runtime?.[name]) !== goal)
    if (!a.hidden) count++
  }
  $('count').textContent = count+' / '+games.size
  $('empty').hidden = count > 0
  $('empty').textContent = t('No matching games.','没有匹配的游戏。')
  list.scrollTop = 0
}
fpsFilter.addEventListener('change',filter)
search.addEventListener('input',filter)
search.addEventListener('keydown',event=>{
  if (event.key === 'Enter') list.querySelector('a:not([hidden])')?.click()
})
async function catalog() {
  $('retry').hidden = true
  $('empty').textContent = t('Loading games…','读取游戏清单中…')
  try {
    const response = await fetch(document.getElementById('spx').dataset.report)
    if (!response.ok) throw new Error(response.status)
    const report = await response.json()
    hosts = report.hosts
    const bench = report.browserCompile
    const rows = bench?.protocol === 'paired-workers-v1' && bench.go2wasm === report.go2wasm ? bench.games : []
    builds = new Map(rows.map(row=>[String(row.id),row]))
    games = new Map(report.games.filter(g=>(!g.suite || g.suite==='favorite') && validID(g.id))
      .map(g=>[String(g.id),g]).sort(([a],[b])=>Number(a)-Number(b)))
    if (!games.size) throw new Error('Empty catalog')
    const url = new URL(location.href)
    const request = url.searchParams.get('game')
    for (const id of games.keys()) {
      const a = document.createElement('a')
      url.searchParams.set('game',id)
      a.href = url.href
      a.dataset.id = id
      a.textContent = '#'+id
      a.addEventListener('click',event=>{
        if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return
        event.preventDefault()
        select(id)
      })
      list.append(a)
    }
    setupFilters()
    search.disabled = false
    filter()
    if (request && !games.has(request)) {
      $('notice').hidden = false
      $('notice').textContent = t('This ID is outside the Favorite set. Select a game from the list.',
        '该编号不在 Favorite 清单中，请选择列表中的游戏。')
      return
    }
    select(request || games.keys().next().value)
    const current = list.querySelector('[aria-current]')
    list.scrollTop = current.offsetTop - (list.clientHeight-current.offsetHeight)/2
  } catch {
    $('empty').hidden = false
    $('empty').textContent = t('Favorite games unavailable. Try again or play the browser demos below.',
      '暂时无法读取 Favorite 清单。请重试或试玩下方的在线小游戏。')
    $('retry').hidden = false
  }
}

function launch(original) {
  if (!games.has(selected)) return
  if (!port.reportValidity() || !/^\d{1,5}$/.test(port.value)) {
    $('help').textContent = t('Enter a port from 1 to 65535.','请输入 1 到 65535 之间的端口号。')
    return
  }
  window.open(`http://127.0.0.1:${Number(port.value)}/${selected}/${original ? 'ixgo/' : ''}`,'_blank','noopener,noreferrer')
  $('help').textContent = t('Connection refused? Start the local server using the instructions below and check its port.',
    '若新窗口提示连接被拒绝，请按下方说明启动本地服务并检查端口。')
  $('setup').open = true
}
$('retry').addEventListener('click',catalog)
$('go2wasm').addEventListener('click',()=>launch(false))
$('ixgo').addEventListener('click',()=>launch(true))
window.addEventListener('hashchange',updateLanguage)
updateLanguage()
catalog()
