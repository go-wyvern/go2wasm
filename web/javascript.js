// syscall/js bridge for a single explicitly enabled, standalone instance.
// Handles stay valid until the Worker stops. Interning also preserves the
// identity of objects and functions across nested Go ↔ JavaScript calls.
export function javascriptImports(instance) {
  const values = [undefined, null, globalThis, true, false]
  const handles = new Map(values.map((value, id) => [value, id]))
  const callbacks = new Map()
  let trap
  const decoder = new TextDecoder('utf-8', { ignoreBOM: true })
  const encoder = new TextEncoder()
  const negativeZero = Symbol()
  const limit = 1 << 20

  function save(value) {
    // Map treats +0 and -0 as the same key, but Float must preserve the sign.
    const key = Object.is(value, -0) ? negativeZero : value
    const id = handles.get(key)
    if (id !== undefined) return id
    if (values.length >= limit) throw new RangeError('syscall/js handle limit exceeded')
    handles.set(key, values.length)
    return values.push(value) - 1
  }

  function load(id) {
    if (id >= values.length) throw new RangeError('Invalid syscall/js handle')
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
      const argv = save(args)
      try {
        return load(instance().__go2wasm_js_callback(id, receiver, argv) >>> 0)
      } catch (error) {
        // The guest can no longer resume safely, even if application JS
        // catches this exception before returning to the caller.
        trap = error
        throw error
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
    return Array.from({ length: n }, (_, i) => load(data.getUint32(4 * i, true)))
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
        return save(Reflect.apply(Reflect.get(receiver, load(b)), receiver, argumentsAt(c, d)))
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
      default: throw new RangeError('Unknown syscall/js operation')
    }
  }

  return {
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
