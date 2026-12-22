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

for (const word of [4, 8]) {
  test(`synchronous scalar calls with ${word * 8}-bit Go integers`, () => {
    const memory = new WebAssembly.Memory({ initial: 1 })
    const { call } = javascriptImports(() => ({ memory }))
    const data = new DataView(memory.buffer)
    const put = (p, v) => data.setUint32(p, v, true)
    const text = s => {
      const bytes = new TextEncoder().encode(s)
      new Uint8Array(memory.buffer).set(bytes, 1024)
      return call(1, 1024, bytes.length)
    }
    const prop = (obj, key) => call(6, obj, text(key))
    const obj = call(24, prop(2, 'Object'))
    const fn = prop(prop(2, 'Math'), 'max')
    const slow = 1 << 21
    assert.equal(call(21, 64, 8, word, 9), 0)
    for (let i = 0; i < 9; ++i) put(68 + i * 8, 100 + i)
    assert.equal(call(21, 64, 8, word, 9), 1)
    assert.equal(call(21, 64, 8, word, 9), 0)
    put(256, 512)
    put(260, 105)
    if (word === 8) data.setBigInt64(512, -4000000000n, true)
    else data.setInt32(512, -25, true)
    put(264, 528)
    put(268, 101)
    data.setFloat32(528, -1.25, true)
    const max = call(22, fn, 256, 2)
    call(4, max, 640)
    assert.equal(data.getFloat64(640, true), -1.25)
    put(260, 108)
    put(512, 560)
    put(560, 1200)
    put(560 + word, 3)
    new Uint8Array(memory.buffer).set(new TextEncoder().encode('水'), 1200)
    text('x')
    assert.equal(call(23, obj, 1024, 1, 256), 0)
    const got = call(25, obj, 1024, 1)
    assert.equal(got, text('水'))
    put(260, 100)
    put(512, 600)
    put(600, 0x6a400000 | 3)
    text('x')
    assert.equal(call(23, obj, 1024, 1, 256), 0)
    put(260, 999) // a named type cannot borrow the underlying type's conversion
    assert.equal(call(23, obj, 1024, 1, 256), slow)
    assert.equal(call(25, obj, 1024, 1), 3)
    assert.equal(call(22, fn, 256, 1), slow)
    assert.equal(call(25, 1, 1024, 1), slow)
    assert.equal(call(24, 4), slow)
  })
}
