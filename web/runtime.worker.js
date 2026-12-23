// No Go compiler or wasm_exec.js in the execution worker.
let program, parentExports, stringTypes

// A generated program owns its output buffer. Reset its length after
// each call, and recreate the views in case linear memory has grown.
function drain(exports) {
  if (typeof exports?.__go2wasm_output !== 'function') return ''
  const address = exports.__go2wasm_output() >>> 0
  const buffer = exports.memory.buffer
  const header = new DataView(buffer, address, 12)
  const length = header.getUint32(4, true)
  if (length > header.getUint32(8, true)) throw new Error('Invalid output length')
  if (!length) return ''
  const bytes = new Uint8Array(buffer, header.getUint32(0, true), length)
  header.setUint32(4, 0, true)
  return new TextDecoder().decode(bytes)
}

async function start(wasm, host, javascript, playground) {
  const module = await WebAssembly.compile(wasm)
  if (playground) {
    const [section] = WebAssembly.Module.customSections(module, 'go2wasm.playground')
    stringTypes = section ? JSON.parse(new TextDecoder().decode(section)) : {}
  }
  const imports = {}
  const required = WebAssembly.Module.imports(module)
  if (required.some(i => i.module === 'go2wasm.fs')) {
    throw new Error('A GOROOT mount requires the native Go SDK or CLI')
  }
  const usesJS = required.some(i => i.module === 'go2wasm.js' && i.name === 'call' && i.kind === 'function')
  const usesRandom = required.some(i => i.module === 'go2wasm.random' && i.name === 'fill' && i.kind === 'function')
  const usesClock = required.some(i => i.module === 'go2wasm.clock' && i.name === 'now' && i.kind === 'function')
  if (usesRandom || usesJS || usesClock) {
    if (host !== undefined) throw new Error('Only standalone and host modules can import services')
    if (usesJS && javascript !== true) throw new Error('syscall/js requires javascript: true for trusted programs')
    const { javascriptImports, randomImports, clockImports } = await import('./javascript.js')
    if (usesRandom) imports['go2wasm.random'] = randomImports(() => program)
    if (usesClock) imports['go2wasm.clock'] = clockImports()
    if (usesJS) imports['go2wasm.js'] = javascriptImports(() => program)
  }
  if (host !== undefined) {
    // The ABI-specific attach import is checked by WebAssembly.instantiate.
    const [section] = WebAssembly.Module.customSections(module, 'go2wasm.link')
    const contract = section && JSON.parse(new TextDecoder().decode(section))
    if (contract?.version !== 4 || contract.kind !== 'guest') {
      throw new Error('Expected a go2wasm ABI v4 guest for this host')
    }
    const parent = await WebAssembly.compile(host)
    const services = WebAssembly.Module.imports(parent)
    if (services.some(i => i.module === 'go2wasm.js' || i.module === 'go2wasm.random' || i.module === 'go2wasm.clock')) {
      const { instantiateHost } = await import('./javascript.js')
      parentExports = (await instantiateHost(parent, { javascript })).exports
    } else {
      parentExports = (await WebAssembly.instantiate(parent)).exports
    }
    imports.host = parentExports
  }
  program = (await WebAssembly.instantiate(module, imports)).exports
  // Initializers may already need access to instance memory for services.
  if (usesJS || usesRandom) program.__go2wasm_start()
}

// Only the Playground opts into Go strings. Plain Wasm has no way to
// distinguish a string header address from a numeric i32.
function callEditor(fn, entry, args) {
  const { params = [], results = [] } = Object.hasOwn(stringTypes, entry) ? stringTypes[entry] : {}
  const encoder = new TextEncoder()
  const values = args.map((raw, index) => {
    if (params.includes(index)) return encoder.encode(raw)
    if (/^-?\d+n$/.test(raw)) return BigInt(raw.slice(0, -1))
    if (raw !== '' && Number.isFinite(Number(raw))) return Number(raw)
    throw new Error(`${entry} expects a number for argument ${index + 1}`)
  })

  // One allocation keeps earlier arguments alive while filling the other
  // headers. Each wasm32 Go string points to a pair of byte address and length.
  if (params.length) {
    const size = params.reduce((n, i) => n + 8 + values[i].length, 0)
    let header = program.__go2wasm_alloc(size) >>> 0
    let data = header + 8 * params.length
    const view = new DataView(program.memory.buffer)
    for (const index of params) {
      const bytes = values[index]
      view.setUint32(header, data, true)
      view.setUint32(header + 4, bytes.length, true)
      new Uint8Array(view.buffer, data, bytes.length).set(bytes)
      values[index] = header
      header += 8
      data += bytes.length
    }
  }

  const value = fn(...values)
  if (!results.length) return value
  // The call can grow memory, invalidating all earlier views.
  const view = new DataView(program.memory.buffer)
  const decode = (ptr, index) => {
    if (!results.includes(index)) return ptr
    if (!ptr) return ''
    const data = view.getUint32(ptr >>> 0, true)
    const size = view.getUint32((ptr >>> 0) + 4, true)
    return new TextDecoder('utf-8', { ignoreBOM: true }).decode(new Uint8Array(view.buffer, data, size))
  }
  return Array.isArray(value) ? value.map(decode) : decode(value, 0)
}

self.onmessage = async ({ data: { id, op, wasm, host, playground, javascript, entry, args } }) => {
  try {
    if (op === 'start') await start(wasm, host, javascript, playground)
    if (op === 'dispatch') {
      entry = '__go2wasm_dispatch'
    } else if (typeof entry !== 'string' || entry.startsWith('__go2wasm_')) {
      throw new Error('Expected an application export')
    }
    const fn = program[entry]
    if (typeof fn !== 'function') throw new Error(`Missing Wasm export ${entry}`)
    if (!Array.isArray(args) || args.length !== fn.length) {
      throw new Error(`${entry} expects ${fn.length} arguments`)
    }
    // Timers advance virtual time inside a call. Reconcile with wall time
    // between calls without rewinding a host/guest clock.
    const buffer = (parentExports ?? program).memory?.buffer
    if (buffer?.byteLength >= 240) {
      const clock = new DataView(buffer, 228, 12)
      if (clock.getUint32(0, true) === 0x54494d45) {
        const now = BigInt(Date.now()) * 1000000n
        if (clock.getBigUint64(4, true) < now) clock.setBigUint64(4, now, true)
      }
    }
    const value = stringTypes && op !== 'dispatch' ? callEditor(fn, entry, args) : fn(...args)
    self.postMessage({ id, value, output: drain(parentExports) + drain(program) })
  } catch (error) {
    // os.Exit traps to skip defers. Its record lives in shared memory.
    const buffer = (parentExports ?? program)?.memory?.buffer
    if (error instanceof WebAssembly.RuntimeError && buffer?.byteLength >= 256) {
      const record = new DataView(buffer, 248, 8)
      if (record.getUint32(0, true) === 0x45584954) {
        try {
          const exitCode = record.getInt32(4, true)
          self.postMessage({ id, exitCode, output: drain(parentExports) + drain(program) })
          return
        } catch (err) {
          error = err
        }
      }
    }
    self.postMessage({ id, error: error.message || String(error) })
  }
}
