import { run } from './go2wasm.js'

const $ = id => document.getElementById(id)
const params = new URLSearchParams(location.search)
const zh = params.get('lang') === 'zh'
if (params.get('embed') === '1' && window.frameElement?.id === 'go-editor') {
  document.documentElement.classList.add('embedded')
  const editor = window.frameElement
  new ResizeObserver(() => {
    editor.style.height = Math.ceil(document.body.getBoundingClientRect().height) + 'px'
  }).observe(document.body)
}
const text = (en, cn) => zh ? cn : en
if (zh) {
  document.documentElement.lang = 'zh-CN'
  document.title = 'Go 在线编辑器 · go2wasm'
  document.querySelectorAll('[data-zh]').forEach(el => { el.textContent = el.dataset.zh })
  $('language').textContent = 'English'
  $('language').href = '?lang=en'
  $('language').lang = 'en'
  $('docs').href = 'https://go-wyvern.github.io/go2wasm/zh-CN/document.html'
  document.querySelector('.brand').href = 'https://go-wyvern.github.io/go2wasm/zh-CN/'
}

const samples = {
  main: ['main', '', `package main

import (
    "fmt"
    "strings"
)

func Greet(s string) string {
    s = strings.ToUpper(s)
    return "Hello, " + s + "!"
}

func main() {
    fmt.Println(Greet("Go"))
}
`],
  squares: ['SumSquares', 10, `package calc

// ${text('Add the squares of 1 through n.', '计算 1 到 n 的平方和。')}
func SumSquares(n int32) int32 {
    var total int32
    for i := int32(1); i <= n; i++ {
        total += i * i
    }
    return total
}
`],
  fib: ['Fib', 10, `package calc

func Fib(n int32) int32 {
    if n < 2 {
        return n
    }
    return Fib(n-1) + Fib(n-2)
}
`],
  counter: ['Count', 5, `package calc

func Count(start int32) int32 {
    n := start
    next := func() int32 {
        n++
        return n
    }
    next()
    return next()
}
`]
}

samples.greet = ['Greet', 'wasm2go', samples.main[2]]

// These examples use the same Go files as the CLI and native tests.
const sourceExamples = new Map([
  ['walk', ['Walk', 2]],
  ['unwind', ['Timeout', 0]],
  ['stdlib', ['Score', 7]],
  ['channels', ['Pipeline', 4]],
])

const source = $('source')
const empty = '—'
let files, current, binary, controller
const formatSize = size => `${size.toLocaleString()} B`
const duration = ms => `${ms.toFixed(1)} ms`

function status(label, state = 'idle') {
  $('status').textContent = label
  $('status').dataset.state = state
}

function resetOutput() {
  status(text('Ready', '就绪'))
  $('console').hidden = true
  $('console').textContent = ''
  $('result').className = ''
  $('result').textContent = empty
  $('compile-time').textContent = empty
  $('run-time').textContent = empty
  $('size').textContent = binary ? formatSize(binary.length) : empty
  $('run').querySelector('span').textContent = binary ? text('Run','运行') : text('Compile & run','编译并运行')
  $('download').disabled = !binary
}

function failure(error) {
  status(text('Failed', '出错'), 'error')
  $('result').className = 'error'
  $('result').textContent = error.message || String(error)
}

function syncScroll() {
  $('mirror').scrollTop = $('lines').scrollTop = source.scrollTop
  $('mirror').scrollLeft = source.scrollLeft
}

function position() {
  const lines = source.value.slice(0, source.selectionStart).split('\n')
  const row = lines.length, col = lines.at(-1).length + 1
  $('position').textContent = text(`Ln ${row}, Col ${col}`, `第 ${row} 行，第 ${col} 列`)
}

