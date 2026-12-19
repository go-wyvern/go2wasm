// No Go compiler, wasm_exec.js or application APIs in the execution worker.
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

async function start(wasm, host) {
  const module = await WebAssembly.compile(wasm)
  const imports = {}
  if (host !== undefined) {
    // The ABI-specific attach import is checked by WebAssembly.instantiate.
    const [section] = WebAssembly.Module.customSections(module, 'go2wasm.link')
    const contract = section && JSON.parse(new TextDecoder().decode(section))
    if (contract?.version !== 4 || contract.kind !== 'guest') {
      throw new Error('Expected a go2wasm ABI v4 guest for this host')
    }
    const { instance } = await WebAssembly.instantiate(host)
    parentExports = instance.exports
    imports.host = parentExports
  }
  program = (await WebAssembly.instantiate(module, imports)).exports
}

self.onmessage = async ({ data: { id, op, wasm, host, entry, args } }) => {
  try {
    if (op === 'start') await start(wasm, host)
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
    const value = fn(...args)
    self.postMessage({ id, value, output: drain(parentExports) + drain(program) })
  } catch (error) {
    self.postMessage({ id, error: error.message || String(error) })
  }
}
