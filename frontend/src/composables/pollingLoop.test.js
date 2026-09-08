import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createPollingLoop } from './pollingLoop.js'

test('refreshes share one operation and stop prevents rescheduling', async () => {
  let resolve
  let calls = 0
  const scheduled = new Map()
  const timers = {
    setTimeout(fn) { const id = Symbol(); scheduled.set(id, fn); return id },
    clearTimeout(id) { scheduled.delete(id) },
  }
  const loop = createPollingLoop(() => {
    calls++
    return new Promise(r => { resolve = r })
  }, 3000, timers)
  loop.start()
  await Promise.resolve()
  const manual = loop.trigger()
  assert.equal(calls, 1)
  assert.equal(scheduled.size, 0)
  resolve()
  await manual
  assert.equal(scheduled.size, 1)
  loop.stop()
  assert.equal(scheduled.size, 0)
  loop.start()
  await Promise.resolve()
  const pending = loop.trigger()
  loop.stop()
  resolve()
  await pending
  assert.equal(calls, 2)
  assert.equal(scheduled.size, 0)
})
