import test from 'node:test'
import assert from 'node:assert/strict'
import { createPinia, setActivePinia } from 'pinia'
// Keep tests independent of browser storage and previously persisted history.
Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: { getItem: () => null, setItem: () => {} } })
const { useChatStore } = await import('./chatStore.js')

test('confirmation stays available while the preceding stream finishes', () => {
  setActivePinia(createPinia())
  const store = useChatStore()
  store.isStreaming = true
  store.pendingConfirmation = { confirmId: 'plan-token', originalMessage: 'delete these VMs' }
  store.confirmDestructiveAction()
  assert.equal(store.pendingConfirmation?.confirmId, 'plan-token')
})

test('approval sends the pending token without regenerating its conversation', async t => {
  setActivePinia(createPinia())
  const store = useChatStore()
  store.messages = [{ id: 1, role: 'user', content: 'delete these VMs' }, { id: 2, role: 'assistant', content: '', toolEvents: [], blocks: [] }]
  store.pendingConfirmation = { confirmId: 'plan-token', originalMessage: 'delete these VMs' }
  let sent
  t.mock.method(globalThis, 'fetch', async (_url, options) => {
    sent = JSON.parse(options.body)
    return new Response('data: {"type":"token","content":"Approved actions processed."}\n\ndata: {"type":"done"}\n\n')
  })
  await store.confirmDestructiveAction()
  assert.deepEqual(sent.confirmed_tools, ['plan-token'])
  assert.deepEqual(sent.history, [])
  assert.equal(store.messages[1].content, 'Approved actions processed.')
  assert.equal(store.isStreaming, false)
})


test('history cannot disappear beneath an active stream and clearing drops old approval', () => {
  setActivePinia(createPinia())
  const store = useChatStore()
  store.messages = [{ id: 1, role: 'assistant', content: '' }]
  store.isStreaming = true
  store.clearHistory()
  assert.equal(store.messages.length, 1)
  store.isStreaming = false
  store.pendingConfirmation = { confirmId: 'old-plan' }
  store.clearHistory()
  assert.equal(store.messages.length, 0)
  assert.equal(store.pendingConfirmation, null)
})
