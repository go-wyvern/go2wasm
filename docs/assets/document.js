(() => {
  const zh = document.documentElement.lang === 'zh-CN'
  const current = document.querySelector('.manual-tabs [aria-current]')
  if (current) current.parentElement.scrollLeft = current.offsetLeft - (innerWidth-current.offsetWidth)/2
  const toggle = document.querySelector('.manual-side button')
  const setOpen = value => toggle.setAttribute('aria-expanded',String(value))
  toggle.onclick = () => setOpen(toggle.getAttribute('aria-expanded')!=='true')
  document.querySelector('#manual-links').addEventListener('click', e => {
    if (e.target.closest('a')) setOpen(false)
  })
  document.addEventListener('keydown', e => {
    if (e.key==='Escape' && toggle.getAttribute('aria-expanded')==='true') {
      setOpen(false)
      toggle.focus()
    }
  })
  const sections = [...document.querySelectorAll('#manual-links>a[href*="#"]')]
    .filter(a => a.pathname===location.pathname)
    .map(a => [a,document.getElementById(a.hash.slice(1))]).filter(([,heading])=>heading)
  if (sections.length) {
    const mark = () => {
      let active = sections[0]
      for (const pair of sections) if (pair[1].getBoundingClientRect().top<=155) active = pair
      if (scrollY+innerHeight>=document.documentElement.scrollHeight-2) active = sections.at(-1)
      for (const pair of sections) {
        if (pair===active) pair[0].setAttribute('aria-current','location')
        else pair[0].removeAttribute('aria-current')
      }
    }
    addEventListener('scroll',mark,{passive:true})
    mark()
  }
  function addCopy(bar, source) {
    const button = document.createElement('button')
    button.type = 'button'
    button.className = 'copy-code'
    button.title = zh ? '复制代码' : 'Copy code'
    button.setAttribute('aria-label',button.title)
    button.innerHTML = '<span role="status"></span><svg viewBox="0 0 24 24" class="icon" aria-hidden="true"><rect x="8" y="8" width="12" height="13" rx="2"/><path d="M15 5V4a1 1 0 0 0-1-1H5a2 2 0 0 0-2 2v10a1 1 0 0 0 1 1h1"/></svg>'
    let reset
    button.onclick = async () => {
      const status = button.firstElementChild
      const code = source()
      try {
        await navigator.clipboard.writeText(code.textContent.trimEnd())
        status.textContent = zh ? '已复制' : 'Copied'
      } catch {
        const range = document.createRange()
        range.selectNodeContents(code)
        getSelection().removeAllRanges()
        getSelection().addRange(range)
        status.textContent = zh ? '已选中，请复制' : 'Selected for copying'
      }
      clearTimeout(reset)
      reset = setTimeout(()=>{status.textContent = ''}, 1800)
    }
    bar.append(button)
  }
  const select = document.querySelector('#sample')
  if (select) {
    const samples = document.querySelectorAll('[data-example]')
    for (const example of samples) {
      const pre = example.querySelector('pre')
      const numbers = document.createElement('span')
      numbers.className = 'line-numbers'
      numbers.setAttribute('aria-hidden','true')
      numbers.textContent = pre.textContent.trimEnd().split('\n').map((_,i)=>i+1).join('\n')
      pre.prepend(numbers)
    }
    select.onchange = () => {
      for (const example of samples) example.hidden = example.id!==select.value
    }
    select.onchange()
    addCopy(document.querySelector('.example-tools'),()=>document.getElementById(select.value).querySelector('code'))
  }
  for (const wrapper of document.querySelectorAll('.prose div.highlighter-rouge')) {
    const code = wrapper.querySelector('pre code')
    if (!code) continue
    const bar = document.createElement('div')
    bar.className = 'example-tools'
    const lang = [...wrapper.classList].find(c=>c.startsWith('language-'))?.slice(9)
    bar.textContent = {go:'Go',js:'JavaScript',sh:'Shell',bash:'Bash'}[lang] || lang || ''
    addCopy(bar,()=>code)
    wrapper.prepend(bar)
  }
})()