// Keep the textarea as the editable control. The mirror contains only text
// nodes and fixed token classes, including when the file came from disk.
function highlight() {
  const code = source.value
  const tokens = /(?<comment>\/\/[^\n]*|\/\*[\s\S]*?\*\/)|(?<str>"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|\x60[^\x60]*\x60)|(?<kw>\b(?:func|package|if|else|for|range|map|import|type|interface|struct|var|const|return|defer|go|chan|select|switch|case|break|continue|default)\b)|(?<typ>\b(?:u?int(?:8|16|32|64)?|float32|float64|complex64|complex128|string|rune|comparable|any|byte|bool|nil|true|false)\b)|(?<num>\b\d+(?:\.\d+)?\b)|(?<fn>\b\w+(?=\())/g
  const fragment = document.createDocumentFragment()
  let offset = 0
  for (const token of code.matchAll(tokens)) {
    fragment.append(code.slice(offset, token.index))
    const span = document.createElement('span')
    span.className = Object.keys(token.groups).find(k => token.groups[k] !== undefined)
    span.textContent = token[0]
    fragment.append(span)
    offset = token.index + token[0].length
  }
  fragment.append(code.slice(offset), '\n')
  $('mirror').replaceChildren(fragment)
  $('lines').textContent = code.split('\n').map((_, i) => i + 1).join('\n')
  syncScroll()
  position()
}

function selectFile(name) {
  current = name
  for (const button of $('names').children) {
    button.setAttribute('aria-pressed', button.textContent === name)
  }
  if (files) {
    source.value = files[name]
    source.setSelectionRange(0, 0)
    source.scrollTop = source.scrollLeft = 0
    highlight()
  }
}

function openProject(input, name, wasm) {
  files = input
  binary = wasm
  $('editor').hidden = !files
  $('binary').hidden = !!files
  $('binary-name').textContent = name
  $('type').textContent = files ? 'Go' : 'WebAssembly'
  $('position').textContent = wasm ? formatSize(wasm.length) : ''
  $('names').replaceChildren()
  for (const path of files ? Object.keys(files) : [name]) {
    const button = document.createElement('button')
    button.textContent = path
    button.onclick = () => selectFile(path)
    $('names').append(button)
  }
  selectFile(name)
  resetOutput()
}

async function example(key) {
  const preset = sourceExamples.get(key)
  if (key === 'wasm' || preset) {
    busy(true)
    try {
      const file = preset ? `${key}.go.txt` : 'calc.wasm'
      const response = await fetch('./' + file)
      if (!response.ok) throw new Error(`${file} (HTTP ${response.status})`)
      if (preset) {
        const [entry, arg] = preset
        const code = await response.text()
        const name = `${key}.go`
        $('entry').value = entry
        $('args').value = arg
        openProject({ [name]: code }, name)
        return
      }
      const data = new Uint8Array(await response.arrayBuffer())
      $('entry').value = 'SumSquares'
      $('args').value = '10'
      openProject(null, 'calc.wasm', data)
    } catch (error) {
      failure(error)
    } finally {
      $('examples').value = ''
      busy(false)
    }
    return
  }
  const [name, n, code] = samples[key]
  $('entry').value = name
  $('args').value = n
  $('examples').value = ''
  openProject({ 'main.go': code }, 'main.go')
}

source.addEventListener('scroll', syncScroll)
document.addEventListener('selectionchange', () => { if (document.activeElement === source) position() })
source.oninput = () => {
  files[current] = source.value
  binary = undefined
  highlight()
  resetOutput()
}
$('examples').onchange = event => example(event.target.value)
$('entry').oninput = $('args').oninput = resetOutput
$('open').onclick = () => $('files').click()
$('files').onchange = async () => {
  const selected = Array.from($('files').files)
  $('files').value = ''
  if (!selected.length) return
  busy(true)
  try {
    const modules = selected.filter(file => file.name.endsWith('.wasm'))
    if (modules.length > 1) throw new Error(text('Choose one Wasm module.', '请选择一个 Wasm 模块。'))
    if (modules.length) {
      const [file] = modules
      openProject(null, file.name, new Uint8Array(await file.arrayBuffer()))
    } else {
      const input = Object.create(null)
      for (const file of selected) {
        if (!file.name.endsWith('.go') || file.name in input) {
          throw new Error(text('Choose distinct .go files.', '请选择不同文件名的 .go 文件。'))
        }
        input[file.name] = await file.text()
      }
      if (Object.values(input).some(code => /\bfunc\s+main\s*\(\s*\)/.test(code))) {
        $('entry').value = 'main'
        $('args').value = ''
      }
      openProject(input, selected[0].name)
    }
  } catch (error) {
    failure(error)
  } finally {
    busy(false)
  }
}

$('download').onclick = () => {
  const link = document.createElement('a')
  link.href = URL.createObjectURL(new Blob([binary], { type: 'application/wasm' }))
  link.download = files ? 'main.wasm' : current
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}

function busy(active) {
  for (const id of ['run', 'entry', 'args', 'open', 'examples']) $(id).disabled = active
  source.readOnly = active
  $('stop').disabled = !controller
  $('download').disabled = active || !binary
}

function parseArgs(raw) {
  if (!raw.trim()) return []
  // Keep numbers as text until the worker knows the Go parameter types.
  const args = []
  const field = /\s*("(?:\\.|[^"\\])*"|[^,"]+)\s*(,|$)/y
  while (true) {
    const match = field.exec(raw)
    if (!match || !match[1].trim()) throw new Error(text('Check commas and double quotes.', '请检查参数间的逗号和双引号。'))
    const value = match[1].trim()
    try {
      args.push(value.startsWith('"') ? JSON.parse(value) : value)
    } catch {
      throw new Error(text('Use JSON escapes inside double quotes.', '双引号内请使用 JSON 转义。'))
    }
    if (!match[2]) return args
  }
}

$('stop').onclick = () => controller?.abort()
$('execute').onsubmit = async event => {
  event.preventDefault()
  if ($('run').disabled) return
  controller = new AbortController()
  resetOutput()
  busy(true)
  let session, start, running
  try {
    session = await run({
      wasm: binary, files, playground: true, entry: $('entry').value.trim(), args: parseArgs($('args').value),
      signal: controller.signal,
      onOutput(chunk) {
        $('console').hidden = false
        $('console').textContent += chunk
      },
      onProgress(phase) {
        if (phase === 'run') {
          running = performance.now()
          $('compile-time').textContent = binary ? text('Skipped', '已跳过') : duration(running - start)
          status(text('Running', '运行中'), 'busy')
        } else {
          start = performance.now()
          status(binary ? text('Loading', '加载中') : text('Compiling', '编译中'), 'busy')
        }
      }
    })
    binary = session.wasm
    $('run').querySelector('span').textContent = text('Run', '运行')
    $('run-time').textContent = duration(performance.now() - running)
    $('size').textContent = formatSize(binary.length)
    const display = value => value === '' ? '""' : String(value)
    $('result').textContent = session.result === undefined ? text('Done', '完成')
      : Array.isArray(session.result) ? session.result.map(display).join(', ') : display(session.result)
    status(text('Finished', '已完成'), 'done')
  } catch (error) {
    if (controller.signal.aborted) status(text('Stopped', '已停止'))
    else failure(error)
  } finally {
    session?.stop()
    controller = null
    busy(false)
  }
}

source.addEventListener('keydown', event => {
  if ((event.ctrlKey || event.metaKey) && event.key === 'Enter') {
    event.preventDefault()
    if (!$('run').disabled) $('execute').requestSubmit()
  }
})
const initial = params.get('example')
example('squares')
if (initial === 'wasm' || sourceExamples.has(initial) || Object.hasOwn(samples, initial)) {
  $('language').href += '&example=' + initial
  example(initial)
}
