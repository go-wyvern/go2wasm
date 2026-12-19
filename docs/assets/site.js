const menu = document.querySelector('.menu')
const nav = document.querySelector('#nav')
const setMenu = open => {
  menu.setAttribute('aria-expanded', open)
  nav.classList.toggle('open', open)
}
menu.addEventListener('click', () => setMenu(!nav.classList.contains('open')))
document.addEventListener('keydown', e => {
  if (e.key === 'Escape' && nav.classList.contains('open')) {
    setMenu(false)
    menu.focus()
  }
})
document.addEventListener('click', e => {
  if (!menu.contains(e.target)) setMenu(false)
})

const modes = document.querySelectorAll('.switch button')
function showMode(selected) {
  for (const mode of modes) {
    mode.setAttribute('aria-pressed', mode === selected)
    document.getElementById(mode.getAttribute('aria-controls')).hidden = mode !== selected
  }
}
for (const mode of modes) mode.addEventListener('click', () => showMode(mode))
if (modes.length) showMode(modes[0])

const toc = document.querySelector('.toc')
if (toc) {
  const headings = [...document.querySelectorAll('.prose h2')]
  const links = headings.map((heading, index) => {
    if (!heading.id) heading.id = 'section-' + (index + 1)
    const link = document.createElement('a')
    link.href = '#' + heading.id
    link.textContent = heading.textContent
    toc.querySelector('nav').append(link)
    return link
  })
  toc.hidden = !links.length
  const markSection = () => {
    const end = window.scrollY + window.innerHeight >= document.documentElement.scrollHeight - 2
    const active = end ? headings.length - 1 : headings.filter(h => h.getBoundingClientRect().top < 135).length - 1
    links.forEach((link, i) => {
      if (i === Math.max(0, active)) link.setAttribute('aria-current', 'location')
      else link.removeAttribute('aria-current')
    })
  }
  window.addEventListener('scroll', markSection, { passive: true })
  markSection()
}
