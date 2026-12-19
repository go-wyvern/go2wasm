// No Go compiler, wasm_exec.js or application APIs in the execution worker.
let program

async function start(wasm, host) {
  const module = await WebAssembly.compile(wasm)
  const imports = {}
  if (host !== undefined) {
    // The ABI-specific attach import is checked by WebAssembly.instantiate.
    const [section] = WebAssembly.Module.customSections(module, 'go2wasm.link')
    const contract = section && JSON.parse(new TextDecoder().decode(section))
    if (contract?.version !== 3 || contract.kind !== 'guest') {
      throw new Error('Expected a go2wasm ABI v3 guest for this host')
    }
    const { instance } = await WebAssembly.instantiate(host)
    imports.host = instance.exports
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
    self.postMessage({ id, value: fn(...args) })
  } catch (error) {
    self.postMessage({ id, error: error.message || String(error) })
  }
}
