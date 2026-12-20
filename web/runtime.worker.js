// No Go compiler or wasm_exec.js in the execution worker.
let program, parentExports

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

async function start(wasm, host, javascript) {
  const module = await WebAssembly.compile(wasm)
  const imports = {}
  const required = WebAssembly.Module.imports(module)
  if (required.some(i => i.module === 'go2wasm.fs')) {
    throw new Error('A GOROOT mount requires the native Go SDK or CLI')
  }
  const usesJS = required.some(i => i.module === 'go2wasm.js' && i.name === 'call' && i.kind === 'function')
  const usesRandom = required.some(i => i.module === 'go2wasm.random' && i.name === 'fill' && i.kind === 'function')
  if (usesRandom) {
    if (host !== undefined) throw new Error('crypto/rand requires a standalone module')
    if (typeof globalThis.crypto?.getRandomValues !== 'function') throw new Error('crypto/rand requires Web Crypto')
    const fill = globalThis.crypto.getRandomValues.bind(globalThis.crypto)
    imports['go2wasm.random'] = {
      fill(ptr, size) {
        // Web Crypto accepts at most 65,536 bytes per call. Recreate the
        // view for each request because Go allocations can grow memory.
        const bytes = new Uint8Array(program.memory.buffer, ptr >>> 0, size >>> 0)
        for (let i = 0; i < bytes.length; i += 65536) fill(bytes.subarray(i, i + 65536))
      },
    }
  }
  if (usesJS) {
    if (javascript !== true) throw new Error('syscall/js requires javascript: true for trusted programs')
    if (host !== undefined) throw new Error('syscall/js requires a standalone or host module')
    const { javascriptImports } = await import('./javascript.js')
    imports['go2wasm.js'] = javascriptImports(() => program)
  }
  if (host !== undefined) {
    // The ABI-specific attach import is checked by WebAssembly.instantiate.
    const [section] = WebAssembly.Module.customSections(module, 'go2wasm.link')
    const contract = section && JSON.parse(new TextDecoder().decode(section))
    if (contract?.version !== 4 || contract.kind !== 'guest') {
      throw new Error('Expected a go2wasm ABI v4 guest for this host')
    }
    const parent = await WebAssembly.compile(host)
    if (WebAssembly.Module.imports(parent).some(i => i.module === 'go2wasm.js')) {
      if (javascript !== true) throw new Error('syscall/js requires javascript: true for trusted programs')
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

self.onmessage = async ({ data: { id, op, wasm, host, javascript, entry, args } }) => {
  try {
    if (op === 'start') await start(wasm, host, javascript)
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
    const value = fn(...args)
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
