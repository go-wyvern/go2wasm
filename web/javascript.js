// Instantiate one linked host in the current realm (Window or Worker).
// Explicitly enabling syscall/js gives the host access to this realm's global
// object. Initialize packages once, after its memory is available to imports.
// The caller controls the main entry point and when to attach guests.
// Set realtime to advance time.Now within synchronous calls. Timers still
// advance cooperatively and never block the browser's main thread.
export async function instantiateHost(input, { javascript = false, realtime = false } = {}) {
  // A module compiled by a parent window has a different prototype.
  const module = Object.prototype.toString.call(input) === '[object WebAssembly.Module]'
    ? input : await WebAssembly.compile(input)
  const [section] = WebAssembly.Module.customSections(module, 'go2wasm.link')
  const contract = section && JSON.parse(new TextDecoder().decode(section))
  if (contract?.kind !== 'host' || contract.version !== 4) throw new Error('Expected a go2wasm ABI v4 host')
  const imports = {}
  const required = WebAssembly.Module.imports(module)
  const requiresJS = required.some(i => i.module === 'go2wasm.js')
  const requiresRandom = required.some(i => i.module === 'go2wasm.random')
  if (realtime && !requiresJS) throw new Error('realtime requires a host using syscall/js')
  let instance
  if (requiresJS) {
    if (javascript !== true) throw new Error('syscall/js requires javascript: true for trusted programs')
    imports['go2wasm.js'] = javascriptImports(() => instance.exports, { realtime })
  }
  if (requiresRandom) imports['go2wasm.random'] = randomImports(() => instance.exports)
  instance = await WebAssembly.instantiate(module, imports)
  if (realtime) {
    // Set the mode before initializers (including time.Now in globals).
    new DataView(instance.exports.memory.buffer).setUint32(228, 0x54494d52, true)
  }
  if (requiresJS || requiresRandom) instance.exports.__go2wasm_start()
  return instance
}

// Read shared heap counters from the current memory buffer (growth detaches
// the old one). Reading once enables pause timing for this memory only.
// Keep uint64 counters exact until the caller subtracts two samples.
const heapClocks = new WeakMap()
export function readHeapStats(memory) {
  let clock = heapClocks.get(memory)
  if (!clock) {
    clock = { now: performance.now.bind(performance), start: 0, ms: 0, timed: 0 }
    heapClocks.set(memory, clock)
  }
  const data = new DataView(memory.buffer)
  // Offsets from internal/runtime/layout.go. Do not expose them as an ABI.
  return {
    totalAlloc: data.getBigUint64(148, true), mallocs: data.getBigUint64(156, true),
    collections: data.getUint32(72, true), timed: clock.timed, pauseMs: clock.ms,
  }
}

// A request for random bytes never enables access to the JS handle table.
export function randomImports(instance) {
  if (typeof globalThis.crypto?.getRandomValues !== 'function') throw new Error('crypto/rand requires Web Crypto')
  const fill = globalThis.crypto.getRandomValues.bind(globalThis.crypto)
  return {
    fill(ptr, size) {
      // Each request can follow a memory growth. Web Crypto accepts at most
      // 65,536 bytes per call.
      const bytes = new Uint8Array(instance().memory.buffer, ptr >>> 0, size >>> 0)
      for (let i = 0; i < bytes.length; i += 65536) fill(bytes.subarray(i, i + 65536))
    },
  }
}

