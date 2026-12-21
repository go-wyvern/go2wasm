// Compile exactly one request. The page terminates this worker before
// starting the program, so the compiler heap cannot affect its lifetime.
self.onmessage = async ({ data: { id, ...request } }) => {
  try {
    const response = await fetch('./compiler.wasm.gz')
    if (!response.ok) throw new Error(`Cannot load compiler (HTTP ${response.status})`)
    const data = new Uint8Array(await response.arrayBuffer())
    // Some servers already decoded the file using Content-Encoding: gzip.
    const binary = data[0] === 0x1f && data[1] === 0x8b
      ? await new Response(new Blob([data]).stream().pipeThrough(new DecompressionStream('gzip'))).arrayBuffer()
      : data
    const module = await WebAssembly.compile(binary)
    self.go2wasmRequest = request
    if (WebAssembly.Module.imports(module).some(i => i.module === 'gojs')) {
      importScripts('./wasm_exec.js')
      const go = new Go()
      await go.run(await WebAssembly.instantiate(module, go.importObject))
    } else {
      const { javascriptImports, randomImports, clockImports } = await import('./javascript.js')
      const current = () => instance.exports
      const instance = await WebAssembly.instantiate(module, {
        'go2wasm.js': javascriptImports(current),
        'go2wasm.random': randomImports(current),
        'go2wasm.clock': clockImports()
      })
      instance.exports.__go2wasm_start?.()
      instance.exports.main()
    }
    const { wasm, error } = self.go2wasmResult || {}
    if (!wasm) throw new Error(error || 'The compiler exited without a result')
    self.postMessage({ id, value: wasm }, [wasm.buffer])
  } catch (error) {
    self.postMessage({ id, error: error.message || String(error) })
  }
}
