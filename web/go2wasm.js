// Browser entry point. Each session owns its execution worker. The compiler
// lives in a separate, short-lived worker, loaded only for source requests.
async function bytes(input, signal) {
  signal?.throwIfAborted()
  if (typeof input === 'string' || input instanceof URL) {
    const response = await fetch(input, { signal })
    if (!response.ok) throw new Error(`Cannot load ${response.url} (HTTP ${response.status})`)
    return new Uint8Array(await response.arrayBuffer())
  }
  if (input instanceof Blob) return new Uint8Array(await input.arrayBuffer())
  if (input instanceof ArrayBuffer) return new Uint8Array(input)
  if (input instanceof Uint8Array) return input
  throw new TypeError('Expected Wasm bytes, a Blob or a URL')
}

function channel(url, name, signal, onOutput) {
  signal?.throwIfAborted()
  const worker = new Worker(url, { name })
  let serial = 0
  let closed
  const pending = new Map()
  const abort = () => stop(signal.reason)
  signal?.addEventListener('abort', abort, { once: true })

  function stop(error = new DOMException('Stopped', 'AbortError')) {
    if (closed) return
    closed = error || new DOMException('Stopped', 'AbortError')
    signal?.removeEventListener('abort', abort)
    worker.terminate()
    for (const request of pending.values()) request.reject(closed)
    pending.clear()
  }

  worker.onerror = event => {
    event.preventDefault()
    stop(new Error(event.message || `Failed to start ${name}`))
  }
  worker.onmessageerror = () => stop(new Error(`Invalid response from ${name}`))
  worker.onmessage = ({ data: { id, value, error, output, exitCode } }) => {
    const request = pending.get(id)
    if (!request) return
    pending.delete(id)
    if (exitCode !== undefined) {
      const exit = Object.assign(new Error(`exit status ${exitCode}`), { exitCode })
      stop(exit)
      try {
        if (output) onOutput?.(output)
        if (exitCode === 0) request.resolve(undefined)
        else request.reject(exit)
      } catch (err) {
        request.reject(err)
      }
      return
    }
    // A trap can leave the shared runtime midway through a call.
    if (error !== undefined) {
      const failure = new Error(error)
      request.reject(failure)
      stop(failure)
    } else {
      try {
        if (output) onOutput?.(output)
        request.resolve(value)
      } catch (err) {
        request.reject(err)
      }
    }
  }

  function send(message) {
    if (closed) return Promise.reject(closed)
    return new Promise((resolve, reject) => {
      const id = ++serial
      worker.postMessage({ id, ...message })
      pending.set(id, { resolve, reject })
    })
  }
  return { send, stop }
}

// Compile a package without executing it. No input buffer is detached.
export async function compile({ files, packages, mode, hostPath, host, wallClock = false, signal }) {
  if (host !== undefined) host = await bytes(host, signal)
  const compiler = channel(new URL('./compiler.worker.js', import.meta.url), 'go2wasm-compiler', signal)
  try {
    return await compiler.send({ files, packages, mode, hostPath, host, wallClock })
  } finally {
    compiler.stop()
  }
}

// A supplied module is authoritative. A failed fetch, validation or link
// must never silently switch to compiling a different program. Set
// javascript: true only for trusted programs. syscall/js grants access to
// the execution Worker's global scope, including browser networking APIs.
export async function run({ wasm, files, packages, host, javascript = false, wallClock = false, playground = false, entry = 'main', args = [], signal, onProgress, onOutput }) {
  signal?.throwIfAborted()
  if (host !== undefined) host = await bytes(host, signal)
  if (wasm === undefined) {
    onProgress?.('compile')
    wasm = await compile({ files, packages, host, wallClock, signal, mode: playground ? 'playground' : undefined })
  } else {
    onProgress?.('load')
    wasm = await bytes(wasm, signal)
  }

  onProgress?.('run')
  const runtime = channel(new URL('./runtime.worker.js', import.meta.url), 'go2wasm-runtime', signal, onOutput)
  try {
    // Send a copy so the caller can reuse, download or cache the same bytes.
    const result = await runtime.send({ op: 'start', wasm, host, playground, javascript: javascript === true, entry, args })
    return {
      wasm, result,
      call: (entry, ...args) => runtime.send({ op: 'call', entry, args }),
      dispatch(id, value = 0) {
        if (!Number.isInteger(id) || id < 0 || id > 0xffffffff || !Number.isFinite(value)) {
          return Promise.reject(new TypeError('Expected a uint32 event ID and a finite payload'))
        }
        return runtime.send({ op: 'dispatch', args: [id, value] })
      },
      stop: () => runtime.stop()
    }
  } catch (error) {
    runtime.stop()
    throw error
  }
}