// syscall/js bridge for one standalone or host instance.
// Intern references until the shared Go collector reports them unreachable.
// Old modules without the sweep import retain the original lifetime policy.
export function javascriptImports(instance, { realtime = false } = {}) {
  const ticks = realtime && performance.now.bind(performance)
  let origin = realtime && (BigInt(Date.now()) * 1000000n - BigInt(Math.trunc(ticks() * 1e6)))
  const values = [undefined, null, globalThis, true, false]
  const handles = new Map(values.map((value, id) => [value, id]))
  const free = []
  const callbacks = new Map()
  let trap, callbackArgs
  const decoder = new TextDecoder('utf-8', { ignoreBOM: true })
  const encoder = new TextEncoder()
  const negativeZero = Symbol()
  const limit = 1 << 20

  // Map treats +0 and -0 as the same key, but Float must preserve the sign.
  const keyFor = value => Object.is(value, -0) ? negativeZero : value
  function save(value) {
    const key = keyFor(value)
    const id = handles.get(key)
    if (id !== undefined) return id
    const slot = free.length ? free.pop() : values.length
    if (slot >= limit) throw new RangeError('syscall/js handle limit exceeded')
    values[slot] = value
    handles.set(key, slot)
    return slot
  }

  function load(id) {
    if (id === limit && callbackArgs) return callbackArgs
    if (id >= values.length || (id !== 0 && values[id] === undefined)) throw new RangeError('Invalid syscall/js handle')
    return values[id]
  }

  function typeOf(value) {
    switch (typeof value) {
      case 'undefined': return 0
      case 'boolean': return 2
      case 'number': return 3
      case 'string': return 4
      case 'symbol': return 5
      case 'object': return value === null ? 1 : 6
      case 'function': return 7
      default: throw new TypeError('Unsupported JavaScript type')
    }
  }

  function callback(id) {
    function invoke(...args) {
      if (callbacks.get(id) !== invoke) throw new Error('Call to released Go function')
      if (trap) throw trap
      const receiver = save(this)
      // syscall/js.dispatch copies its private argument vector to []Value.
      // Borrow a slot for the vector, keeping only the individual values
      // interned. This also works for nested synchronous callbacks.
      const previous = callbackArgs
      callbackArgs = args
      try {
        return load(instance().__go2wasm_js_callback(id, receiver, limit) >>> 0)
      } catch (error) {
        // The module can no longer resume safely, even if application JS
        // catches this exception before returning to the caller.
        trap = error
        throw error
      } finally {
        callbackArgs = previous
      }
    }
    callbacks.set(id, invoke)
    return invoke
  }

  // Growing memory detaches the old buffer. Recreate views on every call
  // and avoid retaining them across application callbacks.
  const memory = () => instance().memory.buffer
  function argumentsAt(ptr, n) {
    if (n > limit) throw new RangeError('Too many syscall/js arguments')
    const data = new DataView(memory(), ptr, 4 * n)
    // New argument vectors contain traced Go pointers. Untagged vectors
    // from previously compiled modules use the same low 20 bits.
    return Array.from({ length: n }, (_, i) => load(data.getUint32(4 * i, true) & ~0x6a400000))
  }

  function copy(toGo, ptr, n, value) {
    if (!(value instanceof Uint8Array || value instanceof Uint8ClampedArray)) {
      throw new TypeError('Expected Uint8Array or Uint8ClampedArray')
    }
    const count = Math.min(n, value.length)
    const bytes = new Uint8Array(memory(), ptr, count)
    if (toGo) bytes.set(value.subarray(0, count))
    else value.set(bytes)
    return count
  }

  // Keep operation numbers in sync with the guest syscall/js package.
  function dispatch(op, a, b, c, d) {
    switch (op) {
      case 1: return save(decoder.decode(new Uint8Array(memory(), a, b)))
      case 2: return save(new DataView(memory()).getFloat64(a, true))
      case 3: return typeOf(load(a))
      case 4:
        new DataView(memory()).setFloat64(b, load(a), true)
        return 0
      case 5: {
        const bytes = encoder.encode(load(a))
        if (bytes.length <= c) new Uint8Array(memory(), b, bytes.length).set(bytes)
        return bytes.length
      }
      case 6: return save(Reflect.get(load(a), load(b)))
      case 7:
        Reflect.set(load(a), load(b), load(c))
        return 0
      case 8:
        Reflect.deleteProperty(load(a), load(b))
        return 0
      case 9: return save(Reflect.apply(load(a), undefined, argumentsAt(b, c)))
      case 10: return save(Reflect.construct(load(a), argumentsAt(b, c)))
      case 11: {
        const receiver = load(a)
        // A getter can re-enter Go and run GC. Resolve the vector first.
        const args = argumentsAt(c, d)
        return save(Reflect.apply(Reflect.get(receiver, load(b)), receiver, args))
      }
      case 12: return save(callback(a))
      case 13:
        callbacks.delete(a)
        return 0
      case 14: return Number(load(a) === load(b))
      case 15: return Number(load(a) instanceof load(b))
      case 16: return Number(Boolean(load(a)))
      case 17: return save(String(load(a)))
      case 18: return copy(true, a, b, load(c))
      case 19: return copy(false, b, c, load(a))
      case 20: {
        if (!ticks) return 0
        // Pair a wall-clock origin with elapsed monotonic time. Rebase
        // after a virtual timer jump so time keeps moving without waiting
        // for the wall clock to catch up. Memory may grow between samples.
        const ns = BigInt(Math.trunc(ticks() * 1e6))
        const clock = new DataView(memory(), 232, 8)
        const previous = clock.getBigInt64(0, true)
        if (previous > origin + ns) origin = previous - ns
        else clock.setBigInt64(0, origin + ns, true)
        return 0
      }
      default: throw new RangeError('Unknown syscall/js operation')
    }
  }

  return {
    // Bracket the full collection, including mark, JS handles and sweep.
    // Never call back into the application while the heap is inconsistent.
    traceGC(phase) {
      const clock = heapClocks.get(instance().memory)
      if (!clock) return
      if (phase === 0) clock.start = clock.now()
      else {
        clock.ms += clock.now() - clock.start
        clock.timed++
      }
    },
    // The collector calls once after marking, including for explicit GC.
    // Never invoke application code during sweep. Reserved slots 0–4 and
    // the separate callback registry have independent lifetimes.
    sweep(ptr) {
      const marks = new Uint8Array(memory(), ptr >>> 0, limit / 8)
      for (let id = 5; id < values.length; id++) {
        const value = values[id]
        if (value === undefined || (marks[id >> 3] & (1 << (id & 7)))) continue
        handles.delete(keyFor(value))
        values[id] = undefined
        free.push(id)
      }
    },
    call(op, a, b, c, d) {
      let result
      try {
        result = dispatch(op, a >>> 0, b >>> 0, c >>> 0, d >>> 0)
      } catch (error) {
        if (!trap) result = 0x80000000 | save(error)
      }
      if (trap) throw trap
      return result
    }
  }
}
