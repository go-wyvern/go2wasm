import assert from 'node:assert/strict'
import { test } from 'node:test'
import { javascriptImports } from './javascript.js'

test('syscall/js refreshes numeric and argument views after memory growth', () => {
  const memory = new WebAssembly.Memory({initial:1})
  const {call} = javascriptImports(() => ({memory}))
  const text = s => {
    const bytes = new TextEncoder().encode(s)
    new Uint8Array(memory.buffer).set(bytes)
    return call(1, 0, bytes.length)
  }
  const abs = call(6, call(6, 2, text('Math')), text('abs'))
  for (const offset of [24, 65536]) {
    new DataView(memory.buffer).setFloat64(offset, -3.25, true)
    const x = call(2, offset)
    for (const tag of [0, 0x6a400000]) {
      new DataView(memory.buffer).setUint32(offset + 8, tag | x, true)
      const result = call(9, abs, offset + 8, 1)
      call(4, result, offset + 16)
      assert.equal(new DataView(memory.buffer).getFloat64(offset + 16, true), 3.25)
    }
    assert.ok(call(9, abs, memory.buffer.byteLength - 1, 1) < 0)
    memory.grow(1)
  }
})
